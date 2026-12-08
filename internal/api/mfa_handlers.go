package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"rsc.io/qr"

	"webtopui/internal/auth"
	"webtopui/internal/store"
)

type webauthnSession = webauthn.SessionData

// waUser adapts a user to go-webauthn.
type waUser struct {
	u     *store.User
	creds []webauthn.Credential
}

func (x *waUser) WebAuthnID() []byte   { return []byte(x.u.ID) }
func (x *waUser) WebAuthnName() string { return x.u.Username }
func (x *waUser) WebAuthnDisplayName() string {
	if x.u.DisplayName != "" {
		return x.u.DisplayName
	}
	return x.u.Username
}
func (x *waUser) WebAuthnCredentials() []webauthn.Credential { return x.creds }

// webAuthnFor returns the relying party (the dashboard's host) and u's credentials.
func (a *API) webAuthnFor(ctx context.Context, u *store.User) (*webauthn.WebAuthn, *waUser, error) {
	origin := a.cfg.PublicOrigin()
	pu, err := url.Parse(origin)
	if err != nil {
		return nil, nil, err
	}
	wa, err := webauthn.New(&webauthn.Config{RPID: pu.Hostname(), RPDisplayName: a.branding(ctx).ProductName,
		RPOrigins: []string{origin}})
	if err != nil {
		return nil, nil, err
	}
	rows, err := a.st.ListWebAuthn(ctx, u.ID)
	if err != nil {
		return nil, nil, err
	}
	wu := &waUser{u: u}
	for _, row := range rows {
		var c webauthn.Credential
		if json.Unmarshal(row.Credential, &c) == nil {
			wu.creds = append(wu.creds, c)
		}
	}
	return wa, wu, nil
}

