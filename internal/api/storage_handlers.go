package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/autoscale"
	"webtopui/internal/policy"
	"webtopui/internal/rbac"
	"webtopui/internal/sessions"
	"webtopui/internal/storage"
	"webtopui/internal/store"
)

// registerStorage adds rclone storage providers and mappings (ADR 0028):
// admin providers and group/workspace mappings, users' own mappings, and
// the OAuth "Connect" flow of cloud drives.
func (a *API) registerStorage(mux *http.ServeMux) {
	h := func(pattern string, fn http.HandlerFunc) { mux.HandleFunc(pattern, fn) }
	manage := func(fn handler) http.HandlerFunc { return a.perm(rbac.StorageManage, fn) }

	h("GET /api/v1/admin/storage/kinds", a.anyPerm(a.storageKinds, rbac.StorageManage, rbac.SettingsView))
	h("GET /api/v1/admin/storage/providers", a.anyPerm(a.listStorageProviders, rbac.StorageManage, rbac.SettingsView))
	h("POST /api/v1/admin/storage/providers", manage(a.createStorageProvider))
	h("PATCH /api/v1/admin/storage/providers/{id}", manage(a.updateStorageProvider))
	h("DELETE /api/v1/admin/storage/providers/{id}", manage(a.deleteStorageProvider))
	h("GET /api/v1/admin/storage/mappings", a.anyPerm(a.listStorageMappings, rbac.StorageManage, rbac.SettingsView))
	h("POST /api/v1/admin/storage/mappings", manage(a.createStorageMapping))
	h("PATCH /api/v1/admin/storage/mappings/{id}", manage(a.updateStorageMapping))
	h("DELETE /api/v1/admin/storage/mappings/{id}", manage(a.deleteStorageMapping))
	h("POST /api/v1/admin/storage/mappings/{id}/connect", manage(a.connectStorageMapping))

	h("GET /api/v1/account/storage", a.user(a.myStorage))
	h("POST /api/v1/account/storage", a.user(a.createMyStorage))
	h("PATCH /api/v1/account/storage/{id}", a.user(a.updateMyStorage))
	h("DELETE /api/v1/account/storage/{id}", a.user(a.deleteMyStorage))
	h("POST /api/v1/account/storage/{id}/connect", a.user(a.connectMyStorage))
	h("GET /api/v1/storage/oauth/callback", a.user(a.storageCallback))
}

func (a *API) storageRedirectURL() string {
	return a.cfg.PublicOrigin() + "/api/v1/storage/oauth/callback"
}

func (a *API) storageKinds(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	writeJSON(w, http.StatusOK, map[string]any{"kinds": storage.Kinds, "redirect_uri": a.storageRedirectURL()})
}

// ---- providers ----

type storageProviderJSON struct {
	*store.StorageProvider
	SecretsSet []string `json:"secrets_set"`
	Mappings   int      `json:"mappings"`
}

func (a *API) toStorageProviderJSON(p *store.StorageProvider, mappings int) storageProviderJSON {
	sec, _ := a.mgr.OpenSecrets(sessions.ProviderAAD(p.ID), p.SecretsEnc)
	return storageProviderJSON{StorageProvider: p, SecretsSet: sortedKeys(sec), Mappings: mappings}
}

type storageProviderInput struct {
	Name          *string            `json:"name"`
	Kind          string             `json:"kind"`
	Description   *string            `json:"description"`
	Enabled       *bool              `json:"enabled"`
	Config        *map[string]string `json:"config"`
	Secrets       map[string]string  `json:"secrets"`
	UserMappable  *bool              `json:"user_mappable"`
	ReadOnly      *bool              `json:"read_only"`
	DefaultTarget *string            `json:"default_target"`
}

// apply validates in onto p. sec is the provider's current secrets map,
// updated in place.
func (in storageProviderInput) apply(p *store.StorageProvider, sec map[string]string) map[string]string {
	update := p.ID != ""
	if !update {
		p.Kind = in.Kind
	} else if in.Kind != "" && in.Kind != p.Kind {
		return map[string]string{"kind": "cannot be changed"}
	}
	if in.Name != nil {
		p.Name = strings.TrimSpace(*in.Name)
	}
	if in.Description != nil {
		p.Description = strings.TrimSpace(*in.Description)
	}
	if in.Enabled != nil {
		p.Enabled = *in.Enabled
	}
	if in.Config != nil {
		p.Config = *in.Config
	}
	if p.Config == nil {
		p.Config = map[string]string{}
	}
	if in.UserMappable != nil {
		p.UserMappable = *in.UserMappable
	}
	if in.ReadOnly != nil {
		p.ReadOnly = *in.ReadOnly
	}
	if in.DefaultTarget != nil {
		p.DefaultTarget = strings.TrimSpace(*in.DefaultTarget)
	}
	f := storage.ValidateProvider(p.Kind, p.Config, in.Secrets, update)
	if p.Name == "" || len(p.Name) > 100 {
		f["name"] = "1-100 characters"
	}
	if len(p.Description) > 500 {
		f["description"] = "at most 500 characters"
	}
	if p.DefaultTarget != "" && !validTarget(p.DefaultTarget) {
		f["default_target"] = "an absolute folder inside the desktop, e.g. /config/Drive"
	}
	for k, v := range in.Secrets {
		if v == "" {
			delete(sec, k)
		} else {
			sec[k] = v
		}
	}
	return f
}

