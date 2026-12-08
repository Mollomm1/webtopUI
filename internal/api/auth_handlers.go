package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/go-webauthn/webauthn/protocol"

	"webtopui/internal/auth"
	"webtopui/internal/policy"
	"webtopui/internal/sso"
	"webtopui/internal/store"
)

var usernameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._@-]{0,63}$`)

type meResponse struct {
	User              userJSON `json:"user"`
	CSRFToken         string   `json:"csrf_token"`
	Permissions       []string `json:"permissions"`
	MFAEnrollRequired bool     `json:"mfa_enroll_required"`
}

type providerRef struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

func (a *API) getInfo(w http.ResponseWriter, r *http.Request) {
	n, err := a.st.CountUsers(r.Context())
	if err != nil {
		a.storeError(w, err, "info")
		return
	}
	ps, err := a.st.ListProviders(r.Context())
	if err != nil {
		a.storeError(w, err, "info")
		return
	}
	refs := []providerRef{}
	for _, p := range ps {
		if p.Enabled {
			refs = append(refs, providerRef{Slug: p.Slug, Name: p.Name, Kind: p.Kind})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":             a.version,
		"setup_required":      n == 0,
		"routing_mode":        a.cfg.Routing.Mode,
		"password_min_length": a.cfg.Security.PasswordMinLength,
		"branding":            a.branding(r.Context()),
		"providers":           refs,
	})
}

func (a *API) completeSetup(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if !a.limiter.allow("setup:" + c.ip) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many attempts; wait a minute")
		return
	}
	var req struct {
		SetupToken string `json:"setup_token"`
		Username   string `json:"username"`
		Password   string `json:"password"`
	}
	if !decode(w, r, &req) {
		return
	}
	a.setupMu.Lock()
	tok := a.setupToken
	a.setupMu.Unlock()
	if tok == "" {
		writeError(w, http.StatusConflict, "setup_done", "setup is already complete")
		return
	}
	if subtle.ConstantTimeCompare([]byte(req.SetupToken), []byte(tok)) != 1 {
		writeError(w, http.StatusForbidden, "bad_setup_token", "wrong setup token (see the manager log)")
		return
	}
	if !usernameRe.MatchString(req.Username) {
		writeFieldErrors(w, map[string]string{"username": "1-64 characters: letters, digits, . _ @ -"})
		return
	}
	if err := a.pwPolicy.Check(req.Password, req.Username); err != nil {
		writeFieldErrors(w, map[string]string{"password": err.Error()})
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	u, err := a.st.CreateFirstAdmin(r.Context(), req.Username, hash)
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "setup_done", "setup is already complete")
		return
	}
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	a.SetSetupToken("")
	c.user = u
	a.audit(r, c, "setup.admin_created", u.Username, nil)
	a.startLogin(w, r, c, u, store.NewLogin{})
}

func (a *API) login(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	limitKey := "login:" + c.ip
	if !a.limiter.allow(limitKey) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many login attempts; wait a minute")
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Provider string `json:"provider"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Provider != "" {
		a.ldapLogin(w, r, c, limitKey, req.Provider, req.Username, req.Password)
		return
	}
	const badCreds = "invalid username or password"
	u, err := a.st.GetUserByUsername(r.Context(), req.Username)
	if errors.Is(err, store.ErrNotFound) {
		auth.VerifyDummy(req.Password)
		a.audit(r, c, "auth.login_failed", req.Username, map[string]any{"reason": "unknown_user"})
		writeError(w, http.StatusUnauthorized, "invalid_credentials", badCreds)
		return
	}
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	if u.Locked(time.Now()) {
		a.audit(r, c, "auth.login_failed", u.Username, map[string]any{"reason": "locked"})
		writeJSON(w, http.StatusLocked, apiError{Error: "account locked after too many failed logins; try again later or ask an admin", Code: "locked"})
		return
	}
	ok, err := auth.VerifyPassword(u.PasswordHash, req.Password)
	if err != nil || !ok || u.Realm != "local" {
		if u.Realm == "local" {
			_ = a.st.RecordLoginFailure(r.Context(), u.ID, a.cfg.Security.LockoutThreshold, a.cfg.Security.LockoutDuration)
		}
		a.audit(r, c, "auth.login_failed", u.Username, map[string]any{"reason": "bad_password"})
		writeError(w, http.StatusUnauthorized, "invalid_credentials", badCreds)
		return
	}
	if u.Disabled {
		a.audit(r, c, "auth.login_failed", u.Username, map[string]any{"reason": "disabled"})
		writeError(w, http.StatusUnauthorized, "disabled", "this account is disabled")
		return
	}
	_ = a.st.RecordLoginSuccess(r.Context(), u.ID)
	a.limiter.refund(limitKey) // only failed attempts count against the address
	a.continueLogin(w, r, c, u, store.NewLogin{}, "password")
}

