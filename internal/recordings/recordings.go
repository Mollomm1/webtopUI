// Package recordings stores session recordings (MP4 segments) on the local
// data volume or in an S3-compatible bucket, names them from a path template
// and serves them back. Capture itself is driven by the sessions manager
// through the Selkies recording API (see docs/adr/0020-session-recording.md).
package recordings

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/objstore"
	"webtopui/internal/store"
)

// Backends.
const (
	BackendLocal = "local"
	BackendS3    = "s3"
)

// DefaultTemplate names objects by date, user and session.
const DefaultTemplate = "{yyyy}/{mm}/{dd}/{username}/{session_id}-{seq}.mp4"

// configKey is the server_config row holding the settings.
const configKey = "recording_storage"

// S3 are the bucket settings; the secret key is sealed.
type S3 struct {
	Endpoint    string `json:"endpoint"`
	Region      string `json:"region"`
	Bucket      string `json:"bucket"`
	AccessKeyID string `json:"access_key_id"`
	SecretEnc   []byte `json:"secret_enc,omitempty"`
	PathStyle   bool   `json:"path_style"`
}

// Settings are where and how recordings are stored.
type Settings struct {
	Backend        string `json:"backend"`
	S3             S3     `json:"s3"`
	PathTemplate   string `json:"path_template"`
	SegmentMinutes int    `json:"segment_minutes"`
	FPS            int    `json:"fps"`
}

// Defaults are the settings of a new installation.
func Defaults() Settings {
	return Settings{Backend: BackendLocal, PathTemplate: DefaultTemplate, SegmentMinutes: 30, FPS: 10}
}

// Store reads and writes recordings.
type Store struct {
	st      *store.Store
	keys    *auth.Keys
	dataDir string

	mu       sync.Mutex
	settings *Settings
}

func New(st *store.Store, keys *auth.Keys, dataDir string) *Store {
	return &Store{st: st, keys: keys, dataDir: dataDir}
}

// LocalDir is where local recordings go.
func (s *Store) LocalDir() string { return filepath.Join(s.dataDir, "recordings") }

// Settings returns the current settings (cached).
func (s *Store) Settings(ctx context.Context) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settings != nil {
		return *s.settings, nil
	}
	v := Defaults()
	if err := s.st.GetConfig(ctx, configKey, &v); err != nil {
		return Settings{}, err
	}
	v.normalize()
	s.settings = &v
	return v, nil
}

func (v *Settings) normalize() {
	d := Defaults()
	if v.Backend != BackendS3 {
		v.Backend = BackendLocal
	}
	if strings.TrimSpace(v.PathTemplate) == "" {
		v.PathTemplate = d.PathTemplate
	}
	if v.SegmentMinutes < 5 || v.SegmentMinutes > 720 {
		v.SegmentMinutes = d.SegmentMinutes
	}
	if v.FPS < 1 || v.FPS > 30 {
		v.FPS = d.FPS
	}
}

// SaveSettings stores v (already validated).
func (s *Store) SaveSettings(ctx context.Context, v Settings) error {
	v.normalize()
	if err := s.st.PutConfig(ctx, configKey, v); err != nil {
		return err
	}
	s.mu.Lock()
	s.settings = &v
	s.mu.Unlock()
	return nil
}

// SealSecret seals an S3 secret key for storage in Settings.
func (s *Store) SealSecret(secret string) []byte {
	return s.keys.Seal([]byte(secret), []byte(configKey))
}

// Client returns an S3 client for the bucket settings.
func (s *Store) Client(c S3) (*objstore.Client, error) {
	secret := ""
	if len(c.SecretEnc) > 0 {
		b, err := s.keys.Open(c.SecretEnc, []byte(configKey))
		if err != nil {
			return nil, errors.New("cannot decrypt the S3 secret key (was the secret key changed?)")
		}
		secret = string(b)
	}
	return objstore.New(objstore.Config{Endpoint: c.Endpoint, Region: c.Region, Bucket: c.Bucket,
		AccessKeyID: c.AccessKeyID, SecretAccessKey: secret, PathStyle: c.PathStyle})
}