// validTarget checks a mount target (templates such as {username} allowed).
func validTarget(t string) bool {
	c := path.Clean(t)
	return strings.HasPrefix(t, "/") && c != "/" && c != "/config" && len(t) <= 512 && !strings.Contains(t, "..")
}

func (a *API) listStorageProviders(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ps, err := a.st.ListStorageProviders(r.Context())
	if err != nil {
		a.storeError(w, err, "storage providers")
		return
	}
	ms, err := a.st.ListStorageMappings(r.Context(), "", "")
	if err != nil {
		a.storeError(w, err, "storage providers")
		return
	}
	n := map[string]int{}
	for _, m := range ms {
		n[m.ProviderID]++
	}
	out := make([]storageProviderJSON, 0, len(ps))
	for _, p := range ps {
		out = append(out, a.toStorageProviderJSON(p, n[p.ID]))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) saveStorageProvider(w http.ResponseWriter, r *http.Request, c *reqCtx, p *store.StorageProvider,
	in storageProviderInput) {
	created := p.ID == ""
	sec := map[string]string{}
	if !created {
		var err error
		if sec, err = a.mgr.OpenSecrets(sessions.ProviderAAD(p.ID), p.SecretsEnc); err != nil {
			sec = map[string]string{}
		}
	}
	if f := in.apply(p, sec); len(f) > 0 {
		writeFieldErrors(w, f)
		return
	}
	saved, err := a.st.SaveStorageProvider(r.Context(), p)
	if err != nil {
		a.storeError(w, err, "storage provider")
		return
	}
	// Secrets are sealed with the provider id, known only once it exists.
	saved.SecretsEnc = a.mgr.SealSecrets(sessions.ProviderAAD(saved.ID), sec)
	if saved, err = a.st.SaveStorageProvider(r.Context(), saved); err != nil {
		a.storeError(w, err, "storage provider")
		return
	}
	action, code := "storage.provider.update", http.StatusOK
	if created {
		action, code = "storage.provider.create", http.StatusCreated
	}
	a.audit(r, c, action, saved.Name, map[string]any{"id": saved.ID, "kind": saved.Kind, "enabled": saved.Enabled,
		"user_mappable": saved.UserMappable, "secrets_changed": sortedKeys(in.Secrets)})
	writeJSON(w, code, a.toStorageProviderJSON(saved, 0))
}

func (a *API) createStorageProvider(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in storageProviderInput
	if !decode(w, r, &in) {
		return
	}
	a.saveStorageProvider(w, r, c, &store.StorageProvider{Enabled: true}, in)
}

func (a *API) updateStorageProvider(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	p, err := a.st.GetStorageProvider(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "storage provider")
		return
	}
	var in storageProviderInput
	if !decode(w, r, &in) {
		return
	}
	a.saveStorageProvider(w, r, c, p, in)
}

func (a *API) deleteStorageProvider(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	p, err := a.st.GetStorageProvider(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "storage provider")
		return
	}
	if err := a.st.DeleteStorageProvider(r.Context(), p.ID); err != nil {
		a.storeError(w, err, "storage provider")
		return
	}
	a.audit(r, c, "storage.provider.delete", p.Name, map[string]any{"id": p.ID, "kind": p.Kind})
	w.WriteHeader(http.StatusNoContent)
}

// ---- mappings ----

type storageMappingJSON struct {
	*store.StorageMapping
	SecretsSet []string `json:"secrets_set"`
	// OAuth: the provider kind connects with OAuth; Connected: a token is stored.
	OAuth     bool `json:"oauth"`
	Connected bool `json:"connected"`
}

func (a *API) toStorageMappingJSON(m *store.StorageMapping) storageMappingJSON {
	sec, _ := a.mgr.OpenSecrets(sessions.MappingAAD(m.ID), m.SecretsEnc)
	j := storageMappingJSON{StorageMapping: m, SecretsSet: []string{}}
	for _, k := range sortedKeys(sec) {
		if k != "token" {
			j.SecretsSet = append(j.SecretsSet, k)
		}
	}
	if k, ok := storage.LookupKind(m.ProviderKind); ok && k.OAuth != nil {
		j.OAuth, j.Connected = true, sec["token"] != ""
	}
	return j
}

type storageMappingInput struct {
	ProviderID *string            `json:"provider_id"`
	Scope      *string            `json:"scope"`
	ScopeID    *string            `json:"scope_id"`
	Name       *string            `json:"name"`
	Target     *string            `json:"target"`
	ReadOnly   *bool              `json:"read_only"`
	Config     *map[string]string `json:"config"`
	Secrets    map[string]string  `json:"secrets"`
	Enabled    *bool              `json:"enabled"`
}

