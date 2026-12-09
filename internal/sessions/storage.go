package sessions

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"webtopui/internal/docker"
	"webtopui/internal/policy"
	"webtopui/internal/runtime"
	"webtopui/internal/storage"
	"webtopui/internal/store"
)

// Storage mappings (ADR 0028) mount cloud drives and object storage in a
// session with one rclone sidecar per mapping, on the session's host.

// Labels of storage sidecars.
const (
	kindStorage         = "storage"
	labelStorageMapping = "webtopui.storage_mapping"
	labelStorageDir     = "webtopui.storage_dir"
)

// storageWaitUploads bounds how long a final teardown waits for rclone to
// upload files written in the session.
const storageWaitUploads = 2 * time.Minute

// SealSecrets seals a secrets map of a storage provider or mapping, or of
// an autoscale provider (aad names the object: "storage-provider:<id>").
func (m *Manager) SealSecrets(aad string, secrets map[string]string) []byte {
	if len(secrets) == 0 {
		return nil
	}
	b, _ := json.Marshal(secrets)
	return m.keys.Seal(b, []byte(aad))
}

// OpenSecrets opens a map sealed by SealSecrets.
func (m *Manager) OpenSecrets(aad string, enc []byte) (map[string]string, error) {
	out := map[string]string{}
	if len(enc) == 0 {
		return out, nil
	}
	b, err := m.keys.Open(enc, []byte(aad))
	if err != nil {
		return nil, errors.New("cannot decrypt stored secrets (was the secret key changed?)")
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ProviderAAD and MappingAAD name sealed storage secrets.
func ProviderAAD(id string) string { return "storage-provider:" + id }
func MappingAAD(id string) string  { return "storage-mapping:" + id }

// storageMount is one planned sidecar of a session.
type storageMount struct {
	mapping *store.StorageMapping
	spec    storage.MountSpec
	conf    string
	target  string
}

// storagePlan renders the sidecars a new session gets. Mappings that cannot
// be rendered are skipped with a session event.
func (m *Manager) storagePlan(ctx context.Context, drv *runtime.Driver, sess *store.Session, user *store.User,
	ws *store.Workspace, r policy.Resolved, vars TemplateVars) ([]*storageMount, error) {
	if !r.Bool(policy.StorageMappings) {
		return nil, nil
	}
	maps, err := m.st.StorageMappingsFor(ctx, user.ID, ws.ID)
	if err != nil || len(maps) == 0 {
		return nil, err
	}
	root := m.storageRoot(drv)
	if root == "" {
		return nil, errors.New("the session's host reports no storage root")
	}
	providers := map[string]*store.StorageProvider{}
	var out []*storageMount
	targets := map[string]bool{}
	for i, mp := range maps {
		p := providers[mp.ProviderID]
		if p == nil {
			if p, err = m.st.GetStorageProvider(ctx, mp.ProviderID); err != nil {
				return nil, err
			}
			providers[mp.ProviderID] = p
		}
		sm, err := m.renderStorage(p, mp, vars, r)
		if err == nil && targets[sm.target] {
			err = fmt.Errorf("another mapping already mounts %s", sm.target)
		}
		if err != nil {
			m.log.Warn("storage mapping skipped", "session", sess.ID, "mapping", mp.Name, "err", err)
			m.event(sess.ID, "storage.mapping_skipped", System, map[string]any{"mapping": mp.Name, "error": err.Error()})
			continue
		}
		targets[sm.target] = true
		sm.spec.Name = fmt.Sprintf("%s-storage-%s-%d", m.cfg.Docker.ContainerPrefix, sess.ID, i)
		sm.spec.HostDir = path.Join(root, sess.ID, strings.ReplaceAll(mp.ID, "-", ""))
		labels := drv.Labels(kindStorage)
		labels[runtime.LabelSessionID] = sess.ID
		labels[runtime.LabelUserID] = user.ID
		labels[labelStorageMapping] = mp.ID
		labels[labelStorageDir] = sm.spec.HostDir
		sm.spec.Labels = labels
		out = append(out, sm)
	}
	return out, nil
}

// renderStorage expands a mapping's templates and renders its rclone.conf.
func (m *Manager) renderStorage(p *store.StorageProvider, mp *store.StorageMapping, vars TemplateVars,
	r policy.Resolved) (*storageMount, error) {
	psec, err := m.OpenSecrets(ProviderAAD(p.ID), p.SecretsEnc)
	if err != nil {
		return nil, err
	}
	msec, err := m.OpenSecrets(MappingAAD(mp.ID), mp.SecretsEnc)
	if err != nil {
		return nil, err
	}
	cfg := map[string]string{}
	for k, v := range mp.Config {
		x, err := vars.Expand(v, false)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		cfg[k] = x
	}
	token := msec["token"]
	if k, _ := storage.LookupKind(p.Kind); k != nil && k.OAuth != nil && token == "" {
		return nil, errors.New("not connected yet: connect the account from the storage page")
	}
	conf, err := storage.Config(p.Kind, p.Config, psec, cfg, msec, token)
	if err != nil {
		return nil, err
	}
	target, err := vars.Expand(mp.Target, true)
	if err != nil {
		return nil, fmt.Errorf("target: %w", err)
	}
	target = path.Clean(target)
	if !strings.HasPrefix(target, "/") || target == "/" || target == "/config" {
		return nil, fmt.Errorf("target %q must be an absolute directory inside the desktop", target)
	}
	ro := mp.ReadOnly || p.ReadOnly || r.Bool(policy.StorageReadOnly)
	return &storageMount{mapping: mp, conf: conf, target: target,
		spec: storage.MountSpec{Remote: storage.RemotePath(p.Kind, cfg), ReadOnly: ro}}, nil
}

// storageRoot is where a host makes storage mounts.
func (m *Manager) storageRoot(drv *runtime.Driver) string {
	if m.cl != nil {
		return m.cl.StorageRoot(drv.HostID())
	}
	return m.cfg.Cluster.StorageRoot
}

// sessionMounts are the session container's binds of planned sidecars.
func sessionMounts(plan []*storageMount) []docker.Mount {
	out := make([]docker.Mount, 0, len(plan))
	for _, sm := range plan {
		out = append(out, sm.spec.SessionMount(sm.target).Mount())
	}
	return out
}

// startStorage creates and starts the planned sidecars of a session whose
// container is running. A mount that fails is reported, not fatal.
func (m *Manager) startStorage(ctx context.Context, drv *runtime.Driver, sess *store.Session, plan []*storageMount) {
	dc := drv.Docker()
	for _, sm := range plan {
		err := func() error {
			cfg, hc, err := sm.spec.Container()
			if err != nil {
				return err
			}
			id, err := dc.ContainerCreate(ctx, sm.spec.Name, cfg, hc, "")
			if err != nil {
				return err
			}
			tb, err := confTar(storage.DefaultConfigPath, sm.conf)
			if err != nil {
				return err
			}
			if err := dc.CopyToContainer(ctx, id, "/", tb); err != nil {
				return err
			}
			if err := dc.ContainerStart(ctx, id); err != nil {
				return err
			}
			return waitMounted(ctx, dc, id, sm.spec)
		}()
		if err != nil {
			m.log.Warn("storage mount failed", "session", sess.ID, "mapping", sm.mapping.Name, "err", err)
			m.event(sess.ID, "storage.mount_failed", System, map[string]any{"mapping": sm.mapping.Name, "error": err.Error()})
			continue
		}
		m.event(sess.ID, "storage.mounted", System, map[string]any{"mapping": sm.mapping.Name, "target": sm.target,
			"read_only": sm.spec.ReadOnly})
	}
}

// waitMounted waits until rclone has mounted the remote.
func waitMounted(ctx context.Context, dc *docker.Client, id string, spec storage.MountSpec) error {
	deadline := time.Now().Add(30 * time.Second)
	for {
		res, err := dc.Exec(ctx, id, spec.ReadyCommand(), "", nil, 4096)
		if err == nil && res.ExitCode == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			logs, _ := dc.ContainerLogs(ctx, id, 20, 4096)
			msg := strings.TrimSpace(string(logs))
			if msg == "" && err != nil {
				msg = err.Error()
			}
			return fmt.Errorf("rclone did not mount the remote: %s", msg)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// confTar is a tar of one root-only file.
func confTar(p, content string) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	dir := strings.TrimPrefix(path.Dir(p), "/")
	parts := strings.Split(dir, "/")
	for i := range parts {
		if err := tw.WriteHeader(&tar.Header{Name: strings.Join(parts[:i+1], "/") + "/", Typeflag: tar.TypeDir,
			Mode: 0o700, ModTime: time.Now()}); err != nil {
			return nil, err
		}
	}
	if err := tw.WriteHeader(&tar.Header{Name: strings.TrimPrefix(p, "/"), Mode: 0o600, Size: int64(len(content)),
		ModTime: time.Now()}); err != nil {
		return nil, err
	}
	if _, err := tw.Write([]byte(content)); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// sidecars lists a session's storage sidecars on its host.
func (m *Manager) sidecars(ctx context.Context, drv *runtime.Driver, sessionID string) ([]docker.ContainerSummary, error) {
	f := drv.ManagedFilter(kindStorage)
	f[runtime.LabelSessionID] = sessionID
	return drv.Docker().ContainerList(ctx, f)
}

// attachStorage starts the existing sidecars of a session whose container
// was just started again (the mounts propagate into its binds).
func (m *Manager) attachStorage(ctx context.Context, drv *runtime.Driver, s *store.Session) {
	cs, err := m.sidecars(ctx, drv, s.ID)
	if err != nil {
		m.log.Warn("list storage sidecars", "session", s.ID, "err", err)
		return
	}
	for _, c := range cs {
		if c.State == "running" {
			continue
		}
		if err := drv.Docker().ContainerStart(ctx, c.ID); err != nil {
			m.log.Warn("restart storage sidecar", "session", s.ID, "err", err)
			m.event(s.ID, "storage.mount_failed", System, map[string]any{"mapping": c.Labels[labelStorageMapping],
				"error": err.Error()})
		}
	}
}

// detachStorage stops a session's sidecars once their uploads are done.
// final (termination) also saves refreshed OAuth tokens, removes the
// sidecars and their mount points. The session container must be stopped
// first so nothing writes meanwhile; a final detach stops it.
func (m *Manager) detachStorage(ctx context.Context, drv *runtime.Driver, s *store.Session, final bool) error {
	cs, err := m.sidecars(ctx, drv, s.ID)
	if err != nil || len(cs) == 0 {
		return err
	}
	dc := drv.Docker()
	if final && deref(s.ContainerID) != "" {
		_ = drv.Stop(ctx, deref(s.ContainerID))
	}
	var errs []error
	for _, c := range cs {
		if c.State == "running" {
			m.waitUploads(ctx, dc, c.ID, s.ID)
			if err := dc.ContainerStop(ctx, c.ID, 30*time.Second); err != nil && !docker.IsNotFound(err) {
				errs = append(errs, err)
				continue
			}
		}
		if !final {
			continue
		}
		m.saveToken(ctx, dc, c)
		if err := m.removeSidecar(ctx, drv, c); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// waitUploads waits (bounded) until rclone has uploaded the files written
// in the session.
func (m *Manager) waitUploads(ctx context.Context, dc *docker.Client, id, sessionID string) {
	spec := storage.MountSpec{}
	deadline := time.Now().Add(storageWaitUploads)
	for time.Now().Before(deadline) {
		res, err := dc.Exec(ctx, id, spec.StatsCommand(), "", nil, 64<<10)
		if err != nil || res.ExitCode != 0 {
			return
		}
		st, err := storage.ParseStats(res.Output)
		if err != nil || st.Pending() == 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
	m.log.Warn("storage uploads still pending; the sidecar is stopped anyway", "session", sessionID)
}

// saveToken keeps the OAuth token rclone refreshed during the session.
func (m *Manager) saveToken(ctx context.Context, dc *docker.Client, c docker.ContainerSummary) {
	id := c.Labels[labelStorageMapping]
	if id == "" {
		return
	}
	rc, err := dc.CopyFromContainer(ctx, c.ID, storage.DefaultConfigPath)
	if err != nil {
		return
	}
	defer rc.Close()
	tr := tar.NewReader(rc)
	if _, err := tr.Next(); err != nil {
		return
	}
	b, err := io.ReadAll(io.LimitReader(tr, 1<<20))
	if err != nil {
		return
	}
	tok := storage.TokenFromConfig(string(b))
	if tok == "" {
		return
	}
	mp, err := m.st.GetStorageMapping(ctx, id)
	if err != nil {
		return
	}
	sec, err := m.OpenSecrets(MappingAAD(id), mp.SecretsEnc)
	if err != nil || sec["token"] == "" || sec["token"] == tok {
		return
	}
	sec["token"] = tok
	_ = m.st.SetStorageMappingSecrets(ctx, id, m.SealSecrets(MappingAAD(id), sec))
}

// removeSidecar removes a stopped sidecar and its mount point.
func (m *Manager) removeSidecar(ctx context.Context, drv *runtime.Driver, c docker.ContainerSummary) error {
	dc := drv.Docker()
	if err := dc.ContainerRemove(ctx, c.ID); err != nil && !docker.IsNotFound(err) {
		return err
	}
	if dir := c.Labels[labelStorageDir]; dir != "" {
		spec := storage.MountSpec{Name: firstName(c.Names) + "-cleanup", Remote: storage.RemoteName + ":",
			HostDir: dir, Labels: c.Labels, Image: c.Image}
		m.runCleanup(ctx, dc, spec)
	}
	return nil
}

// runCleanup runs a sidecar's one-shot cleanup container.
func (m *Manager) runCleanup(ctx context.Context, dc *docker.Client, spec storage.MountSpec) {
	cfg, hc, err := spec.Cleanup()
	if err != nil {
		return
	}
	_ = dc.ContainerRemove(ctx, spec.Name)
	id, err := dc.ContainerCreate(ctx, spec.Name, cfg, hc, "")
	if err != nil {
		m.log.Warn("storage cleanup", "err", err)
		return
	}
	defer func() { _ = dc.ContainerRemove(context.WithoutCancel(ctx), id) }()
	if err := dc.ContainerStart(ctx, id); err != nil {
		return
	}
	wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, _ = dc.ContainerWait(wctx, id)
}

// reapStorageSidecars removes sidecars whose session is gone.
func (m *Manager) reapStorageSidecars(ctx context.Context, drv *runtime.Driver, alive func(string) bool) {
	cs, err := drv.Docker().ContainerList(ctx, drv.ManagedFilter(kindStorage))
	if err != nil {
		return
	}
	for _, c := range cs {
		sid := c.Labels[runtime.LabelSessionID]
		if alive(sid) || m.launchingElsewhere(ctx, sid) || strings.HasSuffix(firstName(c.Names), "-cleanup") {
			continue
		}
		m.log.Info("removing orphan storage sidecar", "host", drv.HostID(), "container", c.Names, "session", sid)
		if c.State == "running" {
			_ = drv.Docker().ContainerStop(ctx, c.ID, 30*time.Second)
		}
		_ = m.removeSidecar(ctx, drv, c)
	}
}

func firstName(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return strings.TrimPrefix(names[0], "/")
}

// StorageHTTP is the HTTP client used for OAuth token exchanges.
var StorageHTTP = &http.Client{Timeout: 30 * time.Second}
