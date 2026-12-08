package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"

	apispec "webtopui/api"
	"webtopui/internal/sessions"
	"webtopui/internal/store"
)

// ---- branding ----

// Branding customizes the product name, logo, color and login notice.
type Branding struct {
	ProductName  string `json:"product_name"`
	PageTitle    string `json:"page_title"`
	LogoURL      string `json:"logo_url"`
	PrimaryColor string `json:"primary_color"`
	LoginNotice  string `json:"login_notice"`
}

// branding returns the configured branding with defaults filled in.
func (a *API) branding(ctx context.Context) Branding {
	var b Branding
	if err := a.st.GetConfig(ctx, "branding", &b); err != nil {
		a.log.Warn("load branding", "err", err)
	}
	if b.ProductName == "" {
		b.ProductName = "webtopUI"
	}
	if b.PageTitle == "" {
		b.PageTitle = b.ProductName
	}
	return b
}

// Branding is the public branding (for the PWA manifest).
func (a *API) Branding(ctx context.Context) Branding { return a.branding(ctx) }

func (a *API) getBranding(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.branding(r.Context()))
}

var colorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func (a *API) putBranding(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var b Branding
	if !decode(w, r, &b) {
		return
	}
	f := map[string]string{}
	b.ProductName, b.PageTitle = strings.TrimSpace(b.ProductName), strings.TrimSpace(b.PageTitle)
	if len(b.ProductName) > 64 {
		f["product_name"] = "at most 64 characters"
	}
	if len(b.PageTitle) > 64 {
		f["page_title"] = "at most 64 characters"
	}
	if b.LogoURL != "" {
		u, err := url.Parse(b.LogoURL)
		if len(b.LogoURL) > 200000 || err != nil || !(u.Scheme == "https" || (u.Scheme == "data" && strings.HasPrefix(u.Opaque, "image/"))) {
			f["logo_url"] = "must be an https URL or a data:image URI (at most 200 kB)"
		}
	}
	if b.PrimaryColor != "" && !colorRe.MatchString(b.PrimaryColor) {
		f["primary_color"] = "must be a color like #3b82f6"
	}
	if len(b.LoginNotice) > 2000 {
		f["login_notice"] = "at most 2000 characters"
	}
	if len(f) > 0 {
		writeFieldErrors(w, f)
		return
	}
	if err := a.st.PutConfig(r.Context(), "branding", b); err != nil {
		a.storeError(w, err, "branding")
		return
	}
	a.audit(r, c, "settings.branding", "branding", nil)
	writeJSON(w, http.StatusOK, a.branding(r.Context()))
}

// ---- OpenAPI ----

var (
	specJSONOnce sync.Once
	specJSON     []byte
)

func (a *API) openAPIYAML(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/yaml")
	_, _ = w.Write(apispec.YAML)
}

func (a *API) openAPIJSON(w http.ResponseWriter, r *http.Request) {
	specJSONOnce.Do(func() {
		var v any
		if err := yaml.Unmarshal(apispec.YAML, &v); err == nil {
			specJSON, _ = json.Marshal(v)
		}
	})
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(specJSON)
}

// ---- audit & stats ----

func queryInt(r *http.Request, k string, def, min, max int) int {
	v, err := strconv.Atoi(r.URL.Query().Get(k))
	if err != nil {
		return def
	}
	return clamp(v, min, max)
}

