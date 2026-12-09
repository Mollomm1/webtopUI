package api

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"webtopui/internal/auth"
	"webtopui/internal/config"
	"webtopui/internal/docker"
	"webtopui/internal/policy"
	"webtopui/internal/rbac"
	"webtopui/internal/runtime"
	"webtopui/internal/sessions"
	"webtopui/internal/store"
)

// ---- policy & system settings ----

func (a *API) listPolicyDefinitions(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	writeJSON(w, http.StatusOK, policy.Defs)
}

func (a *API) getSystemSettings(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	v, err := a.st.GetSystemSettings(r.Context())
	if err != nil {
		a.storeError(w, err, "settings")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"values": v})
}

func (a *API) putSystemSettings(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var req struct {
		Values map[string]any `json:"values"`
	}
	if !decode(w, r, &req) {
		return
	}
	v, errs := policy.Validate(policy.ScopeSystem, req.Values)
	if errs != nil {
		writeFieldErrors(w, errs)
		return
	}
	if !a.refsExist(w, r, &v, "") {
		return
	}
	if err := a.st.PutSystemSettings(r.Context(), v); err != nil {
		a.storeError(w, err, "settings")
		return
	}
	a.audit(r, c, "settings.update", "system", map[string]any{"values": v})
	writeJSON(w, http.StatusOK, map[string]any{"values": v})
}

// ---- anti-escalation ----

// mayManageUser: only someone holding every permission of target may change
// it (so a user manager cannot take over an admin by resetting a password).
func (a *API) mayManageUser(w http.ResponseWriter, r *http.Request, c *reqCtx, target *store.User) bool {
	tp, err := a.st.UserPermissions(r.Context(), target)
	if err != nil {
		a.storeError(w, err, "user")
		return false
	}
	if !c.perms.Covers(tp) {
		writeError(w, http.StatusForbidden, "escalation", "this user has permissions you do not have")
		return false
	}
	return true
}

// mayGrantGroups: adding someone to groups grants the groups' roles.
func (a *API) mayGrantGroups(w http.ResponseWriter, r *http.Request, c *reqCtx, groupIDs []string) bool {
	if len(groupIDs) == 0 {
		return true
	}
	gp, err := a.st.GroupPermissions(r.Context(), groupIDs)
	if err != nil {
		a.storeError(w, err, "groups")
		return false
	}
	if !c.perms.Covers(gp) {
		writeError(w, http.StatusForbidden, "escalation", "these groups grant permissions you do not have")
		return false
	}
	return true
}

var attrKeyRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

func validAttributes(m map[string]string) string {
	if len(m) > 50 {
		return "at most 50 attributes"
	}
	for k, v := range m {
		if !attrKeyRe.MatchString(k) {
			return "names are 1-64 characters: letters, digits, _ . -"
		}
		if len(v) > 1024 {
			return "values are at most 1024 characters"
		}
	}
	return ""
}

func keepLogin(c *reqCtx, userID string) string {
	if c.login != nil && c.user != nil && c.user.ID == userID {
		return c.login.ID
	}
	return ""
}

// ---- users ----

func (a *API) listUsers(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	us, err := a.st.ListUsers(r.Context())
	if err != nil {
		a.storeError(w, err, "users")
		return
	}
	out := make([]userJSON, 0, len(us))
	for _, u := range us {
		out = append(out, toUserJSON(u))
	}
	writeJSON(w, http.StatusOK, out)
}

func validRole(r string) bool { return r == "admin" || r == "user" }

