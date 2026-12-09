package sessions

import (
	"context"
	"errors"
	"fmt"
	"net/netip"

	"webtopui/internal/egress"
	"webtopui/internal/store"
)

// egressControlled reports whether a session's traffic must go through the
// egress proxy (a web filter or an egress gateway applies).
func egressControlled(s *store.Session) bool {
	return s.WebFilterID != nil || s.EgressGatewayID != nil
}

// checkEgressNetworks refuses extra Docker networks that would give a
// controlled session a route around the proxy (fail closed).
func (m *Manager) checkEgressNetworks(ctx context.Context, networks []string) error {
	for _, n := range networks {
		info, err := m.rt.Docker().NetworkInspect(ctx, n)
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
func (m *Manager) egressPlan(ctx context.Context, s *store.Session, netID string) (*egress.Plan, error) {
	if m.egress == nil {
		return nil, errors.New("web filtering and egress gateways are not available on this server")
	}
	host, err := m.rt.ManagerAddr(ctx, netID)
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
	m.egress.Register(egress.Registration{SessionID: s.ID, UserID: s.UserID, Username: s.Username, Addr: addr,
		FilterID: deref(s.WebFilterID), GatewayID: deref(s.EgressGatewayID)})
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
	live, err := m.st.SessionsInStates(ctx, store.StateStarting, store.StateReady, store.StatePaused)
	if err != nil {
		m.log.Warn("egress: list sessions", "err", err)
		return
	}
	for _, s := range live {
		m.registerEgress(s)
	}
}
