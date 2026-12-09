package sessions

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"webtopui/internal/cluster"
	"webtopui/internal/policy"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// SetCluster connects the Docker hosts (set once at start). Without a
// cluster the manager drives only its own Docker host.
// It registers the leader's takeover, so call it before the cluster starts.
func (m *Manager) SetCluster(c *cluster.Cluster) {
	m.cl = c
	m.started = make(chan struct{})
	// Once per leadership term (the interval only bounds a very long term).
	c.OnLeader("sessions-takeover", 1000*time.Hour, func(ctx context.Context) {
		select {
		case <-m.started:
		case <-ctx.Done():
			return
		}
		m.takeover(ctx)
	})
}

// Cluster is the cluster the manager places sessions in (nil in tests).
func (m *Manager) Cluster() *cluster.Cluster { return m.cl }

// ErrNoDocker means no Docker host can be reached for the operation.
var ErrNoDocker = errors.New("no Docker host is reachable")

// driver returns the driver of a host ("" = the local host).
func (m *Manager) driver(hostID string) (*runtime.Driver, error) {
	if m.cl != nil {
		return m.cl.Driver(hostID)
	}
	if m.rt == nil {
		return nil, ErrNoDocker
	}
	return m.rt, nil
}

// sdriver returns the driver of a session's host.
func (m *Manager) sdriver(s *store.Session) (*runtime.Driver, error) { return m.driver(s.HostID) }

// anyDriver returns the local host's driver, else any reachable host's
// (image pulls that pin a digest, runtime checks, network lists).
func (m *Manager) anyDriver() (*runtime.Driver, error) {
	if m.rt != nil {
		return m.rt, nil
	}
	if m.cl != nil {
		for _, d := range m.cl.Drivers() {
			return d, nil
		}
	}
	return nil, ErrNoDocker
}

// Runtime is the local host's driver, else any reachable host's (nil when
// none is reachable).
func (m *Manager) Runtime() *runtime.Driver {
	d, _ := m.anyDriver()
	return d
}

// leader reports whether this replica runs the cluster-wide loops.
func (m *Manager) leader() bool { return m.cl == nil || m.cl.IsLeader() }

// replicaID names this replica ("" without a cluster).
func (m *Manager) replicaID() string {
	if m.cl == nil {
		return ""
	}
	return m.cl.ReplicaID()
}

// transports are HTTP transports to session containers, per host driver.
type transports struct {
	mu sync.Mutex
	m  map[*runtime.Driver]http.RoundTripper
}

func (t *transports) get(d *runtime.Driver) http.RoundTripper {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = map[*runtime.Driver]http.RoundTripper{}
	}
	if rt, ok := t.m[d]; ok {
		return rt
	}
	if len(t.m) > 256 { // drivers of reconnected agents replace old ones
		t.m = map[*runtime.Driver]http.RoundTripper{}
	}
	rt := d.NewTransport()
	t.m[d] = rt
	return rt
}

// httpClient is an HTTP client to a session's container.
func (m *Manager) httpClient(s *store.Session, timeout time.Duration) (*http.Client, error) {
	d, err := m.sdriver(s)
	if err != nil {
		return nil, err
	}
	return &http.Client{Timeout: timeout, Transport: m.tr.get(d)}, nil
}

// placement decides where a new session runs.
func (m *Manager) placement(ctx context.Context, ws *store.Workspace, r policy.Resolved, userID, zoneChoice string,
	profileVolume string) (hostID string, zoneID *string, err error) {
	if m.cl == nil {
		return store.LocalHostID, nil, nil
	}
	req := cluster.PlaceRequest{WorkspaceID: ws.ID, Digest: deref(ws.ImageDigest), CPUCores: ws.CPUCores,
		MemoryMB: ws.MemoryMB, GPU: ws.GPU, Runtime: ws.Runtime, HostLabels: ws.HostLabels}
	req.Zones = m.zonePreference(r, zoneChoice)
	req.StrictZone = r.Bool(policy.ZoneRestrict) && r.String(policy.Zone) != ""
	if profileVolume != "" {
		h, err := m.profileHost(ctx, userID, ws, profileVolume)
		if err != nil {
			return "", nil, err
		}
		req.Host = h
	}
	h, err := m.cl.Place(ctx, req)
	if err != nil {
		return "", nil, err
	}
	z := h.ZoneID
	return h.ID, &z, nil
}

// zonePreference orders the zones to try: the user's choice (when the
// policy lets users choose), the policy zone, then the replica's zone.
func (m *Manager) zonePreference(r policy.Resolved, choice string) []string {
	var zones []string
	add := func(z string) {
		if z == "" {
			return
		}
		for _, x := range zones {
			if x == z {
				return
			}
		}
		zones = append(zones, z)
	}
	pz := r.String(policy.Zone)
	if choice != "" && r.Bool(policy.ZoneUserChoice) && (!r.Bool(policy.ZoneRestrict) || pz == "" || choice == pz) {
		add(choice)
	}
	add(pz)
	if m.cl != nil && m.cl.ZoneID() != nil && !(r.Bool(policy.ZoneRestrict) && pz != "") {
		add(*m.cl.ZoneID())
	}
	return zones
}

// profileHost is the host a launch with a persistent profile must use (""
// = any): the host of the volume for host profiles; for roaming (S3)
// profiles only while S3 has no up-to-date copy (never uploaded, or the
// last upload failed). Profiles made before hosts existed live on the
// local host.
func (m *Manager) profileHost(ctx context.Context, userID string, ws *store.Workspace, volume string) (string, error) {
	p, err := m.st.GetProfile(ctx, userID, ws.ID)
	if err == nil {
		pin := p.HostID != "" && (!m.roamingOn(ctx, ws) || p.Storage != store.ProfileStorageS3 ||
			p.Version == 0 || p.Status == "error")
		if !pin {
			return "", nil
		}
		if _, herr := m.st.GetHost(ctx, p.HostID); herr == nil {
			return p.HostID, nil
		}
		return "", nil // the host was deleted: start over
	}
	if !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	if m.rt != nil && m.hasVolume(ctx, m.rt, userID, volume) {
		_ = m.st.TouchProfile(ctx, userID, ws.ID, store.ProfileStorageHost, m.rt.HostID())
		return m.rt.HostID(), nil
	}
	return "", nil
}