// ValidateTemplate checks a path template.
func ValidateTemplate(t string) error {
	if strings.TrimSpace(t) == "" {
		return errors.New("required")
	}
	if len(t) > 300 {
		return errors.New("at most 300 characters")
	}
	if strings.HasPrefix(t, "/") || strings.Contains(t, "..") || strings.Contains(t, "\\") {
		return errors.New("must be a relative path without .. or backslashes")
	}
	for _, m := range placeholderRe.FindAllString(t, -1) {
		if _, ok := placeholders[m]; !ok {
			return fmt.Errorf("unknown placeholder %s", m)
		}
	}
	if !strings.Contains(t, "{session_id}") && !strings.Contains(t, "{recording_id}") {
		return errors.New("must contain {session_id} or {recording_id} so names are unique")
	}
	if !strings.Contains(t, "{seq}") && !strings.Contains(t, "{recording_id}") {
		return errors.New("must contain {seq} or {recording_id} so segments are unique")
	}
	return nil
}

var placeholderRe = regexp.MustCompile(`\{[a-z_]+\}`)

var placeholders = map[string]struct{}{"{username}": {}, "{user_id}": {}, "{session_id}": {}, "{workspace}": {},
	"{date}": {}, "{yyyy}": {}, "{mm}": {}, "{dd}": {}, "{seq}": {}, "{recording_id}": {}}

var unsafeRe = regexp.MustCompile(`[^A-Za-z0-9._@+-]+`)

// safe makes a value usable as one path segment.
func safe(v string) string {
	v = unsafeRe.ReplaceAllString(v, "_")
	v = strings.Trim(v, "._")
	if v == "" {
		return "_"
	}
	if len(v) > 64 {
		v = v[:64]
	}
	return v
}

// ObjectKey renders the path template for a recording.
func ObjectKey(tmpl string, r *store.Recording) string {
	t := r.StartedAt.UTC()
	uid := ""
	if r.UserID != nil {
		uid = *r.UserID
	}
	repl := strings.NewReplacer(
		"{username}", safe(r.Username), "{user_id}", safe(uid), "{session_id}", safe(r.SessionID),
		"{workspace}", safe(r.WorkspaceName), "{date}", t.Format("2006-01-02"), "{yyyy}", t.Format("2006"),
		"{mm}", t.Format("01"), "{dd}", t.Format("02"), "{seq}", fmt.Sprintf("%03d", r.Seq), "{recording_id}", r.ID)
	key := path.Clean(repl.Replace(tmpl))
	key = strings.TrimLeft(key, "/")
	if !strings.HasSuffix(strings.ToLower(key), ".mp4") {
		key += ".mp4"
	}
	return key
}

// Put stores a segment read from r (size bytes) and returns the backend and
// key used.
func (s *Store) Put(ctx context.Context, rec *store.Recording, r io.Reader, size int64) (backend, key string, err error) {
	v, err := s.Settings(ctx)
	if err != nil {
		return "", "", err
	}
	key = ObjectKey(v.PathTemplate, rec)
	if v.Backend == BackendS3 {
		c, err := s.Client(v.S3)
		if err != nil {
			return "", "", err
		}
		if err := c.Put(ctx, key, r, size, "video/mp4"); err != nil {
			return "", "", fmt.Errorf("upload to S3: %w", err)
		}
		return BackendS3, key, nil
	}
	p, err := s.localPath(key)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", "", err
	}
	tmp := p + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", "", err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		os.Remove(tmp)
		return "", "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return "", "", err
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return "", "", err
	}
	return BackendLocal, key, nil
}

func (s *Store) localPath(key string) (string, error) {
	root := s.LocalDir()
	p := filepath.Join(root, filepath.FromSlash(key))
	if !strings.HasPrefix(p, root+string(filepath.Separator)) {
		return "", errors.New("recording path escapes the recordings directory")
	}
	return p, nil
}

// ReadSeekSizer is an open recording.
type ReadSeekSizer interface {
	io.ReadSeekCloser
	Size() int64
}

type localFile struct {
	*os.File
	size int64
}

func (f localFile) Size() int64 { return f.size }

// ErrGone means the video is not in storage any more.
var ErrGone = errors.New("the video file is missing from storage")