// apply validates in onto m (p is m's provider); sec is updated in place.
func (in storageMappingInput) apply(m *store.StorageMapping, p *store.StorageProvider, sec map[string]string) map[string]string {
	update := m.ID != ""
	f := map[string]string{}
	if in.Name != nil {
		m.Name = strings.TrimSpace(*in.Name)
	}
	if m.Name == "" || len(m.Name) > 100 {
		f["name"] = "1-100 characters"
	}
	if in.Target != nil {
		m.Target = strings.TrimSpace(*in.Target)
	}
	if m.Target == "" {
		m.Target = p.DefaultTarget
	}
	if m.Target == "" {
		m.Target = "/config/" + safeFolder(m.Name)
	}
	if !validTarget(m.Target) {
		f["target"] = "an absolute folder inside the desktop, e.g. /config/Drive"
	}
	if in.ReadOnly != nil {
		m.ReadOnly = *in.ReadOnly
	}
	if in.Enabled != nil {
		m.Enabled = *in.Enabled
	}
	if in.Config != nil {
		m.Config = *in.Config
	}
	if m.Config == nil {
		m.Config = map[string]string{}
	}
	secrets := map[string]string{}
	for k, v := range in.Secrets {
		if k != "token" { // set only by the OAuth flow
			secrets[k] = v
		}
	}
	for k, v := range storage.ValidateMapping(p.Kind, m.Config, secrets, update) {
		f[k] = v
	}
	for k, v := range secrets {
		if v == "" {
			delete(sec, k)
		} else {
			sec[k] = v
		}
	}
	return f
}

// safeFolder turns a mapping name into a folder name.
func safeFolder(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r == '/' || r == '\\' || r < ' ':
			b.WriteRune('-')
		default:
			b.WriteRune(r)
		}
	}
	s := strings.Trim(strings.TrimSpace(b.String()), ".")
	if s == "" {
		return "Storage"
	}
	return s
}

func (a *API) listStorageMappings(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	q := r.URL.Query()
	ms, err := a.st.ListStorageMappings(r.Context(), q.Get("scope"), q.Get("scope_id"))
	if err != nil {
		a.storeError(w, err, "storage mappings")
		return
	}
	out := make([]storageMappingJSON, 0, len(ms))
	for _, m := range ms {
		out = append(out, a.toStorageMappingJSON(m))
	}
	writeJSON(w, http.StatusOK, out)
}

// saveStorageMapping validates and stores a mapping. For a new one, m holds
// its provider, scope and creator.
func (a *API) saveStorageMapping(w http.ResponseWriter, r *http.Request, c *reqCtx, m *store.StorageMapping,
	in storageMappingInput, account bool) {
	ctx := r.Context()
	created := m.ID == ""
	p, err := a.st.GetStorageProvider(ctx, m.ProviderID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeFieldErrors(w, map[string]string{"provider_id": "unknown storage provider"})
			return
		}
		a.storeError(w, err, "storage provider")
		return
	}
	if account && (!p.UserMappable || !p.Enabled) {
		writeFieldErrors(w, map[string]string{"provider_id": "this storage provider is not available to users"})
		return
	}
	sec := map[string]string{}
	if !created {
		if sec, err = a.mgr.OpenSecrets(sessions.MappingAAD(m.ID), m.SecretsEnc); err != nil {
			sec = map[string]string{}
		}
	}
	if f := in.apply(m, p, sec); len(f) > 0 {
		writeFieldErrors(w, f)
		return
	}
	saved, err := a.st.SaveStorageMapping(ctx, m)
	if err != nil {
		a.storeError(w, err, "storage mapping")
		return
	}
	saved.SecretsEnc = a.mgr.SealSecrets(sessions.MappingAAD(saved.ID), sec)
	if err := a.st.SetStorageMappingSecrets(ctx, saved.ID, saved.SecretsEnc); err != nil {
		a.storeError(w, err, "storage mapping")
		return
	}
	action, code := "storage.mapping.update", http.StatusOK
	if created {
		action, code = "storage.mapping.create", http.StatusCreated
	}
	a.audit(r, c, action, saved.Name, map[string]any{"id": saved.ID, "provider": p.Name, "scope": saved.Scope,
		"scope_id": saved.ScopeID, "target": saved.Target, "read_only": saved.ReadOnly})
	writeJSON(w, code, a.toStorageMappingJSON(saved))
}

