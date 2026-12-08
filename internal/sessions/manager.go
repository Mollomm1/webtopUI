// Package sessions implements the session lifecycle (PLAN §6.3): launch,
// readiness, termination, the reaper, and reconciliation with Docker.
package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/config"
	"webtopui/internal/policy"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

var (
	ErrForbidden     = errors.New("workspace not available to this user")
	ErrImageNotReady = errors.New("workspace image is not installed yet")
)

// Timeouts of the launch steps.
const (
	launchTimeout = 15 * time.Minute // includes re-pulling a missing pinned image
	readyTimeout  = 3 * time.Minute
)

// SessionUser is the basic-auth user name set in every session container.
const SessionUser = "webtopui"

type Manager struct {
	cfg     *config.Config
	st      *store.Store
	rt      *runtime.Driver
	keys    *auth.Keys
	log     *slog.Logger
	Tracker *Tracker

	mu       sync.Mutex
	launches map[string]context.CancelFunc // session id → cancel
	ending   map[string]bool               // sessions being cleaned up
	pulls    map[string]context.CancelFunc // workspace id → cancel
	cache    map[string]cachedTarget
	wg       sync.WaitGroup
	ctx      context.Context
	stop     context.CancelFunc
}

func NewManager(cfg *config.Config, st *store.Store, rt *runtime.Driver, keys *auth.Keys, log *slog.Logger) *Manager {
	ctx, stop := context.WithCancel(context.Background())
	return &Manager{
		cfg: cfg, st: st, rt: rt, keys: keys, log: log, Tracker: NewTracker(),
		launches: map[string]context.CancelFunc{}, ending: map[string]bool{},
		pulls: map[string]context.CancelFunc{}, cache: map[string]cachedTarget{},
		ctx: ctx, stop: stop,
	}
}

// Runtime exposes the driver.
func (m *Manager) Runtime() *runtime.Driver { return m.rt }

// Start reconciles with Docker, resumes interrupted pulls and starts the background loops.
func (m *Manager) Start(ctx context.Context) error {
	if err := m.Reconcile(ctx, true); err != nil {
		return fmt.Errorf("reconcile: %w", err)
	}
	pulling, err := m.st.WorkspacesWithStatus(ctx, "pulling")
	if err != nil {
		return err
	}
	for _, w := range pulling {
		m.log.Info("resuming interrupted image pull", "workspace", w.Name, "image", w.Image)
		_ = m.st.SetImageStatus(ctx, w.ID, "missing", nil, nil)
		if _, err := m.PullWorkspace(ctx, w.ID); err != nil {
			m.log.Warn("resume pull", "workspace", w.Name, "err", err)
		}
	}
	m.loop(15*time.Second, m.reap)
	m.loop(30*time.Second, m.flushActivity)
	m.loop(5*time.Minute, func(ctx context.Context) {
		if err := m.Reconcile(ctx, false); err != nil {
			m.log.Warn("periodic reconcile", "err", err)
		}
	})
	if m.cfg.Docker.ImageCheckInterval > 0 {
		m.loop(m.cfg.Docker.ImageCheckInterval, m.checkAllUpdates)
	}
	return nil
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

// LaunchRequest is a user's launch.
type LaunchRequest struct {
	User        *store.User
	WorkspaceID string
	Language    string
	Timezone    string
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
	if ws.ImageStatus != "ready" || ws.ImageDigest == nil {
		return nil, ErrImageNotReady
	}
	sys, err := m.st.GetSystemSettings(ctx)
	if err != nil {
		return nil, err
	}
	groups, err := m.st.UserGroupValues(ctx, req.User.ID)
	if err != nil {
		return nil, err
	}
	r := policy.Resolve(sys, groups, ws.Settings)

	id := auth.RandomID(16)
	secret := auth.RandomToken(24)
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
	}
	if err := m.st.CreateSession(ctx, sess, r.Int(policy.MaxSessionsPerUser), ws.PersistentProfile); err != nil {
		return nil, err
	}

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
		m.build(lctx, sess, ws, r, secret)
	})
	return sess, nil
}

