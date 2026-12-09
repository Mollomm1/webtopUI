package api

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"webtopui/internal/egress/gateways"
	"webtopui/internal/rbac"
	"webtopui/internal/store"
)

// registerEgressGateways adds the /admin/egress-gateways endpoints.
func (a *API) registerEgressGateways(mux *http.ServeMux) {
	h := func(pattern string, fn http.HandlerFunc) { mux.HandleFunc(pattern, fn) }
	view := func(fn handler) http.HandlerFunc {
		return a.anyPerm(fn, rbac.NetworkManage, rbac.SettingsView, rbac.GroupsView, rbac.WorkspacesView)
	}
	h("GET /api/v1/admin/egress-gateways", view(a.listEgressGateways))
	h("POST /api/v1/admin/egress-gateways", a.perm(rbac.NetworkManage, a.createEgressGateway))
	h("GET /api/v1/admin/egress-gateways/{id}", view(a.getEgressGateway))
	h("PATCH /api/v1/admin/egress-gateways/{id}", a.perm(rbac.NetworkManage, a.updateEgressGateway))
	h("DELETE /api/v1/admin/egress-gateways/{id}", a.perm(rbac.NetworkManage, a.deleteEgressGateway))
	h("POST /api/v1/admin/egress-gateways/{id}/check", a.perm(rbac.NetworkManage, a.checkEgressGateway))
	h("POST /api/v1/admin/egress-gateways/{id}/restart", a.perm(rbac.NetworkManage, a.restartEgressGateway))
}

// gatewaySupervisor is the egress gateway supervisor (nil when egress is off).
func (a *API) gatewaySupervisor() *gateways.Supervisor {
	if a.egress == nil {
		return nil
	}
	return a.egress.Gateways()
}

func (a *API) gatewayChanged(id string) {
	if sup := a.gatewaySupervisor(); sup != nil {
		sup.Changed(id)
	}
}

type egressGatewayJSON struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Description      string            `json:"description"`
	Kind             string            `json:"kind"`
	Enabled          bool              `json:"enabled"`
	UserSelectable   bool              `json:"user_selectable"`
	GroupIDs         []string          `json:"group_ids"`
	Env              map[string]string `json:"env"`
	SecretEnvKeys    []string          `json:"secret_env_keys"`
	Image            string            `json:"image"`
	ProxyURL         string            `json:"proxy_url"`
	ProxyUsername    string            `json:"proxy_username"`
	ProxyPasswordSet bool              `json:"proxy_password_set"`
	Status           string            `json:"status"`
	StatusMessage    string            `json:"status_message"`
	PublicIP         string            `json:"public_ip"`
	CheckedAt        *time.Time        `json:"checked_at"`
	SessionsRunning  int               `json:"sessions_running"`
	CreatedAt        time.Time         `json:"created_at"`
	UpdatedAt        time.Time         `json:"updated_at"`
}

func toEgressGatewayJSON(g *store.EgressGateway) egressGatewayJSON {
	j := egressGatewayJSON{ID: g.ID, Name: g.Name, Description: g.Description, Kind: g.Kind, Enabled: g.Enabled,
		UserSelectable: g.UserSelectable, GroupIDs: g.GroupIDs, Env: map[string]string{}, SecretEnvKeys: []string{},
		Status: g.Status, StatusMessage: g.StatusMessage, PublicIP: g.PublicIP, CheckedAt: g.CheckedAt,
		SessionsRunning: g.SessionsRunning, CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt}
	switch g.Kind {
	case store.EgressGluetun:
		if g.Config.Env != nil {
			j.Env = g.Config.Env
		}
		if g.Config.SecretEnvKeys != nil {
			j.SecretEnvKeys = g.Config.SecretEnvKeys
		}
		j.Image = g.Config.Image
	case store.EgressProxy:
		j.ProxyURL, j.ProxyUsername, j.ProxyPasswordSet = g.Config.URL, g.Config.Username, len(g.SecretEnc) > 0
	}
	if j.GroupIDs == nil {
		j.GroupIDs = []string{}
	}
	if j.Status == "" {
		j.Status = store.EgressStatusUnknown
	}
	return j
}

