package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/cluster"
	"webtopui/internal/hoststats"
	"webtopui/internal/pki"
	"webtopui/internal/rbac"
	"webtopui/internal/sessions"
	"webtopui/internal/store"
)

// registerCluster adds the scale-out endpoints (Phase 4): Docker hosts,
// join tokens, zones, replicas and the scheduler, session staging and
// roaming profile storage.
func (a *API) registerCluster(mux *http.ServeMux) {
	h := func(pattern string, fn http.HandlerFunc) { mux.HandleFunc(pattern, fn) }
	view := func(fn handler) http.HandlerFunc { return a.anyPerm(fn, rbac.HostsView, rbac.HostsManage) }
	manage := func(fn handler) http.HandlerFunc { return a.perm(rbac.HostsManage, fn) }

	h("GET /api/v1/admin/cluster", view(a.getCluster))
	h("PUT /api/v1/admin/cluster/scheduler", manage(a.putScheduler))
	h("GET /api/v1/admin/hosts", view(a.listHosts))
	h("GET /api/v1/admin/hosts/{id}", view(a.getHost))
	h("PATCH /api/v1/admin/hosts/{id}", manage(a.updateHost))
	h("DELETE /api/v1/admin/hosts/{id}", manage(a.deleteHost))
	h("POST /api/v1/admin/hosts/{id}/revoke", manage(a.revokeHost))
	h("GET /api/v1/admin/hosts/{id}/metrics", view(a.hostMetrics))
	h("GET /api/v1/admin/join-tokens", manage(a.listJoinTokens))
	h("POST /api/v1/admin/join-tokens", manage(a.createJoinToken))
	h("DELETE /api/v1/admin/join-tokens/{id}", manage(a.deleteJoinToken))
	h("GET /api/v1/admin/zones", a.anyPerm(a.listZones, rbac.HostsView, rbac.HostsManage, rbac.SettingsView, rbac.GroupsView))
	h("POST /api/v1/admin/zones", manage(a.createZone))
	h("PATCH /api/v1/admin/zones/{id}", manage(a.updateZone))
	h("DELETE /api/v1/admin/zones/{id}", manage(a.deleteZone))
	h("GET /api/v1/zones", a.user(a.listMyZones))

	h("GET /api/v1/admin/staging", a.anyPerm(a.listStaging, rbac.WorkspacesView, rbac.HostsView))
	h("POST /api/v1/admin/staging", a.perm(rbac.WorkspacesManage, a.createStaging))
	h("PATCH /api/v1/admin/staging/{id}", a.perm(rbac.WorkspacesManage, a.updateStaging))
	h("DELETE /api/v1/admin/staging/{id}", a.perm(rbac.WorkspacesManage, a.deleteStaging))

	h("GET /api/v1/admin/profile-storage", a.perm(rbac.SettingsView, a.getProfileStorage))
	h("PUT /api/v1/admin/profile-storage", a.perm(rbac.SettingsManage, a.putProfileStorage))
	h("POST /api/v1/admin/profile-storage/test", a.perm(rbac.SettingsManage, a.testProfileStorage))

	a.registerStorage(mux)
	a.registerAutoscale(mux)
}

// clusterOff answers endpoints that need the cluster (tests without one).
func (a *API) clusterOff(w http.ResponseWriter) bool {
	if a.cl == nil {
		writeError(w, http.StatusServiceUnavailable, "cluster_off", "the cluster is not available on this server")
		return true
	}
	return false
}

// ---- cluster and scheduler ----

func (a *API) getCluster(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if a.clusterOff(w) {
		return
	}
	reps, err := a.cl.Replicas(r.Context())
	if err != nil {
		a.storeError(w, err, "replicas")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"replica_id":     a.cl.ReplicaID(),
		"leader":         a.cl.IsLeader(),
		"replicas":       reps,
		"agent_address":  a.cl.AgentAddr(),
		"ca_fingerprint": a.cl.CAFingerprint(),
		"scheduler":      a.cl.Scheduler(),
	})
}