func (a *API) createStorageMapping(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in storageMappingInput
	if !decode(w, r, &in) {
		return
	}
	f := map[string]string{}
	m := &store.StorageMapping{Enabled: true}
	if in.ProviderID == nil {
		f["provider_id"] = "required"
	} else {
		m.ProviderID = *in.ProviderID
	}
	if in.Scope == nil || (*in.Scope != "user" && *in.Scope != "group" && *in.Scope != "workspace") {
		f["scope"] = "must be user, group or workspace"
	} else {
		m.Scope = *in.Scope
	}
	if in.ScopeID == nil || *in.ScopeID == "" {
		f["scope_id"] = "required"
	} else {
		m.ScopeID = *in.ScopeID
		var err error
		switch m.Scope {
		case "user":
			_, err = a.st.GetUser(r.Context(), m.ScopeID)
		case "group":
			_, err = a.st.GetGroup(r.Context(), m.ScopeID)
		case "workspace":
			_, err = a.st.GetWorkspace(r.Context(), m.ScopeID)
		}
		if err != nil {
			f["scope_id"] = "unknown " + m.Scope
		}
	}
	if len(f) > 0 {
		writeFieldErrors(w, f)
		return
	}
	if c.user != nil {
		m.CreatedBy = &c.user.ID
	}
	a.saveStorageMapping(w, r, c, m, in, false)
}

func (a *API) updateStorageMapping(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	m, err := a.st.GetStorageMapping(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "storage mapping")
		return
	}
	var in storageMappingInput
	if !decode(w, r, &in) {
		return
	}
	if (in.ProviderID != nil && *in.ProviderID != m.ProviderID) || (in.Scope != nil && *in.Scope != m.Scope) ||
		(in.ScopeID != nil && *in.ScopeID != m.ScopeID) {
		writeFieldErrors(w, map[string]string{"provider_id": "provider and scope cannot be changed"})
		return
	}
	a.saveStorageMapping(w, r, c, m, in, false)
}

func (a *API) deleteStorageMapping(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	m, err := a.st.GetStorageMapping(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "storage mapping")
		return
	}
	if err := a.st.DeleteStorageMapping(r.Context(), m.ID); err != nil {
		a.storeError(w, err, "storage mapping")
		return
	}
	a.audit(r, c, "storage.mapping.delete", m.Name, map[string]any{"id": m.ID, "scope": m.Scope, "scope_id": m.ScopeID})
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) connectStorageMapping(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	m, err := a.st.GetStorageMapping(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "storage mapping")
		return
	}
	if c.user == nil {
		writeError(w, http.StatusBadRequest, "user_required", "connect an account from a signed-in browser")
		return
	}
	a.startStorageOAuth(w, r, c, m, "/admin/storage")
}

// ---- users' own mappings ----

// storagePolicy is a user's storage mapping policy.
func (a *API) storagePolicy(ctx context.Context, userID string) (allowed bool, max int, err error) {
	sys, err := a.st.GetSystemSettings(ctx)
	if err != nil {
		return false, 0, err
	}
	groups, err := a.st.UserGroupValues(ctx, userID)
	if err != nil {
		return false, 0, err
	}
	pol := policy.Resolve(sys, groups, nil)
	return pol.Bool(policy.StorageMappings) && pol.Bool(policy.StorageUserMappings), pol.Int(policy.StorageMaxUserMappings), nil
}

type userStorageProviderJSON struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Kind          string          `json:"kind"`
	KindLabel     string          `json:"kind_label"`
	Description   string          `json:"description"`
	ReadOnly      bool            `json:"read_only"`
	DefaultTarget string          `json:"default_target"`
	OAuth         bool            `json:"oauth"`
	Fields        []storage.Field `json:"fields"`
}

func (a *API) myStorage(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ctx := r.Context()
	allowed, max, err := a.storagePolicy(ctx, c.user.ID)
	if err != nil {
		a.storeError(w, err, "storage")
		return
	}
	ps, err := a.st.ListStorageProviders(ctx)
	if err != nil {
		a.storeError(w, err, "storage")
		return
	}
	providers := []userStorageProviderJSON{}
	for _, p := range ps {
		k, ok := storage.LookupKind(p.Kind)
		if !ok || !p.Enabled || !p.UserMappable {
			continue
		}
		fields := k.MappingFields
		if fields == nil {
			fields = []storage.Field{}
		}
		providers = append(providers, userStorageProviderJSON{ID: p.ID, Name: p.Name, Kind: p.Kind, KindLabel: k.Label,
			Description: p.Description, ReadOnly: p.ReadOnly, DefaultTarget: p.DefaultTarget, OAuth: k.OAuth != nil,
			Fields: fields})
	}
	own, err := a.st.ListStorageMappings(ctx, "user", c.user.ID)
	if err != nil {
		a.storeError(w, err, "storage")
		return
	}
	all, err := a.st.StorageMappingsFor(ctx, c.user.ID, "")
	if err != nil {
		a.storeError(w, err, "storage")
		return
	}
	mine := make([]storageMappingJSON, 0, len(own))
	for _, m := range own {
		mine = append(mine, a.toStorageMappingJSON(m))
	}
	type assigned struct {
		Name     string `json:"name"`
		Provider string `json:"provider"`
		Target   string `json:"target"`
		ReadOnly bool   `json:"read_only"`
	}
	shared := []assigned{}
	for _, m := range all {
		if m.Scope == "group" {
			shared = append(shared, assigned{Name: m.Name, Provider: m.ProviderName, Target: m.Target, ReadOnly: m.ReadOnly})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"allowed": allowed, "max_mappings": max, "providers": providers,
		"mappings": mine, "assigned": shared})
}