type egressGatewayInput struct {
	Name           *string            `json:"name"`
	Description    *string            `json:"description"`
	Kind           *string            `json:"kind"`
	Enabled        *bool              `json:"enabled"`
	UserSelectable *bool              `json:"user_selectable"`
	GroupIDs       *[]string          `json:"group_ids"`
	Env            *map[string]string `json:"env"`
	SecretEnv      *map[string]string `json:"secret_env"`
	Image          *string            `json:"image"`
	ProxyURL       *string            `json:"proxy_url"`
	ProxyUsername  *string            `json:"proxy_username"`
	ProxyPassword  nullable[string]   `json:"proxy_password"`
}

var egressUUIDRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func newEgressGatewayID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// applyEgressGateway validates in onto g (a new gateway when isNew; g.ID is
// set either way, secrets are sealed with it). It returns field errors.
func (a *API) applyEgressGateway(ctx context.Context, in egressGatewayInput, g *store.EgressGateway, isNew bool) (map[string]string, error) {
	f := map[string]string{}
	if isNew {
		if in.Kind == nil || (*in.Kind != store.EgressGluetun && *in.Kind != store.EgressProxy) {
			f["kind"] = "must be gluetun or proxy"
			return f, nil
		}
		g.Kind = *in.Kind
	} else if in.Kind != nil && *in.Kind != g.Kind {
		f["kind"] = "cannot be changed"
		return f, nil
	}
	if in.Name != nil {
		g.Name = strings.TrimSpace(*in.Name)
	}
	if n := utf8.RuneCountInString(g.Name); n < 1 || n > 100 {
		f["name"] = "1-100 characters"
	}
	if in.Description != nil {
		g.Description = strings.TrimSpace(*in.Description)
	}
	if utf8.RuneCountInString(g.Description) > 1000 {
		f["description"] = "at most 1000 characters"
	}
	if in.Enabled != nil {
		g.Enabled = *in.Enabled
	}
	if in.UserSelectable != nil {
		g.UserSelectable = *in.UserSelectable
	}
	if in.GroupIDs != nil {
		seen := map[string]bool{}
		ids := []string{}
		for _, id := range *in.GroupIDs {
			id = strings.ToLower(strings.TrimSpace(id))
			if !egressUUIDRe.MatchString(id) {
				f["group_ids"] = "unknown group " + id
				break
			}
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		if f["group_ids"] == "" {
			unknown, err := a.st.UnknownEgressGroupIDs(ctx, ids)
			if err != nil {
				return nil, err
			}
			if len(unknown) > 0 {
				f["group_ids"] = "unknown group " + unknown[0]
			}
		}
		sort.Strings(ids)
		g.GroupIDs = ids
	}

	set := func(p *string) bool { return p != nil && strings.TrimSpace(*p) != "" }
	switch g.Kind {
	case store.EgressGluetun:
		if set(in.ProxyURL) {
			f["proxy_url"] = "only for proxy gateways"
		}
		if set(in.ProxyUsername) {
			f["proxy_username"] = "only for proxy gateways"
		}
		if in.ProxyPassword.Set && in.ProxyPassword.V != nil && *in.ProxyPassword.V != "" {
			f["proxy_password"] = "only for proxy gateways"
		}
		if in.Env != nil {
			env := map[string]string{}
			for k, v := range *in.Env {
				env[k] = v
			}
			if msg := gateways.ValidateEnv(env, false); msg != "" {
				f["env"] = msg
			}
			g.Config.Env = env
		}
		if g.Config.Env == nil {
			g.Config.Env = map[string]string{}
		}
		if f["env"] == "" && strings.TrimSpace(g.Config.Env["VPN_SERVICE_PROVIDER"]) == "" {
			f["env"] = "VPN_SERVICE_PROVIDER is required (e.g. custom, mullvad, protonvpn)"
		}
		stored, err := gateways.OpenSecretEnv(a.keys, g.ID, g.SecretEnc)
		if err != nil {
			return nil, err
		}
		secret := stored
		if in.SecretEnv != nil {
			merged, msg := gateways.MergeSecretEnv(stored, *in.SecretEnv)
			if msg == "" {
				msg = gateways.ValidateEnv(merged, true)
			}
			if msg != "" {
				f["secret_env"] = msg
			}
			secret = merged
		}
		for k := range secret {
			if _, dup := g.Config.Env[k]; dup && f["secret_env"] == "" {
				f["secret_env"] = k + ": also in env; set it in one of them"
			}
		}
		if in.Image != nil {
			g.Config.Image = strings.TrimSpace(*in.Image)
		}
		if !gateways.ValidImage(g.Config.Image) {
			f["image"] = "not a valid image reference"
		}
		if len(f) == 0 {
			g.Config.SecretEnvKeys = make([]string, 0, len(secret))
			for k := range secret {
				g.Config.SecretEnvKeys = append(g.Config.SecretEnvKeys, k)
			}
			sort.Strings(g.Config.SecretEnvKeys)
			g.SecretEnc = gateways.SealSecretEnv(a.keys, g.ID, secret)
			g.Config.URL, g.Config.Username = "", ""
		}
	case store.EgressProxy:
		if in.Env != nil && len(*in.Env) > 0 {
			f["env"] = "only for gluetun gateways"
		}
		if in.SecretEnv != nil && len(*in.SecretEnv) > 0 {
			f["secret_env"] = "only for gluetun gateways"
		}
		if set(in.Image) {
			f["image"] = "only for gluetun gateways"
		}
		if in.ProxyURL != nil {
			g.Config.URL = strings.TrimSpace(*in.ProxyURL)
		}
		if g.Config.URL == "" {
			f["proxy_url"] = "required"
		} else if norm, err := gateways.NormalizeProxyURL(g.Config.URL); err != nil {
			f["proxy_url"] = err.Error()
		} else {
			g.Config.URL = norm
		}
		if in.ProxyUsername != nil {
			g.Config.Username = strings.TrimSpace(*in.ProxyUsername)
		}
		if !gateways.ValidProxyCredential(g.Config.Username) {
			f["proxy_username"] = "at most 255 characters, no line breaks"
		}
		if in.ProxyPassword.Set {
			pw := ""
			if in.ProxyPassword.V != nil {
				pw = *in.ProxyPassword.V
			}
			if !gateways.ValidProxyCredential(pw) {
				f["proxy_password"] = "at most 255 characters, no line breaks"
			} else if len(f) == 0 {
				g.SecretEnc = gateways.SealPassword(a.keys, g.ID, pw)
			}
		}
		if len(f) == 0 {
			g.Config.Env, g.Config.SecretEnvKeys, g.Config.Image = nil, nil, ""
		}
	}
	if len(f) == 0 {
		return nil, nil
	}
	return f, nil
}

func writeEgressNameConflict(w http.ResponseWriter) {
	writeJSON(w, http.StatusConflict, apiError{Error: "an egress gateway with this name already exists", Code: "conflict",
		Fields: map[string]string{"name": "already used by another egress gateway"}})
}

func (a *API) listEgressGateways(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	gs, err := a.st.ListEgressGateways(r.Context())
	if err != nil {
		a.storeError(w, err, "egress gateways")
		return
	}
	out := make([]egressGatewayJSON, 0, len(gs))
	for _, g := range gs {
		out = append(out, toEgressGatewayJSON(g))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) getEgressGateway(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	g, err := a.st.GetEgressGateway(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "egress gateway")
		return
	}
	writeJSON(w, http.StatusOK, toEgressGatewayJSON(g))
}

func (a *API) createEgressGateway(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in egressGatewayInput
	if !decode(w, r, &in) {
		return
	}
	g := &store.EgressGateway{ID: newEgressGatewayID(), Enabled: true, Status: store.EgressStatusUnknown}
	f, err := a.applyEgressGateway(r.Context(), in, g, true)
	if err != nil {
		a.storeError(w, err, "egress gateway")
		return
	}
	if f != nil {
		writeFieldErrors(w, f)
		return
	}
	if !g.Enabled {
		g.Status = store.EgressStatusDisabled
	}
	g, err = a.st.CreateEgressGateway(r.Context(), g)
	if errors.Is(err, store.ErrConflict) {
		writeEgressNameConflict(w)
		return
	}
	if err != nil {
		a.storeError(w, err, "egress gateway")
		return
	}
	a.audit(r, c, "egress_gateway.create", g.Name, map[string]any{"id": g.ID, "kind": g.Kind, "enabled": g.Enabled})
	a.gatewayChanged(g.ID)
	writeJSON(w, http.StatusCreated, toEgressGatewayJSON(g))
}

func (a *API) updateEgressGateway(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in egressGatewayInput
	if !decode(w, r, &in) {
		return
	}
	g, err := a.st.GetEgressGateway(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "egress gateway")
		return
	}
	f, err := a.applyEgressGateway(r.Context(), in, g, false)
	if err != nil {
		a.storeError(w, err, "egress gateway")
		return
	}
	if f != nil {
		writeFieldErrors(w, f)
		return
	}
	g, err = a.st.UpdateEgressGateway(r.Context(), g)
	if errors.Is(err, store.ErrConflict) {
		writeEgressNameConflict(w)
		return
	}
	if err != nil {
		a.storeError(w, err, "egress gateway")
		return
	}
	a.audit(r, c, "egress_gateway.update", g.Name, map[string]any{"id": g.ID, "enabled": g.Enabled,
		"secret_changed": in.SecretEnv != nil || in.ProxyPassword.Set})
	a.gatewayChanged(g.ID)
	writeJSON(w, http.StatusOK, toEgressGatewayJSON(g))
}