func (a *API) createUser(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var req struct {
		Username           string            `json:"username"`
		Password           string            `json:"password"`
		DisplayName        string            `json:"display_name"`
		Email              string            `json:"email"`
		Role               string            `json:"role"`
		MustChangePassword bool              `json:"must_change_password"`
		GroupIDs           []string          `json:"group_ids"`
		Attributes         map[string]string `json:"attributes"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Role == "" {
		req.Role = "user"
	}
	if msg := validAttributes(req.Attributes); msg != "" {
		writeFieldErrors(w, map[string]string{"attributes": msg})
		return
	}
	if req.Role == "admin" && !c.can(rbac.All) {
		writeError(w, http.StatusForbidden, "escalation", "only administrators can create administrators")
		return
	}
	if !a.mayGrantGroups(w, r, c, req.GroupIDs) {
		return
	}
	fields := map[string]string{}
	if !usernameRe.MatchString(req.Username) {
		fields["username"] = "1-64 characters: letters, digits, . _ @ -"
	}
	if !validRole(req.Role) {
		fields["role"] = "must be admin or user"
	}
	if err := a.pwPolicy.Check(req.Password, req.Username); err != nil {
		fields["password"] = err.Error()
	}
	if len(req.DisplayName) > 128 {
		fields["display_name"] = "at most 128 characters"
	}
	if len(req.Email) > 254 {
		fields["email"] = "at most 254 characters"
	}
	if len(fields) > 0 {
		writeFieldErrors(w, fields)
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	u, err := a.st.CreateUser(r.Context(), &store.User{Username: req.Username, DisplayName: req.DisplayName,
		Email: req.Email, Role: req.Role, PasswordHash: hash, MustChangePassword: req.MustChangePassword, Realm: "local",
		Attributes: req.Attributes}, req.GroupIDs)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "conflict", "a user with this username already exists")
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			writeFieldErrors(w, map[string]string{"group_ids": "unknown group"})
			return
		}
		a.storeError(w, err, "user")
		return
	}
	a.audit(r, c, "user.create", u.Username, map[string]any{"role": u.Role})
	writeJSON(w, http.StatusCreated, toUserJSON(u))
}

func (a *API) getUser(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	u, err := a.st.GetUser(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	writeJSON(w, http.StatusOK, toUserJSON(u))
}

func (a *API) updateUser(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var req struct {
		DisplayName        *string            `json:"display_name"`
		Email              *string            `json:"email"`
		Role               *string            `json:"role"`
		Disabled           *bool              `json:"disabled"`
		MustChangePassword *bool              `json:"must_change_password"`
		GroupIDs           *[]string          `json:"group_ids"`
		Attributes         *map[string]string `json:"attributes"`
	}
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if req.Role != nil && !validRole(*req.Role) {
		writeFieldErrors(w, map[string]string{"role": "must be admin or user"})
		return
	}
	if req.Attributes != nil {
		if msg := validAttributes(*req.Attributes); msg != "" {
			writeFieldErrors(w, map[string]string{"attributes": msg})
			return
		}
	}
	target, err := a.st.GetUser(r.Context(), id)
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	if !a.mayManageUser(w, r, c, target) {
		return
	}
	if req.Role != nil && *req.Role == "admin" && target.Role != "admin" && !c.can(rbac.All) {
		writeError(w, http.StatusForbidden, "escalation", "only administrators can make someone an administrator")
		return
	}
	if req.GroupIDs != nil {
		var added []string
		for _, g := range *req.GroupIDs {
			if !slices.Contains(target.GroupIDs, g) {
				added = append(added, g)
			}
		}
		if !a.mayGrantGroups(w, r, c, added) {
			return
		}
	}
	losesAdmin := target.Role == "admin" && !target.Disabled &&
		((req.Role != nil && *req.Role != "admin") || (req.Disabled != nil && *req.Disabled))
	if losesAdmin {
		if c.user != nil && id == c.user.ID {
			writeError(w, http.StatusBadRequest, "self", "you cannot demote or disable yourself")
			return
		}
		if n, err := a.st.CountAdmins(r.Context()); err == nil && n <= 1 {
			writeError(w, http.StatusBadRequest, "last_admin", "keep at least one enabled admin")
			return
		}
	}
	u, err := a.st.UpdateUser(r.Context(), id, store.UserPatch{DisplayName: req.DisplayName, Email: req.Email,
		Role: req.Role, Disabled: req.Disabled, MustChangePassword: req.MustChangePassword, GroupIDs: req.GroupIDs,
		Attributes: req.Attributes})
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	if u.Disabled {
		// A disabled user loses dashboard logins (and so desktop access) at once.
		_ = a.st.DeleteUserAuthSessions(r.Context(), u.ID, "")
		a.gw.ForgetUser(u.ID, "")
	}
	a.audit(r, c, "user.update", u.Username, nil)
	writeJSON(w, http.StatusOK, toUserJSON(u))
}

func (a *API) deleteUser(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	id := r.PathValue("id")
	if c.user != nil && id == c.user.ID {
		writeError(w, http.StatusBadRequest, "self", "you cannot delete yourself")
		return
	}
	u, err := a.st.GetUser(r.Context(), id)
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	if !a.mayManageUser(w, r, c, u) {
		return
	}
	if u.Role == "admin" && !u.Disabled {
		if n, err := a.st.CountAdmins(r.Context()); err == nil && n <= 1 {
			writeError(w, http.StatusBadRequest, "last_admin", "keep at least one enabled admin")
			return
		}
	}
	if err := a.mgr.TerminateUserSessions(r.Context(), id, c.actor()); err != nil {
		a.storeError(w, err, "user sessions")
		return
	}
	if err := a.st.DeleteUser(r.Context(), id); err != nil {
		a.storeError(w, err, "user")
		return
	}
	a.gw.ForgetUser(id, "")
	_ = a.st.DeleteScopeMappings(r.Context(), "user", id)
	a.audit(r, c, "user.delete", u.Username, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) resetUserPassword(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var req struct {
		Password           string `json:"password"`
		MustChangePassword *bool  `json:"must_change_password"`
	}
	if !decode(w, r, &req) {
		return
	}
	u, err := a.st.GetUser(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	if !a.mayManageUser(w, r, c, u) {
		return
	}
	if u.Realm != "local" {
		writeError(w, http.StatusBadRequest, "external_account", "this user signs in through an identity provider")
		return
	}
	if err := a.pwPolicy.Check(req.Password, u.Username); err != nil {
		writeFieldErrors(w, map[string]string{"password": err.Error()})
		return
	}
	must := true
	if req.MustChangePassword != nil {
		must = *req.MustChangePassword
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	if err := a.st.SetPassword(r.Context(), u.ID, hash, must); err != nil {
		a.storeError(w, err, "user")
		return
	}
	keep := keepLogin(c, u.ID)
	_ = a.st.DeleteUserAuthSessions(r.Context(), u.ID, keep)
	a.gw.ForgetUser(u.ID, keep)
	a.audit(r, c, "user.password_reset", u.Username, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) unlockUser(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	u, err := a.st.Unlock(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	a.audit(r, c, "user.unlock", u.Username, nil)
	writeJSON(w, http.StatusOK, toUserJSON(u))
}

// resetUserMFA removes a user's second factors (lost phone or key) and ends
// their logins; they enroll again at the next login when policy requires it.
func (a *API) resetUserMFA(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	u, err := a.st.GetUser(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	if !a.mayManageUser(w, r, c, u) {
		return
	}
	if err := a.st.ResetMFA(r.Context(), u.ID); err != nil {
		a.storeError(w, err, "user")
		return
	}
	keep := keepLogin(c, u.ID)
	_ = a.st.DeleteUserAuthSessions(r.Context(), u.ID, keep)
	a.gw.ForgetUser(u.ID, keep)
	a.audit(r, c, "user.mfa_reset", u.Username, nil)
	if u, err = a.st.GetUser(r.Context(), u.ID); err != nil {
		a.storeError(w, err, "user")
		return
	}
	writeJSON(w, http.StatusOK, toUserJSON(u))
}

// ---- groups ----

type groupInput struct {
	Name         *string               `json:"name"`
	Description  *string               `json:"description"`
	Priority     *int                  `json:"priority"`
	AutoAddUsers *bool                 `json:"auto_add_users"`
	Settings     *map[string]any       `json:"settings"`
	MemberIDs    *[]string             `json:"member_ids"`
	WorkspaceIDs *[]string             `json:"workspace_ids"`
	SSOMappings  *[]store.GroupMapping `json:"sso_mappings"`
}

func (in groupInput) patch(creating bool) (store.GroupPatch, map[string]string) {
	p := store.GroupPatch{Name: in.Name, Description: in.Description, Priority: in.Priority,
		AutoAddUsers: in.AutoAddUsers, MemberIDs: in.MemberIDs, WorkspaceIDs: in.WorkspaceIDs, SSOMappings: in.SSOMappings}
	fields := map[string]string{}
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		p.Name = &n
		if n == "" || len(n) > 64 {
			fields["name"] = "1-64 characters"
		}
	} else if creating {
		fields["name"] = "required"
	}
	if in.Description != nil && len(*in.Description) > 512 {
		fields["description"] = "at most 512 characters"
	}
	if in.Priority != nil && (*in.Priority < 1 || *in.Priority > 1000) {
		fields["priority"] = "must be between 1 and 1000"
	}
	if in.SSOMappings != nil {
		if len(*in.SSOMappings) > 100 {
			fields["sso_mappings"] = "at most 100 mappings"
		}
		for _, m := range *in.SSOMappings {
			if m.ProviderID == "" || strings.TrimSpace(m.Value) == "" || len(m.Value) > 512 {
				fields["sso_mappings"] = "each mapping needs a provider and a value (at most 512 characters)"
			}
		}
	}
	if in.Settings != nil {
		v, errs := policy.Validate(policy.ScopeGroup, *in.Settings)
		for k, e := range errs {
			fields["settings."+k] = e
		}
		p.Settings = &v
	}
	if len(fields) == 0 {
		fields = nil
	}
	return p, fields
}

func (a *API) listGroups(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	gs, err := a.st.ListGroups(r.Context())
	if err != nil {
		a.storeError(w, err, "groups")
		return
	}
	out := make([]groupJSON, 0, len(gs))
	for _, g := range gs {
		out = append(out, toGroupJSON(g))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) createGroup(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in groupInput
	if !decode(w, r, &in) {
		return
	}
	p, fields := in.patch(true)
	if fields != nil {
		writeFieldErrors(w, fields)
		return
	}
	if !a.refsExist(w, r, p.Settings, "settings.") {
		return
	}
	g, err := a.st.CreateGroup(r.Context(), p)
	if err != nil {
		a.storeError(w, err, "group")
		return
	}
	a.audit(r, c, "group.create", g.Name, nil)
	writeJSON(w, http.StatusCreated, toGroupJSON(g))
}

func (a *API) getGroup(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	g, err := a.st.GetGroup(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "group")
		return
	}
	writeJSON(w, http.StatusOK, toGroupJSON(g))
}

func (a *API) updateGroup(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in groupInput
	if !decode(w, r, &in) {
		return
	}
	p, fields := in.patch(false)
	if fields != nil {
		writeFieldErrors(w, fields)
		return
	}
	if !a.refsExist(w, r, p.Settings, "settings.") {
		return
	}
	cur, err := a.st.GetGroup(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "group")
		return
	}
	if cur.IsSystem && p.Name != nil && *p.Name != cur.Name {
		writeError(w, http.StatusBadRequest, "system_group", "the built-in group cannot be renamed")
		return
	}
	if (p.MemberIDs != nil || p.SSOMappings != nil || (p.AutoAddUsers != nil && *p.AutoAddUsers)) &&
		!a.mayGrantGroups(w, r, c, []string{cur.ID}) {
		return
	}
	g, err := a.st.UpdateGroup(r.Context(), cur.ID, p)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeFieldErrors(w, map[string]string{"sso_mappings": "unknown provider, member or workspace"})
			return
		}
		a.storeError(w, err, "group")
		return
	}
	a.audit(r, c, "group.update", g.Name, nil)
	writeJSON(w, http.StatusOK, toGroupJSON(g))
}

func (a *API) deleteGroup(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	g, err := a.st.GetGroup(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "group")
		return
	}
	if g.IsSystem {
		writeError(w, http.StatusBadRequest, "system_group", "the built-in group cannot be deleted")
		return
	}
	if err := a.st.DeleteGroup(r.Context(), g.ID); err != nil {
		a.storeError(w, err, "group")
		return
	}
	_ = a.st.DeleteScopeMappings(r.Context(), "group", g.ID)
	a.audit(r, c, "group.delete", g.Name, nil)
	w.WriteHeader(http.StatusNoContent)
}

// ---- registry & workspaces ----

func (a *API) workspaceJSON(r *http.Request, w *store.Workspace) (workspaceJSON, error) {
	sys, err := a.st.GetSystemSettings(r.Context())
	if err != nil {
		return workspaceJSON{}, err
	}
	gv, err := a.st.WorkspaceGroupValues(r.Context(), w.ID)
	if err != nil {
		return workspaceJSON{}, err
	}
	sources := append([]policy.Values{sys, w.Settings}, gv...)
	warn := policy.CompatWarnings(w.Family, sources...)
	if a.cfg.Routing.Mode == config.RoutingPath {
		warn = append(warn, policy.PathRoutingWarning(sources...)...)
	}
	warn = append(warn, a.graphicsWarnings(r.Context(), w)...)
	warn = append(warn, a.securityWarnings(r.Context(), w, sources)...)
	if warn == nil {
		warn = []policy.Warning{}
	}
	return workspaceJSON{Workspace: w, UpdateAvailable: w.UpdateAvailable(), CompatWarnings: warn}, nil
}

func (a *API) writeWorkspace(w http.ResponseWriter, r *http.Request, code int, ws *store.Workspace) {
	j, err := a.workspaceJSON(r, ws)
	if err != nil {
		a.storeError(w, err, "workspace")
		return
	}
	writeJSON(w, code, j)
}

func (a *API) listRegistry(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	installed, err := a.st.InstalledRegistryIDs(r.Context())
	if err != nil {
		a.storeError(w, err, "registry")
		return
	}
	type entry struct {
		ID                   string   `json:"id"`
		Name                 string   `json:"name"`
		Description          string   `json:"description"`
		Image                string   `json:"image"`
		Family               string   `json:"family"`
		Categories           []string `json:"categories"`
		ThumbnailURL         string   `json:"thumbnail_url"`
		Architectures        []string `json:"architectures"`
		InstalledWorkspaceID *string  `json:"installed_workspace_id"`
	}
	es := a.reg.Entries()
	out := make([]entry, 0, len(es))
	for _, e := range es {
		j := entry{ID: e.ID, Name: e.Name, Description: e.Description, Image: e.Image, Family: e.Family,
			Categories: e.Categories, ThumbnailURL: e.ThumbnailURL, Architectures: e.Architectures}
		if id, ok := installed[e.ID]; ok {
			j.InstalledWorkspaceID = &id
		}
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) installRegistryEntry(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	e, ok := a.reg.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "registry entry not found")
		return
	}
	var req struct {
		GroupIDs []string `json:"group_ids"`
	}
	if !decode(w, r, &req) {
		return
	}
	if len(req.GroupIDs) == 0 {
		id, err := a.st.SystemGroupID(r.Context())
		if err != nil {
			a.storeError(w, err, "group")
			return
		}
		req.GroupIDs = []string{id}
	}
	regID := e.ID
	cats := append([]string(nil), e.Categories...)
	ws, err := a.st.CreateWorkspace(r.Context(), store.WorkspacePatch{
		Name: &e.Name, Description: &e.Description, Image: &e.Image, RegistryID: &regID, Family: &e.Family,
		Categories: &cats, ThumbnailURL: &e.ThumbnailURL, GroupIDs: &req.GroupIDs,
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeFieldErrors(w, map[string]string{"group_ids": "unknown group"})
			return
		}
		a.storeError(w, err, "workspace")
		return
	}
	if p, err := a.mgr.PullWorkspace(r.Context(), ws.ID); err == nil {
		ws = p
	}
	a.audit(r, c, "workspace.install", ws.Name, map[string]any{"image": ws.Image})
	a.writeWorkspace(w, r, http.StatusCreated, ws)
}

func (a *API) listWorkspaces(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ws, err := a.st.ListWorkspaces(r.Context())
	if err != nil {
		a.storeError(w, err, "workspaces")
		return
	}
	out := make([]workspaceJSON, 0, len(ws))
	for _, x := range ws {
		j, err := a.workspaceJSON(r, x)
		if err != nil {
			a.storeError(w, err, "workspaces")
			return
		}
		out = append(out, j)
	}
	writeJSON(w, http.StatusOK, out)
}

type workspaceInput struct {
	Name         *string         `json:"name"`
	Description  *string         `json:"description"`
	Image        *string         `json:"image"`
	Family       *string         `json:"family"`
	Categories   *[]string       `json:"categories"`
	ThumbnailURL *string         `json:"thumbnail_url"`
	CPUCores     *float64        `json:"cpu_cores"`
	MemoryMB     *int            `json:"memory_mb"`
	ShmMB        *int            `json:"shm_mb"`
	PidsLimit    *int            `json:"pids_limit"`
	ProfileMode  *string         `json:"profile_mode"`
	GPU          *string         `json:"gpu"`
	GPUDevice    *string         `json:"gpu_device"`
	ForceWayland *bool           `json:"force_wayland"`
	Runtime      *string         `json:"runtime"`
	DinD         *bool           `json:"docker_in_docker"`
	Enabled      *bool           `json:"enabled"`
	Settings     *map[string]any `json:"settings"`
	GroupIDs     *[]string       `json:"group_ids"`

	Kind          *string              `json:"kind"`
	LinkURL       *string              `json:"link_url"`
	Hidden        *bool                `json:"hidden"`
	Banner        *store.Banner        `json:"banner"`
	ExecHooks     *store.ExecHooks     `json:"exec_hooks"`
	LaunchForm    *[]store.LaunchField `json:"launch_form"`
	RunOverride   *store.RunOverride   `json:"run_override"`
	Networks      *[]string            `json:"networks"`
	NetworkChoice *string              `json:"network_choice"`

	HostLabels     *map[string]string `json:"host_labels"`
	ProfileStorage *string            `json:"profile_storage"`
}

var imageRe = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?$`)

// patch validates in. cur is the workspace being updated (nil when creating).
func (in workspaceInput) patch(cur *store.Workspace) (store.WorkspacePatch, map[string]string) {
	creating := cur == nil
	p := store.WorkspacePatch{Description: in.Description, Family: in.Family, CPUCores: in.CPUCores,
		MemoryMB: in.MemoryMB, ShmMB: in.ShmMB, PidsLimit: in.PidsLimit, ProfileMode: in.ProfileMode,
		ForceWayland: in.ForceWayland, Enabled: in.Enabled, GroupIDs: in.GroupIDs, Hidden: in.Hidden,
		NetworkChoice: in.NetworkChoice}
	f := map[string]string{}
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		p.Name = &n
		if n == "" || len(n) > 100 {
			f["name"] = "1-100 characters"
		}
	} else if creating {
		f["name"] = "required"
	}
	kind := "container"
	if cur != nil {
		kind = cur.Kind
	}
	if in.Kind != nil {
		kind = *in.Kind
		p.Kind = &kind
		if kind != "container" && kind != "link" {
			f["kind"] = "must be container or link"
		}
	}
	if in.Image != nil {
		img := strings.TrimSpace(*in.Image)
		p.Image = &img
		if (img != "" || kind == "container") && (!imageRe.MatchString(img) || len(img) > 255) {
			f["image"] = "must be an image reference like lscr.io/linuxserver/webtop:ubuntu-xfce"
		}
	} else if creating && kind == "container" {
		f["image"] = "required"
	}
	if in.LinkURL != nil {
		l := strings.TrimSpace(*in.LinkURL)
		p.LinkURL = &l
	}
	if kind == "link" {
		l := ""
		if p.LinkURL != nil {
			l = *p.LinkURL
		} else if cur != nil {
			l = cur.LinkURL
		}
		if u, err := url.Parse(l); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || len(l) > 2000 {
			f["link_url"] = "must be an http(s) URL"
		}
	}
	if in.ProfileMode != nil && *in.ProfileMode != store.ProfileOff && *in.ProfileMode != store.ProfileEnforced &&
		*in.ProfileMode != store.ProfileOptIn {
		f["profile_mode"] = "must be off, enforced or opt_in"
	}
	if in.ProfileStorage != nil {
		if *in.ProfileStorage != store.ProfileStorageHost && *in.ProfileStorage != store.ProfileStorageS3 {
			f["profile_storage"] = "must be host or s3"
		}
		p.ProfileStorage = in.ProfileStorage
	}
	if in.HostLabels != nil {
		if msg := checkLabels(*in.HostLabels, true); msg != "" {
			f["host_labels"] = msg
		}
		p.HostLabels = in.HostLabels
	}
	if in.Banner != nil {
		b := *in.Banner
		b.Text = strings.TrimSpace(b.Text)
		if b.Level == "" {
			b.Level = "info"
		}
		if len(b.Text) > 500 {
			f["banner"] = "text is at most 500 characters"
		} else if b.Level != "info" && b.Level != "warning" && b.Level != "critical" {
			f["banner"] = "level must be info, warning or critical"
		}
		p.Banner = &b
	}
	if in.ExecHooks != nil {
		h := *in.ExecHooks
		for name, hk := range map[string]*store.Hook{"first_launch": h.FirstLaunch, "assign": h.Assign, "go": h.Go} {
			if msg := checkHook(hk); msg != "" {
				f["exec_hooks."+name] = msg
			}
		}
		p.ExecHooks = &h
	}
	if in.LaunchForm != nil {
		form, msg := checkLaunchForm(*in.LaunchForm)
		if msg != "" {
			f["launch_form"] = msg
		}
		p.LaunchForm = &form
	}
	if in.RunOverride != nil {
		if msg := checkRunOverride(in.RunOverride); msg != "" {
			f["run_override"] = msg
		}
		p.RunOverride = in.RunOverride
	}
	if in.Networks != nil {
		ns := []string{}
		for _, n := range *in.Networks {
			n = strings.TrimSpace(n)
			if n == "" {
				continue
			}
			if !networkNameRe.MatchString(n) {
				f["networks"] = "invalid network name " + n
			}
			if !slices.Contains(ns, n) {
				ns = append(ns, n)
			}
		}
		if len(ns) > 10 {
			f["networks"] = "at most 10 networks"
		}
		p.Networks = &ns
	}
	if in.NetworkChoice != nil && *in.NetworkChoice != "all" && *in.NetworkChoice != "user" {
		f["network_choice"] = "must be all or user"
	}
	if in.Description != nil && len(*in.Description) > 2000 {
		f["description"] = "at most 2000 characters"
	}
	if in.Family != nil && *in.Family != policy.FamilyWebtop && *in.Family != policy.FamilyApp && *in.Family != policy.FamilyCustom {
		f["family"] = "must be webtop, app or custom"
	}
	if in.Categories != nil {
		var cats []string
		for _, c := range *in.Categories {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			if len(c) > 40 {
				f["categories"] = "each category at most 40 characters"
			}
			cats = append(cats, c)
		}
		if len(cats) > 10 {
			f["categories"] = "at most 10 categories"
		}
		if cats == nil {
			cats = []string{}
		}
		p.Categories = &cats
	}
	if in.ThumbnailURL != nil {
		t := strings.TrimSpace(*in.ThumbnailURL)
		p.ThumbnailURL = &t
		if t != "" {
			u, err := url.Parse(t)
			if len(t) > 100000 || err != nil || !(u.Scheme == "https" || u.Scheme == "http" ||
				(u.Scheme == "data" && strings.HasPrefix(u.Opaque, "image/"))) {
				f["thumbnail_url"] = "must be an http(s) URL or a data:image URI"
			}
		}
	}
	if in.CPUCores != nil && (*in.CPUCores < 0 || *in.CPUCores > 256) {
		f["cpu_cores"] = "must be between 0 (unlimited) and 256"
	}
	if in.MemoryMB != nil && (*in.MemoryMB < 0 || (*in.MemoryMB > 0 && *in.MemoryMB < 256)) {
		f["memory_mb"] = "must be 0 (unlimited) or at least 256"
	}
	if in.ShmMB != nil && (*in.ShmMB < 64 || *in.ShmMB > 65536) {
		f["shm_mb"] = "must be between 64 and 65536"
	}
	if in.PidsLimit != nil && (*in.PidsLimit < 0 || (*in.PidsLimit > 0 && *in.PidsLimit < 128)) {
		f["pids_limit"] = "must be 0 (unlimited) or at least 128"
	}
	if in.GPU != nil || in.GPUDevice != nil {
		// The device is checked against the kind it ends up with.
		kind, dev := runtime.GPUNone, ""
		if cur != nil {
			kind, dev = cur.GPU, cur.GPUDevice
		}
		if in.GPU != nil {
			if *in.GPU != kind {
				dev = "" // a device of another kind does not carry over
			}
			kind = *in.GPU
		}
		if in.GPUDevice != nil {
			dev = *in.GPUDevice
		}
		if !runtime.ValidGPU(kind) {
			f["gpu"] = "must be none, dri or nvidia"
		} else if nd, err := runtime.NormalizeGPUDevice(kind, dev); err != nil {
			f["gpu_device"] = err.Error()
		} else {
			p.GPU, p.GPUDevice = &kind, &nd
		}
	}
	if in.Settings != nil {
		v, errs := policy.Validate(policy.ScopeWorkspace, *in.Settings)
		for k, e := range errs {
			f["settings."+k] = e
		}
		p.Settings = &v
	}
	if in.Runtime != nil {
		rt := strings.TrimSpace(*in.Runtime)
		if rt != "" && !runtimeNameRe.MatchString(rt) {
			f["runtime"] = "not a valid runtime name"
		}
		p.Runtime = &rt
	}
	p.DockerInDocker = in.DinD
	// Check the combination the workspace ends up with.
	rt, dind, gpu := "", false, "none"
	if cur != nil {
		rt, dind, gpu = cur.Runtime, cur.DockerInDocker, cur.GPU
	}
	if p.Runtime != nil {
		rt = *p.Runtime
	}
	if p.DockerInDocker != nil {
		dind = *p.DockerInDocker
	}
	if p.GPU != nil {
		gpu = *p.GPU
	}
	if rt != "" && gpu != "" && gpu != runtime.GPUNone {
		f["runtime"] = "GPU acceleration needs the Docker default runtime"
	}
	if dind && !runtime.RuntimeSupportsDinD(rt) {
		f["docker_in_docker"] = "Docker inside sessions needs the Sysbox runtime (sysbox-runc)"
	}
	if len(f) == 0 {
		f = nil
	}
	return p, f
}

var runtimeNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

// runtimeInstalled refuses a runtime Docker does not have.
func (a *API) runtimeInstalled(w http.ResponseWriter, r *http.Request, p store.WorkspacePatch) bool {
	if p.Runtime == nil || *p.Runtime == "" {
		return true
	}
	ok, err := a.mgr.Runtime().HasRuntime(r.Context(), *p.Runtime)
	if err != nil {
		a.storeError(w, err, "docker")
		return false
	}
	if !ok {
		writeFieldErrors(w, map[string]string{"runtime": "Docker on this host has no runtime named " + *p.Runtime})
		return false
	}
	return true
}

func (a *API) createWorkspace(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in workspaceInput
	if !decode(w, r, &in) {
		return
	}
	p, fields := in.patch(nil)
	if fields != nil {
		writeFieldErrors(w, fields)
		return
	}
	if p.Family == nil {
		fam := policy.FamilyCustom
		p.Family = &fam
	}
	if !a.networksExist(w, r, p.Networks) || !a.runtimeInstalled(w, r, p) || !a.refsExist(w, r, p.Settings, "settings.") {
		return
	}
	ws, err := a.st.CreateWorkspace(r.Context(), p)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeFieldErrors(w, map[string]string{"group_ids": "unknown group"})
			return
		}
		a.storeError(w, err, "workspace")
		return
	}
	if ws.Kind == "container" {
		if pw, err := a.mgr.PullWorkspace(r.Context(), ws.ID); err == nil {
			ws = pw
		}
	}
	a.audit(r, c, "workspace.create", ws.Name, map[string]any{"image": ws.Image, "kind": ws.Kind, "gpu": ws.GPU,
		"gpu_device": ws.GPUDevice, "force_wayland": ws.ForceWayland, "exec_hooks": ws.ExecHooks,
		"runtime": ws.Runtime, "docker_in_docker": ws.DockerInDocker,
		"run_override": ws.RunOverride, "networks": ws.Networks})
	a.writeWorkspace(w, r, http.StatusCreated, ws)
}