// ldapLogin checks a username and password against an LDAP provider.
func (a *API) ldapLogin(w http.ResponseWriter, r *http.Request, c *reqCtx, limitKey, slug, username, password string) {
	p, err := a.st.GetProviderBySlug(r.Context(), slug)
	if err != nil || !p.Enabled || p.Kind != "ldap" {
		writeFieldErrors(w, map[string]string{"provider": "unknown sign-in provider"})
		return
	}
	cfg, err := a.ldapConfig(p)
	if err != nil {
		a.log.Error("ldap provider config", "provider", p.Slug, "err", err)
		writeError(w, http.StatusBadGateway, "directory_unavailable", "the directory is misconfigured; ask an admin")
		return
	}
	id, err := cfg.Authenticate(r.Context(), username, password)
	if errors.Is(err, sso.ErrInvalidCredentials) {
		a.audit(r, c, "auth.login_failed", username, map[string]any{"reason": "bad_password", "provider": p.Slug})
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
		return
	}
	if err != nil {
		a.log.Warn("ldap login", "provider", p.Slug, "err", err)
		writeError(w, http.StatusBadGateway, "directory_unavailable", "the directory server could not be reached; try again later")
		return
	}
	u, err := a.upsertIdentity(r.Context(), p, id)
	if err != nil {
		a.audit(r, c, "auth.login_failed", username, map[string]any{"reason": err.Error(), "provider": p.Slug})
		writeError(w, http.StatusForbidden, "no_account", err.Error())
		return
	}
	a.limiter.refund(limitKey)
	a.continueLogin(w, r, c, u, store.NewLogin{ProviderID: &p.ID, SSOSubject: id.Subject}, "ldap")
}

// upsertIdentity maps a provider identity to a webtopUI user.
func (a *API) upsertIdentity(ctx context.Context, p *store.AuthProvider, id *sso.Identity) (*store.User, error) {
	if !usernameRe.MatchString(id.Username) {
		return nil, errors.New("the identity provider sent a username webtopUI cannot use: " + id.Username)
	}
	u, err := a.st.UpsertSSOUser(ctx, p, store.SSOProfile{Subject: id.Subject, Username: id.Username, Email: id.Email,
		DisplayName: id.DisplayName, Groups: id.Groups, Attributes: id.Attributes})
	switch {
	case errors.Is(err, store.ErrNoAccount):
		return nil, errors.New("no webtopUI account exists for you and this provider does not create accounts; ask an admin")
	case errors.Is(err, store.ErrUsernameTaken):
		return nil, errors.New("another account already uses the username " + id.Username + "; ask an admin")
	case err != nil:
		a.log.Error("sso user", "provider", p.Slug, "err", err)
		return nil, errors.New("sign-in failed")
	case u.Disabled:
		return nil, errors.New("this account is disabled")
	}
	return u, nil
}

// continueLogin asks for a second factor when the user has one, else logs in.
func (a *API) continueLogin(w http.ResponseWriter, r *http.Request, c *reqCtx, u *store.User, n store.NewLogin, method string) {
	c.user = u
	if !u.HasMFA() {
		a.audit(r, c, "auth.login", u.Username, map[string]any{"method": method})
		req, err := a.require2FA(r.Context(), u)
		if err != nil {
			a.storeError(w, err, "login")
			return
		}
		n.MFAEnrollRequired = req
		a.startLogin(w, r, c, u, n)
		return
	}
	data := map[string]string{"purpose": "mfa_login", "user_id": u.ID, "sso_subject": n.SSOSubject, "method": method}
	if n.ProviderID != nil {
		data["provider_id"] = *n.ProviderID
	}
	ch := mfaChallenge{Methods: []string{}}
	if u.TOTPSecretEnc != nil {
		ch.Methods = append(ch.Methods, "totp")
	}
	if u.WebAuthnCount > 0 {
		if wa, wu, err := a.webAuthnFor(r.Context(), u); err == nil {
			if assertion, sess, err := wa.BeginLogin(wu); err == nil {
				b, _ := json.Marshal(sess)
				data["webauthn_session"] = string(b)
				ch.Methods = append(ch.Methods, "webauthn")
				ch.WebAuthn = assertion
			} else {
				a.log.Warn("webauthn begin login", "user", u.Username, "err", err)
			}
		}
	}
	if u.RecoveryCount > 0 {
		ch.Methods = append(ch.Methods, "recovery")
	}
	ch.Token = auth.RandomToken(32)
	if err := a.st.CreateFlow(r.Context(), ch.Token, "", data, 5*time.Minute); err != nil {
		a.storeError(w, err, "login")
		return
	}
	writeJSON(w, http.StatusUnauthorized, apiError{Error: "enter your second factor", Code: "mfa_required", MFA: &ch})
}

