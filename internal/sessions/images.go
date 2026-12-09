package sessions

import (
	"context"
	"errors"
	"fmt"
	"time"

	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// ErrPullInProgress means the workspace image is already being pulled.
var ErrPullInProgress = errors.New("image pull already in progress")

// PullWorkspace pulls the workspace's image tag in the background and pins
// the resulting digest (install and "update" both use this).
func (m *Manager) PullWorkspace(ctx context.Context, workspaceID string) (*store.Workspace, error) {
	m.mu.Lock()
	if _, busy := m.pulls[workspaceID]; busy {
		m.mu.Unlock()
		return nil, ErrPullInProgress
	}
	pctx, cancel := context.WithTimeout(m.ctx, 2*time.Hour)
	m.pulls[workspaceID] = cancel
	m.mu.Unlock()

	ws, err := m.st.GetWorkspace(ctx, workspaceID)
	if err == nil {
		err = m.st.SetImageStatus(ctx, workspaceID, "pulling", nil, &store.PullProgress{Status: "Starting"})
	}
	if err != nil {
		cancel()
		m.mu.Lock()
		delete(m.pulls, workspaceID)
		m.mu.Unlock()
		return nil, err
	}
	image := ws.Image
	m.goBackground(func() {
		defer func() {
			cancel()
			m.mu.Lock()
			delete(m.pulls, workspaceID)
			m.mu.Unlock()
		}()
		m.pull(pctx, workspaceID, image)
	})
	return m.st.GetWorkspace(ctx, workspaceID)
}

func (m *Manager) pull(ctx context.Context, workspaceID, image string) {
	log := m.log.With("workspace", workspaceID, "image", image)
	log.Info("pulling image")
	start := time.Now()
	// The pull pins the digest; the image pre-puller copies it to the other
	// hosts of each zone (or the first launch on a host pulls it).
	drv, err := m.anyDriver()
	if err != nil {
		msg := err.Error()
		_ = m.st.SetImageStatus(context.WithoutCancel(ctx), workspaceID, "error", &msg, nil)
		return
	}
	digest, err := drv.Pull(ctx, image, time.Second, func(p runtime.Progress) {
		_ = m.st.SetImageStatus(ctx, workspaceID, "pulling", nil,
			&store.PullProgress{CurrentBytes: p.CurrentBytes, TotalBytes: p.TotalBytes, Status: p.Status})
	})
	bg, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err != nil {
		// A locally built image that is not in any registry is still usable.
		if d, lerr := drv.LocalDigest(bg, image); lerr == nil {
			log.Warn("pull failed; using the local image", "err", err)
			if perr := m.st.SetImagePinned(bg, workspaceID, image, d); perr == nil {
				msg := fmt.Sprintf("pull failed, using the local image: %v", err)
				_ = m.st.SetImageStatus(bg, workspaceID, "ready", &msg, nil)
			}
			return
		}
		log.Warn("pull failed", "err", err)
		msg := err.Error()
		_ = m.st.SetImageStatus(bg, workspaceID, "error", &msg, nil)
		return
	}
	if err := m.st.SetImagePinned(bg, workspaceID, image, digest); err != nil {
		log.Warn("pin digest", "err", err)
		return
	}
	log.Info("image ready", "digest", digest, "host", drv.HostID(), "took", time.Since(start).Round(time.Second))
	if m.cl != nil {
		m.cl.InvalidateImages(drv.HostID())
		m.cl.PrepullNow()
	}
}

// CheckUpdate refreshes the registry digest of a workspace's tag.
func (m *Manager) CheckUpdate(ctx context.Context, workspaceID string) (*store.Workspace, error) {
	ws, err := m.st.GetWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	drv, err := m.anyDriver()
	if err != nil {
		return nil, err
	}
	d, err := drv.RemoteDigest(ctx, ws.Image)
	if err != nil {
		return nil, err
	}
	if err := m.st.SetRemoteDigest(ctx, workspaceID, d); err != nil {
		return nil, err
	}
	return m.st.GetWorkspace(ctx, workspaceID)
}

func (m *Manager) checkAllUpdates(ctx context.Context) {
	ready, err := m.st.WorkspacesWithStatus(ctx, "ready")
	if err != nil {
		return
	}
	for _, w := range ready {
		if _, err := m.CheckUpdate(ctx, w.ID); err != nil {
			m.log.Debug("update check failed", "workspace", w.Name, "err", err)
		}
	}
}
