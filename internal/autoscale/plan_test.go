package autoscale

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPlan(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	// online managed host with free slots and sessions
	busy := func(id string, free int) HostView {
		return HostView{ID: id, Managed: true, Online: true, Sessions: 2, FreeSlots: free, CreatedAt: ago(time.Hour)}
	}
	idle := func(id string, free int, empty time.Duration) HostView {
		return HostView{ID: id, Managed: true, Online: true, FreeSlots: free, EmptySince: ago(empty), CreatedAt: ago(2 * time.Hour)}
	}
	pending := func(id string, age time.Duration) HostView {
		return HostView{ID: id, Managed: true, Provisioning: true, CreatedAt: ago(age)}
	}
	base := Config{MinHosts: 1, MaxHosts: 5, StandbySlots: 4, SlotsPerHost: 4, ScaleDownDelay: 10 * time.Minute, MaxPending: 2}

	cases := []struct {
		name   string
		cfg    Config
		hosts  []HostView
		create int
		remove []string
		reason string // a substring of one of the reasons
	}{
		{name: "empty zone: minimum", cfg: base, create: 1, reason: "below the minimum of 1 managed host"},
		{name: "minimum several, pending cap", cfg: Config{MinHosts: 3, MaxHosts: 5, MaxPending: 2},
			create: 2, reason: "at most 2 at once"},
		{name: "steady", cfg: base, hosts: []HostView{busy("a", 4)}},
		{name: "scale up for standby", cfg: base, hosts: []HostView{busy("a", 1)}, create: 1,
			reason: "3 free slots are short of the standby target"},
		{name: "scale up several", cfg: Config{MinHosts: 1, MaxHosts: 10, StandbySlots: 10, SlotsPerHost: 4, MaxPending: 5},
			hosts: []HostView{busy("a", 1)}, create: 3},
		{name: "unmanaged hosts count for slots", cfg: base,
			hosts: []HostView{busy("a", 0), {ID: "static", Online: true, FreeSlots: 8}}},
		{name: "draining and offline hosts give no slots", cfg: base, create: 1,
			hosts: []HostView{busy("a", 0), {ID: "b", Managed: true, Online: true, Draining: true, Sessions: 1, FreeSlots: 9},
				{ID: "static", FreeSlots: 9}}},
		{name: "provisioning host counts as expected slots", cfg: base,
			hosts: []HostView{busy("a", 0), pending("p", time.Minute)}},
		{name: "max hosts cap", cfg: Config{MinHosts: 1, MaxHosts: 2, StandbySlots: 20, SlotsPerHost: 4, MaxPending: 5},
			hosts: []HostView{busy("a", 0)}, create: 1, reason: "capped by the maximum of 2 hosts"},
		{name: "at max hosts", cfg: Config{MaxHosts: 2, StandbySlots: 20, SlotsPerHost: 4},
			hosts: []HostView{busy("a", 0), busy("b", 0)}, reason: "capped by the maximum"},
		{name: "max below min counts as min", cfg: Config{MinHosts: 2, MaxHosts: 1, MaxPending: 3}, create: 2},
		{name: "pending cap", cfg: Config{MinHosts: 0, MaxHosts: 10, StandbySlots: 40, SlotsPerHost: 4, MaxPending: 1},
			hosts: []HostView{busy("a", 0), pending("p", time.Minute)}, reason: "1 host provisioning already (at most 1 at once)"},
		{name: "default max pending is 1", cfg: Config{MinHosts: 3, MaxHosts: 3}, create: 1},
		{name: "boot timeout replaced", cfg: base, hosts: []HostView{pending("p", 16*time.Minute)},
			create: 1, remove: []string{"p"}, reason: "did not come online within 15m0s"},
		{name: "boot timeout custom", cfg: Config{MinHosts: 1, MaxHosts: 1, BootTimeout: 30 * time.Minute},
			hosts: []HostView{pending("p", 16*time.Minute)}},
		{name: "provisioning without CreatedAt never times out", cfg: Config{MinHosts: 1, MaxHosts: 1},
			hosts: []HostView{{ID: "p", Managed: true, Provisioning: true}}},
		{name: "online host is not provisioning", cfg: Config{MinHosts: 1, MaxHosts: 1},
			hosts: []HostView{{ID: "p", Managed: true, Online: true, Provisioning: true, Sessions: 1, CreatedAt: ago(time.Hour)}}},
		{name: "unmanaged provisioning host is left alone", cfg: Config{},
			hosts: []HostView{{ID: "x", Provisioning: true, CreatedAt: ago(time.Hour)}}},
		{name: "drained host removed", cfg: base,
			hosts:  []HostView{busy("a", 8), {ID: "d", Managed: true, Online: true, Draining: true, CreatedAt: ago(time.Hour)}},
			remove: []string{"d"}, reason: "host d is drained"},
		{name: "draining host with sessions kept", cfg: base,
			hosts: []HostView{busy("a", 8), {ID: "d", Managed: true, Online: true, Draining: true, Sessions: 1}}},
		{name: "unmanaged drained host kept", cfg: base,
			hosts: []HostView{busy("a", 8), {ID: "d", Online: true, Draining: true}}},
		{name: "scale down after delay", cfg: base, hosts: []HostView{busy("a", 4), idle("b", 4, 11*time.Minute)},
			remove: []string{"b"}, reason: "host b empty for 11m0s"},
		{name: "scale down waits for the delay", cfg: base, hosts: []HostView{busy("a", 4), idle("b", 4, 9*time.Minute)}},
		{name: "zero delay", cfg: Config{MaxHosts: 2}, hosts: []HostView{idle("b", 4, 0)}, remove: []string{"b"}},
		{name: "longest empty first, one per call", cfg: base,
			hosts:  []HostView{busy("a", 4), idle("b", 4, 20*time.Minute), idle("c", 4, time.Hour), idle("d", 4, 30*time.Minute)},
			remove: []string{"c"}},
		{name: "standby protection", cfg: base, hosts: []HostView{busy("a", 2), idle("b", 4, time.Hour)},
			reason: "1 idle host kept for the standby target"},
		{name: "standby protection picks a smaller host", cfg: Config{MaxHosts: 5, StandbySlots: 6},
			hosts:  []HostView{busy("a", 2), idle("big", 8, 2*time.Hour), idle("small", 2, time.Hour)},
			remove: []string{"small"}},
		{name: "minimum protection", cfg: Config{MinHosts: 2, MaxHosts: 5},
			hosts: []HostView{busy("a", 4), idle("b", 4, time.Hour)}, reason: "kept for the minimum of 2"},
		{name: "unmanaged idle host never removed", cfg: Config{MaxHosts: 5},
			hosts: []HostView{{ID: "x", Online: true, FreeSlots: 4, EmptySince: ago(time.Hour)}}},
		{name: "idle host without EmptySince kept", cfg: Config{MaxHosts: 5},
			hosts: []HostView{{ID: "b", Managed: true, Online: true, FreeSlots: 4}}},
		{name: "no scale-down while provisioning", cfg: Config{MaxHosts: 5, MaxPending: 2},
			hosts: []HostView{idle("b", 4, time.Hour), pending("p", time.Minute)}},
		{name: "no create and idle removal together", cfg: base,
			hosts: []HostView{idle("b", 2, time.Hour), idle("c", 1, time.Hour)}, create: 1},
		{name: "drained removed while creating", cfg: base,
			hosts: []HostView{{ID: "d", Managed: true, Online: true, Draining: true}}, create: 1, remove: []string{"d"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := Plan(tc.cfg, tc.hosts, now)
			if d.Create != tc.create || !reflect.DeepEqual(d.Remove, tc.remove) {
				t.Errorf("Plan = create %d, remove %v; want create %d, remove %v\nreasons: %q",
					d.Create, d.Remove, tc.create, tc.remove, d.Reasons)
			}
			if len(d.Reasons) == 0 || !strings.Contains(d.Reasons[0], "managed") {
				t.Errorf("no summary reason: %q", d.Reasons)
			}
			if tc.reason != "" && !strings.Contains(strings.Join(d.Reasons, "\n"), tc.reason) {
				t.Errorf("reasons %q lack %q", d.Reasons, tc.reason)
			}
		})
	}
}

