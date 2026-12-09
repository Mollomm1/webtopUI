package cluster

import (
	"context"
	"strings"
	"sync"
	"time"

	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// Image pre-pull (leader only): every host keeps the images its zone asks
// for (all installed workspaces, the selected ones, or none), pulled by
// pinned digest, so launches do not wait for a pull.

const maxPullsPerHost = 2

type prepuller struct {
	c  *Cluster
	mu sync.Mutex
	// running pulls: host id → workspace id → true
	running map[string]map[string]bool
}

// EnablePrepull registers the pre-pull loop.
func (c *Cluster) EnablePrepull(every time.Duration) {
	p := &prepuller{c: c, running: map[string]map[string]bool{}}
	c.prepull = p
	c.OnLeader("image-prepull", every, p.sync)
	c.OnAgentUp(func(string) { c.runPrepull() })
	c.bus.Handle(msgPrepull, func(Message) { c.runPrepull() })
}

const msgPrepull = "prepull"

// runPrepull runs a pass now when this replica leads.
func (c *Cluster) runPrepull() {
	if c.prepull == nil || !c.IsLeader() {
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, time.Minute)
	defer cancel()
	c.prepull.sync(ctx)
}

// PrepullNow runs a pre-pull pass in the background (after an install or
// an image update), on the leader.
func (c *Cluster) PrepullNow() {
	if c.IsLeader() {
		go c.runPrepull()
		return
	}
	c.bus.Publish(Message{Kind: msgPrepull})
}

func (p *prepuller) sync(ctx context.Context) {
	c := p.c
	zones, err := c.st.ListZones(ctx)
	if err != nil {
		return
	}
	wss, err := c.st.ListWorkspaces(ctx)
	if err != nil {
		return
	}
	hosts, err := c.Hosts(ctx)
	if err != nil {
		return
	}
	known, _ := c.st.ListHostImages(ctx, "")
	state := map[string]*store.HostImage{}
	for _, hi := range known {
		state[hi.HostID+"/"+hi.WorkspaceID] = hi
	}
	byZone := map[string]*store.Zone{}
	for _, z := range zones {
		byZone[z.ID] = z
	}
	for _, h := range hosts {
		if !h.Online || !h.Connected || h.State == store.HostDisabled {
			continue
		}
		z := byZone[h.ZoneID]
		if z == nil || z.ImagePrepull == "none" {
			continue
		}
		want := map[string]bool{}
		if z.ImagePrepull == "selected" {
			for _, id := range z.WorkspaceIDs {
				want[id] = true
			}
		}
		for _, ws := range wss {
			if ws.Kind != "container" || !ws.Enabled || ws.ImageStatus != "ready" || ws.ImageDigest == nil {
				continue
			}
			if z.ImagePrepull == "selected" && !want[ws.ID] {
				continue
			}
			if !hostMatches(h, ws) {
				continue
			}
			digest := *ws.ImageDigest
			key := h.ID + "/" + ws.ID
			if hasImage(h, digest) {
				if st := state[key]; st == nil || st.Status != "ready" || st.Digest != digest {
					_ = c.st.SetHostImage(ctx, &store.HostImage{HostID: h.ID, WorkspaceID: ws.ID, Digest: digest, Status: "ready"})
				}
				continue
			}
			if st := state[key]; st != nil && st.Status == "error" && st.Digest == digest &&
				time.Since(st.UpdatedAt) < 15*time.Minute {
				continue // retry failed pulls every 15 minutes
			}
			p.start(h.ID, ws, digest)
		}
	}
}

// hostMatches reports whether a host can ever run the workspace (labels).
func hostMatches(h *Host, ws *store.Workspace) bool {
	for k, v := range ws.HostLabels {
		hv, ok := h.Labels[k]
		if !ok || (v != "*" && v != hv) {
			return false
		}
	}
	return true
}

func (p *prepuller) start(hostID string, ws *store.Workspace, digest string) {
	p.mu.Lock()
	if p.running[hostID] == nil {
		p.running[hostID] = map[string]bool{}
	}
	if p.running[hostID][ws.ID] || len(p.running[hostID]) >= maxPullsPerHost {
		p.mu.Unlock()
		return
	}
	p.running[hostID][ws.ID] = true
	p.mu.Unlock()
	c := p.c
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer func() {
			p.mu.Lock()
			delete(p.running[hostID], ws.ID)
			p.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(c.ctx, 2*time.Hour)
		defer cancel()
		drv, err := c.Driver(hostID)
		if err != nil {
			return
		}
		ref := strings.SplitN(ws.Image, "@", 2)[0]
		repo := ref
		if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
			repo = ref[:i]
		}
		pinned := repo + "@" + digest
		c.log.Info("pre-pulling image", "host", hostID, "workspace", ws.Name, "image", pinned)
		hi := &store.HostImage{HostID: hostID, WorkspaceID: ws.ID, Digest: digest, Status: "pulling"}
		_ = c.st.SetHostImage(ctx, hi)
		_, err = drv.Pull(ctx, pinned, 2*time.Second, func(pr runtime.Progress) {
			hi.Progress = &store.PullProgress{CurrentBytes: pr.CurrentBytes, TotalBytes: pr.TotalBytes, Status: pr.Status}
			_ = c.st.SetHostImage(ctx, hi)
		})
		hi.Progress = nil
		if err != nil {
			c.log.Warn("pre-pull failed", "host", hostID, "workspace", ws.Name, "err", err)
			hi.Status, hi.Error = "error", err.Error()
		} else {
			hi.Status, hi.Error = "ready", ""
		}
		_ = c.st.SetHostImage(context.WithoutCancel(ctx), hi)
		c.InvalidateImages(hostID)
	}()
}
