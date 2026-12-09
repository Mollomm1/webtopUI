package cluster

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// Placement strategies.
const (
	// StrategySpread puts a session on the least-loaded host.
	StrategySpread = "spread"
	// StrategyBinpack fills the most-loaded host that still fits, so
	// autoscaling can remove empty hosts.
	StrategyBinpack = "binpack"
)

// SchedulerSettings are the placement settings (server_config "scheduler").
type SchedulerSettings struct {
	Strategy string `json:"strategy"`
	// IgnoreImageCache turns off the preference for hosts that already
	// have the workspace image.
	IgnoreImageCache bool `json:"ignore_image_cache"`
}

const schedulerKey = "scheduler"

func (c *Cluster) loadScheduler(ctx context.Context) (*SchedulerSettings, error) {
	s := &SchedulerSettings{Strategy: StrategySpread}
	if err := c.st.GetConfig(ctx, schedulerKey, s); err != nil {
		return nil, err
	}
	if s.Strategy != StrategyBinpack {
		s.Strategy = StrategySpread
	}
	return s, nil
}

// Scheduler returns the placement settings.
func (c *Cluster) Scheduler() SchedulerSettings { return *c.sched.Load() }

// SetScheduler saves the placement settings on every replica.
func (c *Cluster) SetScheduler(ctx context.Context, s SchedulerSettings) error {
	if s.Strategy != StrategySpread && s.Strategy != StrategyBinpack {
		return fmt.Errorf("strategy must be %s or %s", StrategySpread, StrategyBinpack)
	}
	if err := c.st.PutConfig(ctx, schedulerKey, s); err != nil {
		return err
	}
	c.sched.Store(&s)
	c.bus.Publish(Message{Kind: msgScheduler})
	return nil
}

// PlaceRequest describes the session to place.
type PlaceRequest struct {
	WorkspaceID string
	// Digest is the pinned image digest (sha256:…).
	Digest     string
	CPUCores   float64
	MemoryMB   int
	GPU        string // none | dri | nvidia
	Runtime    string
	HostLabels map[string]string
	// Zones are preferred zones, best first (empty = any zone).
	Zones []string
	// StrictZone allows only Zones.
	StrictZone bool
	// Host pins the session to one host (a persistent profile volume lives there).
	Host string
	// Exclude skips hosts (a retry after a failed launch).
	Exclude map[string]bool
}

