package autoscale

import (
	"fmt"
	"sort"
	"time"
)

// DefaultBootTimeout is Config.BootTimeout when unset.
const DefaultBootTimeout = 15 * time.Minute

// Config is an autoscale configuration of a zone.
type Config struct {
	MinHosts, MaxHosts int           // managed hosts; MaxHosts below MinHosts counts as MinHosts
	StandbySlots       int           // free session slots to keep available in the zone
	SlotsPerHost       int           // expected session slots a new host adds (used while hosts are provisioning; at least 1)
	ScaleDownDelay     time.Duration // a managed host must be empty this long before it is removed
	BootTimeout        time.Duration // a managed host not online by then is deleted (default 15m)
	MaxPending         int           // hosts provisioning at once (default 1)
}

// HostView is what Plan needs to know about a host of the zone.
type HostView struct {
	ID           string
	Managed      bool // created by this autoscale config (only managed hosts are ever removed)
	Online       bool
	Draining     bool
	Provisioning bool // created, not yet online
	CreatedAt    time.Time
	Sessions     int       // live sessions, staged ones included (they hold slots)
	FreeSlots    int       // session slots still available (0 when draining/offline)
	EmptySince   time.Time // zero when it has sessions
}

// Decision is what Plan decided: hosts to create, managed hosts to delete
// (by HostView.ID), and short human-readable reasons for the admin UI and
// the log. The first reason always summarises the zone.
type Decision struct {
	Create  int      `json:"create"`
	Remove  []string `json:"remove,omitempty"`
	Reasons []string `json:"reasons"`
}

func (c Config) normalized() Config {
	c.MinHosts = max(c.MinHosts, 0)
	c.MaxHosts = max(c.MaxHosts, c.MinHosts)
	c.StandbySlots = max(c.StandbySlots, 0)
	c.SlotsPerHost = max(c.SlotsPerHost, 1)
	c.ScaleDownDelay = max(c.ScaleDownDelay, 0)
	if c.BootTimeout <= 0 {
		c.BootTimeout = DefaultBootTimeout
	}
	c.MaxPending = max(c.MaxPending, 1)
	return c
}

// Plan decides how to scale a zone. It is pure: the caller creates and
// deletes the hosts.
//
//   - Managed hosts still provisioning after BootTimeout, and managed
//     draining hosts without sessions, are removed.
//   - Hosts are created while there are fewer managed hosts (provisioning
//     ones included) than MinHosts, or while the free slots (FreeSlots of
//     online, non-draining hosts, plus SlotsPerHost per provisioning host)
//     are below StandbySlots; never above MaxHosts, and never more than
//     MaxPending provisioning at once.
//   - Otherwise, when nothing is provisioning, one managed online host with
//     no sessions, empty for ScaleDownDelay or more, is removed (the one
//     empty the longest), provided MinHosts managed hosts and StandbySlots
//     free slots remain.
//
// Unmanaged hosts count towards the free slots only.
func Plan(cfg Config, hosts []HostView, now time.Time) Decision {
	cfg = cfg.normalized()
	var d Decision
	managed, pending, free := 0, 0, 0
	for _, h := range hosts {
		provisioning := h.Provisioning && !h.Online
		if h.Managed {
			switch {
			case provisioning && !h.CreatedAt.IsZero() && now.Sub(h.CreatedAt) > cfg.BootTimeout:
				d.Remove = append(d.Remove, h.ID)
				d.Reasons = append(d.Reasons, fmt.Sprintf("host %s did not come online within %s: deleting it", h.ID, cfg.BootTimeout))
				continue
			case h.Draining && h.Sessions == 0:
				d.Remove = append(d.Remove, h.ID)
				d.Reasons = append(d.Reasons, fmt.Sprintf("host %s is drained: deleting it", h.ID))
				continue
			}
			managed++
			if provisioning {
				pending++
			}
		}
		if h.Online && !h.Draining && h.FreeSlots > 0 {
			free += h.FreeSlots
		}
	}
	expected := pending * cfg.SlotsPerHost
	d.Reasons = append([]string{fmt.Sprintf("%d managed %s (%d provisioning; min %d, max %d), %d free %s + %d expected (standby %d)",
		managed, plural(managed, "host", "hosts"), pending, cfg.MinHosts, cfg.MaxHosts,
		free, plural(free, "slot", "slots"), expected, cfg.StandbySlots)}, d.Reasons...)

	// Scale up.
	want := 0
	if managed < cfg.MinHosts {
		want = cfg.MinHosts - managed
		d.Reasons = append(d.Reasons, fmt.Sprintf("below the minimum of %d managed %s", cfg.MinHosts, plural(cfg.MinHosts, "host", "hosts")))
	}
	if short := cfg.StandbySlots - free - expected; short > 0 {
		want = max(want, (short+cfg.SlotsPerHost-1)/cfg.SlotsPerHost)
		d.Reasons = append(d.Reasons, fmt.Sprintf("%d free %s short of the standby target", short, plural(short, "slot is", "slots are")))
	}
	if want > 0 {
		n := want
		if room := max(cfg.MaxHosts-managed, 0); n > room {
			n = room
			d.Reasons = append(d.Reasons, fmt.Sprintf("capped by the maximum of %d %s", cfg.MaxHosts, plural(cfg.MaxHosts, "host", "hosts")))
		}
		if room := max(cfg.MaxPending-pending, 0); n > room {
			n = room
			d.Reasons = append(d.Reasons, fmt.Sprintf("%d %s provisioning already (at most %d at once)", pending, plural(pending, "host", "hosts"), cfg.MaxPending))
		}
		if n > 0 {
			d.Create = n
			d.Reasons = append(d.Reasons, fmt.Sprintf("creating %d %s", n, plural(n, "host", "hosts")))
		}
		return d // never remove idle hosts while capacity is wanted
	}
	if pending > 0 {
		return d // no scale-down while scaling up
	}

	// Scale down: one idle host per call.
	var idle []HostView
	for _, h := range hosts {
		if h.Managed && h.Online && !h.Draining && h.Sessions == 0 && !h.EmptySince.IsZero() &&
			now.Sub(h.EmptySince) >= cfg.ScaleDownDelay {
			idle = append(idle, h)
		}
	}
	if len(idle) == 0 {
		return d
	}
	if managed-1 < cfg.MinHosts {
		d.Reasons = append(d.Reasons, fmt.Sprintf("%d idle %s kept for the minimum of %d", len(idle), plural(len(idle), "host", "hosts"), cfg.MinHosts))
		return d
	}
	sort.SliceStable(idle, func(i, j int) bool {
		if !idle[i].EmptySince.Equal(idle[j].EmptySince) {
			return idle[i].EmptySince.Before(idle[j].EmptySince)
		}
		return idle[i].ID < idle[j].ID
	})
	for _, h := range idle {
		if left := free - max(h.FreeSlots, 0); left >= cfg.StandbySlots {
			d.Remove = append(d.Remove, h.ID)
			d.Reasons = append(d.Reasons, fmt.Sprintf("host %s empty for %s: deleting it (%d free %s left)",
				h.ID, now.Sub(h.EmptySince).Round(time.Second), left, plural(left, "slot", "slots")))
			return d
		}
	}
	d.Reasons = append(d.Reasons, fmt.Sprintf("%d idle %s kept for the standby target", len(idle), plural(len(idle), "host", "hosts")))
	return d
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
