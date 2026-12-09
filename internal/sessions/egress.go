package sessions

import (
	"context"
	"errors"
	"fmt"
	"net/netip"

	"webtopui/internal/egress"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// egressControlled reports whether a session's traffic must go through the
// egress proxy (a web filter or an egress gateway applies).
func egressControlled(s *store.Session) bool {
	return s.WebFilterID != nil || s.EgressGatewayID != nil
}

// checkEgressNetworks refuses extra Docker networks that would give a
// controlled session a route around the proxy (fail closed).
func (m *Manager) checkEgressNetworks(ctx context.Context, drv *runtime.Driver, networks []string) error {
	for _, n := range networks {
		info, err := drv.Docker().NetworkInspect(ctx, n)
		if err != nil {
			return fmt.Errorf("network %s: %w", n, err)
		}
		if !info.Internal {
			return fmt.Errorf("the workspace joins Docker network %q, which has a route out; web filtering and egress gateways cannot be enforced (use internal networks only)", n)
		}
	}
	return nil
}

// egressPlan asks the egress proxy what the container needs.
func (m *Manager) egressPlan(ctx context.Context, drv *runtime.Driver, s *store.Session, netID string) (*egress.Plan, error) {
	if m.egress == nil {
		return nil, errors.New("web filtering and egress gateways are not available on this server")
	}
	// On an agent's host, the agent relays the proxy and DNS ports.
	host, err := drv.ManagerAddr(ctx, netID)
	if err != nil {
		return nil, fmt.Errorf("manager address on the session network: %w", err)
	}
	return m.egress.Plan(ctx, egress.LaunchSpec{SessionID: s.ID, FilterID: deref(s.WebFilterID),
		GatewayID: deref(s.EgressGatewayID), ProxyHost: host})
}

// registerEgress lets a controlled session's current address use the proxy.
func (m *Manager) registerEgress(s *store.Session) {
	if m.egress == nil || !egressControlled(s) {
		return
	}
	addr, err := netip.ParseAddr(deref(s.ContainerIP))
	if err != nil {
		return
	}
	m.egress.Register(egressRegistration(s, addr))
}

func egressRegistration(s *store.Session, addr netip.Addr) egress.Registration {
	return egress.Registration{SessionID: s.ID, UserID: s.UserID, Username: s.Username, HostID: s.HostID,
		Addr: addr, FilterID: deref(s.WebFilterID), GatewayID: deref(s.EgressGatewayID)}
}

// EgressSession finds the controlled session at an address of a host (for
// sessions another replica launched); nil when there is none.
func (m *Manager) EgressSession(ctx context.Context, hostID string, addr netip.Addr) (*egress.Registration, error) {
	s, err := m.st.SessionByHostAddr(ctx, hostID, addr.String())
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil || !egressControlled(s) {
		return nil, err
	}
	r := egressRegistration(s, addr)
	return &r, nil
}

// registerEgressHost registers the controlled sessions of a host.
func (m *Manager) registerEgressHost(ctx context.Context, hostID string) {
	if m.egress == nil {
		return
	}
	ss, err := m.st.HostSessions(ctx, hostID)
	if err != nil {
		return
	}
	for _, s := range ss {
		if s.State == store.StateStarting || s.State == store.StateReady || s.State == store.StatePaused ||
			s.State == store.StateStaged {
			m.registerEgress(s)
		}
	}
}

// unregisterEgress forgets a session in the proxy.
func (m *Manager) unregisterEgress(id string) {
	if m.egress != nil {
		m.egress.Unregister(id)
	}
}

// registerEgressAll registers running controlled sessions at start.
func (m *Manager) registerEgressAll(ctx context.Context) {
	if m.egress == nil {
		return
	}
	live, err := m.st.SessionsInStates(ctx, store.StateStarting, store.StateReady, store.StatePaused, store.StateStaged)
	if err != nil {
		m.log.Warn("egress: list sessions", "err", err)
		return
	}
	for _, s := range live {
		m.registerEgress(s)
	}
}
