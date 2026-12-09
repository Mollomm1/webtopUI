package sessions

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"sync"
	"time"

	"webtopui/internal/docker"
	"webtopui/internal/objstore"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// Roaming profiles (ADR 0027): a workspace with profile_storage "s3" keeps
// each user's /config in S3 as a tar.gz. The volume on the host that ran
// the last session is a cache: a launch on that host uses it as is, a
// launch elsewhere restores the archive before the desktop starts. Stopping
// or ending a session uploads the profile.

// profileConfigKey is the server_config row of the roaming profile store.
const profileConfigKey = "profile_storage"

// ProfileStorage is where roaming profiles are kept.
type ProfileStorage struct {
	Endpoint    string `json:"endpoint"`
	Region      string `json:"region"`
	Bucket      string `json:"bucket"`
	AccessKeyID string `json:"access_key_id"`
	SecretEnc   []byte `json:"secret_enc,omitempty"`
	PathStyle   bool   `json:"path_style"`
	// Prefix is prepended to object keys ("profiles").
	Prefix string `json:"prefix"`
	// MaxSizeMB refuses to upload larger profiles (the previous copy stays).
	MaxSizeMB int `json:"max_size_mb"`
	// Exclude are paths under /config that are not synced (caches).
	Exclude []string `json:"exclude"`
}

// DefaultProfileExclude are skipped unless the admin says otherwise.
var DefaultProfileExclude = []string{".cache", ".local/share/Trash", ".config/rclone"}

func (p *ProfileStorage) normalize() {
	if p.Prefix == "" {
		p.Prefix = "profiles"
	}
	p.Prefix = strings.Trim(p.Prefix, "/")
	if p.MaxSizeMB <= 0 {
		p.MaxSizeMB = 2048
	}
	if p.Exclude == nil {
		p.Exclude = append([]string(nil), DefaultProfileExclude...)
	}
}

// Configured reports whether a bucket is set.
func (p ProfileStorage) Configured() bool { return p.Bucket != "" }

type profileStore struct {
	mu  sync.Mutex
	v   *ProfileStorage
	cli *objstore.Client
}

// ProfileStorageSettings returns the roaming profile store settings.
func (m *Manager) ProfileStorageSettings(ctx context.Context) (ProfileStorage, error) {
	m.prof.mu.Lock()
	defer m.prof.mu.Unlock()
	if m.prof.v != nil {
		return *m.prof.v, nil
	}
	var v ProfileStorage
	if err := m.st.GetConfig(ctx, profileConfigKey, &v); err != nil {
		return ProfileStorage{}, err
	}
	v.normalize()
	m.prof.v = &v
	return v, nil
}

// SaveProfileStorage stores the settings; secret, when non-nil, replaces the secret key.
func (m *Manager) SaveProfileStorage(ctx context.Context, v ProfileStorage, secret *string) error {
	cur, err := m.ProfileStorageSettings(ctx)
	if err != nil {
		return err
	}
	v.SecretEnc = cur.SecretEnc
	if secret != nil {
		v.SecretEnc = nil
		if *secret != "" {
			v.SecretEnc = m.keys.Seal([]byte(*secret), []byte(profileConfigKey))
		}
	}
	v.normalize()
	if err := m.st.PutConfig(ctx, profileConfigKey, v); err != nil {
		return err
	}
	m.prof.mu.Lock()
	m.prof.v, m.prof.cli = &v, nil
	m.prof.mu.Unlock()
	m.publish("profile_storage", "")
	return nil
}

// forgetProfileStorage drops cached settings (another replica saved them).
func (m *Manager) forgetProfileStorage() {
	m.prof.mu.Lock()
	m.prof.v, m.prof.cli = nil, nil
	m.prof.mu.Unlock()
}

// ProfileClient is an S3 client for the settings v (nil secret = the stored one).
func (m *Manager) ProfileClient(v ProfileStorage, secret *string) (*objstore.Client, error) {
	if !v.Configured() {
		return nil, errors.New("roaming profile storage is not configured")
	}
	sk := ""
	if secret != nil {
		sk = *secret
	} else if len(v.SecretEnc) > 0 {
		b, err := m.keys.Open(v.SecretEnc, []byte(profileConfigKey))
		if err != nil {
			return nil, errors.New("cannot decrypt the S3 secret key (was the secret key changed?)")
		}
		sk = string(b)
	}
	return objstore.New(objstore.Config{Endpoint: v.Endpoint, Region: v.Region, Bucket: v.Bucket,
		AccessKeyID: v.AccessKeyID, SecretAccessKey: sk, PathStyle: v.PathStyle})
}