// Open opens a stored recording for reading. Recordings stay where they were
// written: an S3 recording is read with the current bucket settings.
func (s *Store) Open(ctx context.Context, rec *store.Recording) (ReadSeekSizer, error) {
	if rec.Storage == BackendS3 {
		v, err := s.Settings(ctx)
		if err != nil {
			return nil, err
		}
		c, err := s.Client(v.S3)
		if err != nil {
			return nil, err
		}
		r, err := c.NewReader(ctx, rec.ObjectKey)
		if errors.Is(err, objstore.ErrNotFound) {
			return nil, ErrGone
		}
		return r, err
	}
	p, err := s.localPath(rec.ObjectKey)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrGone
	}
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	return localFile{File: f, size: fi.Size()}, nil
}

// Delete removes a stored recording's video (missing is not an error).
func (s *Store) Delete(ctx context.Context, rec *store.Recording) error {
	if rec.ObjectKey == "" {
		return nil
	}
	if rec.Storage == BackendS3 {
		v, err := s.Settings(ctx)
		if err != nil {
			return err
		}
		c, err := s.Client(v.S3)
		if err != nil {
			return err
		}
		return c.Delete(ctx, rec.ObjectKey)
	}
	p, err := s.localPath(rec.ObjectKey)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Drop now-empty directories up to the root.
	root := s.LocalDir()
	for d := filepath.Dir(p); d != root && strings.HasPrefix(d, root); d = filepath.Dir(d) {
		if os.Remove(d) != nil {
			break
		}
	}
	return nil
}

// Test checks that storage works with v (S3: put/get/delete a small object;
// local: write a file).
func (s *Store) Test(ctx context.Context, v Settings) error {
	if v.Backend == BackendS3 {
		c, err := s.Client(v.S3)
		if err != nil {
			return err
		}
		return c.Test(ctx)
	}
	dir := s.LocalDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".webtopui-test-*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

// ---- signed media links ----

// Media link modes.
const (
	ModePlay     = "play"
	ModeDownload = "download"
)

const mediaPurpose = "recording-media"

// MediaToken signs a short-lived link to a recording for one principal
// ("user:<id>" or "key:<id>").
func (s *Store) MediaToken(recID, mode, principal string, exp time.Time) string {
	return s.keys.Sign(mediaPurpose, strings.Join([]string{recID, mode, principal, fmt.Sprint(exp.Unix())}, "|"))
}

// MediaLink is what a token grants.
type MediaLink struct {
	RecordingID string
	Mode        string
	Principal   string
	Expires     time.Time
}

// ParseMediaToken checks a token's signature and expiry.
func (s *Store) ParseMediaToken(tok string, now time.Time) (*MediaLink, error) {
	v, ok := s.keys.Verify(mediaPurpose, tok)
	if !ok {
		return nil, errors.New("invalid link")
	}
	parts := strings.Split(v, "|")
	if len(parts) != 4 {
		return nil, errors.New("invalid link")
	}
	var unix int64
	if _, err := fmt.Sscan(parts[3], &unix); err != nil {
		return nil, errors.New("invalid link")
	}
	exp := time.Unix(unix, 0)
	if now.After(exp) {
		return nil, errors.New("link expired")
	}
	return &MediaLink{RecordingID: parts[0], Mode: parts[1], Principal: parts[2], Expires: exp}, nil
}

// Serve writes a recording to w with range support.
func (s *Store) Serve(w http.ResponseWriter, r *http.Request, rec *store.Recording, download bool) error {
	f, err := s.Open(r.Context(), rec)
	if err != nil {
		return err
	}
	defer f.Close()
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// Opened directly, the response is never a page that can run script.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	name := fmt.Sprintf("%s-%s-%s-%03d.mp4", safe(rec.Username), safe(rec.WorkspaceName), rec.SessionID, rec.Seq)
	disp := "inline"
	if download {
		disp = "attachment"
	}
	w.Header().Set("Content-Disposition", disp+`; filename="`+name+`"`)
	modtime := rec.StartedAt
	if rec.EndedAt != nil {
		modtime = *rec.EndedAt
	}
	http.ServeContent(w, r, "", modtime, f)
	return nil
}