func (a *API) getWorkspace(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ws, err := a.st.GetWorkspace(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "workspace")
		return
	}
	a.writeWorkspace(w, r, http.StatusOK, ws)
}

func (a *API) updateWorkspace(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in workspaceInput
	if !decode(w, r, &in) {
		return
	}
	cur, err := a.st.GetWorkspace(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "workspace")
		return
	}
	p, fields := in.patch(cur)
	if fields != nil {
		writeFieldErrors(w, fields)
		return
	}
	if !a.networksExist(w, r, p.Networks) || !a.runtimeInstalled(w, r, p) || !a.refsExist(w, r, p.Settings, "settings.") {
		return
	}
	ws, imageChanged, err := a.st.UpdateWorkspace(r.Context(), cur.ID, p)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) && in.GroupIDs != nil {
			writeFieldErrors(w, map[string]string{"group_ids": "unknown group or workspace"})
			return
		}
		a.storeError(w, err, "workspace")
		return
	}
	if imageChanged && ws.Kind == "container" {
		if pw, err := a.mgr.PullWorkspace(r.Context(), ws.ID); err == nil {
			ws = pw
		}
	}
	data := map[string]any{}
	if in.GPU != nil || in.GPUDevice != nil || in.ForceWayland != nil {
		// Device passthrough widens what a session can reach: record it.
		data["gpu"], data["gpu_device"], data["force_wayland"] = ws.GPU, ws.GPUDevice, ws.ForceWayland
	}
	if in.Runtime != nil || in.DinD != nil {
		data["runtime"], data["docker_in_docker"] = ws.Runtime, ws.DockerInDocker
	}
	// So do commands run in sessions, run options and networks.
	if in.ExecHooks != nil {
		data["exec_hooks"] = ws.ExecHooks
	}
	if in.RunOverride != nil {
		data["run_override"] = ws.RunOverride
	}
	if in.Networks != nil {
		data["networks"] = ws.Networks
	}
	if len(data) == 0 {
		data = nil
	}
	a.audit(r, c, "workspace.update", ws.Name, data)
	a.writeWorkspace(w, r, http.StatusOK, ws)
}