func (m *Manager) build(ctx context.Context, sess *store.Session, ws *store.Workspace, r policy.Resolved, secret string) {
	log := m.log.With("session", sess.ID, "user", sess.Username, "workspace", ws.Name)
	start := time.Now()
	fail := func(step string, err error) {
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			return // terminated while launching; Terminate cleans up
		}
		msg := fmt.Sprintf("%s: %v", step, err)
		log.Warn("launch failed", "step", step, "err", err)
		cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if changed, _ := m.st.SetState(cctx, sess.ID, store.StateError, &msg, store.RunningStates...); changed {
			if cur, err := m.st.GetSession(cctx, sess.ID); err == nil {
				_ = m.rt.Remove(cctx, deref(cur.ContainerID), deref(cur.NetworkID))
			}
		}
	}
	step := func(state string) bool {
		changed, err := m.st.SetState(ctx, sess.ID, state, nil, store.RunningStates...)
		return err == nil && changed
	}

	ref, err := m.rt.PinnedRef(ctx, ws.Image, deref(ws.ImageDigest))
	if err != nil {
		// The pinned image was removed from the host: pull it by digest.
		if !step(store.StatePulling) {
			return
		}
		repo := strings.SplitN(sess.Image, "@", 2)[0]
		pinned := repo + "@" + deref(ws.ImageDigest)
		if _, perr := m.rt.Pull(ctx, pinned, time.Second, nil); perr != nil {
			fail("pull", perr)
			return
		}
		ref = pinned
	}
	if !step(store.StateCreating) {
		return
	}
	netID, err := m.rt.CreateNetwork(ctx, sess.ID)
	if err != nil {
		fail("network", err)
		return
	}
	_ = m.st.SetSessionContainer(ctx, sess.ID, nil, &netID, nil)

	spec := runtime.Spec{
		SessionID:       sess.ID,
		UserID:          sess.UserID,
		WorkspaceID:     ws.ID,
		Image:           ref,
		Env:             m.containerEnv(sess, ws, r, secret),
		CPUCores:        ws.CPUCores,
		MemoryMB:        ws.MemoryMB,
		ShmMB:           ws.ShmMB,
		PidsLimit:       ws.PidsLimit,
		NoNewPrivileges: !r.Bool(policy.Sudo) || r.Bool(policy.HardenDesktop),
		Graphics:        workspaceGraphics(ws),
		PolicyHash:      policyHash(policy.Env(r)),
	}
	if ws.PersistentProfile {
		spec.ProfileVolume = m.rt.ProfileVolumeName(sess.UserID, ws.ID)
	}
	if !step(store.StateStarting) {
		return
	}
	inst, err := m.rt.CreateContainer(ctx, spec, netID)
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
	rctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	readyPath := "/"
	if m.cfg.Routing.Mode == config.RoutingPath {
		readyPath = config.SessionPathPrefix(sess.ID) // Selkies serves under SUBFOLDER
	}
	if err := m.rt.WaitReady(rctx, inst.ContainerID, inst.IP, readyPath, SessionUser, secret); err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			err = fmt.Errorf("desktop did not answer within %s", readyTimeout)
		}
		fail("ready", err)
		return
	}
	if ok, err := m.st.MarkReady(ctx, sess.ID); err != nil || !ok {
		return
	}
	log.Info("session ready", "took", time.Since(start).Round(100*time.Millisecond), "ip", inst.IP)
}

// workspaceGraphics is the GPU and display setup of a workspace's sessions.
func workspaceGraphics(ws *store.Workspace) runtime.Graphics {
	return runtime.Graphics{GPU: ws.GPU, Device: ws.GPUDevice, ForceWayland: ws.ForceWayland}
}