func (a *API) deleteEgressGateway(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	g, err := a.st.GetEgressGateway(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "egress gateway")
		return
	}
	refs, err := a.st.EgressGatewayReferences(r.Context(), g.ID)
	if err != nil {
		a.storeError(w, err, "egress gateway")
		return
	}
	if len(refs) > 0 {
		writeError(w, http.StatusConflict, "in_use", "egress gateway is used by "+strings.Join(refs, ", "))
		return
	}
	if err := a.st.DeleteEgressGateway(r.Context(), g.ID); err != nil {
		a.storeError(w, err, "egress gateway")
		return
	}
	a.audit(r, c, "egress_gateway.delete", g.Name, map[string]any{"id": g.ID, "kind": g.Kind})
	a.gatewayChanged(g.ID)
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) checkEgressGateway(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	g, err := a.st.GetEgressGateway(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "egress gateway")
		return
	}
	if sup := a.gatewaySupervisor(); sup != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		h, err := sup.Check(ctx, g.ID)
		cancel()
		if errors.Is(err, gateways.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "egress gateway not found")
			return
		}
		if err != nil && r.Context().Err() == nil {
			// The result (or why there is none) is in the gateway's status.
			a.log.Info("egress gateway check", "gateway", g.Name, "err", err)
		}
		a.audit(r, c, "egress_gateway.check", g.Name, map[string]any{"id": g.ID, "status": h.Status})
	}
	if g, err = a.st.GetEgressGateway(r.Context(), g.ID); err != nil {
		a.storeError(w, err, "egress gateway")
		return
	}
	writeJSON(w, http.StatusOK, toEgressGatewayJSON(g))
}

