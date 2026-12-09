package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/cluster"
	"webtopui/internal/gateway"
	"webtopui/internal/policy"
	"webtopui/internal/rbac"
	"webtopui/internal/sessions"
	"webtopui/internal/store"
)

func (a *API) listCatalog(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ws, err := a.st.CatalogForUser(r.Context(), c.user.ID)
	if err != nil {
		a.storeError(w, err, "catalog")
		return
	}
	profiles := map[string]bool{}
	for _, x := range ws {
		if x.ProfileMode != store.ProfileOff {
			if ps, err := a.mgr.Profiles(r.Context(), c.user.ID); err == nil {
				for _, p := range ps {
					profiles[p.WorkspaceID] = true
				}
			}
			break
		}
	}
	sys, err := a.st.GetSystemSettings(r.Context())
	if err != nil {
		a.storeError(w, err, "catalog")
		return
	}
	groups, err := a.st.UserGroupValues(r.Context(), c.user.ID)
	if err != nil {
		a.storeError(w, err, "catalog")
		return
	}
	var choices []egressChoiceJSON // loaded once, when a workspace lets the user choose
	out := make([]catalogItemJSON, 0, len(ws))
	for _, x := range ws {
		j := catalogItemJSON{ID: x.ID, Name: x.Name, Description: x.Description, Categories: x.Categories,
			ThumbnailURL: x.ThumbnailURL, Family: x.Family, Kind: x.Kind, LinkURL: x.LinkURL, Banner: x.Banner,
			LaunchForm: x.LaunchForm, NetworkChoice: x.NetworkChoice, Networks: []string{}, ProfileMode: x.ProfileMode,
			ProfileExists: profiles[x.ID],
			Available:     x.Kind == "link" || (x.ImageStatus == "ready" && x.ImageDigest != nil)}
		if x.NetworkChoice == "user" && x.Networks != nil {
			j.Networks = x.Networks
		}
		if j.LaunchForm == nil {
			j.LaunchForm = []store.LaunchField{}
		}
		pol := policy.Resolve(sys, groups, x.Settings)
		j.Recording = pol.Bool(policy.Recording)
		j.ZoneChoice = pol.Bool(policy.ZoneUserChoice) && !(pol.Bool(policy.ZoneRestrict) && pol.String(policy.Zone) != "")
		j.EgressChoices = []egressChoiceJSON{}
		if pol.Bool(policy.InternetAccess) {
			if gw := pol.String(policy.EgressGateway); gw != "" {
				j.EgressDefault = &gw
			}
			if pol.Bool(policy.EgressUserChoice) {
				if choices == nil {
					cs, err := a.st.UserEgressChoices(r.Context(), c.user.ID)
					if err != nil {
						a.storeError(w, err, "catalog")
						return
					}
					choices = []egressChoiceJSON{}
					for _, c := range cs {
						choices = append(choices, egressChoiceJSON{ID: c.ID, Name: c.Name, Description: c.Description})
					}
				}
				j.EgressChoices = choices
			}
		}
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, out)
}

// ---- access to a session ----

// Session access levels.
const (
	accessOwner      = "owner"
	accessController = "controller"
	accessViewer     = "viewer"
	accessAdmin      = "admin" // reached through a permission, not ownership or a share
)

// Needs of a session endpoint.
const (
	needRead    = iota // owner, share participant, or sessions.view
	needManage         // owner or sessions.manage
	needConnect        // owner, share participant, or (API keys) sessions.launch_for_user
)