func (m *Manager) profileClient(ctx context.Context) (*objstore.Client, ProfileStorage, error) {
	v, err := m.ProfileStorageSettings(ctx)
	if err != nil {
		return nil, v, err
	}
	m.prof.mu.Lock()
	cli := m.prof.cli
	m.prof.mu.Unlock()
	if cli != nil {
		return cli, v, nil
	}
	cli, err = m.ProfileClient(v, nil)
	if err != nil {
		return nil, v, err
	}
	m.prof.mu.Lock()
	m.prof.cli = cli
	m.prof.mu.Unlock()
	return cli, v, nil
}

// profileKey is the object of a user's profile of a workspace.
func profileKey(v ProfileStorage, userID, workspaceID string) string {
	return path.Join(v.Prefix, userID, workspaceID+".tar.gz")
}

// prepareProfile readies a roaming profile for a session on drv: it returns
// the hook that restores the archive into /config, or nil when the host's
// volume already holds the latest copy (or there is nothing to restore).
func (m *Manager) prepareProfile(ctx context.Context, drv *runtime.Driver, s *store.Session) (
	func(ctx context.Context, dc *docker.Client, containerID string) error, error) {
	p, err := m.st.GetProfile(ctx, s.UserID, deref(s.WorkspaceID))
	if errors.Is(err, store.ErrNotFound) || (err == nil && p.Version == 0) {
		return nil, nil // a new profile: the image's /config
	}
	if err != nil {
		return nil, err
	}
	if p.HostID == drv.HostID() && m.hasVolume(ctx, drv, s.UserID, s.ProfileVolume) {
		return nil, nil
	}
	cli, _, err := m.profileClient(ctx)
	if err != nil {
		return nil, err
	}
	// A volume left on this host by an older session is stale.
	if err := drv.RemoveProfile(ctx, s.ProfileVolume); err != nil && !docker.IsNotFound(err) {
		return nil, fmt.Errorf("remove the stale profile volume: %w", err)
	}
	key := p.ObjectKey
	return func(ctx context.Context, dc *docker.Client, containerID string) error {
		start := time.Now()
		r, err := cli.NewReader(ctx, key)
		if err != nil {
			return fmt.Errorf("download profile: %w", err)
		}
		defer r.Close()
		// Docker extracts gzip-compressed tar streams; entries are config/….
		if err := dc.CopyToContainerReader(ctx, containerID, "/", r); err != nil {
			return fmt.Errorf("restore profile: %w", err)
		}
		m.event(s.ID, "profile.restored", System, map[string]any{"version": p.Version, "bytes": r.Size(),
			"took_ms": time.Since(start).Milliseconds()})
		return nil
	}, nil
}

func (m *Manager) hasVolume(ctx context.Context, drv *runtime.Driver, userID, volume string) bool {
	ps, err := drv.Profiles(ctx, userID)
	if err != nil {
		return false
	}
	for _, p := range ps {
		if p.Volume == volume {
			return true
		}
	}
	return false
}

// roamingOn reports whether a workspace's profiles go to S3: it asks for
// it and a bucket is configured. Without a bucket, profiles stay on hosts.
func (m *Manager) roamingOn(ctx context.Context, ws *store.Workspace) bool {
	if ws.ProfileStorage != store.ProfileStorageS3 {
		return false
	}
	v, err := m.ProfileStorageSettings(ctx)
	return err == nil && v.Configured()
}

// roaming reports whether a session's profile is kept in S3.
func (m *Manager) roaming(ctx context.Context, s *store.Session) bool {
	if s.ProfileVolume == "" || s.WorkspaceID == nil || s.UserID == "" {
		return false
	}
	p, err := m.st.GetProfile(ctx, s.UserID, *s.WorkspaceID)
	return err == nil && p.Storage == store.ProfileStorageS3
}

// saveProfile uploads a roaming profile from the session's (stopped)
// container. Profiles kept on the host need nothing.
func (m *Manager) saveProfile(ctx context.Context, drv *runtime.Driver, s *store.Session) error {
	if !m.roaming(ctx, s) || deref(s.ContainerID) == "" {
		return nil
	}
	ws := *s.WorkspaceID
	cli, v, err := m.profileClient(ctx)
	if err != nil {
		_ = m.st.ProfileError(ctx, s.UserID, ws, drv.HostID(), err.Error())
		return err
	}
	p, err := m.st.GetProfile(ctx, s.UserID, ws)
	if err != nil {
		return err
	}
	if savedAtStop(s, p) {
		return nil
	}
	_ = drv.Stop(ctx, deref(s.ContainerID)) // a consistent copy
	_ = m.st.SetProfileSyncing(ctx, s.UserID, ws)
	start := time.Now()
	key := profileKey(v, s.UserID, ws)
	size, sum, err := uploadProfile(ctx, drv.Docker(), cli, deref(s.ContainerID), key, v)
	if err != nil {
		if docker.IsNotFound(err) {
			_ = m.st.ProfileError(ctx, s.UserID, ws, "", "the session's container is gone")
			return nil // nothing left to save
		}
		_ = m.st.ProfileError(ctx, s.UserID, ws, drv.HostID(), err.Error())
		return err
	}
	p.HostID, p.ObjectKey, p.SizeBytes, p.SHA256 = drv.HostID(), key, size, sum
	p.Version++
	if err := m.st.ProfileSynced(ctx, p); err != nil {
		return err
	}
	m.event(s.ID, "profile.saved", System, map[string]any{"version": p.Version, "bytes": size,
		"took_ms": time.Since(start).Milliseconds()})
	return nil
}