func (a *API) restartEgressGateway(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	g, err := a.st.GetEgressGateway(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "egress gateway")
		return
	}
	if g.Kind != store.EgressGluetun {
		writeError(w, http.StatusBadRequest, "not_container", "only gluetun gateways have a container to restart")
		return
	}
	if !g.Enabled {
		writeError(w, http.StatusBadRequest, "disabled", "the gateway is disabled; enable it first")
		return
	}
	sup := a.gatewaySupervisor()
	if sup == nil {
		writeError(w, http.StatusServiceUnavailable, "egress_disabled", "egress control is not running on this manager")
		return
	}
	switch err := sup.Restart(r.Context(), g.ID); {
	case errors.Is(err, gateways.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "egress gateway not found")
		return
	case errors.Is(err, gateways.ErrNotContainer), errors.Is(err, gateways.ErrDisabled):
		writeError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	case err != nil:
		a.storeError(w, err, "egress gateway")
		return
	}
	a.audit(r, c, "egress_gateway.restart", g.Name, map[string]any{"id": g.ID})
	if g, err = a.st.GetEgressGateway(r.Context(), g.ID); err != nil {
		a.storeError(w, err, "egress gateway")
		return
	}
	writeJSON(w, http.StatusOK, toEgressGatewayJSON(g))
}
