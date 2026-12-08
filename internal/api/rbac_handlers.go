package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/rbac"
	"webtopui/internal/store"
)

// Anti-escalation: nobody can hand out (to a role, a group, a user or an API
// key) a permission they do not hold themselves.

func (a *API) listPermissions(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	writeJSON(w, http.StatusOK, rbac.Defs)
}

type roleJSON struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Permissions []string  `json:"permissions"`
	IsSystem    bool      `json:"is_system"`
	GroupIDs    []string  `json:"group_ids"`
	CreatedAt   time.Time `json:"created_at"`
}

func toRoleJSON(x *store.Role) roleJSON {
	j := roleJSON{ID: x.ID, Name: x.Name, Description: x.Description, Permissions: x.Permissions, IsSystem: x.IsSystem,
		GroupIDs: x.GroupIDs, CreatedAt: x.CreatedAt}
	if j.GroupIDs == nil {
		j.GroupIDs = []string{}
	}
	return j
}

type roleInput struct {
	Name        *string   `json:"name"`
	Description *string   `json:"description"`
	Permissions *[]string `json:"permissions"`
	GroupIDs    *[]string `json:"group_ids"`
}

func (in roleInput) patch(creating bool) (store.RolePatch, map[string]string) {
	p := store.RolePatch{Description: in.Description, GroupIDs: in.GroupIDs}
	f := map[string]string{}
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		p.Name = &n
		if n == "" || len(n) > 64 {
			f["name"] = "1-64 characters"
		}
	} else if creating {
		f["name"] = "required"
	}
	if in.Description != nil && len(*in.Description) > 512 {
		f["description"] = "at most 512 characters"
	}
	if in.Permissions != nil {
		perms := rbac.NewSet()
		for _, x := range *in.Permissions {
			if !rbac.Valid(x) {
				f["permissions"] = "unknown permission " + x
			}
			perms.Add(x)
		}
		l := perms.List()
		p.Permissions = &l
	}
	if len(f) == 0 {
		f = nil
	}
	return p, f
}

func (a *API) listRoles(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	rs, err := a.st.ListRoles(r.Context())
	if err != nil {
		a.storeError(w, err, "roles")
		return
	}
	out := make([]roleJSON, 0, len(rs))
	for _, x := range rs {
		out = append(out, toRoleJSON(x))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) getRole(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	x, err := a.st.GetRole(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "role")
		return
	}
	writeJSON(w, http.StatusOK, toRoleJSON(x))
}

// roleGrantAllowed checks that c holds every permission of perms.
func roleGrantAllowed(w http.ResponseWriter, c *reqCtx, perms []string) bool {
	if !c.perms.Covers(rbac.NewSet(perms...)) {
		writeError(w, http.StatusForbidden, "escalation", "you cannot grant permissions you do not have")
		return false
	}
	return true
}

func (a *API) createRole(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in roleInput
	if !decode(w, r, &in) {
		return
	}
	p, f := in.patch(true)
	if f != nil {
		writeFieldErrors(w, f)
		return
	}
	if p.Permissions != nil && !roleGrantAllowed(w, c, *p.Permissions) {
		return
	}
	x, err := a.st.CreateRole(r.Context(), p)
	if err != nil {
		a.roleError(w, err)
		return
	}
	a.audit(r, c, "role.create", x.Name, map[string]any{"permissions": x.Permissions, "group_ids": x.GroupIDs})
	writeJSON(w, http.StatusCreated, toRoleJSON(x))
}

func (a *API) roleError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrConflict):
		writeFieldErrors(w, map[string]string{"name": "a role with this name already exists"})
	case errors.Is(err, store.ErrNotFound):
		writeFieldErrors(w, map[string]string{"group_ids": "unknown group"})
	default:
		a.storeError(w, err, "role")
	}
}

func (a *API) updateRole(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in roleInput
	if !decode(w, r, &in) {
		return
	}
	cur, err := a.st.GetRole(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "role")
		return
	}
	p, f := in.patch(false)
	if f != nil {
		writeFieldErrors(w, f)
		return
	}
	if cur.IsSystem && (p.Permissions != nil || (p.Name != nil && *p.Name != cur.Name)) {
		writeError(w, http.StatusBadRequest, "system_role", "built-in roles keep their name and permissions; copy one to customize it")
		return
	}
	// Whoever edits a role must hold what it grants, before and after.
	perms := cur.Permissions
	if p.Permissions != nil {
		perms = append(append([]string{}, perms...), *p.Permissions...)
	}
	if !roleGrantAllowed(w, c, perms) {
		return
	}
	x, err := a.st.UpdateRole(r.Context(), cur.ID, p)
	if err != nil {
		a.roleError(w, err)
		return
	}
	a.audit(r, c, "role.update", x.Name, map[string]any{"permissions": x.Permissions, "group_ids": x.GroupIDs})
	writeJSON(w, http.StatusOK, toRoleJSON(x))
}