// loadSession resolves {id} and checks the caller's access to it. It
// answers 404 rather than 403 for sessions the caller may not see.
func (a *API) loadSession(w http.ResponseWriter, r *http.Request, c *reqCtx, need int) (*store.Session, string, *store.Participant, bool) {
	id := r.PathValue("id")
	notFound := func() (*store.Session, string, *store.Participant, bool) {
		writeError(w, http.StatusNotFound, "not_found", "session not found")
		return nil, "", nil, false
	}
	if !gateway.ValidSessionID(id) {
		return notFound()
	}
	s, err := a.st.GetSession(r.Context(), id)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			a.storeError(w, err, "session")
			return nil, "", nil, false
		}
		return notFound()
	}
	if c.user != nil && s.UserID == c.user.ID {
		if s.State == store.StateTerminated && need != needRead {
			return notFound()
		}
		return s, accessOwner, nil, true
	}
	if c.user != nil && need != needManage && s.State != store.StateTerminated {
		if p, err := a.st.UserShare(r.Context(), s.ID, c.user.ID); err == nil {
			acc := accessViewer
			if p.Mode == policy.SharingControl {
				acc = accessController
			}
			return s, acc, p, true
		}
	}
	switch need {
	case needRead:
		if c.can(rbac.SessionsView) {
			return s, accessAdmin, nil, true
		}
	case needManage:
		if c.can(rbac.SessionsManage) && s.State != store.StateTerminated {
			return s, accessAdmin, nil, true
		}
	case needConnect:
		if c.key != nil && c.can(rbac.SessionsLaunchOther) && s.State != store.StateTerminated {
			return s, accessOwner, nil, true
		}
	}
	return notFound()
}

