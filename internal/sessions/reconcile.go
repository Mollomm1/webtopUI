package sessions

import (
	"context"

	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// Reconcile compares Docker with the database (PLAN §6.2). On boot, launches
// that were interrupted by the restart are failed and cleaned up; at any
// time, containers and networks without a live session are removed, and
// ready sessions whose container vanished are marked as errors.
func (m *Manager) Reconcile(ctx context.Context, boot bool) error {
	dc := m.rt.Docker()
	containers, err := dc.ContainerList(ctx, m.rt.ManagedFilter("session"))
	if err != nil {
		return err
	}
	networks, err := dc.NetworkList(ctx, m.rt.ManagedFilter("network"))
	if err != nil {
		return err
	}
	live, err := m.st.ListLiveSessions(ctx)
	if err != nil {
		return err
	}
	bySession := map[string]*store.Session{}
	for _, s := range live {
		bySession[s.ID] = s
	}
	running := map[string]string{} // session id → container state
	for _, c := range containers {
		running[c.Labels[runtime.LabelSessionID]] = c.State
	}

	m.mu.Lock()
	launching := map[string]bool{}
	for id := range m.launches {
		launching[id] = true
	}
	m.mu.Unlock()

	for _, s := range live {
		switch s.State {
		case store.StatePaused, store.StateStopped:
			if _, ok := running[s.ID]; !ok {
				msg := "container disappeared"
				m.log.Warn(s.State+" session lost its container", "session", s.ID)
				if changed, _ := m.st.SetState(ctx, s.ID, store.StateError, &msg, s.State); changed {
					m.invalidate(s.ID)
					_ = m.rt.Remove(ctx, "", deref(s.NetworkID))
				}
				continue
			}
			if err := m.rt.EnsureJoined(ctx, deref(s.NetworkID)); err != nil {
				m.log.Warn("rejoin session network", "session", s.ID, "err", err)
			}
		case store.StateReady:
			if st, ok := running[s.ID]; !ok || st != "running" {
				msg := "container stopped or disappeared"
				if !ok {
					msg = "container disappeared"
				}
				m.log.Warn("ready session lost its container", "session", s.ID, "container_state", st)
				if changed, _ := m.st.SetState(ctx, s.ID, store.StateError, &msg, store.StateReady); changed {
					m.invalidate(s.ID)
					_ = m.rt.Remove(ctx, deref(s.ContainerID), deref(s.NetworkID))
				}
				continue
			}
			if err := m.rt.EnsureJoined(ctx, deref(s.NetworkID)); err != nil {
				m.log.Warn("rejoin session network", "session", s.ID, "err", err)
			}
			// The IP can change if Docker restarted the container's networking.
			if c, err := dc.ContainerInspect(ctx, deref(s.ContainerID)); err == nil {
				for _, n := range c.NetworkSettings.Networks {
					if n.NetworkID == deref(s.NetworkID) && n.IPAddress != "" && n.IPAddress != deref(s.ContainerIP) {
						ip := n.IPAddress
						_ = m.st.SetSessionContainer(ctx, s.ID, nil, nil, &ip)
						m.invalidate(s.ID)
					}
				}
			}
		case store.StateRequested, store.StatePulling, store.StateCreating, store.StateStarting:
			if !boot || launching[s.ID] || s.ReadyAt != nil {
				continue // a restart of a stopped session is resumed by the reaper
			}
			msg := "launch interrupted by a manager restart"
			if changed, _ := m.st.SetState(ctx, s.ID, store.StateError, &msg, store.RunningStates...); changed {
				_ = m.rt.Remove(ctx, m.rt.ContainerName(s.ID), deref(s.NetworkID))
			}
		case store.StateTerminating:
			m.goBackground(func() { m.cleanup(s.ID) })
		}
	}

	// Orphans: Docker objects whose session is not live (or not ours anymore).
	for _, c := range containers {
		sid := c.Labels[runtime.LabelSessionID]
		if s, ok := bySession[sid]; ok && (s.Running() || s.State == store.StateTerminating) {
			continue
		}
		if launching[sid] {
			continue
		}
		m.log.Info("removing orphan session container", "container", c.Names, "session", sid)
		_ = dc.ContainerRemove(ctx, c.ID)
	}
	for _, n := range networks {
		sid := n.Labels[runtime.LabelSessionID]
		if s, ok := bySession[sid]; ok && (s.Running() || s.State == store.StateTerminating) {
			continue
		}
		if launching[sid] {
			continue
		}
		m.log.Info("removing orphan session network", "network", n.Name, "session", sid)
		_ = m.rt.Remove(ctx, "", n.ID)
	}
	return nil
}