// Rejection says why a host cannot take a session.
type Rejection struct {
	HostID string `json:"host_id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// NoHostError lists why no host could take a session.
type NoHostError struct{ Rejections []Rejection }

func (e *NoHostError) Error() string {
	if len(e.Rejections) == 0 {
		return "no Docker host is registered"
	}
	parts := make([]string, 0, len(e.Rejections))
	for _, r := range e.Rejections {
		parts = append(parts, r.Name+": "+r.Reason)
	}
	return "no Docker host can run this session (" + strings.Join(parts, "; ") + ")"
}

// ErrNoHost matches NoHostError.
var ErrNoHost = errors.New("no Docker host can run this session")

func (e *NoHostError) Is(target error) bool { return target == ErrNoHost }

// Place picks the host for a session.
func (c *Cluster) Place(ctx context.Context, req PlaceRequest) (*Host, error) {
	hosts, err := c.Hosts(ctx)
	if err != nil {
		return nil, err
	}
	loads, err := c.st.HostLoads(ctx)
	if err != nil {
		return nil, err
	}
	h, rej := Place(hosts, loads, req, c.Scheduler())
	if h == nil {
		return nil, &NoHostError{Rejections: rej}
	}
	return h, nil
}

type candidate struct {
	h      *Host
	zone   int
	cached bool
	util   float64
	n      int
}

// Place chooses among hosts: it filters (online and reachable, active,
// zone, labels, GPU, runtime, capacity, pinned host) and ranks the rest by
// zone preference, cached image, then load (spread: least loaded first;
// binpack: most loaded first).
func Place(hosts []*Host, loads map[string]*store.HostLoad, req PlaceRequest, s SchedulerSettings) (*Host, []Rejection) {
	var cands []candidate
	var rej []Rejection
	for _, h := range hosts {
		l := loads[h.ID]
		if l == nil {
			l = &store.HostLoad{Workspace: map[string]int{}}
		}
		reason := admit(h, l, req)
		if reason != "" {
			rej = append(rej, Rejection{HostID: h.ID, Name: h.Name, Reason: reason})
			continue
		}
		c := candidate{h: h, zone: zoneRank(h.ZoneID, req.Zones), n: l.Sessions,
			cached: !s.IgnoreImageCache && hasImage(h, req.Digest)}
		c.util = utilization(h, l)
		cands = append(cands, c)
	}
	if len(cands) == 0 {
		return nil, rej
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.zone != b.zone {
			return a.zone < b.zone
		}
		if a.cached != b.cached {
			return a.cached
		}
		if a.util != b.util {
			if s.Strategy == StrategyBinpack {
				return a.util > b.util
			}
			return a.util < b.util
		}
		if a.n != b.n {
			if s.Strategy == StrategyBinpack {
				return a.n > b.n
			}
			return a.n < b.n
		}
		return a.h.Name < b.h.Name
	})
	return cands[0].h, rej
}

// admit returns why h cannot take the session ("" = it can).
func admit(h *Host, l *store.HostLoad, req PlaceRequest) string {
	switch {
	case req.Exclude[h.ID]:
		return "excluded after a failed attempt"
	case req.Host != "" && h.ID != req.Host:
		return "the user's persistent profile is on another host"
	case h.Revoked:
		return "revoked"
	case !h.Online:
		return "offline"
	case !h.Connected:
		return "not connected to this manager replica"
	case h.State == store.HostDraining:
		return "draining"
	case h.State != store.HostActive:
		return "disabled"
	}
	if len(req.Zones) > 0 && req.StrictZone && zoneRank(h.ZoneID, req.Zones) == len(req.Zones) {
		return "not in the session's zone"
	}
	for k, v := range req.HostLabels {
		hv, ok := h.Labels[k]
		if !ok || (v != "*" && v != hv) {
			return fmt.Sprintf("lacks label %s=%s", k, v)
		}
	}
	switch req.GPU {
	case runtime.GPUDRI:
		if count(h, "dri") == 0 {
			return "has no DRI GPU"
		}
		if h.SessionsPerGPU > 0 && l.GPUs >= count(h, "dri")*h.SessionsPerGPU {
			return "its GPUs are fully shared"
		}
	case runtime.GPUNvidia:
		if count(h, "nvidia") == 0 || !hasRuntime(h, runtime.NvidiaRuntime) {
			return "has no NVIDIA GPU with the NVIDIA runtime"
		}
		if h.SessionsPerGPU > 0 && l.GPUs >= count(h, "nvidia")*h.SessionsPerGPU {
			return "its GPUs are fully shared"
		}
	}
	if req.Runtime != "" && !hasRuntime(h, req.Runtime) {
		return "lacks the " + req.Runtime + " runtime"
	}
	if h.MaxSessions > 0 && l.Sessions >= h.MaxSessions {
		return fmt.Sprintf("full (%d sessions)", l.Sessions)
	}
	if h.CPUOvercommit > 0 && h.Stats.CPUs > 0 && l.CPUCores+req.CPUCores > float64(h.Stats.CPUs)*h.CPUOvercommit+1e-9 {
		return "CPU fully committed"
	}
	if h.MemoryOvercommit > 0 && h.Stats.MemTotal > 0 &&
		float64(l.MemoryMB+int64(req.MemoryMB)) > float64(h.Stats.MemTotal>>20)*h.MemoryOvercommit {
		return "memory fully committed"
	}
	return ""
}

func zoneRank(zone string, zones []string) int {
	for i, z := range zones {
		if z == zone {
			return i
		}
	}
	return len(zones)
}

func count(h *Host, kind string) int {
	n := 0
	for _, g := range h.Stats.GPUs {
		if g.Kind == kind {
			n++
		}
	}
	return n
}

func hasRuntime(h *Host, name string) bool {
	for _, r := range h.Stats.Runtimes {
		if r == name {
			return true
		}
	}
	return false
}

// hasImage reports whether the host has an image by digest (a repo@digest
// reference or the image id of a locally built image).
func hasImage(h *Host, digest string) bool {
	if digest == "" {
		return false
	}
	for _, ref := range h.Stats.Images {
		if ref == digest || strings.HasSuffix(ref, "@"+digest) {
			return true
		}
	}
	return false
}

// utilization is the larger of the committed CPU and memory shares.
func utilization(h *Host, l *store.HostLoad) float64 {
	u := 0.0
	if h.Stats.CPUs > 0 {
		u = l.CPUCores / float64(h.Stats.CPUs)
	}
	if h.Stats.MemTotal > 0 {
		if m := float64(l.MemoryMB) / float64(h.Stats.MemTotal>>20); m > u {
			u = m
		}
	}
	if h.MaxSessions > 0 {
		if s := float64(l.Sessions) / float64(h.MaxSessions); s > u {
			u = s
		}
	}
	return u
}