func (a *API) putScheduler(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if a.clusterOff(w) {
		return
	}
	var in cluster.SchedulerSettings
	if !decode(w, r, &in) {
		return
	}
	if in.Strategy != cluster.StrategySpread && in.Strategy != cluster.StrategyBinpack {
		writeFieldErrors(w, map[string]string{"strategy": "must be spread or binpack"})
		return
	}
	if err := a.cl.SetScheduler(r.Context(), in); err != nil {
		a.storeError(w, err, "scheduler")
		return
	}
	a.audit(r, c, "cluster.scheduler", in.Strategy, map[string]any{"strategy": in.Strategy,
		"ignore_image_cache": in.IgnoreImageCache})
	writeJSON(w, http.StatusOK, a.cl.Scheduler())
}

// ---- hosts ----

type hostJSON struct {
	*store.Host
	Status    hoststats.Status `json:"status"`
	Online    bool             `json:"online"`
	Connected bool             `json:"connected"`
	Sessions  int              `json:"sessions"`
	CPUCores  float64          `json:"cpu_cores_allocated"`
	MemoryMB  int64            `json:"memory_mb_allocated"`
}

func toHostJSON(h *cluster.Host, l *store.HostLoad) hostJSON {
	j := hostJSON{Host: h.Host, Status: h.Stats, Online: h.Online, Connected: h.Connected}
	if j.Status.GPUs == nil {
		j.Status.GPUs = []hoststats.GPU{}
	}
	if j.Status.Runtimes == nil {
		j.Status.Runtimes = []string{}
	}
	j.Status.Images = nil // long; GET /admin/hosts/{id} lists the workspace images
	if j.Labels == nil {
		j.Labels = map[string]string{}
	}
	if l != nil {
		j.Sessions, j.CPUCores, j.MemoryMB = l.Sessions, l.CPUCores, l.MemoryMB
	}
	return j
}

