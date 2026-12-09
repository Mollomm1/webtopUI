package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/cluster"
	"webtopui/internal/policy"
	"webtopui/internal/store"
)

// Session staging (ADR 0026): pools of pre-warmed sessions per workspace
// (and zone) that a launch takes over instead of building a container.
//
// A staged session is built like any other, without a user. A launch may
// take one only when it would build the same container (Kasm's staging
// compatibility rules): same workspace, image, policy environment, network,
// launch form answers, egress, sudo, language and time zone, and nothing
// user-specific: no persistent profile, volume or storage mappings,
// watermark or recording. The staging fingerprint captures the container
// side; the per-user conditions are checked at the claim.

const (
	stagingEvery = 15 * time.Second
	// stagingBatch bounds new staged sessions per config and pass.
	stagingBatch = 3
	// stagingStuck drops staged sessions whose build never finished.
	stagingStuck = 20 * time.Minute
)

type stagingState struct {
	mu sync.Mutex
}

// stageFingerprint is what a staged container was built for.
func stageFingerprint(ws *store.Workspace, r policy.Resolved, filterID, gatewayID string, network *string,
	values map[string]string, language, timezone string) string {
	h := sha256.New()
	w := func(k, v string) { h.Write([]byte(k + "=" + v + "\n")) }
	w("workspace", ws.ID)
	w("digest", deref(ws.ImageDigest))
	w("updated", strconv.FormatInt(ws.UpdatedAt.UnixNano(), 10))
	w("policy_env", policyHash(policy.Env(r)))
	w("internet", strconv.FormatBool(r.Bool(policy.InternetAccess)))
	w("filter", filterID)
	w("gateway", gatewayID)
	w("no_new_privs", strconv.FormatBool(!r.Bool(policy.Sudo) || r.Bool(policy.HardenDesktop)))
	w("network", deref(network))
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		w("value."+k, values[k])
	}
	w("language", language)
	w("timezone", timezone)
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// stagedEgress is the filter and gateway of a policy without a user choice.
func stagedEgress(r policy.Resolved) (filterID, gatewayID string) {
	if !r.Bool(policy.InternetAccess) {
		return "", ""
	}
	return r.String(policy.WebFilter), r.String(policy.EgressGateway)
}

// stageable reports why sessions of a workspace cannot be staged ("" = they can).
func stageable(ws *store.Workspace, r policy.Resolved) (network *string, values map[string]string, reason string) {
	switch {
	case ws.Kind == "link":
		return nil, nil, "link workspaces have no sessions"
	case ws.ImageStatus != "ready" || ws.ImageDigest == nil:
		return nil, nil, "the workspace image is not installed"
	case !ws.Enabled:
		return nil, nil, "the workspace is disabled"
	case ws.ProfileMode == store.ProfileEnforced:
		return nil, nil, "the workspace enforces persistent profiles"
	case r.Bool(policy.Recording):
		return nil, nil, "sessions are recorded"
	case r.Bool(policy.Watermark):
		return nil, nil, "sessions carry a watermark"
	}
	if ws.NetworkChoice == "user" && len(ws.Networks) > 0 {
		if len(ws.Networks) > 1 {
			return nil, nil, "users choose a network"
		}
		n := ws.Networks[0]
		network = &n
	}
	values, errs := LaunchFormValues(ws.LaunchForm, nil)
	if len(errs) > 0 {
		return nil, nil, "the launch form has required fields without defaults"
	}
	return network, values, ""
}

