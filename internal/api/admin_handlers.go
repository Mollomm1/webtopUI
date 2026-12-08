package api

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"webtopui/internal/auth"
	"webtopui/internal/config"
	"webtopui/internal/policy"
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
	if err := a.st.PutSystemSettings(r.Context(), v); err != nil {
		a.storeError(w, err, "settings")
		return
	}
	a.audit(r, c, "settings.update", "system", map[string]any{"values": v})
	writeJSON(w, http.StatusOK, map[string]any{"values": v})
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
		Username           string   `json:"username"`
		Password           string   `json:"password"`
		DisplayName        string   `json:"display_name"`
		Email              string   `json:"email"`
		Role               string   `json:"role"`
		MustChangePassword bool     `json:"must_change_password"`
		GroupIDs           []string `json:"group_ids"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Role == "" {
		req.Role = "user"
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
		Email: req.Email, Role: req.Role, PasswordHash: hash, MustChangePassword: req.MustChangePassword}, req.GroupIDs)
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
		DisplayName        *string   `json:"display_name"`
		Email              *string   `json:"email"`
		Role               *string   `json:"role"`
		Disabled           *bool     `json:"disabled"`
		MustChangePassword *bool     `json:"must_change_password"`
		GroupIDs           *[]string `json:"group_ids"`
	}
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if req.Role != nil && !validRole(*req.Role) {
		writeFieldErrors(w, map[string]string{"role": "must be admin or user"})
		return
	}
	target, err := a.st.GetUser(r.Context(), id)
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	losesAdmin := target.Role == "admin" && !target.Disabled &&
		((req.Role != nil && *req.Role != "admin") || (req.Disabled != nil && *req.Disabled))
	if losesAdmin {
		if id == c.user.ID {
			writeError(w, http.StatusBadRequest, "self", "you cannot demote or disable yourself")
			return
		}
		if n, err := a.st.CountAdmins(r.Context()); err == nil && n <= 1 {
			writeError(w, http.StatusBadRequest, "last_admin", "keep at least one enabled admin")
			return
		}
	}
	u, err := a.st.UpdateUser(r.Context(), id, store.UserPatch{DisplayName: req.DisplayName, Email: req.Email,
		Role: req.Role, Disabled: req.Disabled, MustChangePassword: req.MustChangePassword, GroupIDs: req.GroupIDs})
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
	if id == c.user.ID {
		writeError(w, http.StatusBadRequest, "self", "you cannot delete yourself")
		return
	}
	u, err := a.st.GetUser(r.Context(), id)
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	if u.Role == "admin" && !u.Disabled {
		if n, err := a.st.CountAdmins(r.Context()); err == nil && n <= 1 {
			writeError(w, http.StatusBadRequest, "last_admin", "keep at least one enabled admin")
			return
		}
	}
	if err := a.mgr.TerminateUserSessions(r.Context(), id); err != nil {
		a.storeError(w, err, "user sessions")
		return
	}
	if err := a.st.DeleteUser(r.Context(), id); err != nil {
		a.storeError(w, err, "user")
		return
	}
	a.gw.ForgetUser(id, "")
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
	keep := ""
	if u.ID == c.user.ID {
		keep = c.login.ID
	}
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

// ---- groups ----

type groupInput struct {
	Name         *string         `json:"name"`
	Description  *string         `json:"description"`
	Priority     *int            `json:"priority"`
	AutoAddUsers *bool           `json:"auto_add_users"`
	Settings     *map[string]any `json:"settings"`
	MemberIDs    *[]string       `json:"member_ids"`
	WorkspaceIDs *[]string       `json:"workspace_ids"`
}

func (in groupInput) patch(creating bool) (store.GroupPatch, map[string]string) {
	p := store.GroupPatch{Name: in.Name, Description: in.Description, Priority: in.Priority,
		AutoAddUsers: in.AutoAddUsers, MemberIDs: in.MemberIDs, WorkspaceIDs: in.WorkspaceIDs}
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
	cur, err := a.st.GetGroup(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "group")
		return
	}
	if cur.IsSystem && p.Name != nil && *p.Name != cur.Name {
		writeError(w, http.StatusBadRequest, "system_group", "the built-in group cannot be renamed")
		return
	}
	g, err := a.st.UpdateGroup(r.Context(), cur.ID, p)
	if err != nil {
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
	Name              *string         `json:"name"`
	Description       *string         `json:"description"`
	Image             *string         `json:"image"`
	Family            *string         `json:"family"`
	Categories        *[]string       `json:"categories"`
	ThumbnailURL      *string         `json:"thumbnail_url"`
	CPUCores          *float64        `json:"cpu_cores"`
	MemoryMB          *int            `json:"memory_mb"`
	ShmMB             *int            `json:"shm_mb"`
	PidsLimit         *int            `json:"pids_limit"`
	PersistentProfile *bool           `json:"persistent_profile"`
	GPU               *string         `json:"gpu"`
	GPUDevice         *string         `json:"gpu_device"`
	ForceWayland      *bool           `json:"force_wayland"`
	Enabled           *bool           `json:"enabled"`
	Settings          *map[string]any `json:"settings"`
	GroupIDs          *[]string       `json:"group_ids"`
}

var imageRe = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?$`)

// patch validates in. cur is the workspace being updated (nil when creating).
func (in workspaceInput) patch(cur *store.Workspace) (store.WorkspacePatch, map[string]string) {
	creating := cur == nil
	p := store.WorkspacePatch{Description: in.Description, Family: in.Family, CPUCores: in.CPUCores,
		MemoryMB: in.MemoryMB, ShmMB: in.ShmMB, PidsLimit: in.PidsLimit, PersistentProfile: in.PersistentProfile,
		ForceWayland: in.ForceWayland, Enabled: in.Enabled, GroupIDs: in.GroupIDs}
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
	if in.Image != nil {
		img := strings.TrimSpace(*in.Image)
		p.Image = &img
		if !imageRe.MatchString(img) || len(img) > 255 {
			f["image"] = "must be an image reference like lscr.io/linuxserver/webtop:ubuntu-xfce"
		}
	} else if creating {
		f["image"] = "required"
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
	if len(f) == 0 {
		f = nil
	}
	return p, f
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
	ws, err := a.st.CreateWorkspace(r.Context(), p)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeFieldErrors(w, map[string]string{"group_ids": "unknown group"})
			return
		}
		a.storeError(w, err, "workspace")
		return
	}
	if pw, err := a.mgr.PullWorkspace(r.Context(), ws.ID); err == nil {
		ws = pw
	}
	a.audit(r, c, "workspace.create", ws.Name, map[string]any{"image": ws.Image, "gpu": ws.GPU,
		"gpu_device": ws.GPUDevice, "force_wayland": ws.ForceWayland})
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
	ws, imageChanged, err := a.st.UpdateWorkspace(r.Context(), cur.ID, p)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) && in.GroupIDs != nil {
			writeFieldErrors(w, map[string]string{"group_ids": "unknown group or workspace"})
			return
		}
		a.storeError(w, err, "workspace")
		return
	}
	if imageChanged {
		if pw, err := a.mgr.PullWorkspace(r.Context(), ws.ID); err == nil {
			ws = pw
		}
	}
	var data map[string]any
	if in.GPU != nil || in.GPUDevice != nil || in.ForceWayland != nil {
		// Device passthrough widens what a session can reach: record it.
		data = map[string]any{"gpu": ws.GPU, "gpu_device": ws.GPUDevice, "force_wayland": ws.ForceWayland}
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
