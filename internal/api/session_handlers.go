package api

import (
	"errors"
	"net/http"

	"webtopui/internal/gateway"
	"webtopui/internal/sessions"
	"webtopui/internal/store"
)

func (a *API) listCatalog(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ws, err := a.st.CatalogForUser(r.Context(), c.user.ID)
	if err != nil {
		a.storeError(w, err, "catalog")
		return
	}
	out := make([]catalogItemJSON, 0, len(ws))
	for _, w := range ws {
		out = append(out, catalogItemJSON{ID: w.ID, Name: w.Name, Description: w.Description, Categories: w.Categories,
			ThumbnailURL: w.ThumbnailURL, Family: w.Family, Available: w.ImageStatus == "ready" && w.ImageDigest != nil})
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) listMySessions(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ss, err := a.st.ListUserSessions(r.Context(), c.user.ID)
	if err != nil {
		a.storeError(w, err, "sessions")
		return
	}
	out := make([]sessionJSON, 0, len(ss))
	for _, s := range ss {
		out = append(out, a.toSessionJSON(s, false))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) createSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var req struct {
		WorkspaceID string `json:"workspace_id"`
		Language    string `json:"language"`
		Timezone    string `json:"timezone"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.WorkspaceID == "" {
		writeFieldErrors(w, map[string]string{"workspace_id": "required"})
		return
	}
	s, err := a.mgr.Launch(r.Context(), sessions.LaunchRequest{User: c.user, WorkspaceID: req.WorkspaceID,
		Language: req.Language, Timezone: req.Timezone})
	var inUse *store.ProfileInUseError
	switch {
	case errors.As(err, &inUse):
		writeJSON(w, http.StatusConflict, apiError{Code: "profile_in_use", SessionID: inUse.SessionID,
			Error: "This workspace keeps your files in a persistent profile, which only one session at a time can use. Resume your running session instead."})
		return
	case errors.Is(err, store.ErrLimit):
		writeError(w, http.StatusConflict, "max_sessions", "you already run the maximum number of sessions; delete one first")
		return
	case errors.Is(err, sessions.ErrImageNotReady):
		writeError(w, http.StatusConflict, "image_not_ready", "this workspace is still being installed")
		return
	case errors.Is(err, sessions.ErrForbidden), errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "workspace not found")
		return
	case err != nil:
		a.storeError(w, err, "session")
		return
	}
	a.audit(r, c, "session.create", s.ID, map[string]any{"workspace": s.WorkspaceName})
	writeJSON(w, http.StatusAccepted, a.toSessionJSON(s, false))
}

// ownSession loads a session the caller owns.
func (a *API) ownSession(w http.ResponseWriter, r *http.Request, c *reqCtx) (*store.Session, bool) {
	id := r.PathValue("id")
	if !gateway.ValidSessionID(id) {
		writeError(w, http.StatusNotFound, "not_found", "session not found")
		return nil, false
	}
	s, err := a.st.GetSession(r.Context(), id)
	if err != nil || s.UserID != c.user.ID || s.State == store.StateTerminated {
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			a.storeError(w, err, "session")
			return nil, false
		}
		writeError(w, http.StatusNotFound, "not_found", "session not found")
		return nil, false
	}
	return s, true
}

func (a *API) getSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if s, ok := a.ownSession(w, r, c); ok {
		writeJSON(w, http.StatusOK, a.toSessionJSON(s, true))
	}
}

func (a *API) deleteSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	s, ok := a.ownSession(w, r, c)
	if !ok {
		return
	}
	s, err := a.mgr.Terminate(r.Context(), s.ID, "user_deleted")
	if err != nil {
		a.storeError(w, err, "session")
		return
	}
	a.audit(r, c, "session.delete", s.ID, nil)
	writeJSON(w, http.StatusAccepted, a.toSessionJSON(s, false))
}

func (a *API) connectSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	s, ok := a.ownSession(w, r, c)
	if !ok {
		return
	}
	if s.State != store.StateReady {
		writeError(w, http.StatusConflict, "not_ready", "the session is "+s.State)
		return
	}
	_ = a.mgr.Keepalive(r.Context(), s.ID)
	writeJSON(w, http.StatusOK, map[string]string{"url": a.gw.IssueTicket(s.ID, c.user.ID, c.login.ID)})
}

func (a *API) keepaliveSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	s, ok := a.ownSession(w, r, c)
	if !ok {
		return
	}
	if err := a.mgr.Keepalive(r.Context(), s.ID); err != nil {
		a.storeError(w, err, "session")
		return
	}
	s, err := a.st.GetSession(r.Context(), s.ID)
	if err != nil {
		a.storeError(w, err, "session")
		return
	}
	writeJSON(w, http.StatusOK, a.toSessionJSON(s, false))
}

// ---- admin ----

func (a *API) listAllSessions(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ss, err := a.st.ListLiveSessions(r.Context())
	if err != nil {
		a.storeError(w, err, "sessions")
		return
	}
	out := make([]sessionJSON, 0, len(ss))
	for _, s := range ss {
		out = append(out, a.toSessionJSON(s, true))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) terminateSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	id := r.PathValue("id")
	if !gateway.ValidSessionID(id) {
		writeError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	s, err := a.mgr.Terminate(r.Context(), id, "admin_terminated")
	if err != nil {
		a.storeError(w, err, "session")
		return
	}
	a.audit(r, c, "session.terminate", id, map[string]any{"owner": s.Username})
	writeJSON(w, http.StatusAccepted, a.toSessionJSON(s, true))
}
