package api

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"regexp"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/store"
)

var usernameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._@-]{0,63}$`)

type meResponse struct {
	User      userJSON `json:"user"`
	CSRFToken string   `json:"csrf_token"`
}

func (a *API) getInfo(w http.ResponseWriter, r *http.Request) {
	n, err := a.st.CountUsers(r.Context())
	if err != nil {
		a.storeError(w, err, "info")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":             a.version,
		"setup_required":      n == 0,
		"routing_mode":        a.cfg.Routing.Mode,
		"password_min_length": a.cfg.Security.PasswordMinLength,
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
	a.startLogin(w, r, c, u)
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
	}
	if !decode(w, r, &req) {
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
	if err != nil || !ok {
		_ = a.st.RecordLoginFailure(r.Context(), u.ID, a.cfg.Security.LockoutThreshold, a.cfg.Security.LockoutDuration)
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
	c.user = u
	a.audit(r, c, "auth.login", u.Username, nil)
	a.startLogin(w, r, c, u)
}

// startLogin creates a dashboard login, sets the cookie and writes Me.
func (a *API) startLogin(w http.ResponseWriter, r *http.Request, c *reqCtx, u *store.User) {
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
	login, err := a.st.CreateAuthSession(r.Context(), u.ID, auth.HashToken(tok), auth.RandomToken(24), c.ip, ua, exp)
	if err != nil {
		a.storeError(w, err, "login")
		return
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
	fresh, err := a.st.GetUser(r.Context(), u.ID)
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	writeJSON(w, http.StatusOK, meResponse{User: toUserJSON(fresh), CSRFToken: login.CSRFToken})
}

func (a *API) logout(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	_ = a.st.DeleteAuthSession(r.Context(), c.login.ID)
	a.gw.ForgetLogin(c.login.ID)
	http.SetCookie(w, &http.Cookie{Name: a.CookieName(), Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: a.cfg.Secure(), SameSite: http.SameSiteStrictMode})
	a.audit(r, c, "auth.logout", c.user.Username, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) me(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	writeJSON(w, http.StatusOK, meResponse{User: toUserJSON(c.user), CSRFToken: c.login.CSRFToken})
}

func (a *API) changePassword(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var req struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
	}
	if !decode(w, r, &req) {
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