// ownMapping loads one of the caller's own mappings.
func (a *API) ownMapping(w http.ResponseWriter, r *http.Request, c *reqCtx) (*store.StorageMapping, bool) {
	m, err := a.st.GetStorageMapping(r.Context(), r.PathValue("id"))
	if err != nil || m.Scope != "user" || m.ScopeID != c.user.ID {
		writeError(w, http.StatusNotFound, "not_found", "storage mapping not found")
		return nil, false
	}
	return m, true
}

func (a *API) createMyStorage(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	allowed, max, err := a.storagePolicy(r.Context(), c.user.ID)
	if err != nil {
		a.storeError(w, err, "storage")
		return
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "forbidden", "your policy does not allow adding storage")
		return
	}
	n, err := a.st.CountUserStorageMappings(r.Context(), c.user.ID)
	if err != nil {
		a.storeError(w, err, "storage")
		return
	}
	if n >= max {
		writeError(w, http.StatusConflict, "limit_reached", "you already have the maximum number of storage mappings")
		return
	}
	var in storageMappingInput
	if !decode(w, r, &in) {
		return
	}
	if in.ProviderID == nil {
		writeFieldErrors(w, map[string]string{"provider_id": "required"})
		return
	}
	m := &store.StorageMapping{ProviderID: *in.ProviderID, Scope: "user", ScopeID: c.user.ID, Enabled: true,
		CreatedBy: &c.user.ID}
	in.Scope, in.ScopeID = nil, nil
	a.saveStorageMapping(w, r, c, m, in, true)
}

func (a *API) updateMyStorage(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	m, ok := a.ownMapping(w, r, c)
	if !ok {
		return
	}
	var in storageMappingInput
	if !decode(w, r, &in) {
		return
	}
	in.ProviderID, in.Scope, in.ScopeID = nil, nil, nil
	a.saveStorageMapping(w, r, c, m, in, true)
}

func (a *API) deleteMyStorage(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	m, ok := a.ownMapping(w, r, c)
	if !ok {
		return
	}
	if err := a.st.DeleteStorageMapping(r.Context(), m.ID); err != nil {
		a.storeError(w, err, "storage mapping")
		return
	}
	a.audit(r, c, "storage.mapping.delete", m.Name, map[string]any{"id": m.ID, "scope": m.Scope})
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) connectMyStorage(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	m, ok := a.ownMapping(w, r, c)
	if !ok {
		return
	}
	a.startStorageOAuth(w, r, c, m, "/account/storage")
}

// ---- OAuth ----

const storageFlowTTL = 15 * time.Minute

func storageStateHash(state string) []byte {
	h := sha256.Sum256([]byte("webtopui-storage-oauth:" + state))
	return h[:]
}

// startStorageOAuth answers the consent URL of a mapping's provider.
func (a *API) startStorageOAuth(w http.ResponseWriter, r *http.Request, c *reqCtx, m *store.StorageMapping, returnTo string) {
	ctx := r.Context()
	p, err := a.st.GetStorageProvider(ctx, m.ProviderID)
	if err != nil {
		a.storeError(w, err, "storage provider")
		return
	}
	k, ok := storage.LookupKind(p.Kind)
	if !ok || k.OAuth == nil {
		writeError(w, http.StatusBadRequest, "no_oauth", "this storage kind is configured with credentials, not by connecting an account")
		return
	}
	if p.Config["client_id"] == "" {
		writeError(w, http.StatusConflict, "provider_incomplete", "the provider has no OAuth client yet")
		return
	}
	state, verifier := auth.RandomToken(32), storage.NewVerifier()
	enc := a.keys.Seal([]byte(verifier), []byte("storage-oauth:"+m.ID))
	if err := a.st.PutOAuthFlow(ctx, storageStateHash(state), m.ID, c.user.ID, enc, returnTo,
		time.Now().Add(storageFlowTTL)); err != nil {
		a.storeError(w, err, "storage")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"auth_url": storage.AuthCodeURL(k, p.Config["client_id"],
		a.storageRedirectURL(), state, verifier)})
}

