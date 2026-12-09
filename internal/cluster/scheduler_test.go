package cluster

import (
	"errors"
	"strings"
	"testing"

	"webtopui/internal/hoststats"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

func host(id, zone string, mut ...func(*Host)) *Host {
	h := &Host{Host: &store.Host{ID: id, Name: id, Kind: "agent", ZoneID: zone, State: store.HostActive,
		Labels: map[string]string{}}, Online: true, Connected: true,
		Stats: hoststats.Status{CPUs: 8, MemTotal: 32 << 30}}
	for _, f := range mut {
		f(h)
	}
	return h
}

func load(sessions int, cpu float64, mem int64) *store.HostLoad {
	return &store.HostLoad{Sessions: sessions, CPUCores: cpu, MemoryMB: mem, Workspace: map[string]int{}}
}

func place(t *testing.T, hosts []*Host, loads map[string]*store.HostLoad, req PlaceRequest, s SchedulerSettings) (string, []Rejection) {
	t.Helper()
	if s.Strategy == "" {
		s.Strategy = StrategySpread
	}
	h, rej := Place(hosts, loads, req, s)
	if h == nil {
		return "", rej
	}
	return h.ID, rej
}

func TestPlaceSpreadAndBinpack(t *testing.T) {
	hosts := []*Host{host("a", "z1"), host("b", "z1"), host("c", "z1")}
	loads := map[string]*store.HostLoad{"a": load(3, 6, 6144), "b": load(1, 2, 2048), "c": load(2, 4, 4096)}
	req := PlaceRequest{CPUCores: 2, MemoryMB: 2048}
	if got, _ := place(t, hosts, loads, req, SchedulerSettings{Strategy: StrategySpread}); got != "b" {
		t.Errorf("spread chose %q, want the least loaded host b", got)
	}
	if got, _ := place(t, hosts, loads, req, SchedulerSettings{Strategy: StrategyBinpack}); got != "a" {
		t.Errorf("binpack chose %q, want the busiest host a", got)
	}
	// Without resource limits, the session count decides.
	loads = map[string]*store.HostLoad{"a": load(5, 0, 0), "b": load(2, 0, 0), "c": load(9, 0, 0)}
	if got, _ := place(t, hosts, loads, PlaceRequest{}, SchedulerSettings{}); got != "b" {
		t.Errorf("spread by count chose %q, want b", got)
	}
	if got, _ := place(t, hosts, loads, PlaceRequest{}, SchedulerSettings{Strategy: StrategyBinpack}); got != "c" {
		t.Errorf("binpack by count chose %q, want c", got)
	}
	// Ties break by name, so placement is deterministic.
	if got, _ := place(t, hosts, nil, PlaceRequest{}, SchedulerSettings{}); got != "a" {
		t.Errorf("tie chose %q, want a", got)
	}
}

func TestPlaceFilters(t *testing.T) {
	gpuHost := host("gpu", "z1", func(h *Host) {
		h.Stats.GPUs = []hoststats.GPU{{Kind: "dri", Device: "/dev/dri/renderD128"}}
		h.SessionsPerGPU = 2
	})
	nv := host("nv", "z1", func(h *Host) {
		h.Stats.GPUs = []hoststats.GPU{{Kind: "nvidia", Device: "0"}}
		h.Stats.Runtimes = []string{"runc", runtime.NvidiaRuntime}
	})
	tests := []struct {
		name   string
		hosts  []*Host
		loads  map[string]*store.HostLoad
		req    PlaceRequest
		want   string
		reason string // expected rejection of the first host when want == ""
	}{
		{name: "offline", hosts: []*Host{host("a", "z1", func(h *Host) { h.Online = false })}, reason: "offline"},
		{name: "not connected here", hosts: []*Host{host("a", "z1", func(h *Host) { h.Connected = false })},
			reason: "not connected"},
		{name: "draining", hosts: []*Host{host("a", "z1", func(h *Host) { h.State = store.HostDraining })},
			reason: "draining"},
		{name: "disabled", hosts: []*Host{host("a", "z1", func(h *Host) { h.State = store.HostDisabled })},
			reason: "disabled"},
		{name: "revoked", hosts: []*Host{host("a", "z1", func(h *Host) { h.Revoked = true })}, reason: "revoked"},
		{name: "label value", hosts: []*Host{host("a", "z1", func(h *Host) { h.Labels["ssd"] = "no" }),
			host("b", "z1", func(h *Host) { h.Labels["ssd"] = "yes" })},
			req: PlaceRequest{HostLabels: map[string]string{"ssd": "yes"}}, want: "b"},
		{name: "label wildcard", hosts: []*Host{host("a", "z1"), host("b", "z1", func(h *Host) { h.Labels["gpu"] = "x" })},
			req: PlaceRequest{HostLabels: map[string]string{"gpu": "*"}}, want: "b"},
		{name: "missing label", hosts: []*Host{host("a", "z1")},
			req: PlaceRequest{HostLabels: map[string]string{"ssd": "yes"}}, reason: "lacks label ssd=yes"},
		{name: "dri gpu", hosts: []*Host{host("a", "z1"), gpuHost}, req: PlaceRequest{GPU: runtime.GPUDRI}, want: "gpu"},
		{name: "gpu sharing limit", hosts: []*Host{gpuHost}, loads: map[string]*store.HostLoad{"gpu": {Sessions: 2, GPUs: 2}},
			req: PlaceRequest{GPU: runtime.GPUDRI}, reason: "fully shared"},
		{name: "nvidia needs runtime", hosts: []*Host{host("a", "z1", func(h *Host) {
			h.Stats.GPUs = []hoststats.GPU{{Kind: "nvidia", Device: "0"}}
		}), nv}, req: PlaceRequest{GPU: runtime.GPUNvidia}, want: "nv"},
		{name: "runtime", hosts: []*Host{host("a", "z1"), host("b", "z1", func(h *Host) { h.Stats.Runtimes = []string{"runsc"} })},
			req: PlaceRequest{Runtime: "runsc"}, want: "b"},
		{name: "max sessions", hosts: []*Host{host("a", "z1", func(h *Host) { h.MaxSessions = 2 })},
			loads: map[string]*store.HostLoad{"a": load(2, 0, 0)}, reason: "full (2 sessions)"},
		{name: "cpu overcommit", hosts: []*Host{host("a", "z1", func(h *Host) { h.CPUOvercommit = 1 })},
			loads: map[string]*store.HostLoad{"a": load(3, 7, 0)}, req: PlaceRequest{CPUCores: 2}, reason: "CPU fully committed"},
		{name: "cpu overcommit fits exactly", hosts: []*Host{host("a", "z1", func(h *Host) { h.CPUOvercommit = 1 })},
			loads: map[string]*store.HostLoad{"a": load(3, 6, 0)}, req: PlaceRequest{CPUCores: 2}, want: "a"},
		{name: "memory overcommit", hosts: []*Host{host("a", "z1", func(h *Host) { h.MemoryOvercommit = 1.5 })},
			loads: map[string]*store.HostLoad{"a": load(3, 0, 47<<10)}, req: PlaceRequest{MemoryMB: 2048},
			reason: "memory fully committed"},
		{name: "pinned profile host", hosts: []*Host{host("a", "z1"), host("b", "z1")},
			loads: map[string]*store.HostLoad{"b": load(9, 0, 0)}, req: PlaceRequest{Host: "b"}, want: "b"},
		{name: "excluded after failure", hosts: []*Host{host("a", "z1"), host("b", "z1")},
			req: PlaceRequest{Exclude: map[string]bool{"a": true}}, want: "b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, rej := place(t, tt.hosts, tt.loads, tt.req, SchedulerSettings{})
			if got != tt.want {
				t.Fatalf("placed on %q, want %q (rejections %+v)", got, tt.want, rej)
			}
			if tt.want == "" {
				if len(rej) == 0 || !strings.Contains(rej[0].Reason, tt.reason) {
					t.Fatalf("rejections %+v, want reason containing %q", rej, tt.reason)
				}
			}
		})
	}
}