// claimStaged hands a compatible staged session to a launch (nil when none).
func (m *Manager) claimStaged(ctx context.Context, req LaunchRequest, ws *store.Workspace, r policy.Resolved,
	network *string, values map[string]string, usagePool string) (*store.Session, error) {
	if r.Bool(policy.Recording) || r.Bool(policy.Watermark) {
		return nil, nil
	}
	var filterID, gatewayID string
	if r.Bool(policy.InternetAccess) {
		filterID, gatewayID = r.String(policy.WebFilter), r.String(policy.EgressGateway)
		if req.EgressGatewayID != "" {
			gatewayID = req.EgressGatewayID
		}
	}
	if maps, err := m.st.MappingsFor(ctx, req.User.ID, ws.ID); err != nil || len(maps) > 0 {
		return nil, err
	}
	if r.Bool(policy.StorageMappings) {
		if sm, err := m.st.StorageMappingsFor(ctx, req.User.ID, ws.ID); err != nil || len(sm) > 0 {
			return nil, err
		}
	}
	lang, tz := NormalizeLocale(req.Language), NormalizeTimezone(req.Timezone)
	fps := []string{stageFingerprint(ws, r, filterID, gatewayID, network, values, lang, tz)}
	if lang != "" || tz != "" {
		// Pools staged without a language and time zone serve everyone.
		fps = append(fps, stageFingerprint(ws, r, filterID, gatewayID, network, values, "", ""))
	}
	zones := m.zonePreference(r, req.ZoneID)
	strict := r.Bool(policy.ZoneRestrict) && r.String(policy.Zone) != ""
	tries := [][]string{zones}
	if len(zones) > 0 && !strict {
		tries = append(tries, nil)
	}
	start := time.Now()
	claim := &store.Session{UserID: req.User.ID, LaunchIP: req.ClientIP, LaunchValues: values, UsagePool: usagePool,
		OwnerReplica: m.replicaID(), ResolvedPolicy: r.Values, KeepaliveSeconds: r.Int(policy.KeepaliveExpiration),
		TimeLimitSeconds: r.Int(policy.SessionTimeLimit)}
	var s *store.Session
	var err error
	for _, fp := range fps {
		for _, zs := range tries {
			s, err = m.st.ClaimStaged(ctx, ws.ID, fp, zs, claim, r.Int(policy.MaxSessionsPerUser))
			if err == nil || !errors.Is(err, store.ErrNotFound) {
				break
			}
		}
		if err == nil || !errors.Is(err, store.ErrNotFound) {
			break
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, derr := m.sdriver(s); derr != nil {
		// Its host went away between the heartbeat and now: build a new one.
		m.log.Warn("staged session's host is unreachable", "session", s.ID, "host", s.HostID, "err", derr)
		_, _ = m.Terminate(ctx, s.ID, "host_unreachable", System)
		return nil, nil
	}
	m.invalidate(s.ID)
	m.event(s.ID, "created", req.Actor, map[string]any{"workspace": ws.Name, "ip": req.ClientIP,
		"persistent_profile": false, "host": s.HostID, "staged": true})
	m.registerEgress(s)

	lctx, cancel := context.WithTimeout(m.ctx, launchTimeout)
	m.mu.Lock()
	m.launches[s.ID] = cancel
	m.mu.Unlock()
	user, sess := req.User, s
	m.goBackground(func() {
		defer func() {
			cancel()
			m.mu.Lock()
			delete(m.launches, sess.ID)
			m.mu.Unlock()
		}()
		m.runLaunchHooks(lctx, sess, ws, user)
		if ok, err := m.st.MarkReady(lctx, sess.ID); err != nil || !ok {
			return
		}
		took := time.Since(start).Round(time.Millisecond)
		m.event(sess.ID, "ready", System, map[string]any{"took_ms": took.Milliseconds(), "staged": true})
		m.log.Info("staged session handed over", "session", sess.ID, "user", user.Username, "took", took)
	})
	return s, nil
}

// dropStaged ends a staged (or staging) session.
func (m *Manager) dropStaged(ctx context.Context, s *store.Session, reason string) {
	_ = m.st.SetEndReason(ctx, s.ID, "staging_"+reason)
	changed, err := m.st.SetState(ctx, s.ID, store.StateTerminating, nil, store.StateStaging, store.StateStaged)
	if err != nil || !changed {
		return
	}
	m.mu.Lock()
	if cancel, ok := m.launches[s.ID]; ok {
		cancel()
	}
	m.mu.Unlock()
	m.goBackground(func() { m.cleanup(s.ID) })
}

// maintainStaging keeps every staging pool at its size (leader only).
func (m *Manager) maintainStaging(ctx context.Context) {
	cfgs, err := m.st.ListStagingConfigs(ctx)
	if err != nil {
		return
	}
	staged, err := m.st.StagedSessions(ctx)
	if err != nil {
		return
	}
	if len(cfgs) == 0 && len(staged) == 0 {
		return
	}
	hostState := map[string]string{}
	if m.cl != nil {
		if hs, err := m.cl.Hosts(ctx); err == nil {
			for _, h := range hs {
				st := h.State
				if !h.Connected {
					st = "offline"
				}
				hostState[h.ID] = st
			}
		}
	}
	sys, err := m.st.GetSystemSettings(ctx)
	if err != nil {
		return
	}
	type pool struct {
		cfg *store.StagingConfig
		ws  *store.Workspace
		r   policy.Resolved
		fp  string
		why string
		net *string
		val map[string]string
		ss  []*store.Session
	}
	pools := map[string]*pool{}
	for _, c := range cfgs {
		p := &pool{cfg: c}
		pools[c.ID] = p
		ws, err := m.st.GetWorkspace(ctx, c.WorkspaceID)
		if err != nil {
			p.why = "workspace not found"
			continue
		}
		p.ws = ws
		p.r = policy.ResolveLaunch(sys, nil, ws.Settings, nil)
		if p.net, p.val, p.why = stageable(ws, p.r); p.why != "" {
			continue
		}
		f, g := stagedEgress(p.r)
		if (f != "" || g != "") && m.egress == nil {
			p.why = "web filtering is not available on this server"
			continue
		}
		p.fp = stageFingerprint(ws, p.r, f, g, p.net, p.val, NormalizeLocale(c.Language), NormalizeTimezone(c.Timezone))
	}
	for _, s := range staged {
		var p *pool
		if s.StagingConfigID != nil {
			p = pools[*s.StagingConfigID]
		}
		reason := ""
		switch {
		case p == nil:
			reason = "config_deleted"
		case !p.cfg.Enabled || p.why != "":
			reason = "disabled"
		case hostState[s.HostID] == store.HostDisabled || hostState[s.HostID] == store.HostDraining:
			reason = "host_" + hostState[s.HostID]
		case s.State == store.StateStaged && s.StagingFingerprint != p.fp:
			reason = "outdated"
		case s.State == store.StateStaged && p.cfg.MaxAgeSeconds > 0 && s.StagedAt != nil &&
			time.Since(*s.StagedAt) > time.Duration(p.cfg.MaxAgeSeconds)*time.Second:
			reason = "expired"
		case s.State == store.StateStaging && time.Since(s.CreatedAt) > stagingStuck:
			reason = "stuck"
		}
		if reason != "" {
			m.log.Info("dropping staged session", "session", s.ID, "reason", reason)
			m.dropStaged(ctx, s, reason)
			continue
		}
		p.ss = append(p.ss, s)
	}
	for _, p := range pools {
		c := p.cfg
		if !c.Enabled {
			continue
		}
		if p.why != "" {
			if c.LastError != p.why {
				_ = m.st.SetStagingError(ctx, c.ID, p.why)
			}
			continue
		}
		if extra := len(p.ss) - c.Sessions; extra > 0 {
			// Newest first: the oldest staged sessions are the warmest.
			sort.Slice(p.ss, func(i, j int) bool { return p.ss[i].CreatedAt.After(p.ss[j].CreatedAt) })
			for _, s := range p.ss[:extra] {
				m.dropStaged(ctx, s, "pool_shrunk")
			}
			continue
		}
		need := c.Sessions - len(p.ss)
		if need > stagingBatch {
			need = stagingBatch
		}
		for i := 0; i < need; i++ {
			if err := m.stage(ctx, c, p.ws, p.r, p.fp, p.net, p.val); err != nil {
				msg := err.Error()
				if c.LastError != msg {
					_ = m.st.SetStagingError(ctx, c.ID, msg)
				}
				break
			}
		}
	}
}

// stage creates one staged session of a pool.
func (m *Manager) stage(ctx context.Context, c *store.StagingConfig, ws *store.Workspace, r policy.Resolved, fp string,
	network *string, values map[string]string) error {
	hostID := store.LocalHostID
	var zoneID *string
	if m.cl != nil {
		req := cluster.PlaceRequest{WorkspaceID: ws.ID, Digest: deref(ws.ImageDigest), CPUCores: ws.CPUCores,
			MemoryMB: ws.MemoryMB, GPU: ws.GPU, Runtime: ws.Runtime, HostLabels: ws.HostLabels}
		if c.ZoneID != nil {
			req.Zones, req.StrictZone = []string{*c.ZoneID}, true
		} else {
			req.Zones = m.zonePreference(r, "")
		}
		h, err := m.cl.Place(ctx, req)
		if err != nil {
			return err
		}
		hostID = h.ID
		z := h.ZoneID
		zoneID = &z
	} else if m.rt == nil {
		return ErrNoDocker
	}
	filterID, gatewayID := stagedEgress(r)
	id := auth.RandomID(16)
	secret := auth.RandomToken(24)
	master, owner := auth.RandomToken(32), auth.RandomToken(32)
	wsID, cfgID := ws.ID, c.ID
	sess := &store.Session{
		ID:                 id,
		WorkspaceID:        &wsID,
		WorkspaceName:      ws.Name,
		ThumbnailURL:       ws.ThumbnailURL,
		State:              store.StateStaging,
		Image:              ws.Image + "@" + *ws.ImageDigest,
		AuthUser:           SessionUser,
		AuthSecretEnc:      m.keys.Seal([]byte(secret), []byte(id)),
		ResolvedPolicy:     r.Values,
		Language:           NormalizeLocale(c.Language),
		Timezone:           NormalizeTimezone(c.Timezone),
		KeepaliveSeconds:   r.Int(policy.KeepaliveExpiration),
		TimeLimitSeconds:   r.Int(policy.SessionTimeLimit),
		MasterTokenEnc:     m.keys.Seal([]byte(master), []byte("master:"+id)),
		OwnerTokenEnc:      m.keys.Seal([]byte(owner), []byte("owner:"+id)),
		Network:            network,
		LaunchValues:       values,
		Banner:             ws.Banner,
		Runtime:            ws.Runtime,
		HostID:             hostID,
		ZoneID:             zoneID,
		OwnerReplica:       m.replicaID(),
		StagingConfigID:    &cfgID,
		StagingFingerprint: fp,
	}
	if filterID != "" {
		sess.WebFilterID = &filterID
	}
	if gatewayID != "" {
		sess.EgressGatewayID = &gatewayID
	}
	if err := m.st.CreateStagedSession(ctx, sess); err != nil {
		return fmt.Errorf("create staged session: %w", err)
	}
	m.event(id, "staging", System, map[string]any{"workspace": ws.Name, "host": hostID})
	m.startBuild(sess, ws, nil, r, secret, master)
	return nil
}

// StagingStatus is a staging config with its pool's state.
type StagingStatus struct {
	*store.StagingConfig
	Staging int `json:"staging"`
	Staged  int `json:"staged"`
}

// StagingStatuses lists staging configs with their pool sizes.
func (m *Manager) StagingStatuses(ctx context.Context) ([]StagingStatus, error) {
	cfgs, err := m.st.ListStagingConfigs(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := m.st.StagedCounts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]StagingStatus, 0, len(cfgs))
	for _, c := range cfgs {
		n := counts[c.ID]
		out = append(out, StagingStatus{StagingConfig: c, Staging: n[0], Staged: n[1]})
	}
	return out, nil
}

// RefreshStaging runs a staging pass now (after a config change) when this
// replica leads.
func (m *Manager) RefreshStaging() {
	if !m.leader() {
		m.publish("staging", "")
		return
	}
	m.goBackground(func() {
		ctx, cancel := context.WithTimeout(m.ctx, time.Minute)
		defer cancel()
		m.staging.mu.Lock()
		defer m.staging.mu.Unlock()
		m.maintainStaging(ctx)
	})
}