// storageCallback finishes a Connect flow and returns to the page that started it.
func (a *API) storageCallback(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ctx := r.Context()
	q := r.URL.Query()
	back := func(path, result, msg string) {
		if path == "" || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
			path = "/account/storage"
		}
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		v := url.Values{"storage": {result}}
		if msg != "" {
			v.Set("storage_error", msg)
		}
		http.Redirect(w, r, path+sep+v.Encode(), http.StatusSeeOther)
	}
	mappingID, userID, verifierEnc, returnTo, err := a.st.TakeOAuthFlow(ctx, storageStateHash(q.Get("state")))
	if err != nil {
		back("", "error", "this connection attempt has expired; try again")
		return
	}
	if userID != c.user.ID {
		back(returnTo, "error", "this connection was started by another user")
		return
	}
	if e := q.Get("error"); e != "" {
		msg := q.Get("error_description")
		if msg == "" {
			msg = e
		}
		back(returnTo, "error", "the provider refused: "+msg)
		return
	}
	m, err := a.st.GetStorageMapping(ctx, mappingID)
	if err != nil {
		back(returnTo, "error", "the storage mapping no longer exists")
		return
	}
	p, err := a.st.GetStorageProvider(ctx, m.ProviderID)
	if err != nil {
		back(returnTo, "error", "the storage provider no longer exists")
		return
	}
	k, _ := storage.LookupKind(p.Kind)
	psec, err := a.mgr.OpenSecrets(sessions.ProviderAAD(p.ID), p.SecretsEnc)
	if err != nil {
		back(returnTo, "error", err.Error())
		return
	}
	verifier, err := a.keys.Open(verifierEnc, []byte("storage-oauth:"+m.ID))
	if err != nil {
		back(returnTo, "error", "this connection attempt is invalid; try again")
		return
	}
	xctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	tok, extra, err := storage.Exchange(xctx, k, p.Config["client_id"], psec["client_secret"], a.storageRedirectURL(),
		q.Get("code"), string(verifier), sessions.StorageHTTP)
	cancel()
	if err != nil {
		back(returnTo, "error", err.Error())
		return
	}
	msec, err := a.mgr.OpenSecrets(sessions.MappingAAD(m.ID), m.SecretsEnc)
	if err != nil {
		msec = map[string]string{}
	}
	msec["token"] = tok
	m.SecretsEnc = a.mgr.SealSecrets(sessions.MappingAAD(m.ID), msec)
	if len(extra) > 0 {
		if m.Config == nil {
			m.Config = map[string]string{}
		}
		for k, v := range extra {
			m.Config[k] = v
		}
	}
	if _, err := a.st.SaveStorageMapping(ctx, m); err != nil {
		back(returnTo, "error", "could not save the connection")
		return
	}
	a.audit(r, c, "storage.mapping.connect", m.Name, map[string]any{"id": m.ID, "provider": p.Name})
	back(returnTo, "connected", "")
}

// ---- autoscaling ----

func (a *API) registerAutoscale(mux *http.ServeMux) {
	h := func(pattern string, fn http.HandlerFunc) { mux.HandleFunc(pattern, fn) }
	view := func(fn handler) http.HandlerFunc { return a.anyPerm(fn, rbac.HostsView, rbac.HostsManage) }
	manage := func(fn handler) http.HandlerFunc { return a.perm(rbac.HostsManage, fn) }
	h("GET /api/v1/admin/autoscale/kinds", view(a.autoscaleKinds))
	h("GET /api/v1/admin/autoscale/proxmox-template.sh", view(a.proxmoxTemplateScript))
	h("GET /api/v1/admin/autoscale/providers", view(a.listAutoscaleProviders))
	h("POST /api/v1/admin/autoscale/providers", manage(a.createAutoscaleProvider))
	h("PATCH /api/v1/admin/autoscale/providers/{id}", manage(a.updateAutoscaleProvider))
	h("DELETE /api/v1/admin/autoscale/providers/{id}", manage(a.deleteAutoscaleProvider))
	h("GET /api/v1/admin/autoscale/configs", view(a.listAutoscaleConfigs))
	h("POST /api/v1/admin/autoscale/configs", manage(a.createAutoscaleConfig))
	h("PATCH /api/v1/admin/autoscale/configs/{id}", manage(a.updateAutoscaleConfig))
	h("DELETE /api/v1/admin/autoscale/configs/{id}", manage(a.deleteAutoscaleConfig))
	h("GET /api/v1/admin/autoscale/configs/{id}/preview", manage(a.previewAutoscale))
}

func (a *API) autoscaleKinds(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	writeJSON(w, http.StatusOK, autoscale.Kinds)
}

// proxmoxTemplateScript serves the script that prepares a Proxmox VM template.
func (a *API) proxmoxTemplateScript(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="webtopui-proxmox-template.sh"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, autoscale.TemplateInstallScript())
}

type autoscaleProviderJSON struct {
	*store.AutoscaleProvider
	SecretsSet []string `json:"secrets_set"`
}

func (a *API) toAutoscaleProviderJSON(p *store.AutoscaleProvider) autoscaleProviderJSON {
	return autoscaleProviderJSON{AutoscaleProvider: p, SecretsSet: sortedKeys(a.cl.OpenAutoscaleSecrets(p))}
}

func (a *API) listAutoscaleProviders(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if a.clusterOff(w) {
		return
	}
	ps, err := a.st.ListAutoscaleProviders(r.Context())
	if err != nil {
		a.storeError(w, err, "autoscale providers")
		return
	}
	out := make([]autoscaleProviderJSON, 0, len(ps))
	for _, p := range ps {
		out = append(out, a.toAutoscaleProviderJSON(p))
	}
	writeJSON(w, http.StatusOK, out)
}

type autoscaleProviderInput struct {
	Name    *string           `json:"name"`
	Kind    string            `json:"kind"`
	Config  *map[string]any   `json:"config"`
	Secrets map[string]string `json:"secrets"`
}