type webauthnCredJSON struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func (a *API) getMFA(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	req, err := a.require2FA(r.Context(), c.user)
	if err != nil {
		a.storeError(w, err, "mfa")
		return
	}
	rows, err := a.st.ListWebAuthn(r.Context(), c.user.ID)
	if err != nil {
		a.storeError(w, err, "mfa")
		return
	}
	creds := make([]webauthnCredJSON, 0, len(rows))
	for _, x := range rows {
		creds = append(creds, webauthnCredJSON{ID: x.ID, Name: x.Name, CreatedAt: x.CreatedAt, LastUsedAt: x.LastUsedAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"required": req, "totp": c.user.TOTPSecretEnc != nil, "webauthn": creds,
		"recovery_codes": c.user.RecoveryCount})
}

func (a *API) totpSetup(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	secret := auth.NewTOTPSecret()
	exp := time.Now().Add(10 * time.Minute).Unix()
	tok := a.keys.Sign("totp-setup", c.user.ID+"|"+secret+"|"+strconv.FormatInt(exp, 10))
	u := auth.TOTPURL(a.branding(r.Context()).ProductName, c.user.Username, secret)
	code, err := qr.Encode(u, qr.M)
	if err != nil {
		a.storeError(w, err, "qr code")
		return
	}
	code.Scale = 6
	writeJSON(w, http.StatusOK, map[string]string{"setup_token": tok, "secret": secret, "otpauth_url": u,
		"qr_png": "data:image/png;base64," + base64.StdEncoding.EncodeToString(code.PNG())})
}

func (a *API) totpEnable(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var req struct {
		SetupToken string `json:"setup_token"`
		Code       string `json:"code"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !a.mfaLimit.allow("totp-enable:" + c.user.ID) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many attempts; wait a few minutes")
		return
	}
	raw, ok := a.keys.Verify("totp-setup", req.SetupToken)
	p := strings.Split(raw, "|")
	if !ok || len(p) != 3 || p[0] != c.user.ID {
		writeFieldErrors(w, map[string]string{"setup_token": "invalid; start the setup again"})
		return
	}
	if exp, err := strconv.ParseInt(p[2], 10, 64); err != nil || time.Now().Unix() > exp {
		writeFieldErrors(w, map[string]string{"setup_token": "expired; start the setup again"})
		return
	}
	step, ok := auth.VerifyTOTP(p[1], req.Code, time.Now(), 0)
	if !ok {
		writeFieldErrors(w, map[string]string{"code": "wrong code; check the clock of your device"})
		return
	}
	if err := a.st.SetTOTP(r.Context(), c.user.ID, a.keys.Seal([]byte(p[1]), []byte("totp:"+c.user.ID))); err != nil {
		a.storeError(w, err, "mfa")
		return
	}
	_, _ = a.st.UseTOTPStep(r.Context(), c.user.ID, step)
	codes, err := a.factorAdded(r.Context(), c.user)
	if err != nil {
		a.storeError(w, err, "mfa")
		return
	}
	a.audit(r, c, "account.totp_enabled", c.user.Username, nil)
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": codes})
}

// factorAdded runs after a second factor is registered: it lifts a pending
// enrollment requirement and, the first time, issues recovery codes.
func (a *API) factorAdded(ctx context.Context, u *store.User) ([]string, error) {
	if err := a.st.ClearMFAEnroll(ctx, u.ID); err != nil {
		return nil, err
	}
	if u.RecoveryCount > 0 {
		return nil, nil
	}
	return a.issueRecoveryCodes(ctx, u.ID)
}

func (a *API) issueRecoveryCodes(ctx context.Context, userID string) ([]string, error) {
	codes := auth.NewRecoveryCodes(10)
	hashes := make([][]byte, len(codes))
	for i, c := range codes {
		hashes[i] = auth.HashToken(auth.NormalizeRecoveryCode(c))
	}
	return codes, a.st.ReplaceRecoveryCodes(ctx, userID, hashes)
}

// lastFactorGuard refuses removing the only second factor while policy requires one.
func (a *API) lastFactorGuard(w http.ResponseWriter, r *http.Request, u *store.User, remaining int) bool {
	if remaining > 0 {
		return true
	}
	req, err := a.require2FA(r.Context(), u)
	if err != nil {
		a.storeError(w, err, "mfa")
		return false
	}
	if req {
		writeError(w, http.StatusConflict, "mfa_required", "two-factor authentication is required; add another factor before removing this one")
		return false
	}
	return true
}

// factorRemoved clears recovery codes once no second factor is left.
func (a *API) factorRemoved(ctx context.Context, userID string) {
	u, err := a.st.GetUser(ctx, userID)
	if err == nil && !u.HasMFA() {
		_ = a.st.ReplaceRecoveryCodes(ctx, userID, nil)
	}
}

func (a *API) totpDisable(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var req struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &req) {
		return
	}
	if c.user.TOTPSecretEnc == nil {
		writeError(w, http.StatusConflict, "not_enabled", "an authenticator app is not set up")
		return
	}
	if !a.mfaLimit.allow("totp-disable:"+c.user.ID) || !a.checkTOTP(r.Context(), c.user, req.Code) {
		writeFieldErrors(w, map[string]string{"code": "wrong code"})
		return
	}
	if !a.lastFactorGuard(w, r, c.user, c.user.WebAuthnCount) {
		return
	}
	if err := a.st.SetTOTP(r.Context(), c.user.ID, nil); err != nil {
		a.storeError(w, err, "mfa")
		return
	}
	a.factorRemoved(r.Context(), c.user.ID)
	a.audit(r, c, "account.totp_disabled", c.user.Username, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) webauthnBegin(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if !decode(w, r, &struct{}{}) {
		return
	}
	wa, wu, err := a.webAuthnFor(r.Context(), c.user)
	if err != nil {
		a.storeError(w, err, "webauthn")
		return
	}
	excl := make([]protocol.CredentialDescriptor, 0, len(wu.creds))
	for _, x := range wu.creds {
		excl = append(excl, x.Descriptor())
	}
	creation, sess, err := wa.BeginRegistration(wu, webauthn.WithExclusions(excl),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementDiscouraged))
	if err != nil {
		a.storeError(w, err, "webauthn")
		return
	}
	b, _ := json.Marshal(sess)
	tok := auth.RandomToken(32)
	if err := a.st.CreateFlow(r.Context(), tok, "", map[string]string{"purpose": "webauthn_register", "user_id": c.user.ID,
		"session": string(b)}, 5*time.Minute); err != nil {
		a.storeError(w, err, "webauthn")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state_token": tok, "options": creation})
}

func (a *API) webauthnFinish(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var req struct {
		StateToken string          `json:"state_token"`
		Name       string          `json:"name"`
		Credential json.RawMessage `json:"credential"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		req.Name = "Security key"
	}
	if len(req.Name) > 64 {
		writeFieldErrors(w, map[string]string{"name": "at most 64 characters"})
		return
	}
	data, err := a.st.GetFlow(r.Context(), req.StateToken, "")
	if err != nil || data["purpose"] != "webauthn_register" || data["user_id"] != c.user.ID {
		writeFieldErrors(w, map[string]string{"state_token": "expired; start again"})
		return
	}
	_ = a.st.DeleteFlow(r.Context(), req.StateToken)
	var sess webauthnSession
	if err := json.Unmarshal([]byte(data["session"]), &sess); err != nil {
		writeFieldErrors(w, map[string]string{"state_token": "invalid; start again"})
		return
	}
	wa, wu, err := a.webAuthnFor(r.Context(), c.user)
	if err != nil {
		a.storeError(w, err, "webauthn")
		return
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(req.Credential)
	if err != nil {
		writeFieldErrors(w, map[string]string{"credential": "could not read the security key's answer"})
		return
	}
	cred, err := wa.CreateCredential(wu, sess, parsed)
	if err != nil {
		writeFieldErrors(w, map[string]string{"credential": "the security key's answer was not accepted"})
		return
	}
	b, _ := json.Marshal(cred)
	row := &store.WebAuthnCredential{UserID: c.user.ID, Name: req.Name, CredentialID: cred.ID, Credential: b}
	if err := a.st.AddWebAuthn(r.Context(), row); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "conflict", "this security key is already registered")
			return
		}
		a.storeError(w, err, "webauthn")
		return
	}
	codes, err := a.factorAdded(r.Context(), c.user)
	if err != nil {
		a.storeError(w, err, "mfa")
		return
	}
	a.audit(r, c, "account.webauthn_added", c.user.Username, map[string]any{"name": req.Name})
	writeJSON(w, http.StatusOK, map[string]any{"credential": webauthnCredJSON{ID: row.ID, Name: row.Name,
		CreatedAt: row.CreatedAt}, "recovery_codes": codes})
}

func (a *API) webauthnDelete(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	remaining := c.user.WebAuthnCount - 1
	if c.user.TOTPSecretEnc != nil {
		remaining++
	}
	if !a.lastFactorGuard(w, r, c.user, remaining) {
		return
	}
	if err := a.st.DeleteWebAuthn(r.Context(), c.user.ID, r.PathValue("id")); err != nil {
		a.storeError(w, err, "security key")
		return
	}
	a.factorRemoved(r.Context(), c.user.ID)
	a.audit(r, c, "account.webauthn_removed", c.user.Username, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) newRecoveryCodes(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if !c.user.HasMFA() {
		writeError(w, http.StatusConflict, "not_enabled", "set up an authenticator app or a security key first")
		return
	}
	codes, err := a.issueRecoveryCodes(r.Context(), c.user.ID)
	if err != nil {
		a.storeError(w, err, "recovery codes")
		return
	}
	a.audit(r, c, "account.recovery_codes", c.user.Username, nil)
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": codes})
}