// containerEnv merges policy env with graphics and per-session values.
func (m *Manager) containerEnv(sess *store.Session, ws *store.Workspace, r policy.Resolved, secret string) map[string]string {
	env := policy.Env(r)
	for k, v := range workspaceGraphics(ws).Env() {
		env[k] = v
	}
	env["CUSTOM_USER"] = SessionUser
	env["PASSWORD"] = secret
	env["TITLE"] = ws.Name
	env["START_DOCKER"] = "false"
	env["SELKIES_ALLOWED_ORIGINS"] = m.cfg.SessionOrigin(sess.ID)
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
	return env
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

// Terminate starts destroying a session. reason is recorded as end_reason.
func (m *Manager) Terminate(ctx context.Context, id, reason string) (*store.Session, error) {
	s, err := m.st.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if s.State == store.StateTerminated {
		return s, nil
	}
	_ = m.st.SetEndReason(ctx, id, reason)
	if _, err := m.st.SetState(ctx, id, store.StateTerminating, nil, append(store.RunningStates, store.StateError)...); err != nil {
		return nil, err
	}
	m.invalidate(id)
	m.mu.Lock()
	if cancel, ok := m.launches[id]; ok {
		cancel()
	}
	m.mu.Unlock()
	m.goBackground(func() { m.cleanup(id) })
	return m.st.GetSession(ctx, id)
}

// cleanup removes the container and network of a terminating session, then marks it terminated.
func (m *Manager) cleanup(id string) {
	m.mu.Lock()
	if m.ending[id] {
		m.mu.Unlock()
		return
	}
	m.ending[id] = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.ending, id)
		m.mu.Unlock()
	}()
	// Wait for an in-flight launch to notice its cancellation so it stops creating things.
	for i := 0; i < 50; i++ {
		m.mu.Lock()
		_, launching := m.launches[id]
		m.mu.Unlock()
		if !launching {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	s, err := m.st.GetSession(ctx, id)
	if err != nil {
		return
	}
	cid, nid := deref(s.ContainerID), deref(s.NetworkID)
	if cid == "" {
		// The launch may have created the container before recording it.
		cid = m.rt.ContainerName(id)
	}
	if err := m.rt.Remove(ctx, cid, nid); err != nil {
		m.log.Warn("cleanup failed; will retry", "session", id, "err", err)
		return
	}
	m.Tracker.Forget(id)
	if err := m.st.MarkTerminated(ctx, id, "deleted"); err != nil {
		m.log.Warn("mark terminated", "session", id, "err", err)
		return
	}
	m.log.Info("session terminated", "session", id, "user", s.Username, "reason", deref(s.EndReason))
}

// reap enforces time limits and keepalive expiration and retries stuck cleanups.
func (m *Manager) reap(ctx context.Context) {
	live, err := m.st.ListLiveSessions(ctx)
	if err != nil {
		m.log.Warn("reaper: list sessions", "err", err)
		return
	}
	now := time.Now()
	for _, s := range live {
		switch s.State {
		case store.StateReady:
			if s.TimeLimitSeconds > 0 && now.After(s.CreatedAt.Add(time.Duration(s.TimeLimitSeconds)*time.Second)) {
				m.log.Info("session time limit reached", "session", s.ID)
				_, _ = m.Terminate(ctx, s.ID, "time_limit")
				continue
			}
			if m.Tracker.Count(s.ID) == 0 && s.KeepaliveSeconds > 0 &&
				now.After(s.LastActivityAt.Add(time.Duration(s.KeepaliveSeconds)*time.Second)) {
				m.log.Info("session keepalive expired", "session", s.ID)
				_, _ = m.Terminate(ctx, s.ID, "keepalive_expired")
			}
		case store.StateTerminating:
			m.goBackground(func() { m.cleanup(s.ID) })
		case store.StateError:
			// Keep failed launches visible for a day, then archive them.
			if now.After(s.CreatedAt.Add(24 * time.Hour)) {
				_ = m.st.SetEndReason(ctx, s.ID, "error_expired")
				_ = m.st.MarkTerminated(ctx, s.ID, "error_expired")
			}
		}
	}
	if n, err := m.st.DeleteExpiredAuthSessions(ctx); err == nil && n > 0 {
		m.log.Debug("expired logins removed", "count", n)
	}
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

// Secret returns the container basic-auth header value of a session.
func (m *Manager) authHeader(s *store.Session) (string, error) {
	pw, err := m.keys.Open(s.AuthSecretEnc, []byte(s.ID))
	if err != nil {
		return "", err
	}
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(s.AuthUser+":"+string(pw))), nil
}

// TerminateUserSessions destroys every session of a user and waits (up to a
// minute) until their containers are gone; used before deleting the user.
func (m *Manager) TerminateUserSessions(ctx context.Context, userID string) error {
	ss, err := m.st.ListUserSessions(ctx, userID)
	if err != nil {
		return err
	}
	for _, s := range ss {
		if _, err := m.Terminate(ctx, s.ID, "user_deleted"); err != nil {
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