// savedAtStop reports whether deleting a stopped session has nothing to
// upload: the stop saved the profile and the desktop has not been ready
// since (a start clears stopped_at once ready). Uploading again would
// waste a version, or overwrite a newer copy saved by a later session.
func savedAtStop(s *store.Session, p *store.Profile) bool {
	return s.StoppedAt != nil && s.ReadyAt != nil && p.Status == "ok" && p.Version > 0 &&
		p.SyncedAt != nil && p.SyncedAt.After(*s.ReadyAt)
}

// errProfileTooLarge stops an upload over the size limit.
var errProfileTooLarge = errors.New("profile is larger than the configured limit")

// uploadProfile streams /config of a container to S3 as a tar.gz without
// the excluded paths. It returns the compressed size and its SHA-256.
func uploadProfile(ctx context.Context, dc *docker.Client, cli *objstore.Client, containerID, key string,
	v ProfileStorage) (int64, string, error) {
	src, err := dc.CopyFromContainer(ctx, containerID, "/config")
	if err != nil {
		return 0, "", err
	}
	defer src.Close()
	pr, pw := io.Pipe()
	h := sha256.New()
	cnt := &countWriter{w: io.MultiWriter(pw, h)}
	go func() {
		pw.CloseWithError(filterProfile(src, cnt, v))
	}()
	if err := cli.Put(ctx, key, pr, -1, "application/gzip"); err != nil {
		pr.CloseWithError(err)
		return 0, "", err
	}
	return cnt.n, hex.EncodeToString(h.Sum(nil)), nil
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// filterProfile copies Docker's tar of /config to a gzip tar, dropping
// excluded paths and enforcing the size limit (uncompressed).
func filterProfile(src io.Reader, dst io.Writer, v ProfileStorage) error {
	zw, _ := gzip.NewWriterLevel(dst, gzip.BestSpeed)
	tw := tar.NewWriter(zw)
	tr := tar.NewReader(src)
	limit := int64(v.MaxSizeMB) << 20
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if excluded(hdr.Name, v.Exclude) {
			continue
		}
		total += hdr.Size
		if total > limit {
			return fmt.Errorf("%w (%d MB)", errProfileTooLarge, v.MaxSizeMB)
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := io.Copy(tw, tr); err != nil {
				return err
			}
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return zw.Close()
}

// excluded reports whether a tar entry (config/…) is under an excluded path.
func excluded(name string, exclude []string) bool {
	rel := strings.TrimPrefix(strings.TrimPrefix(name, "./"), "config")
	rel = strings.Trim(rel, "/")
	for _, x := range exclude {
		x = strings.Trim(x, "/")
		if x != "" && (rel == x || strings.HasPrefix(rel, x+"/")) {
			return true
		}
	}
	return false
}

// ResetProfile deletes a user's profile of a workspace everywhere: the S3
// copy, volumes on every reachable host and the record.
func (m *Manager) ResetProfile(ctx context.Context, userID, workspaceID string) error {
	name := runtime.ProfileVolume(m.cfg.Docker.ContainerPrefix, userID, workspaceID)
	inUse, err := m.st.ProfileInUse(ctx, name)
	if err != nil {
		return err
	}
	if inUse {
		return ErrProfileInUse
	}
	p, err := m.st.GetProfile(ctx, userID, workspaceID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	found := p != nil
	if p != nil && p.ObjectKey != "" {
		cli, _, err := m.profileClient(ctx)
		if err != nil {
			return err
		}
		if err := cli.Delete(ctx, p.ObjectKey); err != nil && !errors.Is(err, objstore.ErrNotFound) {
			return err
		}
	}
	for _, d := range m.drivers() {
		if m.hasVolume(ctx, d, userID, name) {
			found = true
			if err := d.RemoveProfile(ctx, name); err != nil && !docker.IsNotFound(err) {
				return fmt.Errorf("host %s: %w", d.HostID(), err)
			}
		}
	}
	if !found {
		return store.ErrNotFound
	}
	return m.st.DeleteProfile(ctx, userID, workspaceID)
}