func (a *API) listMySessions(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	uid := r.URL.Query().Get("user_id")
	if c.user != nil && (uid == "" || uid == c.user.ID) {
		uid = c.user.ID
	} else if uid == "" {
		writeFieldErrors(w, map[string]string{"user_id": "required with an API key"})
		return
	} else if !c.can(rbac.SessionsView) {
		writeError(w, http.StatusForbidden, "forbidden", "missing permission "+rbac.SessionsView)
		return
	}
	ss, err := a.st.ListUserSessions(r.Context(), uid)
	if err != nil {
		a.storeError(w, err, "sessions")
		return
	}
	access := accessOwner
	if c.user == nil || uid != c.user.ID {
		access = accessAdmin
	}
	out := make([]sessionJSON, 0, len(ss))
	for _, s := range ss {
		out = append(out, a.toSessionJSON(r.Context(), s, access, nil, false))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) listSharedSessions(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ss, ps, err := a.st.SharedWithUser(r.Context(), c.user.ID)
	if err != nil {
		a.storeError(w, err, "sessions")
		return
	}
	out := make([]sessionJSON, 0, len(ss))
	for i, s := range ss {
		acc := accessViewer
		if ps[i].Mode == policy.SharingControl {
			acc = accessController
		}
		out = append(out, a.toSessionJSON(r.Context(), s, acc, ps[i], false))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) createSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var req struct {
		WorkspaceID       string            `json:"workspace_id"`
		Language          string            `json:"language"`
		Timezone          string            `json:"timezone"`
		LaunchValues      map[string]string `json:"launch_values"`
		Network           string            `json:"network"`
		PersistentProfile *bool             `json:"persistent_profile"`
		UserID            string            `json:"user_id"`
		PolicyOverrides   map[string]any    `json:"policy_overrides"`
		EgressGatewayID   string            `json:"egress_gateway_id"`
		ZoneID            string            `json:"zone_id"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.WorkspaceID == "" {
		writeFieldErrors(w, map[string]string{"workspace_id": "required"})
		return
	}
	target := c.user
	forOther := req.UserID != "" && (c.user == nil || req.UserID != c.user.ID)
	if c.user == nil && req.UserID == "" {
		writeFieldErrors(w, map[string]string{"user_id": "required with an API key"})
		return
	}
	if (forOther || req.PolicyOverrides != nil) && !c.can(rbac.SessionsLaunchOther) {
		writeError(w, http.StatusForbidden, "forbidden", "missing permission "+rbac.SessionsLaunchOther)
		return
	}
	if forOther {
		u, err := a.st.GetUser(r.Context(), req.UserID)
		if err != nil || u.Disabled {
			writeFieldErrors(w, map[string]string{"user_id": "unknown or disabled user"})
			return
		}
		target = u
	}
	var overrides policy.Values
	if req.PolicyOverrides != nil {
		v, errs := policy.ValidateLaunch(req.PolicyOverrides)
		if errs != nil {
			f := map[string]string{}
			for k, e := range errs {
				f["policy_overrides."+k] = e
			}
			writeFieldErrors(w, f)
			return
		}
		overrides = v
	}
	s, err := a.mgr.Launch(r.Context(), sessions.LaunchRequest{User: target, Actor: c.actor(), WorkspaceID: req.WorkspaceID,
		Language: req.Language, Timezone: req.Timezone, ClientIP: c.ip, LaunchValues: req.LaunchValues, Network: req.Network,
		PersistentProfile: req.PersistentProfile, PolicyOverrides: overrides, EgressGatewayID: req.EgressGatewayID,
		ZoneID: req.ZoneID})
	var inUse *store.ProfileInUseError
	var noHost *cluster.NoHostError
	var le *sessions.LaunchError
	var ul *sessions.UsageLimitError
	switch {
	case errors.As(err, &ul):
		writeError(w, http.StatusForbidden, "usage_limit", ul.Error())
		return
	case errors.As(err, &le):
		writeFieldErrors(w, le.Fields)
		return
	case errors.As(err, &inUse):
		writeJSON(w, http.StatusConflict, apiError{Code: "profile_in_use", SessionID: inUse.SessionID,
			Error: "This workspace keeps your files in a persistent profile, which only one session at a time can use. Resume your running session instead."})
		return
	case errors.As(err, &noHost):
		// Host names and reasons are for operators; others get the plain message.
		if c.can(rbac.HostsView) || c.can(rbac.HostsManage) {
			writeJSON(w, http.StatusServiceUnavailable, apiError{Code: "no_host", Error: noHost.Error(),
				Rejections: noHost.Rejections})
		} else {
			writeError(w, http.StatusServiceUnavailable, "no_host", "no server can run this desktop right now")
		}
		return
	case errors.Is(err, sessions.ErrNoDocker):
		writeError(w, http.StatusServiceUnavailable, "no_host", "no Docker host is reachable; try again later")
		return
	case errors.Is(err, store.ErrLimit):
		writeError(w, http.StatusConflict, "max_sessions", "you already run the maximum number of sessions; delete one first")
		return
	case errors.Is(err, sessions.ErrImageNotReady):
		writeError(w, http.StatusConflict, "image_not_ready", "this workspace is still being installed")
		return
	case errors.Is(err, sessions.ErrLinkWorkspace):
		writeError(w, http.StatusBadRequest, "link_workspace", "this workspace is a link; open its URL instead")
		return
	case errors.Is(err, sessions.ErrForbidden), errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "workspace not found")
		return
	case err != nil:
		a.storeError(w, err, "session")
		return
	}
	data := map[string]any{"workspace": s.WorkspaceName}
	if forOther {
		data["for_user"] = target.Username
	}
	if overrides != nil {
		data["policy_overrides"] = overrides
	}
	a.audit(r, c, "session.create", s.ID, data)
	acc := accessOwner
	if forOther {
		acc = accessAdmin
	}
	writeJSON(w, http.StatusAccepted, a.toSessionJSON(r.Context(), s, acc, nil, false))
}

func (a *API) getSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if s, acc, p, ok := a.loadSession(w, r, c, needRead); ok {
		writeJSON(w, http.StatusOK, a.toSessionJSON(r.Context(), s, acc, p, acc != accessViewer && acc != accessController))
	}
}

func (a *API) deleteSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	s, acc, _, ok := a.loadSession(w, r, c, needManage)
	if !ok {
		return
	}
	reason := "user_deleted"
	if acc == accessAdmin {
		reason = "admin_terminated"
	}
	s, err := a.mgr.Terminate(r.Context(), s.ID, reason, c.actor())
	if err != nil {
		a.storeError(w, err, "session")
		return
	}
	a.audit(r, c, "session.delete", s.ID, map[string]any{"owner": s.Username})
	writeJSON(w, http.StatusAccepted, a.toSessionJSON(r.Context(), s, acc, nil, false))
}

func (a *API) connectSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	s, acc, p, ok := a.loadSession(w, r, c, needConnect)
	if !ok {
		return
	}
	if s.State != store.StateReady {
		writeJSON(w, http.StatusConflict, apiError{Code: "not_ready", Error: "the session is " + s.State, SessionID: s.ID})
		return
	}
	if a.hostOffline(w, s) {
		return
	}
	var access gateway.Access
	switch {
	case p != nil:
		tok, err := a.mgr.ParticipantToken(p)
		if err != nil {
			a.storeError(w, err, "session")
			return
		}
		access = gateway.Access{UserID: c.user.ID, LoginID: c.login.ID, ParticipantID: p.ID, Token: tok,
			Controller: p.Mode == policy.SharingControl}
		_ = a.st.TouchParticipant(r.Context(), p.ID)
	case acc == accessOwner:
		tok, err := a.mgr.OwnerToken(s)
		if err != nil {
			a.storeError(w, err, "session")
			return
		}
		access = gateway.Access{UserID: s.UserID, ParticipantID: gateway.Owner, Token: tok, Controller: true}
		if c.login != nil {
			access.LoginID = c.login.ID
		} else {
			// An integration opens the desktop for its user: the link
			// works without a dashboard login (one use, 60 s).
			a.audit(r, c, "session.connect_link", s.ID, map[string]any{"owner": s.Username})
		}
		_ = a.mgr.Keepalive(r.Context(), s.ID)
		a.mgr.OnConnect(s)
	default:
		writeError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": a.gw.IssueTicket(s.ID, access)})
}

func (a *API) keepaliveSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	s, acc, _, ok := a.loadSession(w, r, c, needManage)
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
	writeJSON(w, http.StatusOK, a.toSessionJSON(r.Context(), s, acc, nil, false))
}

// hostOffline answers 503 host_offline when this replica cannot reach the
// session's host. The session is kept as it is until the host is back.
func (a *API) hostOffline(w http.ResponseWriter, s *store.Session) bool {
	if a.cl == nil || a.cl.Connected(s.HostID) {
		return false
	}
	writeJSON(w, http.StatusServiceUnavailable, apiError{Code: "host_offline", SessionID: s.ID,
		Error: "the server running this desktop is unreachable; it comes back when the server reconnects"})
	return true
}

// lifecycle runs stop/start/pause/resume.
func (a *API) lifecycle(w http.ResponseWriter, r *http.Request, c *reqCtx, action string, code int,
	fn func(s *store.Session) (*store.Session, error)) {
	s, acc, _, ok := a.loadSession(w, r, c, needManage)
	if !ok {
		return
	}
	if a.hostOffline(w, s) {
		return
	}
	s, err := fn(s)
	var ul *sessions.UsageLimitError
	switch {
	case errors.As(err, &ul):
		writeError(w, http.StatusForbidden, "usage_limit", ul.Error())
		return
	case errors.Is(err, sessions.ErrWrongState):
		writeError(w, http.StatusConflict, "wrong_state", err.Error())
		return
	case err != nil:
		a.storeError(w, err, "session")
		return
	}
	a.audit(r, c, "session."+action, s.ID, map[string]any{"owner": s.Username})
	writeJSON(w, code, a.toSessionJSON(r.Context(), s, acc, nil, false))
}

func (a *API) stopSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	a.lifecycle(w, r, c, "stop", http.StatusAccepted, func(s *store.Session) (*store.Session, error) {
		return a.mgr.Stop(r.Context(), s.ID, c.actor(), "requested")
	})
}

func (a *API) startSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	a.lifecycle(w, r, c, "start", http.StatusAccepted, func(s *store.Session) (*store.Session, error) {
		return a.mgr.StartStopped(r.Context(), s.ID, c.actor())
	})
}

func (a *API) pauseSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	a.lifecycle(w, r, c, "pause", http.StatusOK, func(s *store.Session) (*store.Session, error) {
		return a.mgr.Pause(r.Context(), s.ID, c.actor(), "requested")
	})
}

func (a *API) resumeSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	a.lifecycle(w, r, c, "resume", http.StatusOK, func(s *store.Session) (*store.Session, error) {
		return a.mgr.Resume(r.Context(), s.ID, c.actor())
	})
}

// ---- events & exec ----

type eventJSON struct {
	ID        int64          `json:"id"`
	TS        time.Time      `json:"ts"`
	Type      string         `json:"type"`
	ActorName string         `json:"actor_name"`
	Data      map[string]any `json:"data"`
}

func (a *API) sessionEvents(r *http.Request, id string) ([]eventJSON, error) {
	es, err := a.st.SessionEvents(r.Context(), id, 1000)
	if err != nil {
		return nil, err
	}
	out := make([]eventJSON, 0, len(es))
	for _, e := range es {
		out = append(out, eventJSON{ID: e.ID, TS: e.TS, Type: e.Type, ActorName: e.ActorName, Data: e.Data})
	}
	return out, nil
}

func (a *API) listSessionEvents(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	s, acc, _, ok := a.loadSession(w, r, c, needRead)
	if !ok {
		return
	}
	if acc == accessViewer || acc == accessController {
		writeError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	es, err := a.sessionEvents(r, s.ID)
	if err != nil {
		a.storeError(w, err, "events")
		return
	}
	writeJSON(w, http.StatusOK, es)
}

func (a *API) execSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var req struct {
		Command        string `json:"command"`
		User           string `json:"user"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	if !decode(w, r, &req) {
		return
	}
	s, _, _, ok := a.loadSession(w, r, c, needRead)
	if !ok {
		return
	}
	if req.User == "" {
		req.User = "user"
	}
	f := map[string]string{}
	if strings.TrimSpace(req.Command) == "" || len(req.Command) > 8192 {
		f["command"] = "1-8192 characters"
	}
	if req.User != "user" && req.User != "root" {
		f["user"] = "must be root or user"
	}
	if req.TimeoutSeconds == 0 {
		req.TimeoutSeconds = 30
	}
	if req.TimeoutSeconds < 1 || req.TimeoutSeconds > 600 {
		f["timeout_seconds"] = "must be between 1 and 600"
	}
	if len(f) > 0 {
		writeFieldErrors(w, f)
		return
	}
	if s.State != store.StateReady {
		writeError(w, http.StatusConflict, "not_ready", "the session is "+s.State)
		return
	}
	a.audit(r, c, "session.exec", s.ID, map[string]any{"owner": s.Username, "user": req.User, "command": req.Command})
	res, err := a.mgr.Exec(r.Context(), s, req.Command, req.User, time.Duration(req.TimeoutSeconds)*time.Second, c.actor())
	if err != nil {
		writeError(w, http.StatusBadGateway, "exec_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"exit_code": res.ExitCode, "output": strings.ToValidUTF8(string(res.Output), "\uFFFD")})
}

// ---- sharing ----

type shareJSON struct {
	ID            string     `json:"id"`
	SessionID     string     `json:"session_id"`
	Kind          string     `json:"kind"`
	Mode          string     `json:"mode"`
	UserID        *string    `json:"user_id"`
	Username      *string    `json:"username"`
	Label         string     `json:"label"`
	RequireLogin  bool       `json:"require_login"`
	CreatedByName string     `json:"created_by_name"`
	CreatedAt     time.Time  `json:"created_at"`
	ExpiresAt     *time.Time `json:"expires_at"`
	RevokedAt     *time.Time `json:"revoked_at"`
	LastUsedAt    *time.Time `json:"last_used_at"`
	Active        bool       `json:"active"`
}

func toShareJSON(p *store.Participant) shareJSON {
	return shareJSON{ID: p.ID, SessionID: p.SessionID, Kind: p.Kind, Mode: p.Mode, UserID: p.UserID, Username: p.Username,
		Label: p.Label, RequireLogin: p.RequireLogin, CreatedByName: p.CreatedByName, CreatedAt: p.CreatedAt,
		ExpiresAt: p.ExpiresAt, RevokedAt: p.RevokedAt, LastUsedAt: p.LastUsedAt, Active: p.Active(time.Now())}
}

func (a *API) participantsJSON(r *http.Request, sessionID string, all bool) ([]shareJSON, error) {
	ps, err := a.st.SessionParticipants(r.Context(), sessionID, all)
	if err != nil {
		return nil, err
	}
	out := make([]shareJSON, 0, len(ps))
	for _, p := range ps {
		out = append(out, toShareJSON(p))
	}
	return out, nil
}

func (a *API) listShares(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	s, acc, _, ok := a.loadSession(w, r, c, needRead)
	if !ok {
		return
	}
	if acc == accessViewer || acc == accessController {
		writeError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	out, err := a.participantsJSON(r, s.ID, true)
	if err != nil {
		a.storeError(w, err, "shares")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func shareErrorField(err error) (int, string, bool) {
	for _, e := range []error{sessions.ErrNotSecure, sessions.ErrSharingOff, sessions.ErrControlDenied, sessions.ErrLinksDenied,
		sessions.ErrGuestDenied, sessions.ErrShareSelf, sessions.ErrShareNoTarget} {
		if errors.Is(err, e) {
			return http.StatusBadRequest, e.Error(), true
		}
	}
	return 0, "", false
}

func (a *API) createShare(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var req struct {
		Mode         string `json:"mode"`
		UserID       string `json:"user_id"`
		Username     string `json:"username"`
		Link         bool   `json:"link"`
		RequireLogin *bool  `json:"require_login"`
		ExpiresIn    int    `json:"expires_in"`
		Label        string `json:"label"`
	}
	if !decode(w, r, &req) {
		return
	}
	s, _, _, ok := a.loadSession(w, r, c, needManage)
	if !ok {
		return
	}
	f := map[string]string{}
	if req.Mode != policy.SharingView && req.Mode != policy.SharingControl {
		f["mode"] = "must be view or control"
	}
	if len(req.Label) > 100 {
		f["label"] = "at most 100 characters"
	}
	if req.ExpiresIn < 0 {
		f["expires_in"] = "must not be negative"
	}
	if !req.Link {
		var u *store.User
		var err error
		switch {
		case req.UserID != "":
			u, err = a.st.GetUser(r.Context(), req.UserID)
		case req.Username != "":
			u, err = a.st.GetUserByUsername(r.Context(), req.Username)
		default:
			err = store.ErrNotFound
		}
		if err != nil || u.Disabled {
			f["username"] = "no such user"
		} else {
			req.UserID = u.ID
		}
	}
	if len(f) > 0 {
		writeFieldErrors(w, f)
		return
	}
	if s.State != store.StateReady && s.State != store.StatePaused {
		writeError(w, http.StatusConflict, "not_ready", "only running sessions can be shared")
		return
	}
	p, link, err := a.mgr.CreateShare(r.Context(), s, sessions.ShareRequest{Mode: req.Mode, UserID: req.UserID, Link: req.Link,
		RequireLogin: req.RequireLogin == nil || *req.RequireLogin, ExpiresIn: time.Duration(req.ExpiresIn) * time.Second,
		Label: strings.TrimSpace(req.Label), Actor: c.actor()})
	if code, msg, ok := shareErrorField(err); ok {
		writeError(w, code, "sharing_denied", msg)
		return
	}
	if err != nil {
		a.storeError(w, err, "share")
		return
	}
	p, err = a.st.GetParticipant(r.Context(), p.ID)
	if err != nil {
		a.storeError(w, err, "share")
		return
	}
	var u *string
	if link != "" {
		x := a.cfg.PublicOrigin() + "/share#" + link
		u = &x
	}
	a.audit(r, c, "session.share", s.ID, map[string]any{"share_id": p.ID, "kind": p.Kind, "mode": p.Mode, "user": p.Username,
		"require_login": p.RequireLogin, "expires_at": p.ExpiresAt})
	writeJSON(w, http.StatusCreated, map[string]any{"share": toShareJSON(p), "url": u})
}

func (a *API) revokeShare(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	s, _, _, ok := a.loadSession(w, r, c, needManage)
	if !ok {
		return
	}
	pid := r.PathValue("share_id")
	if err := a.mgr.RevokeParticipant(r.Context(), s, pid, c.actor()); err != nil {
		if errors.Is(err, sessions.ErrShareNotActive) {
			writeError(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		a.storeError(w, err, "share")
		return
	}
	a.audit(r, c, "session.share_revoked", s.ID, map[string]any{"share_id": pid})
	w.WriteHeader(http.StatusNoContent)
}

// redeemShare turns a share link into a connect URL.
func (a *API) redeemShare(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var req struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &req) {
		return
	}
	if !a.limiter.allow("redeem:" + c.ip) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many attempts; wait a minute")
		return
	}
	gone := func() {
		writeError(w, http.StatusNotFound, "not_found", "this share link was revoked, has expired or does not exist")
	}
	p, err := a.st.ParticipantByLink(r.Context(), auth.HashToken(req.Token))
	if err != nil || !p.Active(time.Now()) {
		gone()
		return
	}
	a.limiter.refund("redeem:" + c.ip)
	s, err := a.st.GetSession(r.Context(), p.SessionID)
	if err != nil || s.State == store.StateTerminated {
		gone()
		return
	}
	access := gateway.Access{ParticipantID: p.ID, Controller: p.Mode == policy.SharingControl}
	if p.RequireLogin {
		u, login := a.Authenticate(r)
		if u == nil || u.MustChangePassword || login.MFAEnrollRequired {
			writeError(w, http.StatusUnauthorized, "login_required", "sign in to open this shared desktop")
			return
		}
		access.UserID, access.LoginID = u.ID, login.ID
		c.user = u
	}
	if s.State != store.StateReady {
		writeError(w, http.StatusConflict, "not_ready", "the shared desktop is "+s.State+"; try again later")
		return
	}
	tok, err := a.mgr.ParticipantToken(p)
	if err != nil {
		a.storeError(w, err, "share")
		return
	}
	access.Token = tok
	_ = a.st.TouchParticipant(r.Context(), p.ID)
	a.audit(r, c, "session.share_opened", s.ID, map[string]any{"share_id": p.ID, "mode": p.Mode})
	writeJSON(w, http.StatusOK, map[string]any{"url": a.gw.IssueTicket(s.ID, access), "session_id": s.ID,
		"workspace_name": s.WorkspaceName, "owner": s.Username, "mode": p.Mode})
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
		out = append(out, a.toSessionJSON(r.Context(), s, accessAdmin, nil, true))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) sessionHistory(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	q := r.URL.Query()
	ss, total, err := a.st.SessionHistory(r.Context(), store.HistoryFilter{UserID: q.Get("user_id"),
		WorkspaceID: q.Get("workspace_id"), Query: strings.TrimSpace(q.Get("q")), Limit: queryInt(r, "limit", 50, 1, 200),
		Offset: queryInt(r, "offset", 0, 0, 1<<30)})
	if err != nil {
		a.storeError(w, err, "sessions")
		return
	}
	out := make([]sessionJSON, 0, len(ss))
	for _, s := range ss {
		out = append(out, a.toSessionJSON(r.Context(), s, accessAdmin, nil, false))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "total": total})
}

func (a *API) adminSessionDetail(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	id := r.PathValue("id")
	if !gateway.ValidSessionID(id) {
		writeError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	s, err := a.st.GetSession(r.Context(), id)
	if err != nil {
		a.storeError(w, err, "session")
		return
	}
	ps, err := a.participantsJSON(r, s.ID, true)
	if err != nil {
		a.storeError(w, err, "session")
		return
	}
	es, err := a.sessionEvents(r, s.ID)
	if err != nil {
		a.storeError(w, err, "session")
		return
	}
	recs := []recordingJSON{}
	if c.can(rbac.RecordingsView) {
		rs, err := a.st.SessionRecordings(r.Context(), s.ID)
		if err != nil {
			a.storeError(w, err, "session")
			return
		}
		for _, x := range rs {
			recs = append(recs, toRecordingJSON(x))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"session": a.toSessionJSON(r.Context(), s, accessAdmin, nil, true),
		"participants": ps, "events": es, "recordings": recs})
}

func (a *API) terminateSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	id := r.PathValue("id")
	if !gateway.ValidSessionID(id) {
		writeError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	s, err := a.mgr.Terminate(r.Context(), id, "admin_terminated", c.actor())
	if err != nil {
		a.storeError(w, err, "session")
		return
	}
	a.audit(r, c, "session.terminate", id, map[string]any{"owner": s.Username})
	writeJSON(w, http.StatusAccepted, a.toSessionJSON(r.Context(), s, accessAdmin, nil, true))
}

// shadowSession lets an admin watch (or take over) a user's session. It is
// always recorded in the session timeline and the audit log.
func (a *API) shadowSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if !c.can(rbac.SessionsShadow) {
		writeError(w, http.StatusForbidden, "forbidden", "missing permission "+rbac.SessionsShadow)
		return
	}
	var req struct {
		Mode   string `json:"mode"`
		Reason string `json:"reason"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Mode != policy.SharingView && req.Mode != policy.SharingControl {
		writeFieldErrors(w, map[string]string{"mode": "must be view or control"})
		return
	}
	if len(req.Reason) > 500 {
		writeFieldErrors(w, map[string]string{"reason": "at most 500 characters"})
		return
	}
	id := r.PathValue("id")
	if !gateway.ValidSessionID(id) {
		writeError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	s, err := a.st.GetSession(r.Context(), id)
	if err != nil {
		a.storeError(w, err, "session")
		return
	}
	if s.State != store.StateReady {
		writeError(w, http.StatusConflict, "not_ready", "the session is "+s.State)
		return
	}
	p, err := a.mgr.Shadow(r.Context(), s, req.Mode, strings.TrimSpace(req.Reason), c.actor())
	if errors.Is(err, sessions.ErrNotSecure) {
		writeError(w, http.StatusBadRequest, "not_secure", err.Error())
		return
	}
	if err != nil {
		a.storeError(w, err, "shadow")
		return
	}
	tok, err := a.mgr.ParticipantToken(p)
	if err != nil {
		a.storeError(w, err, "shadow")
		return
	}
	p, err = a.st.GetParticipant(r.Context(), p.ID)
	if err != nil {
		a.storeError(w, err, "shadow")
		return
	}
	a.audit(r, c, "session.shadow", s.ID, map[string]any{"owner": s.Username, "mode": req.Mode, "reason": req.Reason,
		"participant_id": p.ID})
	u := a.gw.IssueTicket(s.ID, gateway.Access{UserID: c.user.ID, LoginID: c.login.ID, ParticipantID: p.ID, Token: tok,
		Controller: req.Mode == policy.SharingControl})
	writeJSON(w, http.StatusOK, map[string]any{"url": u, "participant": toShareJSON(p)})
}

func (a *API) removeParticipant(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	id := r.PathValue("id")
	if !gateway.ValidSessionID(id) {
		writeError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	s, err := a.st.GetSession(r.Context(), id)
	if err != nil {
		a.storeError(w, err, "session")
		return
	}
	p, err := a.st.GetParticipant(r.Context(), r.PathValue("pid"))
	if err != nil || p.SessionID != s.ID {
		writeError(w, http.StatusNotFound, "not_found", "participant not found")
		return
	}
	own := c.user != nil && p.CreatedByID != nil && *p.CreatedByID == c.user.ID
	if !own && !c.can(rbac.SessionsManage) {
		writeError(w, http.StatusForbidden, "forbidden", "missing permission "+rbac.SessionsManage)
		return
	}
	if err := a.mgr.RevokeParticipant(r.Context(), s, p.ID, c.actor()); err != nil {
		if errors.Is(err, sessions.ErrShareNotActive) {
			writeError(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		a.storeError(w, err, "participant")
		return
	}
	a.audit(r, c, "session.participant_removed", s.ID, map[string]any{"participant_id": p.ID, "kind": p.Kind})
	w.WriteHeader(http.StatusNoContent)
}