// Plan is a step function: applying its decisions converges and stays put.
func TestPlanConverges(t *testing.T) {
	cfg := Config{MinHosts: 1, MaxHosts: 4, StandbySlots: 6, SlotsPerHost: 4, ScaleDownDelay: 5 * time.Minute, MaxPending: 1}
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	var hosts []HostView
	n := 0
	for step := 0; step < 20; step++ {
		d := Plan(cfg, hosts, now)
		for _, id := range d.Remove {
			for i := range hosts {
				if hosts[i].ID == id {
					hosts = append(hosts[:i], hosts[i+1:]...)
					break
				}
			}
		}
		// Hosts created last step come online now, empty.
		for i := range hosts {
			if hosts[i].Provisioning {
				hosts[i] = HostView{ID: hosts[i].ID, Managed: true, Online: true, FreeSlots: 4, CreatedAt: hosts[i].CreatedAt, EmptySince: now}
			}
		}
		for range d.Create {
			n++
			hosts = append(hosts, HostView{ID: string(rune('a' + n)), Managed: true, Provisioning: true, CreatedAt: now})
		}
		now = now.Add(time.Minute)
	}
	if len(hosts) != 2 {
		t.Errorf("settled on %d hosts, want 2 (6 standby slots, 4 per host): %+v", len(hosts), hosts)
	}
	if n != 2 {
		t.Errorf("created %d hosts, want 2 (no flapping)", n)
	}
}