func (a *API) saveAutoscaleProvider(w http.ResponseWriter, r *http.Request, c *reqCtx, p *store.AutoscaleProvider,
	in autoscaleProviderInput) {
	if a.clusterOff(w) {
		return
	}
	created := p.ID == ""
	if created {
		p.Kind = in.Kind
	} else if in.Kind != "" && in.Kind != p.Kind {
		writeFieldErrors(w, map[string]string{"kind": "cannot be changed"})
		return
	}
	if in.Name != nil {
		p.Name = strings.TrimSpace(*in.Name)
	}
	if in.Config != nil {
		p.Config = *in.Config
	}
	if p.Config == nil {
		p.Config = map[string]any{}
	}
	f := autoscale.Validate(p.Kind, p.Config, in.Secrets, !created)
	if p.Name == "" || len(p.Name) > 100 {
		f["name"] = "1-100 characters"
	}
	if len(f) > 0 {
		writeFieldErrors(w, f)
		return
	}
	sec := map[string]string{}
	if !created {
		sec = a.cl.OpenAutoscaleSecrets(p)
	}
	for k, v := range in.Secrets {
		if v == "" {
			delete(sec, k)
		} else {
			sec[k] = v
		}
	}
	saved, err := a.st.SaveAutoscaleProvider(r.Context(), p)
	if err != nil {
		a.storeError(w, err, "autoscale provider")
		return
	}
	saved.SecretsEnc = a.cl.SealAutoscaleSecrets(saved.ID, sec)
	if saved, err = a.st.SaveAutoscaleProvider(r.Context(), saved); err != nil {
		a.storeError(w, err, "autoscale provider")
		return
	}
	action, code := "autoscale.provider.update", http.StatusOK
	if created {
		action, code = "autoscale.provider.create", http.StatusCreated
	}
	a.audit(r, c, action, saved.Name, map[string]any{"id": saved.ID, "kind": saved.Kind,
		"secrets_changed": sortedKeys(in.Secrets)})
	writeJSON(w, code, a.toAutoscaleProviderJSON(saved))
}

func (a *API) createAutoscaleProvider(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in autoscaleProviderInput
	if !decode(w, r, &in) {
		return
	}
	a.saveAutoscaleProvider(w, r, c, &store.AutoscaleProvider{}, in)
}

func (a *API) updateAutoscaleProvider(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	p, err := a.st.GetAutoscaleProvider(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "autoscale provider")
		return
	}
	var in autoscaleProviderInput
	if !decode(w, r, &in) {
		return
	}
	a.saveAutoscaleProvider(w, r, c, p, in)
}

func (a *API) deleteAutoscaleProvider(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	p, err := a.st.GetAutoscaleProvider(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "autoscale provider")
		return
	}
	err = a.st.DeleteAutoscaleProvider(r.Context(), p.ID)
	if errors.Is(err, store.ErrProviderInUse) {
		writeError(w, http.StatusConflict, "provider_in_use", "an autoscale configuration uses this provider")
		return
	}
	if err != nil {
		a.storeError(w, err, "autoscale provider")
		return
	}
	a.audit(r, c, "autoscale.provider.delete", p.Name, map[string]any{"id": p.ID})
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) listAutoscaleConfigs(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	cs, err := a.st.ListAutoscaleConfigs(r.Context())
	if err != nil {
		a.storeError(w, err, "autoscale configs")
		return
	}
	writeJSON(w, http.StatusOK, cs)
}

type autoscaleConfigInput struct {
	Name                  *string            `json:"name"`
	ZoneID                *string            `json:"zone_id"`
	ProviderID            *string            `json:"provider_id"`
	Enabled               *bool              `json:"enabled"`
	MinHosts              *int               `json:"min_hosts"`
	MaxHosts              *int               `json:"max_hosts"`
	StandbySlots          *int               `json:"standby_slots"`
	SlotsPerHost          *int               `json:"slots_per_host"`
	ScaleDownDelaySeconds *int               `json:"scale_down_delay_seconds"`
	BootTimeoutSeconds    *int               `json:"boot_timeout_seconds"`
	HostLabels            *map[string]string `json:"host_labels"`
	AgentImage            *string            `json:"agent_image"`
	NamePrefix            *string            `json:"name_prefix"`
}

var namePrefixRe = labelKeyRe

