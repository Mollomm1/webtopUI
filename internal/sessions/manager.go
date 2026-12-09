// Package sessions implements the session lifecycle (PLAN §6.3): launch,
// readiness, stop/start, pause/resume, termination, sharing, the reaper, and
// reconciliation with Docker.
package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/cluster"
	"webtopui/internal/config"
	"webtopui/internal/docker"
	"webtopui/internal/egress"
	"webtopui/internal/policy"
	"webtopui/internal/recordings"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

var (
	ErrForbidden     = errors.New("workspace not available to this user")
	ErrImageNotReady = errors.New("workspace image is not installed yet")
	ErrLinkWorkspace = errors.New("link workspaces open a URL and have no sessions")
)

// LaunchError carries per-field problems of a launch request (launch form,
// network choice, policy overrides).
type LaunchError struct{ Fields map[string]string }

func (e *LaunchError) Error() string { return "invalid launch request" }

// Timeouts of the launch steps.
const (
	launchTimeout = 15 * time.Minute // includes re-pulling a missing pinned image
	readyTimeout  = 3 * time.Minute
)

// SessionUser is the basic-auth user name set in every session container.
const SessionUser = "webtopui"

// Streams is the gateway side of the manager: it ends open desktop streams.
type Streams interface {
	DisconnectSession(sessionID string)
	DisconnectParticipant(participantID string)
	// IdleCut refuses streams of connect links issued before now, so a
	// client cannot silently reconnect after an idle disconnect.
	IdleCut(sessionID string)
}

type nopStreams struct{}

func (nopStreams) DisconnectSession(string)     {}
func (nopStreams) DisconnectParticipant(string) {}
func (nopStreams) IdleCut(string)               {}

type Manager struct {
	cfg     *config.Config
	st      *store.Store
	rt      *runtime.Driver
	keys    *auth.Keys
	log     *slog.Logger
	Tracker *Tracker
	streams Streams
	rules   MappingRules
	cl      *cluster.Cluster // Docker hosts (nil = only rt)
	tr      transports       // HTTP to session containers, per host

	mu       sync.Mutex
	launches map[string]context.CancelFunc // session id → cancel
	ending   map[string]bool               // sessions being cleaned up
	busy     map[string]bool               // sessions in a stop/start transition
	pulls    map[string]context.CancelFunc // workspace id → cancel
	cache    map[string]cachedTarget
	hooks    *rateGate // audit webhook rate limit

	egress   *egress.Service   // web filtering and egress gateways (nil = off)
	recs     *recordings.Store // recording storage (nil = recording unavailable)
	prof     profileStore      // roaming profile storage
	thumbMu  sync.Mutex
	thumbs   map[string]*thumb
	thumbSem chan struct{}
	jobs     imageJobs
	staging  stagingState
	zones    zoneCache
	started  chan struct{} // closed when Start returns (cluster takeover waits for it)

	wg   sync.WaitGroup
	ctx  context.Context
	stop context.CancelFunc
}

// NewManager creates the session manager. rt is the manager's own Docker
// host (nil when it runs sessions only on agents, see SetCluster).
func NewManager(cfg *config.Config, st *store.Store, rt *runtime.Driver, keys *auth.Keys, log *slog.Logger) *Manager {
	ctx, stop := context.WithCancel(context.Background())
	return &Manager{
		cfg: cfg, st: st, rt: rt, keys: keys, log: log, Tracker: NewTracker(), streams: nopStreams{},
		rules:    MappingRules{BindRoots: cfg.Docker.BindMountRoots, ReservedVolumePrefix: cfg.Docker.ContainerPrefix + "-profile-"},
		launches: map[string]context.CancelFunc{}, ending: map[string]bool{}, busy: map[string]bool{},
		pulls: map[string]context.CancelFunc{}, cache: map[string]cachedTarget{}, hooks: newRateGate(20, 200),
		thumbs: map[string]*thumb{}, thumbSem: make(chan struct{}, 4),
		jobs: imageJobs{jobs: map[string]*ImageJob{}},
		ctx:  ctx, stop: stop,
	}
}

// SetEgress connects the egress proxy (set once at start).
func (m *Manager) SetEgress(e *egress.Service) { m.egress = e }

// SetRecordings connects recording storage (set once at start).
func (m *Manager) SetRecordings(r *recordings.Store) { m.recs = r }

// SetStreams connects the gateway (set once at start).
func (m *Manager) SetStreams(s Streams) { m.streams = s }