type mfaChallenge struct {
	Token    string   `json:"token"`
	Methods  []string `json:"methods"`
	WebAuthn any      `json:"webauthn"`
}

// loginMFA completes a login with a second factor.
func (a *API) loginMFA(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var req struct {
		Token      string          `json:"mfa_token"`
		Method     string          `json:"method"`
		Code       string          `json:"code"`
		Credential json.RawMessage `json:"credential"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !a.limiter.allow("mfa-ip:"+c.ip) || !a.mfaLimit.allow("mfa:"+req.Token) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many attempts; sign in again in a few minutes")
		return
	}
	data, err := a.st.GetFlow(r.Context(), req.Token, "")
	if err != nil || data["purpose"] != "mfa_login" {
		writeError(w, http.StatusUnauthorized, "mfa_expired", "this sign-in has expired; enter your password again")
		return
	}
	u, err := a.st.GetUser(r.Context(), data["user_id"])
	if err != nil || u.Disabled {
		writeError(w, http.StatusUnauthorized, "mfa_expired", "this sign-in has expired; enter your password again")
		return
	}
	c.user = u
	ok := false
	switch req.Method {
	case "totp":
		ok = a.checkTOTP(r.Context(), u, req.Code)
	case "recovery":
		ok, err = a.st.UseRecoveryCode(r.Context(), u.ID, auth.HashToken(auth.NormalizeRecoveryCode(req.Code)))
		if err != nil {
			a.storeError(w, err, "recovery code")
			return
		}
	case "webauthn":
		ok = a.checkWebAuthnLogin(r.Context(), u, data["webauthn_session"], req.Credential)
	default:
		writeFieldErrors(w, map[string]string{"method": "must be totp, webauthn or recovery"})
		return
	}
	if !ok {
		a.audit(r, c, "auth.mfa_failed", u.Username, map[string]any{"method": req.Method})
		writeError(w, http.StatusUnauthorized, "invalid_code", "that code or security key was not accepted")
		return
	}
	_ = a.st.DeleteFlow(r.Context(), req.Token)
	a.limiter.refund("mfa-ip:" + c.ip)
	_ = a.st.RecordLoginSuccess(r.Context(), u.ID)
	a.audit(r, c, "auth.login", u.Username, map[string]any{"method": data["method"], "second_factor": req.Method})
	n := store.NewLogin{SSOSubject: data["sso_subject"]}
	if pid := data["provider_id"]; pid != "" {
		n.ProviderID = &pid
	}
	a.startLogin(w, r, c, u, n)
}

// checkTOTP verifies a TOTP code once (replays are refused).
func (a *API) checkTOTP(ctx context.Context, u *store.User, code string) bool {
	if u.TOTPSecretEnc == nil {
		return false
	}
	secret, err := a.keys.Open(u.TOTPSecretEnc, []byte("totp:"+u.ID))
	if err != nil {
		return false
	}
	step, ok := auth.VerifyTOTP(string(secret), code, time.Now(), u.TOTPLastStep)
	if !ok {
		return false
	}
	used, err := a.st.UseTOTPStep(ctx, u.ID, step)
	return err == nil && used
}

func (a *API) checkWebAuthnLogin(ctx context.Context, u *store.User, session string, cred json.RawMessage) bool {
	if session == "" || len(cred) == 0 {
		return false
	}
	wa, wu, err := a.webAuthnFor(ctx, u)
	if err != nil {
		return false
	}
	var sd webauthnSession
	if json.Unmarshal([]byte(session), &sd) != nil {
		return false
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(cred)
	if err != nil {
		return false
	}
	c, err := wa.ValidateLogin(wu, sd, parsed)
	if err != nil {
		return false
	}
	b, _ := json.Marshal(c)
	_ = a.st.UpdateWebAuthn(ctx, u.ID, c.ID, b)
	return true
}

// require2FA reports whether policy makes a second factor mandatory for u.
// OIDC and SAML users authenticate at their identity provider, which is
// where their second factor belongs.
func (a *API) require2FA(ctx context.Context, u *store.User) (bool, error) {
	if u.Realm == "oidc" || u.Realm == "saml" {
		return false, nil
	}
	sys, err := a.st.GetSystemSettings(ctx)
	if err != nil {
		return false, err
	}
	gv, err := a.st.UserGroupValues(ctx, u.ID)
	if err != nil {
		return false, err
	}
	return policy.Resolve(sys, gv, nil).Bool(policy.Require2FA), nil
}

// newLogin creates a dashboard login and sets its cookie.
func (a *API) newLogin(w http.ResponseWriter, r *http.Request, ip string, u *store.User, n store.NewLogin) (*store.AuthSession, error) {
	tok := auth.RandomToken(32)
	now := time.Now()
	exp := now.Add(a.cfg.LoginIdle)
	if abs := now.Add(a.cfg.LoginLifetime); abs.Before(exp) {
		exp = abs
	}
	ua := r.UserAgent()
	if len(ua) > 256 {
		ua = ua[:256]
	}
	n.UserID, n.TokenHash, n.CSRF, n.IP, n.UA, n.Expires = u.ID, auth.HashToken(tok), auth.RandomToken(24), ip, ua, exp
	login, err := a.st.CreateAuthSession(r.Context(), n)
	if err != nil {
		return nil, err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     a.CookieName(),
		Value:    tok,
		Path:     "/",
		Expires:  now.Add(a.cfg.LoginLifetime),
		HttpOnly: true,
		Secure:   a.cfg.Secure(),
		SameSite: http.SameSiteStrictMode,
	})
	return login, nil
}

// startLogin creates a dashboard login, sets the cookie and writes Me.
func (a *API) startLogin(w http.ResponseWriter, r *http.Request, c *reqCtx, u *store.User, n store.NewLogin) {
	login, err := a.newLogin(w, r, c.ip, u, n)
	if err != nil {
		a.storeError(w, err, "login")
		return
	}
	fresh, err := a.st.GetUser(r.Context(), u.ID)
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	a.writeMe(w, r, fresh, login)
}

func (a *API) writeMe(w http.ResponseWriter, r *http.Request, u *store.User, login *store.AuthSession) {
	perms, err := a.st.UserPermissions(r.Context(), u)
	if err != nil {
		a.storeError(w, err, "permissions")
		return
	}
	writeJSON(w, http.StatusOK, meResponse{User: toUserJSON(u), CSRFToken: login.CSRFToken, Permissions: perms.List(),
		MFAEnrollRequired: login.MFAEnrollRequired})
}

func (a *API) logout(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	redirect := a.singleLogoutURL(r.Context(), c.login)
	_ = a.st.DeleteAuthSession(r.Context(), c.login.ID)
	a.gw.ForgetLogin(c.login.ID)
	http.SetCookie(w, &http.Cookie{Name: a.CookieName(), Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: a.cfg.Secure(), SameSite: http.SameSiteStrictMode})
	a.audit(r, c, "auth.logout", c.user.Username, nil)
	writeJSON(w, http.StatusOK, map[string]*string{"redirect_url": redirect})
}

func (a *API) me(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	a.writeMe(w, r, c.user, c.login)
}

func (a *API) changePassword(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var req struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
	}
	if !decode(w, r, &req) {
		return
	}
	if c.user.Realm != "local" {
		writeError(w, http.StatusBadRequest, "external_account", "your password is managed by your identity provider")
		return
	}
	if ok, err := auth.VerifyPassword(c.user.PasswordHash, req.Current); err != nil || !ok {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "current password is wrong")
		return
	}
	if req.New == req.Current {
		writeFieldErrors(w, map[string]string{"new_password": "must differ from the current password"})
		return
	}
	if err := a.pwPolicy.Check(req.New, c.user.Username); err != nil {
		writeFieldErrors(w, map[string]string{"new_password": err.Error()})
		return
	}
	hash, err := auth.HashPassword(req.New)
	if err != nil {
		a.storeError(w, err, "password")
		return
	}
	if err := a.st.SetPassword(r.Context(), c.user.ID, hash, false); err != nil {
		a.storeError(w, err, "user")
		return
	}
	// Sign out every other browser.
	_ = a.st.DeleteUserAuthSessions(r.Context(), c.user.ID, c.login.ID)
	a.gw.ForgetUser(c.user.ID, c.login.ID)
	a.audit(r, c, "auth.password_changed", c.user.Username, nil)
	w.WriteHeader(http.StatusNoContent)
}
