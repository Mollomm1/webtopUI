package sessions

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"webtopui/internal/cluster"
	"webtopui/internal/config"
	"webtopui/internal/store"
)

// presenceEvery is how often a replica publishes its open streams.
const presenceEvery = 5 * time.Second

// publishPresence shares this replica's open streams and reads the others'.
func (m *Manager) publishPresence(ctx context.Context) {
	conns, inputs := m.Tracker.Local()
	if err := m.st.SetStreamPresence(ctx, m.replicaID(), conns, inputs); err != nil {
		m.log.Debug("stream presence", "err", err)
		return
	}
	remote, rin, err := m.st.RemoteStreams(ctx, m.replicaID(), 30*time.Second)
	if err != nil {
		return
	}
	m.Tracker.SetRemote(remote, rin)
}

// busOp is a sessions message between replicas.
type busOp struct {
	Op string `json:"op"`
}

// publish tells the other replicas about a change (no-op without a cluster).
func (m *Manager) publish(op, id string) {
	if m.cl == nil {
		return
	}
	b, _ := json.Marshal(busOp{Op: op})
	m.cl.Bus().Publish(cluster.Message{Kind: "sessions", ID: id, Data: b})
}

// onBus applies another replica's change.
func (m *Manager) onBus(msg cluster.Message) {
	var op busOp
	_ = json.Unmarshal(msg.Data, &op)
	switch op.Op {
	case "profile_storage":
		m.forgetProfileStorage()
	case "zones":
		m.zones.forget()
	case "staging":
		if m.leader() {
			m.RefreshStaging()
		}
	}
}

// ---- zones and their gateways ----

type zoneCache struct {
	mu sync.Mutex
	at time.Time
	zs map[string]*store.Zone
}

func (z *zoneCache) forget() {
	z.mu.Lock()
	z.at = time.Time{}
	z.mu.Unlock()
}

// zone returns a zone (cached 30 s; nil when unknown).
func (m *Manager) zone(ctx context.Context, id string) *store.Zone {
	zs := m.zoneMap(ctx)
	return zs[id]
}

func (m *Manager) zoneMap(ctx context.Context) map[string]*store.Zone {
	m.zones.mu.Lock()
	defer m.zones.mu.Unlock()
	if m.zones.zs != nil && time.Since(m.zones.at) < 30*time.Second {
		return m.zones.zs
	}
	list, err := m.st.ListZones(ctx)
	if err != nil {
		return m.zones.zs
	}
	zs := map[string]*store.Zone{}
	for _, z := range list {
		zs[z.ID] = z
	}
	m.zones.zs, m.zones.at = zs, time.Now()
	return zs
}

// ZonesChanged drops cached zones here and on the other replicas.
func (m *Manager) ZonesChanged() {
	m.zones.forget()
	m.publish("zones", "")
}

// gatewayOf is the public URL a zone's sessions are served from (nil = the manager's).
func (m *Manager) gatewayOf(ctx context.Context, zoneID *string) *url.URL {
	if zoneID == nil {
		return nil
	}
	z := m.zone(ctx, *zoneID)
	if z == nil || z.PublicURL == "" {
		return nil
	}
	u, err := url.Parse(z.PublicURL)
	if err != nil || u.Host == "" {
		return nil
	}
	return u
}

// sessionDomainOf is the session domain of a zone ("" = the manager's).
func (m *Manager) sessionDomainOf(ctx context.Context, zoneID *string) string {
	if zoneID == nil {
		return ""
	}
	if z := m.zone(ctx, *zoneID); z != nil {
		return zoneSessionDomain(z)
	}
	return ""
}

// zoneSessionDomain is a zone's session domain: as set, or the host name
// of its public URL (as the manager's defaults to its own), or "".
func zoneSessionDomain(z *store.Zone) string {
	d := z.SessionDomain
	if d == "" && z.PublicURL != "" {
		if u, err := url.Parse(z.PublicURL); err == nil {
			d = u.Hostname()
		}
	}
	return strings.ToLower(strings.TrimSuffix(d, "."))
}

// SessionOrigin is the browser origin of a session: its zone's gateway
// when the zone has one, else the manager's (Config.SessionOrigin).
func (m *Manager) SessionOrigin(ctx context.Context, s *store.Session) string {
	gw := m.gatewayOf(ctx, s.ZoneID)
	dom := m.sessionDomainOf(ctx, s.ZoneID)
	if gw == nil && dom == "" {
		return m.cfg.SessionOrigin(s.ID)
	}
	scheme, port := m.cfg.Public.Scheme, m.cfg.Public.Port()
	host := m.cfg.Public.Host
	if gw != nil {
		scheme, port, host = gw.Scheme, gw.Port(), gw.Host
	}
	if m.cfg.Routing.Mode == config.RoutingPath {
		return scheme + "://" + host
	}
	if dom == "" {
		dom = m.cfg.Routing.SessionDomain
	}
	h := s.ID + "." + dom
	if port != "" {
		h = net.JoinHostPort(h, port)
	}
	return scheme + "://" + h
}

// SessionDomains are the session domains of every zone besides the
// manager's own (subdomain routing), for the gateway.
func (m *Manager) SessionDomains(ctx context.Context) []string {
	var out []string
	for _, z := range m.zoneMap(ctx) {
		if d := zoneSessionDomain(z); d != "" && d != m.cfg.Routing.SessionDomain {
			out = append(out, d)
		}
	}
	return out
}

// ConnectOrigin is the origin of a session's connect link when its zone
// has its own gateway ("" = the manager's).
func (m *Manager) ConnectOrigin(ctx context.Context, id string) string {
	s, err := m.st.GetSession(ctx, id)
	if err != nil || (m.gatewayOf(ctx, s.ZoneID) == nil && m.sessionDomainOf(ctx, s.ZoneID) == "") {
		return ""
	}
	return m.SessionOrigin(ctx, s)
}