func (a *API) deleteRole(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	x, err := a.st.GetRole(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "role")
		return
	}
	if x.IsSystem {
		writeError(w, http.StatusBadRequest, "system_role", "built-in roles cannot be deleted")
		return
	}
	if !roleGrantAllowed(w, c, x.Permissions) {
		return
	}
	if err := a.st.DeleteRole(r.Context(), x.ID); err != nil {
		if errors.Is(err, store.ErrInUse) {
			writeError(w, http.StatusConflict, "in_use", "API keys use this role; revoke them first")
			return
		}
		a.storeError(w, err, "role")
		return
	}
	a.audit(r, c, "role.delete", x.Name, nil)
	w.WriteHeader(http.StatusNoContent)
}

// ---- API keys ----

type apiKeyJSON struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Prefix        string     `json:"prefix"`
	RoleID        string     `json:"role_id"`
	RoleName      string     `json:"role_name"`
	CreatedByID   *string    `json:"created_by_id"`
	CreatedByName string     `json:"created_by_name"`
	CreatedAt     time.Time  `json:"created_at"`
	ExpiresAt     *time.Time `json:"expires_at"`
	LastUsedAt    *time.Time `json:"last_used_at"`
	LastUsedIP    string     `json:"last_used_ip"`
	RevokedAt     *time.Time `json:"revoked_at"`
}

func toAPIKeyJSON(k *store.APIKey) apiKeyJSON {
	return apiKeyJSON{ID: k.ID, Name: k.Name, Prefix: k.Prefix, RoleID: k.RoleID, RoleName: k.RoleName,
		CreatedByID: k.CreatedByID, CreatedByName: k.CreatedByName, CreatedAt: k.CreatedAt, ExpiresAt: k.ExpiresAt,
		LastUsedAt: k.LastUsedAt, LastUsedIP: k.LastUsedIP, RevokedAt: k.RevokedAt}
}

func (a *API) listAPIKeys(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ks, err := a.st.ListAPIKeys(r.Context())
	if err != nil {
		a.storeError(w, err, "api keys")
		return
	}
	out := make([]apiKeyJSON, 0, len(ks))
	for _, k := range ks {
		out = append(out, toAPIKeyJSON(k))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) createAPIKey(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var req struct {
		Name      string     `json:"name"`
		RoleID    string     `json:"role_id"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	f := map[string]string{}
	if req.Name == "" || len(req.Name) > 64 {
		f["name"] = "1-64 characters"
	}
	if req.ExpiresAt != nil && req.ExpiresAt.Before(time.Now()) {
		f["expires_at"] = "must be in the future"
	}
	role, err := a.st.GetRole(r.Context(), req.RoleID)
	if err != nil {
		f["role_id"] = "unknown role"
	}
	if len(f) > 0 {
		writeFieldErrors(w, f)
		return
	}
	if !roleGrantAllowed(w, c, role.Permissions) {
		return
	}
	key, prefix := auth.NewAPIKey()
	k := &store.APIKey{Name: req.Name, Prefix: prefix, RoleID: role.ID, ExpiresAt: req.ExpiresAt, CreatedByName: c.actor().Name}
	if c.user != nil {
		k.CreatedByID = &c.user.ID
	}
	k, err = a.st.CreateAPIKey(r.Context(), k, auth.HashToken(key))
	if err != nil {
		a.storeError(w, err, "api key")
		return
	}
	a.audit(r, c, "api_key.create", k.Name, map[string]any{"role": role.Name, "prefix": prefix})
	writeJSON(w, http.StatusCreated, map[string]any{"api_key": toAPIKeyJSON(k), "key": key})
}

func (a *API) revokeAPIKey(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	k, err := a.st.RevokeAPIKey(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "api key")
		return
	}
	a.audit(r, c, "api_key.revoke", k.Name, map[string]any{"prefix": k.Prefix})
	w.WriteHeader(http.StatusNoContent)
}