func (a *API) deleteWorkspace(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ws, err := a.st.GetWorkspace(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "workspace")
		return
	}
	n, err := a.st.CountWorkspaceRunning(r.Context(), ws.ID)
	if err != nil {
		a.storeError(w, err, "workspace")
		return
	}
	if n > 0 {
		writeError(w, http.StatusConflict, "sessions_running", "delete or wait for this workspace's running sessions first")
		return
	}
	if err := a.st.DeleteWorkspace(r.Context(), ws.ID); err != nil {
		a.storeError(w, err, "workspace")
		return
	}
	_ = a.st.DeleteScopeMappings(r.Context(), "workspace", ws.ID)
	a.audit(r, c, "workspace.delete", ws.Name, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) pullWorkspace(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ws, err := a.mgr.PullWorkspace(r.Context(), r.PathValue("id"))
	if errors.Is(err, sessions.ErrPullInProgress) {
		writeError(w, http.StatusConflict, "pull_in_progress", "a pull of this image is already running")
		return
	}
	if err != nil {
		a.storeError(w, err, "workspace")
		return
	}
	a.audit(r, c, "workspace.pull", ws.Name, map[string]any{"image": ws.Image})
	a.writeWorkspace(w, r, http.StatusAccepted, ws)
}

func (a *API) checkWorkspaceUpdate(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ws, err := a.mgr.CheckUpdate(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			a.storeError(w, err, "workspace")
			return
		}
		writeError(w, http.StatusBadGateway, "registry", "registry check failed: "+err.Error())
		return
	}
	a.writeWorkspace(w, r, http.StatusOK, ws)
}