// Rules are the deployment's mapping limits.
func (m *Manager) Rules() MappingRules { return m.rules }

// Start reconciles with Docker, resumes interrupted pulls and starts the
// background loops. With several replicas, the loops that act on every
// session (reaper, usage, recordings, reconcile, staging) run on the leader.
func (m *Manager) Start(ctx context.Context) error {
	if err := m.Reconcile(ctx, true); err != nil {
		if m.cl == nil {
			return fmt.Errorf("reconcile: %w", err)
		}
		m.log.Warn("reconcile", "err", err)
	}
	if err := m.st.SyncAllUsage(ctx); err != nil {
		m.log.Warn("usage accounting repair", "err", err)
	}
	m.registerEgressAll(ctx)
	m.recoverRecordings(ctx)
	if m.cl == nil {
		m.takeover(ctx)
	}
	m.loop(10*time.Second, m.leaderOnly(m.reap))
	m.loop(30*time.Second, m.flushActivity)
	m.loop(time.Minute, m.leaderOnly(m.enforceUsage))
	if m.recs != nil {
		m.loop(recordingCheckEvery, m.leaderOnly(m.watchRecordings))
		m.loop(10*time.Minute, m.leaderOnly(m.expireRecordings))
	}
	m.loop(5*time.Minute, func(ctx context.Context) {
		if err := m.Reconcile(ctx, false); err != nil {
			m.log.Warn("periodic reconcile", "err", err)
		}
	})
	if m.cfg.Docker.ImageCheckInterval > 0 {
		m.loop(m.cfg.Docker.ImageCheckInterval, m.leaderOnly(m.checkAllUpdates))
	}
	m.loop(stagingEvery, m.leaderOnly(func(ctx context.Context) {
		m.staging.mu.Lock()
		defer m.staging.mu.Unlock()
		m.maintainStaging(ctx)
	}))
	if m.cl != nil {
		m.loop(presenceEvery, m.publishPresence)
		m.cl.OnAgentUp(func(hostID string) {
			ctx, cancel := context.WithTimeout(m.ctx, 2*time.Minute)
			defer cancel()
			if err := m.ReconcileHost(ctx, hostID); err != nil {
				m.log.Warn("reconcile host", "host", hostID, "err", err)
			}
			m.registerEgressHost(ctx, hostID)
		})
		m.cl.Bus().Handle("sessions", m.onBus)
		m.cl.Bus().Handle(cluster.MsgResync, func(cluster.Message) {
			m.forgetProfileStorage()
			m.zones.forget()
		})
		close(m.started)
	}
	return nil
}

// takeover is what a leader does once: at start without a cluster, or when
// a replica becomes the leader (the previous one may have died mid-launch
// or mid-pull).
func (m *Manager) takeover(ctx context.Context) {
	if m.cl != nil {
		if err := m.Reconcile(ctx, true); err != nil {
			m.log.Warn("leader reconcile", "err", err)
		}
	}
	m.resumePulls(ctx)
	// Shares may have expired while the manager was down: re-send every
	// running session's token table.
	if ready, err := m.st.SessionsInStates(ctx, store.StateReady); err == nil {
		for _, s := range ready {
			if s.Secure() {
				m.goBackground(func() { m.reprovision(s.ID) })
			}
		}
	}
}

// leaderOnly runs fn only on the leader replica.
func (m *Manager) leaderOnly(fn func(ctx context.Context)) func(ctx context.Context) {
	return func(ctx context.Context) {
		if m.leader() {
			fn(ctx)
		}
	}
}

// resumePulls restarts image pulls interrupted by a restart.
func (m *Manager) resumePulls(ctx context.Context) {
	pulling, err := m.st.WorkspacesWithStatus(ctx, "pulling")
	if err != nil {
		return
	}
	for _, w := range pulling {
		m.log.Info("resuming interrupted image pull", "workspace", w.Name, "image", w.Image)
		_ = m.st.SetImageStatus(ctx, w.ID, "missing", nil, nil)
		if _, err := m.PullWorkspace(ctx, w.ID); err != nil {
			m.log.Warn("resume pull", "workspace", w.Name, "err", err)
		}
	}
}

// Shutdown stops background loops and waits for them (launches are cancelled;
// their sessions are cleaned up by the next start's reconcile).
func (m *Manager) Shutdown(ctx context.Context) {
	m.stop()
	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
	m.flushActivity(context.Background())
}

