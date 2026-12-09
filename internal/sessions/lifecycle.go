package sessions

import (
	"context"
	"errors"
	"time"

	"webtopui/internal/docker"
	"webtopui/internal/policy"
	"webtopui/internal/store"
)

// ErrWrongState means the session cannot do that in its current state.
var ErrWrongState = errors.New("session is not in a state that allows this")

// Terminate starts destroying a session. reason is recorded as end_reason.
func (m *Manager) Terminate(ctx context.Context, id, reason string, a Actor) (*store.Session, error) {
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
	if s.State != store.StateTerminating {
		m.event(id, "terminating", a, map[string]any{"reason": reason})
	}
	m.invalidate(id)
	m.streams.DisconnectSession(id)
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
	// Wait for an in-flight launch or stop/start to notice so it stops creating things.
	for i := 0; i < 100; i++ {
		m.mu.Lock()
		_, launching := m.launches[id]
		busy := m.busy[id]
		m.mu.Unlock()
		if !launching && !busy {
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
	drv, err := m.sdriver(s)
	if err != nil {
		if s.HostID != "" && m.hostGone(ctx, s.HostID) {
			// The host was deleted: nothing is left to remove.
			drv = nil
		} else {
			m.log.Warn("cleanup waits for the session's host", "session", id, "host", s.HostID, "err", err)
			return
		}
	}
	cid, nid := deref(s.ContainerID), deref(s.NetworkID)
	if cid == "" && drv != nil {
		// The launch may have created the container before recording it.
		cid = drv.ContainerName(id)
	}
	if drv != nil {
		m.stopRecording(ctx, s, "terminated")
	}
	m.unregisterEgress(id)
	m.forgetThumbnail(id)
	if drv != nil {
		if err := m.detachStorage(ctx, drv, s, true); err != nil {
			m.log.Warn("storage teardown; will retry", "session", id, "err", err)
			return
		}
		if err := m.saveProfile(ctx, drv, s); err != nil {
			// The volume stays on the host, and the profile's error status
			// pins the user's next launch there. Retrying would hold the
			// profile (and the user's next launch) until S3 is fixed.
			m.log.Warn("profile upload failed; the host keeps the profile", "session", id, "err", err)
			m.event(id, "profile.sync_failed", System, map[string]any{"error": err.Error()})
		}
		if err := drv.Remove(ctx, cid, nid); err != nil {
			m.log.Warn("cleanup failed; will retry", "session", id, "err", err)
			return
		}
	}
	m.Tracker.Forget(id)
	if err := m.st.MarkTerminated(ctx, id, "deleted"); err != nil {
		m.log.Warn("mark terminated", "session", id, "err", err)
		return
	}
	m.event(id, "terminated", System, map[string]any{"reason": deref(s.EndReason)})
	m.log.Info("session terminated", "session", id, "user", s.Username, "reason", deref(s.EndReason))
}

// claim marks a session busy for a stop/start transition; false if it already is.
func (m *Manager) claim(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy[id] || m.ending[id] {
		return false
	}
	m.busy[id] = true
	return true
}

func (m *Manager) release(id string) {
	m.mu.Lock()
	delete(m.busy, id)
	m.mu.Unlock()
}

// Stop stops a ready or paused session's container in the background; its
// files are kept and Start brings it back.
func (m *Manager) Stop(ctx context.Context, id string, a Actor, reason string) (*store.Session, error) {
	s, err := m.st.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if s.State != store.StateReady && s.State != store.StatePaused {
		return nil, ErrWrongState
	}
	if !m.claim(id) {
		return nil, ErrWrongState
	}
	changed, err := m.st.SetState(ctx, id, store.StateStopping, nil, store.StateReady, store.StatePaused)
	if err != nil || !changed {
		m.release(id)
		if err == nil {
			err = ErrWrongState
		}
		return nil, err
	}
	m.invalidate(id)
	m.streams.DisconnectSession(id)
	m.event(id, "stopping", a, map[string]any{"reason": reason})
	wasPaused := s.State == store.StatePaused
	m.goBackground(func() {
		defer m.release(id)
		m.doStop(id, deref(s.ContainerID), wasPaused)
	})
	return m.st.GetSession(ctx, id)
}

func (m *Manager) doStop(id, containerID string, paused bool) {
	ctx, cancel := context.WithTimeout(m.ctx, 2*time.Minute)
	defer cancel()
	s, err := m.st.GetSession(ctx, id)
	if err != nil {
		return
	}
	drv, err := m.sdriver(s)
	if err != nil {
		m.log.Warn("stop session: host unreachable", "session", id, "err", err)
		msg := "stop failed: " + err.Error()
		_, _ = m.st.SetState(ctx, id, store.StateError, &msg, store.StateStopping)
		return
	}
	if paused {
		_ = drv.Unpause(ctx, containerID)
	}
	m.stopRecording(ctx, s, "stopped")
	m.unregisterEgress(id)
	m.forgetThumbnail(id)
	err = drv.Stop(ctx, containerID)
	if err == nil || docker.IsNotFound(err) {
		_ = m.detachStorage(ctx, drv, s, false)
		if perr := m.saveProfile(ctx, drv, s); perr != nil {
			m.log.Warn("profile upload after stop", "session", id, "err", perr)
			m.event(id, "profile.sync_failed", System, map[string]any{"error": perr.Error()})
		}
	}
	if err != nil && !docker.IsNotFound(err) {
		m.log.Warn("stop session", "session", id, "err", err)
		msg := "stop failed: " + err.Error()
		_, _ = m.st.SetState(ctx, id, store.StateError, &msg, store.StateStopping)
		m.event(id, "error", System, map[string]any{"step": "stop", "error": err.Error()})
		return
	}
	if ok, _ := m.st.MarkStopped(ctx, id); ok {
		m.event(id, "stopped", System, nil)
		m.log.Info("session stopped", "session", id)
	}
}

// StartStopped starts a stopped session again in the background.
func (m *Manager) StartStopped(ctx context.Context, id string, a Actor) (*store.Session, error) {
	s, err := m.st.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if s.State != store.StateStopped {
		return nil, ErrWrongState
	}
	if err := m.checkSessionUsage(ctx, s); err != nil {
		return nil, err
	}
	if !m.claim(id) {
		return nil, ErrWrongState
	}
	if changed, err := m.st.SetState(ctx, id, store.StateStarting, nil, store.StateStopped); err != nil || !changed {
		m.release(id)
		if err == nil {
			err = ErrWrongState
		}
		return nil, err
	}
	m.event(id, "starting", a, nil)
	m.goBackground(func() {
		defer m.release(id)
		m.doStart(id)
	})
	return m.st.GetSession(ctx, id)
}

func (m *Manager) doStart(id string) {
	ctx, cancel := context.WithTimeout(m.ctx, readyTimeout+time.Minute)
	defer cancel()
	fail := func(step string, err error) {
		m.log.Warn("start session", "session", id, "step", step, "err", err)
		msg := step + ": " + err.Error()
		_, _ = m.st.SetState(context.Background(), id, store.StateStopped, &msg, store.StateStarting)
		m.event(id, "error", System, map[string]any{"step": step, "error": err.Error()})
	}
	s, err := m.st.GetSession(ctx, id)
	if err != nil {
		return
	}
	drv, err := m.sdriver(s)
	if err != nil {
		fail("host", err)
		return
	}
	if err := drv.EnsureJoined(ctx, deref(s.NetworkID)); err != nil {
		fail("network", err)
		return
	}
	ip, err := drv.Start(ctx, deref(s.ContainerID), deref(s.NetworkID))
	if err != nil {
		fail("start", err)
		return
	}
	// Storage sidecars start after the session (mount propagation).
	m.attachStorage(ctx, drv, s)
	_ = m.st.SetSessionContainer(ctx, id, nil, nil, &ip)
	s.ContainerIP = &ip
	m.registerEgress(s)
	pw, err := m.keys.Open(s.AuthSecretEnc, []byte(s.ID))
	if err != nil {
		fail("credentials", err)
		return
	}
	if err := m.waitReady(ctx, drv, s, deref(s.ContainerID), ip, string(pw)); err != nil {
		fail("ready", err)
		return
	}
	if err := m.provision(ctx, s); err != nil { // a restart empties Selkies' token table
		fail("tokens", err)
		return
	}
	if s.Recording {
		if err := m.startRecording(ctx, s); err != nil {
			// Fail closed: a recorded session does not run unrecorded.
			_ = drv.Stop(ctx, deref(s.ContainerID))
			m.unregisterEgress(id)
			fail("recording", err)
			return
		}
	}
	if ok, _ := m.st.MarkReady(ctx, id); ok {
		m.invalidate(id)
		m.event(id, "started", System, nil)
		m.log.Info("session started", "session", id)
	}
}

// Pause freezes a ready session (memory kept; resumes in well under a second).
func (m *Manager) Pause(ctx context.Context, id string, a Actor, reason string) (*store.Session, error) {
	s, err := m.st.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if s.State != store.StateReady || !m.claim(id) {
		return nil, ErrWrongState
	}
	defer m.release(id)
	drv, err := m.sdriver(s)
	if err != nil {
		return nil, err
	}
	m.streams.DisconnectSession(id)
	m.stopRecording(ctx, s, "paused")
	m.forgetThumbnail(id)
	if err := drv.Pause(ctx, deref(s.ContainerID)); err != nil {
		if s.Recording {
			_ = m.startRecording(context.WithoutCancel(ctx), s)
		}
		return nil, err
	}
	if ok, err := m.st.SetPaused(ctx, id, true); err != nil || !ok {
		_ = drv.Unpause(context.WithoutCancel(ctx), deref(s.ContainerID))
		if err == nil {
			err = ErrWrongState
		}
		return nil, err
	}
	m.invalidate(id)
	m.event(id, "paused", a, map[string]any{"reason": reason})
	return m.st.GetSession(ctx, id)
}

// Resume unpauses a paused session.
func (m *Manager) Resume(ctx context.Context, id string, a Actor) (*store.Session, error) {
	s, err := m.st.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if s.State != store.StatePaused {
		return nil, ErrWrongState
	}
	if err := m.checkSessionUsage(ctx, s); err != nil {
		return nil, err
	}
	if !m.claim(id) {
		return nil, ErrWrongState
	}
	defer m.release(id)
	drv, err := m.sdriver(s)
	if err != nil {
		return nil, err
	}
	if err := drv.Unpause(ctx, deref(s.ContainerID)); err != nil {
		return nil, err
	}
	if s.Recording {
		if err := m.startRecording(ctx, s); err != nil {
			// Fail closed: stay paused rather than run unrecorded.
			_ = drv.Pause(context.WithoutCancel(ctx), deref(s.ContainerID))
			return nil, err
		}
	}
	if _, err := m.st.SetPaused(ctx, id, false); err != nil {
		return nil, err
	}
	m.invalidate(id)
	m.event(id, "resumed", a, nil)
	// Shares added or revoked while paused take effect now.
	m.goBackground(func() { m.reprovision(id) })
	return m.st.GetSession(ctx, id)
}

// Exec runs a command in a ready session (admin action; audited by the caller).
func (m *Manager) Exec(ctx context.Context, s *store.Session, command, user string, timeout time.Duration, a Actor) (*docker.ExecResult, error) {
	if s.State != store.StateReady {
		return nil, ErrWrongState
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	drv, err := m.sdriver(s)
	if err != nil {
		return nil, err
	}
	res, err := drv.Exec(ctx, deref(s.ContainerID), command, user, nil, 64<<10)
	data := map[string]any{"command": command, "user": user}
	if err != nil {
		data["error"] = err.Error()
	} else {
		data["exit_code"] = res.ExitCode
	}
	m.event(s.ID, "exec", a, data)
	return res, err
}

// reap enforces time limits, keepalive expiration actions, idle disconnect
// and share expiry, and retries stuck transitions.
func (m *Manager) reap(ctx context.Context) {
	live, err := m.st.ListLiveSessions(ctx)
	if err != nil {
		m.log.Warn("reaper: list sessions", "err", err)
		return
	}
	now := time.Now()
	for _, s := range live {
		overTime := s.TimeLimitSeconds > 0 && now.After(s.CreatedAt.Add(time.Duration(s.TimeLimitSeconds)*time.Second))
		switch s.State {
		case store.StateReady:
			if overTime {
				m.log.Info("session time limit reached", "session", s.ID)
				_, _ = m.Terminate(ctx, s.ID, "time_limit", System)
				continue
			}
			r := policy.FromValues(s.ResolvedPolicy)
			if m.Tracker.Count(s.ID) == 0 && s.KeepaliveSeconds > 0 &&
				now.After(s.LastActivityAt.Add(time.Duration(s.KeepaliveSeconds)*time.Second)) {
				m.keepaliveExpired(ctx, s, r.String(policy.KeepaliveAction))
				continue
			}
			if idle := r.Int(policy.IdleDisconnect); idle > 0 && m.Tracker.Count(s.ID) > 0 {
				if last := m.Tracker.LastInput(s.ID); !last.IsZero() && now.Sub(last) > time.Duration(idle)*time.Second {
					m.log.Info("idle disconnect", "session", s.ID, "idle", now.Sub(last).Round(time.Second))
					m.streams.IdleCut(s.ID)
					m.streams.DisconnectSession(s.ID)
					m.event(s.ID, "idle_disconnect", System, map[string]any{"idle_seconds": int(now.Sub(last).Seconds())})
				}
			}
		case store.StatePaused, store.StateStopped:
			if overTime {
				m.log.Info("session time limit reached", "session", s.ID)
				_, _ = m.Terminate(ctx, s.ID, "time_limit", System)
			}
		case store.StateStopping:
			// Interrupted by a manager restart: finish the stop.
			if m.claim(s.ID) {
				m.goBackground(func() {
					defer m.release(s.ID)
					m.doStop(s.ID, deref(s.ContainerID), false)
				})
			}
		case store.StateStarting:
			if s.ReadyAt != nil && m.claim(s.ID) { // a restart of a stopped session was interrupted
				m.goBackground(func() {
					defer m.release(s.ID)
					m.doStart(s.ID)
				})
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
	m.expireShares(ctx)
	if n, err := m.st.DeleteExpiredAuthSessions(ctx); err == nil && n > 0 {
		m.log.Debug("expired logins removed", "count", n)
	}
	_ = m.st.DeleteExpiredFlows(ctx)
}

func (m *Manager) keepaliveExpired(ctx context.Context, s *store.Session, action string) {
	m.log.Info("session keepalive expired", "session", s.ID, "action", action)
	var err error
	switch action {
	case policy.ActionStop:
		_, err = m.Stop(ctx, s.ID, System, "keepalive_expired")
	case policy.ActionPause:
		_, err = m.Pause(ctx, s.ID, System, "keepalive_expired")
	default:
		_, err = m.Terminate(ctx, s.ID, "keepalive_expired", System)
	}
	if err != nil && !errors.Is(err, ErrWrongState) {
		m.log.Warn("keepalive action", "session", s.ID, "action", action, "err", err)
	}
}