func clamp(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func (a *API) listAudit(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	q := r.URL.Query()
	limit := queryInt(r, "limit", 100, 1, 500)
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	rows, err := a.st.ListAudit(r.Context(), store.AuditFilter{Before: before, Limit: limit, Action: q.Get("action"),
		Actor: q.Get("actor"), Target: q.Get("target")})
	if err != nil {
		a.storeError(w, err, "audit log")
		return
	}
	var next *int64
	if len(rows) == limit {
		id := rows[len(rows)-1].ID
		next = &id
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": rows, "next_before": next})
}

func (a *API) getStats(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	s, err := a.st.Stats(r.Context(), queryInt(r, "days", 14, 1, 90))
	if err != nil {
		a.storeError(w, err, "stats")
		return
	}
	writeJSON(w, http.StatusOK, s)
}

// ---- docker networks ----

func (a *API) listDockerNetworks(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ns, err := a.mgr.Runtime().UserNetworks(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, "docker", "could not list Docker networks: "+err.Error())
		return
	}
	type net struct {
		Name     string `json:"name"`
		Driver   string `json:"driver"`
		Internal bool   `json:"internal"`
	}
	out := make([]net, 0, len(ns))
	for _, n := range ns {
		out = append(out, net{Name: n.Name, Driver: n.Driver, Internal: n.Internal})
	}
	writeJSON(w, http.StatusOK, out)
}

// ---- profiles ----

func (a *API) writeProfiles(w http.ResponseWriter, r *http.Request, userID string) {
	ps, err := a.mgr.Profiles(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "docker", "could not list profiles: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ps)
}

func (a *API) listMyProfiles(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	a.writeProfiles(w, r, c.user.ID)
}

func (a *API) listProfiles(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	a.writeProfiles(w, r, r.URL.Query().Get("user_id"))
}

func (a *API) doResetProfile(w http.ResponseWriter, r *http.Request, c *reqCtx, userID, workspaceID string) {
	err := a.mgr.ResetProfile(r.Context(), userID, workspaceID)
	switch {
	case errors.Is(err, sessions.ErrProfileInUse):
		writeError(w, http.StatusConflict, "profile_in_use", "a session uses this profile; delete the session first")
		return
	case err != nil:
		a.storeError(w, err, "profile")
		return
	}
	a.audit(r, c, "profile.reset", userID, map[string]any{"workspace_id": workspaceID})
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) resetMyProfile(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	a.doResetProfile(w, r, c, c.user.ID, r.PathValue("workspace_id"))
}

func (a *API) resetProfile(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	a.doResetProfile(w, r, c, r.PathValue("user_id"), r.PathValue("workspace_id"))
}

// ---- mappings ----

type mappingInput struct {
	Scope   *string              `json:"scope"`
	ScopeID *string              `json:"scope_id"`
	Kind    *string              `json:"kind"`
	Name    *string              `json:"name"`
	Enabled *bool                `json:"enabled"`
	Volume  *store.VolumeMapping `json:"volume"`
	File    *store.FileMapping   `json:"file"`
}

func (a *API) applyMapping(ctx context.Context, in mappingInput, m *store.Mapping) map[string]string {
	f := map[string]string{}
	if in.Scope != nil {
		m.Scope = *in.Scope
	}
	if in.ScopeID != nil {
		id := *in.ScopeID
		m.ScopeID = &id
		if id == "" {
			m.ScopeID = nil
		}
	}
	if in.Kind != nil {
		m.Kind = *in.Kind
	}
	if in.Name != nil {
		m.Name = strings.TrimSpace(*in.Name)
	}
	if in.Enabled != nil {
		m.Enabled = *in.Enabled
	}
	if in.Volume != nil {
		m.Volume = in.Volume
	}
	if in.File != nil {
		m.File = in.File
	}
	if m.Name == "" || len(m.Name) > 100 {
		f["name"] = "1-100 characters"
	}
	switch m.Scope {
	case "system":
		m.ScopeID = nil
	case "group", "workspace", "user":
		var err error
		switch {
		case m.ScopeID == nil:
			err = store.ErrNotFound
		case m.Scope == "group":
			_, err = a.st.GetGroup(ctx, *m.ScopeID)
		case m.Scope == "workspace":
			_, err = a.st.GetWorkspace(ctx, *m.ScopeID)
		default:
			_, err = a.st.GetUser(ctx, *m.ScopeID)
		}
		if err != nil {
			f["scope_id"] = "unknown " + m.Scope
		}
	default:
		f["scope"] = "must be system, group, workspace or user"
	}
	rules := a.mgr.Rules()
	switch m.Kind {
	case "volume":
		m.File = nil
		if m.Volume == nil {
			f["volume"] = "required"
		} else if err := rules.CheckVolume(m.Volume); err != nil {
			f["volume"] = err.Error()
		}
	case "file":
		m.Volume = nil
		if m.File == nil {
			f["file"] = "required"
		} else {
			if m.File.Mode == "" {
				m.File.Mode = "0644"
			}
			if m.File.Owner == "" {
				m.File.Owner = "user"
			}
			if err := rules.CheckFile(m.File); err != nil {
				f["file"] = err.Error()
			}
		}
	default:
		f["kind"] = "must be volume or file"
	}
	if len(f) == 0 {
		return nil
	}
	return f
}

func (a *API) listMappings(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ms, err := a.st.ListMappings(r.Context(), r.URL.Query().Get("scope"), r.URL.Query().Get("scope_id"))
	if err != nil {
		a.storeError(w, err, "mappings")
		return
	}
	writeJSON(w, http.StatusOK, ms)
}

func (a *API) createMapping(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in mappingInput
	if !decode(w, r, &in) {
		return
	}
	m := &store.Mapping{Enabled: true}
	if f := a.applyMapping(r.Context(), in, m); f != nil {
		writeFieldErrors(w, f)
		return
	}
	m, err := a.st.CreateMapping(r.Context(), m)
	if err != nil {
		a.storeError(w, err, "mapping")
		return
	}
	a.audit(r, c, "mapping.create", m.Name, map[string]any{"scope": m.Scope, "kind": m.Kind, "volume": m.Volume,
		"file_target": fileTarget(m)})
	writeJSON(w, http.StatusCreated, m)
}

func fileTarget(m *store.Mapping) string {
	if m.File == nil {
		return ""
	}
	return m.File.Target
}

func (a *API) updateMapping(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in mappingInput
	if !decode(w, r, &in) {
		return
	}
	m, err := a.st.GetMapping(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "mapping")
		return
	}
	if f := a.applyMapping(r.Context(), in, m); f != nil {
		writeFieldErrors(w, f)
		return
	}
	m, err = a.st.UpdateMapping(r.Context(), m)
	if err != nil {
		a.storeError(w, err, "mapping")
		return
	}
	a.audit(r, c, "mapping.update", m.Name, map[string]any{"scope": m.Scope, "kind": m.Kind, "volume": m.Volume,
		"file_target": fileTarget(m)})
	writeJSON(w, http.StatusOK, m)
}

func (a *API) deleteMapping(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	m, err := a.st.GetMapping(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "mapping")
		return
	}
	if err := a.st.DeleteMapping(r.Context(), m.ID); err != nil {
		a.storeError(w, err, "mapping")
		return
	}
	a.audit(r, c, "mapping.delete", m.Name, nil)
	w.WriteHeader(http.StatusNoContent)
}