func (a *API) applyAutoscaleConfig(ctx context.Context, in autoscaleConfigInput, x *store.AutoscaleConfig) map[string]string {
	set := func(dst *int, v *int) {
		if v != nil {
			*dst = *v
		}
	}
	if in.Name != nil {
		x.Name = strings.TrimSpace(*in.Name)
	}
	if in.ZoneID != nil {
		x.ZoneID = *in.ZoneID
	}
	if in.ProviderID != nil {
		x.ProviderID = *in.ProviderID
	}
	if in.Enabled != nil {
		x.Enabled = *in.Enabled
	}
	set(&x.MinHosts, in.MinHosts)
	set(&x.MaxHosts, in.MaxHosts)
	set(&x.StandbySlots, in.StandbySlots)
	set(&x.SlotsPerHost, in.SlotsPerHost)
	set(&x.ScaleDownDelaySeconds, in.ScaleDownDelaySeconds)
	set(&x.BootTimeoutSeconds, in.BootTimeoutSeconds)
	if in.HostLabels != nil {
		x.HostLabels = *in.HostLabels
	}
	if x.HostLabels == nil {
		x.HostLabels = map[string]string{}
	}
	if in.AgentImage != nil {
		x.AgentImage = strings.TrimSpace(*in.AgentImage)
	}
	if in.NamePrefix != nil {
		x.NamePrefix = strings.TrimSpace(*in.NamePrefix)
	}
	f := map[string]string{}
	if x.Name == "" || len(x.Name) > 100 {
		f["name"] = "1-100 characters"
	}
	if _, err := a.st.GetZone(ctx, x.ZoneID); err != nil {
		f["zone_id"] = "unknown zone"
	}
	if _, err := a.st.GetAutoscaleProvider(ctx, x.ProviderID); err != nil {
		f["provider_id"] = "unknown provider"
	}
	if x.MinHosts < 0 || x.MinHosts > 1000 {
		f["min_hosts"] = "0-1000"
	}
	if x.MaxHosts < 1 || x.MaxHosts > 1000 || x.MaxHosts < x.MinHosts {
		f["max_hosts"] = "1-1000, at least min_hosts"
	}
	if x.StandbySlots < 0 || x.StandbySlots > 10000 {
		f["standby_slots"] = "0-10000"
	}
	if x.SlotsPerHost < 1 || x.SlotsPerHost > 1000 {
		f["slots_per_host"] = "1-1000"
	}
	if x.ScaleDownDelaySeconds < 60 || x.ScaleDownDelaySeconds > 7*86400 {
		f["scale_down_delay_seconds"] = "60-604800"
	}
	if x.BootTimeoutSeconds < 60 || x.BootTimeoutSeconds > 7200 {
		f["boot_timeout_seconds"] = "60-7200"
	}
	if msg := checkLabels(x.HostLabels, false); msg != "" {
		f["host_labels"] = msg
	}
	if len(x.AgentImage) > 255 || strings.ContainsAny(x.AgentImage, " \t\n'\"") {
		f["agent_image"] = "an image reference"
	}
	if x.NamePrefix != "" && (len(x.NamePrefix) > 30 || !namePrefixRe.MatchString(x.NamePrefix) ||
		strings.ContainsAny(x.NamePrefix, "._/")) {
		f["name_prefix"] = "lowercase letters, digits and -, at most 30"
	}
	return f
}

func (a *API) saveAutoscaleConfig(w http.ResponseWriter, r *http.Request, c *reqCtx, x *store.AutoscaleConfig,
	in autoscaleConfigInput) {
	created := x.ID == ""
	if f := a.applyAutoscaleConfig(r.Context(), in, x); len(f) > 0 {
		writeFieldErrors(w, f)
		return
	}
	saved, err := a.st.SaveAutoscaleConfig(r.Context(), x)
	if err != nil {
		a.storeError(w, err, "autoscale config")
		return
	}
	action, code := "autoscale.config.update", http.StatusOK
	if created {
		action, code = "autoscale.config.create", http.StatusCreated
	}
	a.audit(r, c, action, saved.Name, map[string]any{"id": saved.ID, "zone_id": saved.ZoneID, "enabled": saved.Enabled,
		"min_hosts": saved.MinHosts, "max_hosts": saved.MaxHosts, "standby_slots": saved.StandbySlots})
	writeJSON(w, code, saved)
}

func (a *API) createAutoscaleConfig(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in autoscaleConfigInput
	if !decode(w, r, &in) {
		return
	}
	a.saveAutoscaleConfig(w, r, c, &store.AutoscaleConfig{Enabled: false, MaxHosts: 3, SlotsPerHost: 10,
		ScaleDownDelaySeconds: 900, BootTimeoutSeconds: 900}, in)
}

func (a *API) updateAutoscaleConfig(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	x, err := a.st.GetAutoscaleConfig(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "autoscale config")
		return
	}
	var in autoscaleConfigInput
	if !decode(w, r, &in) {
		return
	}
	a.saveAutoscaleConfig(w, r, c, x, in)
}

func (a *API) deleteAutoscaleConfig(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	x, err := a.st.GetAutoscaleConfig(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "autoscale config")
		return
	}
	if err := a.st.DeleteAutoscaleConfig(r.Context(), x.ID); err != nil {
		a.storeError(w, err, "autoscale config")
		return
	}
	a.audit(r, c, "autoscale.config.delete", x.Name, map[string]any{"id": x.ID})
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) previewAutoscale(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if a.clusterOff(w) {
		return
	}
	x, err := a.st.GetAutoscaleConfig(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "autoscale config")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	dec, insts, err := a.cl.AutoscalePreview(ctx, x)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if insts == nil {
		insts = []autoscale.Instance{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "decision": dec, "instances": insts})
}