var (
	networkNameRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	launchKeyRe    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	hostnameRe     = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	dnsNameRe      = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	tmpfsOptionsRe = regexp.MustCompile(`^[a-z0-9=,]{0,100}$`)
)

func checkHook(h *store.Hook) string {
	if h == nil {
		return ""
	}
	if strings.TrimSpace(h.Command) == "" || len(h.Command) > 8192 {
		return "command is 1-8192 characters"
	}
	if h.User == "" {
		h.User = "user"
	}
	if h.User != "user" && h.User != "root" {
		return "user must be root or user"
	}
	if h.TimeoutSeconds == 0 {
		h.TimeoutSeconds = 60
	}
	if h.TimeoutSeconds < 1 || h.TimeoutSeconds > 600 {
		return "timeout_seconds must be between 1 and 600"
	}
	return ""
}

// envAllowed: workspace-provided environment must not override what the
// manager sets (auth, secure mode, paths).
func envAllowed(k string) string {
	if !sessions.ValidEnvName(k) {
		return "invalid environment variable name " + k
	}
	if sessions.ReservedEnv(k) {
		return k + " is set by webtopUI and cannot be overridden"
	}
	return ""
}

func checkLaunchForm(in []store.LaunchField) ([]store.LaunchField, string) {
	if len(in) > 20 {
		return in, "at most 20 fields"
	}
	out := make([]store.LaunchField, 0, len(in))
	keys, envs := map[string]bool{}, map[string]bool{}
	for _, x := range in {
		x.Label = strings.TrimSpace(x.Label)
		if !launchKeyRe.MatchString(x.Key) || keys[x.Key] {
			return in, "each field needs a unique key: lowercase letters, digits, _ (starting with a letter)"
		}
		keys[x.Key] = true
		if x.Label == "" || len(x.Label) > 100 {
			return in, "field " + x.Key + ": label is 1-100 characters"
		}
		if len(x.Description) > 500 {
			return in, "field " + x.Key + ": description is at most 500 characters"
		}
		if x.Type == "" {
			x.Type = "text"
		}
		if msg := envAllowed(x.Env); msg != "" {
			return in, "field " + x.Key + ": " + msg
		}
		if envs[x.Env] {
			return in, "field " + x.Key + ": another field already sets " + x.Env
		}
		envs[x.Env] = true
		if x.MaxLength == 0 {
			x.MaxLength = 256
		}
		if x.MaxLength < 1 || x.MaxLength > 4096 {
			return in, "field " + x.Key + ": max_length must be between 1 and 4096"
		}
		if x.Options == nil {
			x.Options = []string{}
		}
		switch x.Type {
		case "text":
			x.Options = []string{}
		case "select":
			if len(x.Options) == 0 || len(x.Options) > 50 {
				return in, "field " + x.Key + ": a select needs 1-50 options"
			}
			if x.Default != "" && !slices.Contains(x.Options, x.Default) {
				return in, "field " + x.Key + ": the default must be one of the options"
			}
		case "checkbox":
			x.Options = []string{}
			if x.Default != "" && x.Default != "true" && x.Default != "false" {
				return in, "field " + x.Key + ": a checkbox default is true or false"
			}
		default:
			return in, "field " + x.Key + ": type must be text, select or checkbox"
		}
		if len(x.Default) > x.MaxLength {
			return in, "field " + x.Key + ": the default is longer than max_length"
		}
		out = append(out, x)
	}
	return out, ""
}

