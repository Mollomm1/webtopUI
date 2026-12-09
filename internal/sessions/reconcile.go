package sessions

import (
	"context"
	"errors"

	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// Reconcile compares Docker with the database (PLAN §6.2) on every
// reachable host. On boot, launches that were interrupted by the restart
// are failed and cleaned up; at any time, containers and networks without
// a live session are removed, and ready sessions whose container vanished
// are marked as errors. Hosts that cannot be reached are skipped: their
// sessions are left alone until the host is back.
func (m *Manager) Reconcile(ctx context.Context, boot bool) error {
	live, err := m.st.ListAllLiveSessions(ctx)
	if err != nil {
		return err
	}
	byHost := map[string][]*store.Session{}
	for _, s := range live {
		byHost[s.HostID] = append(byHost[s.HostID], s)
	}
	drivers := map[string]*runtime.Driver{}
	if m.cl != nil {
		drivers = m.cl.Drivers()
	} else if m.rt != nil {
		drivers[store.LocalHostID] = m.rt
	}
	var errs []error
	for hostID, drv := range drivers {
		if err := m.reconcileHost(ctx, drv, byHost[hostID], boot); err != nil {
			errs = append(errs, err)
		}
	}
	// Sessions of hosts that were deleted: nothing is left of them.
	for hostID, ss := range byHost {
		if _, ok := drivers[hostID]; ok || !m.hostGone(ctx, hostID) {
			continue
		}
		for _, s := range ss {
			_ = m.st.SetEndReason(ctx, s.ID, "host_deleted")
			_ = m.st.MarkTerminated(ctx, s.ID, "host_deleted")
		}
	}
	return errors.Join(errs...)
}

// hostGone reports whether a host is no longer registered.
func (m *Manager) hostGone(ctx context.Context, hostID string) bool {
	if m.cl == nil {
		return false
	}
	_, err := m.st.GetHost(ctx, hostID)
	return errors.Is(err, store.ErrNotFound)
}

// ReconcileHost reconciles one host (an agent that just connected).
func (m *Manager) ReconcileHost(ctx context.Context, hostID string) error {
	drv, err := m.driver(hostID)
	if err != nil {
		return err
	}
	ss, err := m.st.HostSessions(ctx, hostID)
	if err != nil {
		return err
	}
	return m.reconcileHost(ctx, drv, ss, false)
}

func (m *Manager) reconcileHost(ctx context.Context, drv *runtime.Driver, live []*store.Session, boot bool) error {
	dc := drv.Docker()
	containers, err := dc.ContainerList(ctx, drv.ManagedFilter("session"))
	if err != nil {
		return err
	}
	networks, err := dc.NetworkList(ctx, drv.ManagedFilter("network"))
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
	// Without leadership a replica only repairs its own view (network
	// membership); the leader decides about other replicas' sessions.
	leader := m.leader()

	for _, s := range live {
		switch s.State {
		case store.StatePaused, store.StateStopped:
			if _, ok := running[s.ID]; !ok {
				if !leader {
					continue
				}
				msg := "container disappeared"
				m.log.Warn(s.State+" session lost its container", "session", s.ID)
				if changed, _ := m.st.SetState(ctx, s.ID, store.StateError, &msg, s.State); changed {
					m.invalidate(s.ID)
					_ = drv.Remove(ctx, "", deref(s.NetworkID))
				}
				continue
			}
			if err := drv.EnsureJoined(ctx, deref(s.NetworkID)); err != nil {
				m.log.Warn("rejoin session network", "session", s.ID, "err", err)
			}
		case store.StateReady, store.StateStaged:
			if st, ok := running[s.ID]; !ok || st != "running" {
				if !leader {
					continue
				}
				msg := "container stopped or disappeared"
				if !ok {
					msg = "container disappeared"
				}
				m.log.Warn("session lost its container", "session", s.ID, "state", s.State, "container_state", st)
				if s.State == store.StateStaged {
					m.dropStaged(ctx, s, "container_lost")
					continue
				}
				if changed, _ := m.st.SetState(ctx, s.ID, store.StateError, &msg, store.StateReady); changed {
					m.invalidate(s.ID)
					_ = drv.Remove(ctx, deref(s.ContainerID), deref(s.NetworkID))
				}
				continue
			}
			if err := drv.EnsureJoined(ctx, deref(s.NetworkID)); err != nil {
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
		case store.StateRequested, store.StatePulling, store.StateCreating, store.StateStarting, store.StateStaging:
			if !boot || launching[s.ID] || s.ReadyAt != nil {
				continue // a restart of a stopped session is resumed by the reaper
			}
			if s.OwnerReplica != "" && s.OwnerReplica != m.replicaID() && m.replicaAlive(ctx, s.OwnerReplica) {
				continue // another replica is building it
			}
			msg := "launch interrupted by a manager restart"
			if s.State == store.StateStaging {
				m.dropStaged(ctx, s, "interrupted")
				continue
			}
			if changed, _ := m.st.SetState(ctx, s.ID, store.StateError, &msg, store.RunningStates...); changed {
				_ = drv.Remove(ctx, drv.ContainerName(s.ID), deref(s.NetworkID))
			}
		case store.StateTerminating:
			if leader {
				m.goBackground(func() { m.cleanup(s.ID) })
			}
		}
	}
	if !leader {
		return nil
	}

	// Orphans: Docker objects whose session is not live (or not ours anymore).
	alive := func(sid string) bool {
		s, ok := bySession[sid]
		return launching[sid] || (ok && (s.Running() || s.State == store.StateTerminating ||
			s.State == store.StateStaging || s.State == store.StateStaged))
	}
	for _, c := range containers {
		sid := c.Labels[runtime.LabelSessionID]
		if alive(sid) || m.launchingElsewhere(ctx, sid) {
			continue
		}
		m.log.Info("removing orphan session container", "host", drv.HostID(), "container", c.Names, "session", sid)
		_ = dc.ContainerRemove(ctx, c.ID)
	}
	for _, n := range networks {
		sid := n.Labels[runtime.LabelSessionID]
		if alive(sid) || m.launchingElsewhere(ctx, sid) {
			continue
		}
		m.log.Info("removing orphan session network", "host", drv.HostID(), "network", n.Name, "session", sid)
		_ = drv.Remove(ctx, "", n.ID)
	}
	m.reapStorageSidecars(ctx, drv, alive)
	return nil
}

// launchingElsewhere reports whether a session row created after the list
// above exists (another replica started launching it meanwhile).
func (m *Manager) launchingElsewhere(ctx context.Context, sid string) bool {
	if sid == "" {
		return false
	}
	s, err := m.st.GetSession(ctx, sid)
	return err == nil && s.State != store.StateTerminated
}

// replicaAlive reports whether a manager replica is still heartbeating.
func (m *Manager) replicaAlive(ctx context.Context, id string) bool {
	if m.cl == nil {
		return false
	}
	reps, err := m.cl.Replicas(ctx)
	if err != nil {
		return true // unknown: assume alive
	}
	for _, r := range reps {
		if r.ID == id {
			return true
		}
	}
	return false
}