func (m *Manager) loop(every time.Duration, fn func(ctx context.Context)) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-m.ctx.Done():
				return
			case <-t.C:
				ctx, cancel := context.WithTimeout(m.ctx, every+time.Minute)
				fn(ctx)
				cancel()
			}
		}
	}()
}

func (m *Manager) goBackground(fn func()) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		fn()
	}()
}

// Actor is who asked for an action (a user, an API key, or the system).
type Actor struct {
	ID   string // user id ("" for API keys and the system)
	Name string // username, "apikey:<name>" or "system"
}

// System is the actor of automatic actions (reaper, expiry).
var System = Actor{Name: "system"}

// event appends to a session's timeline; failures are only logged.
func (m *Manager) event(sessionID, typ string, a Actor, data map[string]any) {
	var id *string
	if a.ID != "" {
		id = &a.ID
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.st.AddEvent(ctx, store.SessionEvent{SessionID: sessionID, Type: typ, ActorID: id, ActorName: a.Name, Data: data}); err != nil {
		m.log.Warn("session event", "session", sessionID, "type", typ, "err", err)
	}
}

// LaunchRequest is a launch for User.
type LaunchRequest struct {
	User        *store.User
	Actor       Actor
	WorkspaceID string
	Language    string
	Timezone    string
	ClientIP    string
	// LaunchValues answer the workspace's launch form (by field key).
	LaunchValues map[string]string
	// Network picks one of the workspace's networks when it lets users choose.
	Network string
	// PersistentProfile opts in to (or out of) a persistent profile on opt-in workspaces.
	PersistentProfile *bool
	// PolicyOverrides apply last, only to launch-overridable keys (validated by the caller).
	PolicyOverrides policy.Values
	// EgressGatewayID picks a user-selectable egress gateway (with the
	// egress_user_choice setting); "" = the policy's gateway.
	EgressGatewayID string
	// ZoneID picks a zone (with the zone_user_choice setting); "" = the policy's.
	ZoneID string
}

// Launch validates and records a new session, then builds it in the background.
func (m *Manager) Launch(ctx context.Context, req LaunchRequest) (*store.Session, error) {
	ok, err := m.st.UserCanLaunch(ctx, req.User.ID, req.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrForbidden
	}
	ws, err := m.st.GetWorkspace(ctx, req.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if ws.Kind == "link" {
		return nil, ErrLinkWorkspace
	}
	if ws.ImageStatus != "ready" || ws.ImageDigest == nil {
		return nil, ErrImageNotReady
	}
	values, fields := LaunchFormValues(ws.LaunchForm, req.LaunchValues)
	var network *string
	if ws.NetworkChoice == "user" && len(ws.Networks) > 0 {
		n := req.Network
		if n == "" && len(ws.Networks) == 1 {
			n = ws.Networks[0]
		}
		if !contains(ws.Networks, n) {
			fields["network"] = "choose one of " + strings.Join(ws.Networks, ", ")
		} else {
			network = &n
		}
	}
	if len(fields) > 0 {
		return nil, &LaunchError{Fields: fields}
	}
	sys, err := m.st.GetSystemSettings(ctx)
	if err != nil {
		return nil, err
	}
	groups, err := m.st.UserGroupValues(ctx, req.User.ID)
	if err != nil {
		return nil, err
	}
	r := policy.ResolveLaunch(sys, groups, ws.Settings, req.PolicyOverrides)

	pool, poolName := usagePool(r, req.User.ID, groups)
	if us, err := m.usageStatus(ctx, r, pool, poolName); err == nil {
		if err := us.limitError(); err != nil {
			return nil, err
		}
	} else {
		m.log.Warn("usage accounting", "user", req.User.Username, "err", err)
	}
	var filterID, gatewayID *string
	if r.Bool(policy.InternetAccess) {
		if f := r.String(policy.WebFilter); f != "" {
			filterID = &f
		}
		gw := r.String(policy.EgressGateway)
		if req.EgressGatewayID != "" && req.EgressGatewayID != gw {
			ok := r.Bool(policy.EgressUserChoice)
			if ok {
				ok, err = m.st.CanSelectEgressGateway(ctx, req.User.ID, req.EgressGatewayID)
				if err != nil {
					return nil, err
				}
			}
			if !ok {
				return nil, &LaunchError{Fields: map[string]string{"egress_gateway_id": "not a gateway you may choose"}}
			}
			gw = req.EgressGatewayID
		}
		if gw != "" {
			gatewayID = &gw
		}
	}
	if (filterID != nil || gatewayID != nil) && m.egress == nil {
		return nil, errors.New("web filtering and egress gateways are not available on this server")
	}
	if r.Bool(policy.Recording) && m.recs == nil {
		return nil, errors.New("session recording is not available on this server")
	}

	var profileVolume string
	switch ws.ProfileMode {
	case store.ProfileEnforced:
		profileVolume = runtime.ProfileVolume(m.cfg.Docker.ContainerPrefix, req.User.ID, ws.ID)
	case store.ProfileOptIn:
		if req.PersistentProfile != nil && *req.PersistentProfile {
			profileVolume = runtime.ProfileVolume(m.cfg.Docker.ContainerPrefix, req.User.ID, ws.ID)
		}
	}
	if req.ZoneID != "" && !r.Bool(policy.ZoneUserChoice) {
		return nil, &LaunchError{Fields: map[string]string{"zone_id": "you may not choose a zone"}}
	}

	// A pre-warmed session, when one is compatible (ADR 0026).
	if profileVolume == "" {
		if s, err := m.claimStaged(ctx, req, ws, r, network, values, pool.GroupID); err != nil || s != nil {
			return s, err
		}
	}

	hostID, zoneID, err := m.placement(ctx, ws, r, req.User.ID, req.ZoneID, profileVolume)
	if err != nil {
		return nil, err
	}
	id := auth.RandomID(16)
	secret := auth.RandomToken(24)
	master, owner := auth.RandomToken(32), auth.RandomToken(32)
	wsID := ws.ID
	sess := &store.Session{
		ID:               id,
		UserID:           req.User.ID,
		Username:         req.User.Username,
		WorkspaceID:      &wsID,
		WorkspaceName:    ws.Name,
		ThumbnailURL:     ws.ThumbnailURL,
		State:            store.StateRequested,
		Image:            ws.Image + "@" + *ws.ImageDigest,
		AuthUser:         SessionUser,
		AuthSecretEnc:    m.keys.Seal([]byte(secret), []byte(id)),
		ResolvedPolicy:   r.Values,
		Language:         NormalizeLocale(req.Language),
		Timezone:         NormalizeTimezone(req.Timezone),
		KeepaliveSeconds: r.Int(policy.KeepaliveExpiration),
		TimeLimitSeconds: r.Int(policy.SessionTimeLimit),
		MasterTokenEnc:   m.keys.Seal([]byte(master), []byte("master:"+id)),
		OwnerTokenEnc:    m.keys.Seal([]byte(owner), []byte("owner:"+id)),
		LaunchIP:         req.ClientIP,
		Network:          network,
		LaunchValues:     values,
		Banner:           ws.Banner,
		Runtime:          ws.Runtime,
		WebFilterID:      filterID,
		EgressGatewayID:  gatewayID,
		Recording:        r.Bool(policy.Recording),
		UsagePool:        pool.GroupID,
		ProfileVolume:    profileVolume,
		HostID:           hostID,
		ZoneID:           zoneID,
		OwnerReplica:     m.replicaID(),
	}
	if err := m.st.CreateSession(ctx, sess, r.Int(policy.MaxSessionsPerUser), sess.ProfileVolume != ""); err != nil {
		return nil, err
	}
	if profileVolume != "" {
		if err := m.recordProfile(ctx, sess, ws); err != nil {
			m.log.Warn("profile record", "session", id, "err", err)
		}
	}
	m.event(id, "created", req.Actor, map[string]any{"workspace": ws.Name, "ip": req.ClientIP,
		"persistent_profile": sess.ProfileVolume != "", "host": hostID})
	m.startBuild(sess, ws, req.User, r, secret, master)
	return sess, nil
}

// startBuild builds a recorded session in the background.
func (m *Manager) startBuild(sess *store.Session, ws *store.Workspace, user *store.User, r policy.Resolved, secret, master string) {
	id := sess.ID
	lctx, cancel := context.WithTimeout(m.ctx, launchTimeout)
	m.mu.Lock()
	m.launches[id] = cancel
	m.mu.Unlock()
	m.goBackground(func() {
		defer func() {
			cancel()
			m.mu.Lock()
			delete(m.launches, id)
			m.mu.Unlock()
		}()
		m.build(lctx, sess, ws, user, r, secret, master)
	})
}

// recordProfile notes where a new session's persistent profile lives.
func (m *Manager) recordProfile(ctx context.Context, sess *store.Session, ws *store.Workspace) error {
	p, err := m.st.GetProfile(ctx, sess.UserID, ws.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if m.roamingOn(ctx, ws) {
		if p == nil {
			return m.st.TouchProfile(ctx, sess.UserID, ws.ID, store.ProfileStorageS3, "")
		}
		if p.Storage != store.ProfileStorageS3 {
			// The workspace moved to S3: the host volume is the only copy.
			return m.st.TouchProfile(ctx, sess.UserID, ws.ID, store.ProfileStorageS3, p.HostID)
		}
		return nil
	}
	return m.st.TouchProfile(ctx, sess.UserID, ws.ID, store.ProfileStorageHost, sess.HostID)
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// LaunchFormValues checks answers against a launch form. Unknown keys are
// ignored; missing answers take the field default.
func LaunchFormValues(form []store.LaunchField, in map[string]string) (map[string]string, map[string]string) {
	out := map[string]string{}
	errs := map[string]string{}
	for _, f := range form {
		v, ok := in[f.Key]
		if !ok {
			v = f.Default
		}
		switch f.Type {
		case "checkbox":
			if v != "true" {
				v = "false"
			}
		case "select":
			if v != "" && !contains(f.Options, v) {
				errs["launch_values."+f.Key] = "must be one of " + strings.Join(f.Options, ", ")
				continue
			}
		default:
			max := f.MaxLength
			if max <= 0 || max > 4096 {
				max = 4096
			}
			if len(v) > max {
				errs["launch_values."+f.Key] = fmt.Sprintf("at most %d characters", max)
				continue
			}
			if strings.ContainsAny(v, "\x00\n\r") {
				errs["launch_values."+f.Key] = "must be a single line"
				continue
			}
		}
		if f.Required && (v == "" || (f.Type == "checkbox" && v != "true")) {
			errs["launch_values."+f.Key] = "required"
			continue
		}
		out[f.Key] = v
	}
	return out, errs
}

// build creates a session's network and container on its host and waits
// for the desktop. user is nil for a staged session (ADR 0026), which is
// built without anything user-specific and parked in state staged.
func (m *Manager) build(ctx context.Context, sess *store.Session, ws *store.Workspace, user *store.User, r policy.Resolved,
	secret, master string) {
	staged := user == nil
	log := m.log.With("session", sess.ID, "workspace", ws.Name, "host", sess.HostID)
	if !staged {
		log = log.With("user", sess.Username)
	}
	start := time.Now()
	drv, derr := m.sdriver(sess)
	fail := func(step string, err error) {
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			return // terminated while launching; Terminate cleans up
		}
		msg := fmt.Sprintf("%s: %v", step, err)
		log.Warn("launch failed", "step", step, "err", err)
		cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if staged {
			if sess.StagingConfigID != nil {
				_ = m.st.SetStagingError(cctx, *sess.StagingConfigID, msg)
			}
			m.dropStaged(cctx, sess, "error")
			return
		}
		if changed, _ := m.st.SetState(cctx, sess.ID, store.StateError, &msg, store.LaunchStates...); changed {
			m.event(sess.ID, "error", System, map[string]any{"step": step, "error": err.Error()})
			if cur, err := m.st.GetSession(cctx, sess.ID); err == nil && drv != nil {
				_ = drv.Remove(cctx, deref(cur.ContainerID), deref(cur.NetworkID))
			}
		}
	}
	if derr != nil {
		fail("host", derr)
		return
	}
	step := func(state string) bool {
		from := store.LaunchStates
		if staged {
			state, from = store.StateStaging, []string{store.StateStaging}
		}
		changed, err := m.st.SetState(ctx, sess.ID, state, nil, from...)
		return err == nil && changed
	}

	ref, err := drv.PinnedRef(ctx, ws.Image, deref(ws.ImageDigest))
	if err != nil {
		// The pinned image is not on the host: pull it by digest.
		if !step(store.StatePulling) {
			return
		}
		repo := strings.SplitN(sess.Image, "@", 2)[0]
		pinned := repo + "@" + deref(ws.ImageDigest)
		if _, perr := drv.Pull(ctx, pinned, time.Second, nil); perr != nil {
			fail("pull", perr)
			return
		}
		ref = pinned
		if m.cl != nil {
			m.cl.InvalidateImages(drv.HostID())
		}
	}
	if !step(store.StateCreating) {
		return
	}
	vars := TemplateVars{WorkspaceID: ws.ID, SessionID: sess.ID}
	var mounts []docker.Mount
	var files []runtime.File
	var plan []*storageMount
	if !staged {
		vars = TemplateVars{Username: user.Username, UserID: user.ID, Email: user.Email, WorkspaceID: ws.ID,
			SessionID: sess.ID, Attributes: user.Attributes}
		maps, err := m.st.MappingsFor(ctx, user.ID, ws.ID)
		if err != nil {
			fail("mappings", err)
			return
		}
		mounts, files, err = m.rules.Render(maps, vars)
		if err != nil {
			fail("mappings", err)
			return
		}
		if r.Bool(policy.Watermark) {
			png, err := WatermarkPNG(user.Username, sess.LaunchIP, sess.CreatedAt)
			if err != nil {
				fail("watermark", err)
				return
			}
			files = append(files, runtime.File{Path: policy.WatermarkPath, Content: png, Mode: 0o644})
		}
		plan, err = m.storagePlan(ctx, drv, sess, user, ws, r, vars)
		if err != nil {
			fail("storage", err)
			return
		}
		mounts = append(mounts, sessionMounts(plan)...)
	}
	if sess.Recording {
		files = append(files, recordingFiles()...)
	}
	extra := ws.Networks
	if ws.NetworkChoice == "user" {
		extra = nil
		if sess.Network != nil {
			extra = []string{*sess.Network}
		}
	}
	controlled := egressControlled(sess)
	if controlled {
		if err := m.checkEgressNetworks(ctx, drv, extra); err != nil {
			fail("egress", err)
			return
		}
	}
	netID, err := drv.CreateNetwork(ctx, sess.ID, !r.Bool(policy.InternetAccess) || controlled)
	if err != nil {
		fail("network", err)
		return
	}
	_ = m.st.SetSessionContainer(ctx, sess.ID, nil, &netID, nil)

	env, err := m.containerEnv(ctx, drv, sess, ws, user, r, secret, master, netID)
	if err != nil {
		fail("environment", err)
		return
	}
	dns := ws.RunOverride.DNS
	if controlled {
		plan, err := m.egressPlan(ctx, drv, sess, netID)
		if err != nil {
			fail("egress", err)
			return
		}
		for k, v := range plan.Env {
			env[k] = v
		}
		dns = plan.DNS
		files = append(files, plan.Files...)
	}
	var beforeStart func(ctx context.Context, dc *docker.Client, containerID string) error
	if !staged && sess.ProfileVolume != "" && m.roamingOn(ctx, ws) {
		if beforeStart, err = m.prepareProfile(ctx, drv, sess); err != nil {
			fail("profile", err)
			return
		}
	}
	ro := ws.RunOverride
	spec := runtime.Spec{
		SessionID:       sess.ID,
		UserID:          sess.UserID,
		WorkspaceID:     ws.ID,
		Image:           ref,
		Env:             env,
		CPUCores:        ws.CPUCores,
		MemoryMB:        ws.MemoryMB,
		ShmMB:           ws.ShmMB,
		PidsLimit:       ws.PidsLimit,
		NoNewPrivileges: !r.Bool(policy.Sudo) || r.Bool(policy.HardenDesktop),
		Graphics:        workspaceGraphics(ws),
		PolicyHash:      policyHash(policy.Env(r)),
		ProfileVolume:   sess.ProfileVolume,
		Mounts:          mounts,
		Files:           files,
		Networks:        extra,
		Hostname:        ro.Hostname,
		DNS:             dns,
		DNSSearch:       ro.DNSSearch,
		ExtraHosts:      ro.ExtraHosts,
		Tmpfs:           ro.Tmpfs,
		Runtime:         ws.Runtime,
		BeforeStart:     beforeStart,
	}
	if !step(store.StateStarting) {
		return
	}
	inst, err := drv.CreateContainer(ctx, spec, netID)
	if inst != nil && inst.ContainerID != "" {
		ip := inst.IP
		var ipp *string
		if ip != "" {
			ipp = &ip
		}
		_ = m.st.SetSessionContainer(ctx, sess.ID, &inst.ContainerID, nil, ipp)
	}
	if err != nil {
		fail("container", err)
		return
	}
	sess.ContainerID, sess.ContainerIP = &inst.ContainerID, &inst.IP
	m.registerEgress(sess)
	if len(plan) > 0 {
		m.startStorage(ctx, drv, sess, plan)
	}
	if err := m.waitReady(ctx, drv, sess, inst.ContainerID, inst.IP, secret); err != nil {
		fail("ready", err)
		return
	}
	if err := m.provision(ctx, sess); err != nil {
		fail("tokens", err)
		return
	}
	took := time.Since(start).Round(100 * time.Millisecond)
	if staged {
		if ok, err := m.st.MarkStaged(ctx, sess.ID); err != nil || !ok {
			return
		}
		if sess.StagingConfigID != nil {
			_ = m.st.SetStagingError(ctx, *sess.StagingConfigID, "")
		}
		m.event(sess.ID, "staged", System, map[string]any{"took_ms": took.Milliseconds(), "host": sess.HostID})
		log.Info("session staged", "took", took, "ip", inst.IP)
		return
	}
	m.runLaunchHooks(ctx, sess, ws, user)
	if sess.Recording {
		if err := m.startRecording(ctx, sess); err != nil {
			fail("recording", err)
			return
		}
	}
	if ok, err := m.st.MarkReady(ctx, sess.ID); err != nil || !ok {
		return
	}
	m.event(sess.ID, "ready", System, map[string]any{"took_ms": took.Milliseconds()})
	log.Info("session ready", "took", took, "ip", inst.IP)
}

// waitReady polls the desktop until it answers.
func (m *Manager) waitReady(ctx context.Context, drv *runtime.Driver, sess *store.Session, containerID, ip, secret string) error {
	rctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	if err := drv.WaitReady(rctx, containerID, ip, m.basePath(sess.ID), SessionUser, secret); err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			err = fmt.Errorf("desktop did not answer within %s", readyTimeout)
		}
		return err
	}
	return nil
}

// basePath is where Selkies serves a session ("/", or SUBFOLDER in path mode).
func (m *Manager) basePath(id string) string {
	if m.cfg.Routing.Mode == config.RoutingPath {
		return config.SessionPathPrefix(id)
	}
	return "/"
}

// workspaceGraphics is the GPU and display setup of a workspace's sessions.
func workspaceGraphics(ws *store.Workspace) runtime.Graphics {
	return runtime.Graphics{GPU: ws.GPU, Device: ws.GPUDevice, ForceWayland: ws.ForceWayland}
}

// ReservedEnv reports whether an environment variable is set by webtopUI
// itself, so launch forms and run overrides may not touch it.
func ReservedEnv(k string) bool {
	switch k {
	case "CUSTOM_USER", "PASSWORD", "SUBFOLDER", "TITLE", "START_DOCKER", "DISABLE_SUDO", "NO_WEBCAM", "NO_GAMEPAD",
		"PUID", "PGID", "DRINODE", "DRI_NODE", "LC_ALL", "TZ", "LSIO_NON_ROOT_USER", "LSIO_READ_ONLY_FS",
		"NVIDIA_VISIBLE_DEVICES", "NVIDIA_DRIVER_CAPABILITIES", "PIXELFLUX_WAYLAND":
		return true
	}
	return strings.HasPrefix(k, "SELKIES_") || strings.HasPrefix(k, "HARDEN_") || strings.HasPrefix(k, "WEBTOPUI_") ||
		strings.HasPrefix(k, "PIXELFLUX_")
}

var envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// ValidEnvName checks an environment variable name.
func ValidEnvName(k string) bool { return envNameRe.MatchString(k) }

// containerEnv merges, in increasing precedence: the run override's env,
// launch form answers, then policy env, graphics and per-session values.
func (m *Manager) containerEnv(ctx context.Context, drv *runtime.Driver, sess *store.Session, ws *store.Workspace,
	user *store.User, r policy.Resolved, secret, master, netID string) (map[string]string, error) {
	env := map[string]string{}
	for k, v := range ws.RunOverride.Env {
		if !ReservedEnv(k) {
			env[k] = v
		}
	}
	for _, f := range ws.LaunchForm {
		if v, ok := sess.LaunchValues[f.Key]; ok && f.Env != "" && !ReservedEnv(f.Env) {
			env[f.Env] = v
		}
	}
	for k, v := range policy.Env(r) {
		env[k] = v
	}
	for k, v := range workspaceGraphics(ws).Env() {
		env[k] = v
	}
	env["CUSTOM_USER"] = SessionUser
	env["PASSWORD"] = secret
	env["TITLE"] = ws.Name
	env["START_DOCKER"] = "false"
	if ws.DockerInDocker && ws.Runtime == runtime.SysboxRuntime {
		env["START_DOCKER"] = "true"
	}
	// The computer-use API serves recording and screenshots to the manager.
	env["PIXELFLUX_CU_TOKEN"] = m.cuToken(sess.ID)
	if sess.Recording {
		env["PIXELFLUX_RECORD_DIR"] = RecordDir
	}
	if user != nil {
		env["WEBTOPUI_USER"] = user.Username
	}
	env["SELKIES_MASTER_TOKEN"] = master
	env["SELKIES_ALLOWED_ORIGINS"] = m.SessionOrigin(ctx, sess)
	env["SELKIES_FRAME_ANCESTORS"] = "'self'," + m.cfg.PublicOrigin()
	if m.cfg.Routing.Mode == config.RoutingPath {
		env["SUBFOLDER"] = config.SessionPathPrefix(sess.ID)
	}
	if sess.Timezone != "" {
		env["TZ"] = sess.Timezone
	}
	if sess.Language != "" {
		env["LC_ALL"] = sess.Language
	}
	if port := m.cfg.WebhookPort(); port != "" {
		addr, err := drv.ManagerAddr(ctx, netID)
		if err != nil {
			m.log.Warn("desktop audit events disabled for session: manager address unknown", "session", sess.ID, "err", err)
		} else {
			env["SELKIES_AUDIT_WEBHOOK_URL"] = "http://" + net.JoinHostPort(addr, port) + "/internal/audit/" + sess.ID
			env["SELKIES_AUDIT_WEBHOOK_TOKEN"] = m.auditToken(sess.ID)
		}
	}
	return env, nil
}

func policyHash(env map[string]string) string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k + "=" + env[k] + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

var (
	localeRe = regexp.MustCompile(`^([a-zA-Z]{2,3})(?:[-_]([a-zA-Z]{2}|[0-9]{3}))?`)
	tzRe     = regexp.MustCompile(`^[A-Za-z]+(?:/[A-Za-z0-9_+\-]+){0,2}$`)
)

// NormalizeLocale turns a browser language ("fr-FR", "de") into an LC_ALL
// value ("fr_FR.UTF-8"); unusable input gives "".
func NormalizeLocale(lang string) string {
	m := localeRe.FindStringSubmatch(strings.TrimSpace(lang))
	if m == nil {
		return ""
	}
	l := strings.ToLower(m[1])
	region := strings.ToUpper(m[2])
	if region == "" || len(region) != 2 {
		region = defaultRegion[l]
		if region == "" {
			region = strings.ToUpper(l)
		}
	}
	return l + "_" + region + ".UTF-8"
}

var defaultRegion = map[string]string{"en": "US", "ja": "JP", "zh": "CN", "ko": "KR", "da": "DK", "sv": "SE",
	"nb": "NO", "cs": "CZ", "el": "GR", "uk": "UA", "he": "IL", "ar": "SA", "hi": "IN", "vi": "VN", "fa": "IR"}

// NormalizeTimezone keeps a plausible IANA zone name ("Europe/Paris", "UTC").
func NormalizeTimezone(tz string) string {
	tz = strings.TrimSpace(tz)
	if len(tz) > 64 || !tzRe.MatchString(tz) {
		return ""
	}
	return tz
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (m *Manager) flushActivity(ctx context.Context) {
	ids := m.Tracker.Drain()
	if err := m.st.TouchActivity(ctx, ids); err != nil {
		m.log.Warn("flush activity", "err", err)
	}
}

// Keepalive resets the keepalive timer.
func (m *Manager) Keepalive(ctx context.Context, id string) error {
	return m.st.TouchActivity(ctx, []string{id})
}

// authHeader is the container basic-auth header value of a session.
func (m *Manager) authHeader(s *store.Session) (string, error) {
	pw, err := m.keys.Open(s.AuthSecretEnc, []byte(s.ID))
	if err != nil {
		return "", err
	}
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(s.AuthUser+":"+string(pw))), nil
}

// TerminateUserSessions destroys every session of a user and waits (up to a
// minute) until their containers are gone; used before deleting the user.
func (m *Manager) TerminateUserSessions(ctx context.Context, userID string, a Actor) error {
	ss, err := m.st.ListUserSessions(ctx, userID)
	if err != nil {
		return err
	}
	for _, s := range ss {
		if _, err := m.Terminate(ctx, s.ID, "user_deleted", a); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		left, err := m.st.ListUserSessions(ctx, userID)
		if err != nil {
			return err
		}
		if len(left) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return errors.New("timed out waiting for the user's sessions to end")
}

// SystemEvent records a session event raised by another component (the
// egress proxy's blocked requests, …).
func (m *Manager) SystemEvent(sessionID, typ string, data map[string]any) {
	m.event(sessionID, typ, System, data)
}