func checkRunOverride(o *store.RunOverride) string {
	if len(o.Env) > 50 {
		return "at most 50 environment variables"
	}
	for k, v := range o.Env {
		if msg := envAllowed(k); msg != "" {
			return "env: " + msg
		}
		if len(v) > 4096 {
			return "env: values are at most 4096 characters"
		}
	}
	if o.Hostname != "" && !hostnameRe.MatchString(o.Hostname) {
		return "hostname must be a single DNS label"
	}
	if len(o.DNS) > 5 {
		return "at most 5 DNS servers"
	}
	for _, d := range o.DNS {
		if net.ParseIP(d) == nil {
			return "dns: " + d + " is not an IP address"
		}
	}
	if len(o.DNSSearch) > 6 {
		return "at most 6 DNS search domains"
	}
	for _, d := range o.DNSSearch {
		if !dnsNameRe.MatchString(d) {
			return "dns_search: invalid domain " + d
		}
	}
	if len(o.ExtraHosts) > 50 {
		return "at most 50 extra hosts"
	}
	for _, h := range o.ExtraHosts {
		name, ip, ok := strings.Cut(h, ":")
		if !ok || !dnsNameRe.MatchString(name) || (net.ParseIP(ip) == nil && ip != "host-gateway") {
			return fmt.Sprintf("extra_hosts: %q must look like name:1.2.3.4", h)
		}
	}
	if len(o.Tmpfs) > 10 {
		return "at most 10 tmpfs mounts"
	}
	for p, opts := range o.Tmpfs {
		if !strings.HasPrefix(p, "/") || path.Clean(p) != p || p == "/" || p == "/config" || strings.HasPrefix(p, "/proc") ||
			strings.HasPrefix(p, "/sys") || strings.HasPrefix(p, "/dev") || strings.HasPrefix(p, "/usr") {
			return "tmpfs: " + p + " is not allowed"
		}
		if !tmpfsOptionsRe.MatchString(opts) {
			return "tmpfs: options look like size=256m,mode=1777"
		}
	}
	return ""
}

// networksExist checks that a workspace's networks are Docker networks
// sessions may join.
func (a *API) networksExist(w http.ResponseWriter, r *http.Request, names *[]string) bool {
	if names == nil || len(*names) == 0 {
		return true
	}
	ns, err := a.mgr.Runtime().UserNetworks(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "docker", "could not list Docker networks: "+err.Error())
		return false
	}
	for _, want := range *names {
		if !slices.ContainsFunc(ns, func(n docker.NetworkSummary) bool { return n.Name == want }) {
			writeFieldErrors(w, map[string]string{"networks": "no usable Docker network named " + want})
			return false
		}
	}
	return true
}
