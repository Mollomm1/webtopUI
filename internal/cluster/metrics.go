package cluster

import (
	"context"
	"time"

	"webtopui/internal/store"
)

// MetricsKeep is how long host samples are kept.
const MetricsKeep = 7 * 24 * time.Hour

// EnableMetrics registers the host sampling loop (one sample a minute per
// online host, leader only).
func (c *Cluster) EnableMetrics() {
	c.OnLeader("host-metrics", time.Minute, c.sample)
}

func (c *Cluster) sample(ctx context.Context) {
	hosts, err := c.Hosts(ctx)
	if err != nil {
		return
	}
	loads, err := c.st.HostLoads(ctx)
	if err != nil {
		return
	}
	now := time.Now().UTC().Truncate(time.Minute)
	for _, h := range hosts {
		if !h.Online {
			continue
		}
		n := 0
		if l := loads[h.ID]; l != nil {
			n = l.Sessions
		}
		_ = c.st.AddHostMetric(ctx, store.HostMetric{HostID: h.ID, TS: now, CPU: h.Stats.CPUUsage,
			MemUsed: h.Stats.MemUsed, MemTotal: h.Stats.MemTotal, DiskUsed: h.Stats.DiskUsed,
			DiskTotal: h.Stats.DiskTotal, Sessions: n})
	}
	if now.Minute() == 0 {
		_ = c.st.PurgeHostMetrics(ctx, MetricsKeep)
		_ = c.st.PurgeJoinTokens(ctx)
		_ = c.st.PurgeTickets(ctx)
	}
}

// HostGauge is one host's values for /metrics.
type HostGauge struct {
	ID, Name, Zone, Kind, State string
	Online, Connected           bool
	CPUUsage                    float64
	MemUsed, MemTotal           int64
	DiskUsed, DiskTotal         int64
	Sessions                    int
	GPUs                        int
}

// Gauges returns every host's current values.
func (c *Cluster) Gauges(ctx context.Context) ([]HostGauge, error) {
	hosts, err := c.Hosts(ctx)
	if err != nil {
		return nil, err
	}
	loads, err := c.st.HostLoads(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]HostGauge, 0, len(hosts))
	for _, h := range hosts {
		g := HostGauge{ID: h.ID, Name: h.Name, Zone: h.ZoneName, Kind: h.Kind, State: h.State, Online: h.Online,
			Connected: h.Connected, CPUUsage: h.Stats.CPUUsage, MemUsed: h.Stats.MemUsed, MemTotal: h.Stats.MemTotal,
			DiskUsed: h.Stats.DiskUsed, DiskTotal: h.Stats.DiskTotal, GPUs: len(h.Stats.GPUs)}
		if l := loads[h.ID]; l != nil {
			g.Sessions = l.Sessions
		}
		out = append(out, g)
	}
	return out, nil
}