func TestPlaceZonesAndImageCache(t *testing.T) {
	hosts := []*Host{
		host("eu1", "eu", func(h *Host) { h.Stats.Images = []string{"lscr.io/x@sha256:aaa"} }),
		host("eu2", "eu"),
		host("us1", "us"),
	}
	loads := map[string]*store.HostLoad{"eu1": load(5, 0, 0), "eu2": load(0, 0, 0), "us1": load(0, 0, 0)}

	// The preferred zone wins over load; within it a cached image wins over load.
	req := PlaceRequest{Zones: []string{"eu"}, Digest: "sha256:aaa"}
	if got, _ := place(t, hosts, loads, req, SchedulerSettings{}); got != "eu1" {
		t.Errorf("chose %q, want eu1 (zone, then cached image)", got)
	}
	if got, _ := place(t, hosts, loads, req, SchedulerSettings{IgnoreImageCache: true}); got != "eu2" {
		t.Errorf("ignoring the cache chose %q, want eu2", got)
	}
	// Preference falls back to other zones when the preferred one is full.
	full := []*Host{host("eu1", "eu", func(h *Host) { h.State = store.HostDraining }), host("us1", "us")}
	if got, _ := place(t, full, nil, PlaceRequest{Zones: []string{"eu"}}, SchedulerSettings{}); got != "us1" {
		t.Errorf("fallback chose %q, want us1", got)
	}
	// Strict zones do not fall back.
	got, rej := place(t, full, nil, PlaceRequest{Zones: []string{"eu"}, StrictZone: true}, SchedulerSettings{})
	if got != "" || len(rej) != 2 {
		t.Fatalf("strict zone placed on %q (rejections %+v)", got, rej)
	}
	var reasons []string
	for _, r := range rej {
		reasons = append(reasons, r.Reason)
	}
	if !strings.Contains(strings.Join(reasons, ";"), "not in the session's zone") {
		t.Errorf("rejections %v lack the zone reason", reasons)
	}
	// Several preferred zones are tried in order.
	if got, _ := place(t, hosts, loads, PlaceRequest{Zones: []string{"us", "eu"}}, SchedulerSettings{}); got != "us1" {
		t.Errorf("chose %q, want us1 (first preferred zone)", got)
	}
}

func TestNoHostError(t *testing.T) {
	err := error(&NoHostError{Rejections: []Rejection{{HostID: "a", Name: "alpha", Reason: "offline"},
		{HostID: "b", Name: "beta", Reason: "draining"}}})
	if !errors.Is(err, ErrNoHost) {
		t.Error("NoHostError does not match ErrNoHost")
	}
	if msg := err.Error(); !strings.Contains(msg, "alpha: offline") || !strings.Contains(msg, "beta: draining") {
		t.Errorf("message %q lacks the reasons", msg)
	}
	if msg := (&NoHostError{}).Error(); !strings.Contains(msg, "no Docker host is registered") {
		t.Errorf("empty message %q", msg)
	}
}