func (a *API) listHosts(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if a.clusterOff(w) {
		return
	}
	hs, err := a.cl.Hosts(r.Context())
	if err != nil {
		a.storeError(w, err, "hosts")
		return
	}
	loads, err := a.st.HostLoads(r.Context())
	if err != nil {
		a.storeError(w, err, "hosts")
		return
	}
	out := make([]hostJSON, 0, len(hs))
	for _, h := range hs {
		out = append(out, toHostJSON(h, loads[h.ID]))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) findHost(w http.ResponseWriter, r *http.Request) (*cluster.Host, bool) {
	if a.clusterOff(w) {
		return nil, false
	}
	hs, err := a.cl.Hosts(r.Context())
	if err != nil {
		a.storeError(w, err, "hosts")
		return nil, false
	}
	for _, h := range hs {
		if h.ID == r.PathValue("id") {
			return h, true
		}
	}
	writeError(w, http.StatusNotFound, "not_found", "host not found")
	return nil, false
}

func (a *API) getHost(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	h, ok := a.findHost(w, r)
	if !ok {
		return
	}
	loads, _ := a.st.HostLoads(r.Context())
	imgs, err := a.st.ListHostImages(r.Context(), h.ID)
	if err != nil {
		a.storeError(w, err, "host")
		return
	}
	sess, err := a.st.HostSessions(r.Context(), h.ID)
	if err != nil {
		a.storeError(w, err, "host")
		return
	}
	type hostSession struct {
		ID            string    `json:"id"`
		Username      string    `json:"username"`
		WorkspaceName string    `json:"workspace_name"`
		State         string    `json:"state"`
		CreatedAt     time.Time `json:"created_at"`
	}
	ss := make([]hostSession, 0, len(sess))
	for _, s := range sess {
		ss = append(ss, hostSession{ID: s.ID, Username: s.Username, WorkspaceName: s.WorkspaceName, State: s.State,
			CreatedAt: s.CreatedAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"host": toHostJSON(h, loads[h.ID]), "images": imgs, "sessions": ss})
}

var labelKeyRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9._/-]{0,62}[a-z0-9])?$`)

// checkLabels validates host labels (wildcard: "*" matches any value).
func checkLabels(m map[string]string, wildcard bool) string {
	if len(m) > 32 {
		return "at most 32 labels"
	}
	for k, v := range m {
		if !labelKeyRe.MatchString(k) {
			return fmt.Sprintf("label %q: keys are 1-64 lowercase letters, digits and . _ / -", k)
		}
		if len(v) > 128 || strings.ContainsAny(v, "\x00\n\r") || (!wildcard && v == "*") {
			return fmt.Sprintf("label %q: invalid value", k)
		}
	}
	return ""
}

func (a *API) updateHost(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if a.clusterOff(w) {
		return
	}
	var in struct {
		Name             *string            `json:"name"`
		ZoneID           *string            `json:"zone_id"`
		State            *string            `json:"state"`
		Labels           *map[string]string `json:"labels"`
		MaxSessions      *int               `json:"max_sessions"`
		CPUOvercommit    *float64           `json:"cpu_overcommit"`
		MemoryOvercommit *float64           `json:"memory_overcommit"`
		SessionsPerGPU   *int               `json:"sessions_per_gpu"`
	}
	if !decode(w, r, &in) {
		return
	}
	f := map[string]string{}
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		in.Name = &n
		if n == "" || len(n) > 64 {
			f["name"] = "1-64 characters"
		}
	}
	if in.State != nil && *in.State != store.HostActive && *in.State != store.HostDraining && *in.State != store.HostDisabled {
		f["state"] = "must be active, draining or disabled"
	}
	if in.Labels != nil {
		if msg := checkLabels(*in.Labels, false); msg != "" {
			f["labels"] = msg
		}
	}
	if in.MaxSessions != nil && (*in.MaxSessions < 0 || *in.MaxSessions > 10000) {
		f["max_sessions"] = "0-10000 (0 = no limit)"
	}
	for k, v := range map[string]*float64{"cpu_overcommit": in.CPUOvercommit, "memory_overcommit": in.MemoryOvercommit} {
		if v != nil && (*v < 0 || *v > 100) {
			f[k] = "0-100 (0 = no limit)"
		}
	}
	if in.SessionsPerGPU != nil && (*in.SessionsPerGPU < 0 || *in.SessionsPerGPU > 1000) {
		f["sessions_per_gpu"] = "0-1000 (0 = no limit)"
	}
	if in.ZoneID != nil {
		if _, err := a.st.GetZone(r.Context(), *in.ZoneID); err != nil {
			f["zone_id"] = "unknown zone"
		}
	}
	if len(f) > 0 {
		writeFieldErrors(w, f)
		return
	}
	h, err := a.st.UpdateHost(r.Context(), r.PathValue("id"), store.HostPatch{Name: in.Name, ZoneID: in.ZoneID,
		State: in.State, Labels: in.Labels, MaxSessions: in.MaxSessions, CPUOvercommit: in.CPUOvercommit,
		MemoryOvercommit: in.MemoryOvercommit, SessionsPerGPU: in.SessionsPerGPU})
	if err != nil {
		a.storeError(w, err, "host")
		return
	}
	a.cl.HostsChanged()
	data := map[string]any{"id": h.ID}
	if in.State != nil {
		data["state"] = *in.State
	}
	if in.ZoneID != nil {
		data["zone_id"] = *in.ZoneID
	}
	a.audit(r, c, "host.update", h.Name, data)
	if in.State != nil && *in.State != store.HostActive {
		a.mgr.RefreshStaging() // staged sessions leave draining and disabled hosts
	}
	hh, ok := a.findHost(w, r)
	if !ok {
		return
	}
	loads, _ := a.st.HostLoads(r.Context())
	writeJSON(w, http.StatusOK, toHostJSON(hh, loads[hh.ID]))
}

func (a *API) revokeHost(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if a.clusterOff(w) {
		return
	}
	h, err := a.st.GetHost(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "host")
		return
	}
	if h.Kind != "agent" {
		writeError(w, http.StatusBadRequest, "local_host", "the local Docker host has no agent certificate")
		return
	}
	if err := a.cl.RevokeHost(r.Context(), h.ID); err != nil {
		a.storeError(w, err, "host")
		return
	}
	a.audit(r, c, "host.revoke", h.Name, map[string]any{"id": h.ID})
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) deleteHost(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if a.clusterOff(w) {
		return
	}
	h, err := a.st.GetHost(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "host")
		return
	}
	if h.Kind != "agent" && (cluster.Online(h) || a.cl.Connected(h.ID)) {
		// Once no replica serves it (WEBTOPUI_LOCAL_DOCKER=false everywhere),
		// it is offline and can go like any other host.
		writeError(w, http.StatusBadRequest, "local_host", "the local Docker host is in use; turn it off with WEBTOPUI_LOCAL_DOCKER=false on every replica, then delete it")
		return
	}
	if !h.Revoked && a.cl.Connected(h.ID) {
		writeError(w, http.StatusConflict, "host_connected", "revoke the host (or stop its agent) before deleting it")
		return
	}
	err = a.st.DeleteHost(r.Context(), h.ID)
	if errors.Is(err, store.ErrHostInUse) {
		writeError(w, http.StatusConflict, "host_in_use", "the host still has sessions; end them first")
		return
	}
	if err != nil {
		a.storeError(w, err, "host")
		return
	}
	a.cl.HostsChanged()
	a.audit(r, c, "host.delete", h.Name, map[string]any{"id": h.ID})
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) hostMetrics(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	hours := 24
	if v := r.URL.Query().Get("hours"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 168 {
			writeFieldErrors(w, map[string]string{"hours": "1-168"})
			return
		}
		hours = n
	}
	ms, err := a.st.HostMetrics(r.Context(), r.PathValue("id"), time.Now().Add(-time.Duration(hours)*time.Hour))
	if err != nil {
		a.storeError(w, err, "metrics")
		return
	}
	if ms == nil {
		ms = []store.HostMetric{}
	}
	writeJSON(w, http.StatusOK, ms)
}

// ---- join tokens ----

func (a *API) listJoinTokens(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ts, err := a.st.ListJoinTokens(r.Context())
	if err != nil {
		a.storeError(w, err, "join tokens")
		return
	}
	writeJSON(w, http.StatusOK, ts)
}

func (a *API) createJoinToken(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if a.clusterOff(w) {
		return
	}
	var in struct {
		Description    string            `json:"description"`
		ZoneID         string            `json:"zone_id"`
		Labels         map[string]string `json:"labels"`
		Uses           *int              `json:"uses"`
		ExpiresInHours int               `json:"expires_in_hours"`
	}
	if !decode(w, r, &in) {
		return
	}
	f := map[string]string{}
	in.Description = strings.TrimSpace(in.Description)
	if len(in.Description) > 200 {
		f["description"] = "at most 200 characters"
	}
	if in.ZoneID == "" {
		z, err := a.st.DefaultZone(r.Context())
		if err != nil {
			a.storeError(w, err, "zone")
			return
		}
		in.ZoneID = z.ID
	} else if _, err := a.st.GetZone(r.Context(), in.ZoneID); err != nil {
		f["zone_id"] = "unknown zone"
	}
	if in.Labels == nil {
		in.Labels = map[string]string{}
	}
	if msg := checkLabels(in.Labels, false); msg != "" {
		f["labels"] = msg
	}
	if in.Uses != nil && (*in.Uses < 1 || *in.Uses > 1000) {
		f["uses"] = "1-1000 (omit for any number)"
	}
	if in.ExpiresInHours == 0 {
		in.ExpiresInHours = 24
	}
	if in.ExpiresInHours < 1 || in.ExpiresInHours > 24*365 {
		f["expires_in_hours"] = "1-8760"
	}
	if len(f) > 0 {
		writeFieldErrors(w, f)
		return
	}
	id, secret := strings.ToLower(auth.RandomID(8)), auth.RandomToken(24)
	creator := c.actor().Name
	t := &store.JoinToken{ID: id, SecretHash: pki.HashSecret(secret), Description: in.Description, ZoneID: in.ZoneID,
		Labels: in.Labels, UsesLeft: in.Uses, ExpiresAt: time.Now().Add(time.Duration(in.ExpiresInHours) * time.Hour),
		CreatedBy: creator}
	if err := a.st.CreateJoinToken(r.Context(), t); err != nil {
		a.storeError(w, err, "join token")
		return
	}
	a.audit(r, c, "host.join_token.create", id, map[string]any{"zone_id": in.ZoneID, "expires_at": t.ExpiresAt})
	tok := pki.JoinToken{ID: id, Secret: secret, CAFingerprint: a.cl.CAFingerprint()}.String()
	mgrAddr := a.cl.AgentAddr()
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":         id,
		"token":      tok,
		"manager":    mgrAddr,
		"expires_at": t.ExpiresAt,
		"command": "docker run -d --name webtopui-agent --restart unless-stopped \\\n" +
			"  -v /var/run/docker.sock:/var/run/docker.sock -v webtopui-agent:/data \\\n" +
			"  -e WEBTOPUI_AGENT_MANAGER=" + mgrAddr + " \\\n" +
			"  -e WEBTOPUI_AGENT_JOIN_TOKEN=" + tok + " \\\n" +
			"  -e WEBTOPUI_AGENT_NAME=\"$(hostname)\" \\\n" +
			"  " + a.agentImage() + " agent",
	})
}

// agentImage is the image agents run.
func (a *API) agentImage() string {
	if a.cfg.Cluster.AgentImage != "" {
		return a.cfg.Cluster.AgentImage
	}
	return cluster.AgentImage
}

func (a *API) deleteJoinToken(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if err := a.st.DeleteJoinToken(r.Context(), r.PathValue("id")); err != nil {
		a.storeError(w, err, "join token")
		return
	}
	a.audit(r, c, "host.join_token.delete", r.PathValue("id"), nil)
	w.WriteHeader(http.StatusNoContent)
}

// ---- zones ----

type zoneInput struct {
	Name          *string   `json:"name"`
	Description   *string   `json:"description"`
	PublicURL     *string   `json:"public_url"`
	SessionDomain *string   `json:"session_domain"`
	ImagePrepull  *string   `json:"image_prepull"`
	IsDefault     *bool     `json:"is_default"`
	WorkspaceIDs  *[]string `json:"workspace_ids"`
}

var domainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func (in zoneInput) apply(z *store.Zone) map[string]string {
	f := map[string]string{}
	if in.Name != nil {
		z.Name = strings.TrimSpace(*in.Name)
	}
	if z.Name == "" || len(z.Name) > 64 {
		f["name"] = "1-64 characters"
	}
	if in.Description != nil {
		z.Description = strings.TrimSpace(*in.Description)
		if len(z.Description) > 500 {
			f["description"] = "at most 500 characters"
		}
	}
	if in.PublicURL != nil {
		z.PublicURL = strings.TrimRight(strings.TrimSpace(*in.PublicURL), "/")
		if z.PublicURL != "" {
			u, err := url.Parse(z.PublicURL)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || (u.Path != "" && u.Path != "/") {
				f["public_url"] = "must be an origin like https://eu.webtop.example.com"
			}
		}
	}
	if in.SessionDomain != nil {
		z.SessionDomain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(*in.SessionDomain), "."))
		if z.SessionDomain != "" && (!domainRe.MatchString(z.SessionDomain) || len(z.SessionDomain) > 200) {
			f["session_domain"] = "must be a domain name like eu.webtop.example.com"
		}
	}
	if in.ImagePrepull != nil {
		z.ImagePrepull = *in.ImagePrepull
	}
	if z.ImagePrepull == "" {
		z.ImagePrepull = "all"
	}
	if z.ImagePrepull != "all" && z.ImagePrepull != "selected" && z.ImagePrepull != "none" {
		f["image_prepull"] = "must be all, selected or none"
	}
	if in.IsDefault != nil {
		if !*in.IsDefault && z.IsDefault {
			f["is_default"] = "make another zone the default instead"
		}
		z.IsDefault = *in.IsDefault || z.IsDefault
	}
	if in.WorkspaceIDs != nil {
		z.WorkspaceIDs = *in.WorkspaceIDs
	}
	if z.WorkspaceIDs == nil {
		z.WorkspaceIDs = []string{}
	}
	return f
}

func (a *API) listZones(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	zs, err := a.st.ListZones(r.Context())
	if err != nil {
		a.storeError(w, err, "zones")
		return
	}
	writeJSON(w, http.StatusOK, zs)
}

// listMyZones lists the zones a user may pick at launch.
func (a *API) listMyZones(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	zs, err := a.st.ListZones(r.Context())
	if err != nil {
		a.storeError(w, err, "zones")
		return
	}
	type zoneChoice struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		IsDefault   bool   `json:"is_default"`
	}
	out := make([]zoneChoice, 0, len(zs))
	for _, z := range zs {
		out = append(out, zoneChoice{ID: z.ID, Name: z.Name, Description: z.Description, IsDefault: z.IsDefault})
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) saveZone(w http.ResponseWriter, r *http.Request, c *reqCtx, z *store.Zone, in zoneInput, action string) {
	if f := in.apply(z); len(f) > 0 {
		writeFieldErrors(w, f)
		return
	}
	saved, err := a.st.SaveZone(r.Context(), z)
	if err != nil {
		a.storeError(w, err, "zone")
		return
	}
	a.mgr.ZonesChanged()
	if a.cl != nil {
		a.cl.HostsChanged()
		a.cl.PrepullNow()
	}
	a.audit(r, c, action, saved.Name, map[string]any{"id": saved.ID, "public_url": saved.PublicURL,
		"session_domain": saved.SessionDomain, "image_prepull": saved.ImagePrepull})
	code := http.StatusOK
	if action == "zone.create" {
		code = http.StatusCreated
	}
	writeJSON(w, code, saved)
}

func (a *API) createZone(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in zoneInput
	if !decode(w, r, &in) {
		return
	}
	a.saveZone(w, r, c, &store.Zone{}, in, "zone.create")
}

func (a *API) updateZone(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	z, err := a.st.GetZone(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "zone")
		return
	}
	var in zoneInput
	if !decode(w, r, &in) {
		return
	}
	a.saveZone(w, r, c, z, in, "zone.update")
}

func (a *API) deleteZone(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	z, err := a.st.GetZone(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "zone")
		return
	}
	if z.IsDefault {
		writeError(w, http.StatusConflict, "default_zone", "the default zone cannot be deleted")
		return
	}
	err = a.st.DeleteZone(r.Context(), z.ID)
	if errors.Is(err, store.ErrZoneInUse) {
		writeError(w, http.StatusConflict, "zone_in_use", "hosts, autoscaling or policies still use this zone")
		return
	}
	if err != nil {
		a.storeError(w, err, "zone")
		return
	}
	a.mgr.ZonesChanged()
	a.audit(r, c, "zone.delete", z.Name, map[string]any{"id": z.ID})
	w.WriteHeader(http.StatusNoContent)
}

// ---- staging ----

type stagingInput struct {
	WorkspaceID   *string          `json:"workspace_id"`
	ZoneID        nullable[string] `json:"zone_id"`
	Sessions      *int             `json:"sessions"`
	MaxAgeSeconds *int             `json:"max_age_seconds"`
	Language      *string          `json:"language"`
	Timezone      *string          `json:"timezone"`
	Enabled       *bool            `json:"enabled"`
}

func (a *API) applyStaging(ctx context.Context, in stagingInput, s *store.StagingConfig) map[string]string {
	f := map[string]string{}
	if s.ID == "" {
		if in.WorkspaceID == nil {
			f["workspace_id"] = "required"
		} else {
			s.WorkspaceID = *in.WorkspaceID
		}
	} else if in.WorkspaceID != nil && *in.WorkspaceID != s.WorkspaceID {
		f["workspace_id"] = "cannot be changed"
	}
	if s.WorkspaceID != "" {
		if ws, err := a.st.GetWorkspace(ctx, s.WorkspaceID); err != nil || ws.Kind == "link" {
			f["workspace_id"] = "unknown workspace"
		}
	}
	if in.ZoneID.Set {
		s.ZoneID = in.ZoneID.V
		if s.ZoneID != nil {
			if _, err := a.st.GetZone(ctx, *s.ZoneID); err != nil {
				f["zone_id"] = "unknown zone"
			}
		}
	}
	if in.Sessions != nil {
		s.Sessions = *in.Sessions
	}
	if s.Sessions < 0 || s.Sessions > 500 {
		f["sessions"] = "0-500"
	}
	if in.MaxAgeSeconds != nil {
		s.MaxAgeSeconds = *in.MaxAgeSeconds
	}
	if s.MaxAgeSeconds < 0 || (s.MaxAgeSeconds > 0 && s.MaxAgeSeconds < 300) {
		f["max_age_seconds"] = "0 (keep) or at least 300"
	}
	if in.Language != nil {
		s.Language = strings.TrimSpace(*in.Language)
		if s.Language != "" && sessions.NormalizeLocale(s.Language) == "" {
			f["language"] = "a language like en-US"
		}
	}
	if in.Timezone != nil {
		s.Timezone = strings.TrimSpace(*in.Timezone)
		if s.Timezone != "" && sessions.NormalizeTimezone(s.Timezone) == "" {
			f["timezone"] = "a time zone like Europe/Paris"
		}
	}
	if in.Enabled != nil {
		s.Enabled = *in.Enabled
	}
	return f
}

func (a *API) listStaging(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	out, err := a.mgr.StagingStatuses(r.Context())
	if err != nil {
		a.storeError(w, err, "staging")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) saveStaging(w http.ResponseWriter, r *http.Request, c *reqCtx, s *store.StagingConfig, in stagingInput, action string) {
	if f := a.applyStaging(r.Context(), in, s); len(f) > 0 {
		writeFieldErrors(w, f)
		return
	}
	saved, err := a.st.SaveStagingConfig(r.Context(), s)
	if err != nil {
		a.storeError(w, err, "staging config")
		return
	}
	a.mgr.RefreshStaging()
	a.audit(r, c, action, saved.WorkspaceName, map[string]any{"id": saved.ID, "sessions": saved.Sessions,
		"zone_id": saved.ZoneID, "enabled": saved.Enabled})
	code := http.StatusOK
	if action == "staging.create" {
		code = http.StatusCreated
	}
	writeJSON(w, code, sessions.StagingStatus{StagingConfig: saved})
}

func (a *API) createStaging(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in stagingInput
	if !decode(w, r, &in) {
		return
	}
	a.saveStaging(w, r, c, &store.StagingConfig{Enabled: true}, in, "staging.create")
}

func (a *API) updateStaging(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	s, err := a.st.GetStagingConfig(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "staging config")
		return
	}
	var in stagingInput
	if !decode(w, r, &in) {
		return
	}
	a.saveStaging(w, r, c, s, in, "staging.update")
}

func (a *API) deleteStaging(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	s, err := a.st.GetStagingConfig(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "staging config")
		return
	}
	if err := a.st.DeleteStagingConfig(r.Context(), s.ID); err != nil {
		a.storeError(w, err, "staging config")
		return
	}
	a.mgr.RefreshStaging()
	a.audit(r, c, "staging.delete", s.WorkspaceName, map[string]any{"id": s.ID})
	w.WriteHeader(http.StatusNoContent)
}

// ---- roaming profile storage ----

type profileStorageJSON struct {
	Endpoint    string   `json:"endpoint"`
	Region      string   `json:"region"`
	Bucket      string   `json:"bucket"`
	AccessKeyID string   `json:"access_key_id"`
	SecretSet   bool     `json:"secret_set"`
	PathStyle   bool     `json:"path_style"`
	Prefix      string   `json:"prefix"`
	MaxSizeMB   int      `json:"max_size_mb"`
	Exclude     []string `json:"exclude"`
}

func toProfileStorageJSON(v sessions.ProfileStorage) profileStorageJSON {
	return profileStorageJSON{Endpoint: v.Endpoint, Region: v.Region, Bucket: v.Bucket, AccessKeyID: v.AccessKeyID,
		SecretSet: len(v.SecretEnc) > 0, PathStyle: v.PathStyle, Prefix: v.Prefix, MaxSizeMB: v.MaxSizeMB,
		Exclude: v.Exclude}
}

type profileStorageInput struct {
	Endpoint    string           `json:"endpoint"`
	Region      string           `json:"region"`
	Bucket      string           `json:"bucket"`
	AccessKeyID string           `json:"access_key_id"`
	Secret      nullable[string] `json:"secret_access_key"`
	PathStyle   bool             `json:"path_style"`
	Prefix      string           `json:"prefix"`
	MaxSizeMB   int              `json:"max_size_mb"`
	Exclude     []string         `json:"exclude"`
}

func (in profileStorageInput) settings() (sessions.ProfileStorage, *string, map[string]string) {
	f := map[string]string{}
	v := sessions.ProfileStorage{Endpoint: strings.TrimSpace(in.Endpoint), Region: strings.TrimSpace(in.Region),
		Bucket: strings.TrimSpace(in.Bucket), AccessKeyID: strings.TrimSpace(in.AccessKeyID), PathStyle: in.PathStyle,
		Prefix: strings.Trim(strings.TrimSpace(in.Prefix), "/"), MaxSizeMB: in.MaxSizeMB, Exclude: in.Exclude}
	if v.Bucket != "" {
		if u, err := url.Parse(v.Endpoint); v.Endpoint != "" && (err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "") {
			f["endpoint"] = "must be an http(s) URL (empty = AWS)"
		}
		if v.Region == "" {
			v.Region = "us-east-1"
		}
	}
	if v.MaxSizeMB < 0 || v.MaxSizeMB > 100<<10 {
		f["max_size_mb"] = "0-102400 (0 = 2048)"
	}
	if len(v.Exclude) > 64 {
		f["exclude"] = "at most 64 paths"
	}
	for _, x := range v.Exclude {
		if x == "" || strings.Contains(x, "..") || len(x) > 256 {
			f["exclude"] = "paths relative to /config, without .."
		}
	}
	var secret *string
	if in.Secret.Set {
		s := ""
		if in.Secret.V != nil {
			s = *in.Secret.V
		}
		secret = &s
	}
	return v, secret, f
}

func (a *API) getProfileStorage(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	v, err := a.mgr.ProfileStorageSettings(r.Context())
	if err != nil {
		a.storeError(w, err, "profile storage")
		return
	}
	writeJSON(w, http.StatusOK, toProfileStorageJSON(v))
}

func (a *API) putProfileStorage(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in profileStorageInput
	if !decode(w, r, &in) {
		return
	}
	v, secret, f := in.settings()
	if len(f) > 0 {
		writeFieldErrors(w, f)
		return
	}
	if err := a.mgr.SaveProfileStorage(r.Context(), v, secret); err != nil {
		a.storeError(w, err, "profile storage")
		return
	}
	a.audit(r, c, "profile_storage.update", v.Bucket, map[string]any{"endpoint": v.Endpoint, "bucket": v.Bucket,
		"prefix": v.Prefix})
	a.getProfileStorage(w, r, c)
}

func (a *API) testProfileStorage(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in profileStorageInput
	if !decode(w, r, &in) {
		return
	}
	v, secret, f := in.settings()
	if len(f) > 0 {
		writeFieldErrors(w, f)
		return
	}
	if secret == nil {
		cur, err := a.mgr.ProfileStorageSettings(r.Context())
		if err != nil {
			a.storeError(w, err, "profile storage")
			return
		}
		v.SecretEnc = cur.SecretEnc
	}
	start := time.Now()
	cli, err := a.mgr.ProfileClient(v, secret)
	if err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		err = cli.Test(ctx)
		cancel()
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "The bucket accepted a test object.",
		"latency_ms": time.Since(start).Milliseconds()})
}

// sortedKeys returns m's keys in order.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
