package sessions

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"sort"
	"strings"
	"testing"
	"time"

	"webtopui/internal/policy"
	"webtopui/internal/store"
)

func stagingWorkspace() *store.Workspace {
	d := "sha256:abc"
	return &store.Workspace{ID: "w1", Kind: "container", ImageStatus: "ready", ImageDigest: &d, Enabled: true,
		ProfileMode: store.ProfileOff, UpdatedAt: time.Unix(1700000000, 0)}
}

func TestStageFingerprint(t *testing.T) {
	ws := stagingWorkspace()
	r := policy.Resolve(nil, nil, nil)
	base := stageFingerprint(ws, r, "", "", nil, map[string]string{"a": "1", "b": "2"}, "en_US.UTF-8", "UTC")
	if again := stageFingerprint(ws, r, "", "", nil, map[string]string{"b": "2", "a": "1"}, "en_US.UTF-8", "UTC"); again != base {
		t.Fatal("fingerprint depends on map order")
	}
	net := "lab"
	d2 := "sha256:def"
	changes := map[string]string{
		"language": stageFingerprint(ws, r, "", "", nil, map[string]string{"a": "1", "b": "2"}, "fr_FR.UTF-8", "UTC"),
		"timezone": stageFingerprint(ws, r, "", "", nil, map[string]string{"a": "1", "b": "2"}, "en_US.UTF-8", "Europe/Paris"),
		"values":   stageFingerprint(ws, r, "", "", nil, map[string]string{"a": "1", "b": "3"}, "en_US.UTF-8", "UTC"),
		"network":  stageFingerprint(ws, r, "", "", &net, map[string]string{"a": "1", "b": "2"}, "en_US.UTF-8", "UTC"),
		"filter":   stageFingerprint(ws, r, "f1", "", nil, map[string]string{"a": "1", "b": "2"}, "en_US.UTF-8", "UTC"),
		"gateway":  stageFingerprint(ws, r, "", "g1", nil, map[string]string{"a": "1", "b": "2"}, "en_US.UTF-8", "UTC"),
	}
	ws2 := stagingWorkspace()
	ws2.ImageDigest = &d2
	changes["digest"] = stageFingerprint(ws2, r, "", "", nil, map[string]string{"a": "1", "b": "2"}, "en_US.UTF-8", "UTC")
	ws3 := stagingWorkspace()
	ws3.UpdatedAt = ws3.UpdatedAt.Add(time.Second)
	changes["workspace edited"] = stageFingerprint(ws3, r, "", "", nil, map[string]string{"a": "1", "b": "2"}, "en_US.UTF-8", "UTC")
	r2 := policy.Resolve(policy.Values{policy.InternetAccess: !r.Bool(policy.InternetAccess)}, nil, nil)
	changes["internet"] = stageFingerprint(ws, r2, "", "", nil, map[string]string{"a": "1", "b": "2"}, "en_US.UTF-8", "UTC")
	seen := map[string]string{base: "base"}
	for name, fp := range changes {
		if fp == base {
			t.Errorf("changing %s keeps the fingerprint", name)
		}
		if other, dup := seen[fp]; dup {
			t.Errorf("%s and %s share a fingerprint", name, other)
		}
		seen[fp] = name
	}
}

func TestStageable(t *testing.T) {
	r := policy.Resolve(nil, nil, nil)
	ok := func(*store.Workspace) {}
	tests := []struct {
		name   string
		mut    func(*store.Workspace)
		pol    policy.Values
		reason string
	}{
		{"ok", ok, nil, ""},
		{"link", func(w *store.Workspace) { w.Kind = "link" }, nil, "link"},
		{"not pulled", func(w *store.Workspace) { w.ImageStatus = "pulling" }, nil, "not installed"},
		{"no digest", func(w *store.Workspace) { w.ImageDigest = nil }, nil, "not installed"},
		{"disabled", func(w *store.Workspace) { w.Enabled = false }, nil, "disabled"},
		{"enforced profile", func(w *store.Workspace) { w.ProfileMode = store.ProfileEnforced }, nil, "persistent"},
		{"recorded", ok, policy.Values{policy.Recording: true}, "recorded"},
		{"watermark", ok, policy.Values{policy.Watermark: true}, "watermark"},
		{"network choice", func(w *store.Workspace) { w.NetworkChoice = "user"; w.Networks = []string{"a", "b"} }, nil, "network"},
		{"required field", func(w *store.Workspace) {
			w.LaunchForm = []store.LaunchField{{Key: "project", Label: "Project", Type: "text", Required: true}}
		}, nil, "required"},
		{"field with default", func(w *store.Workspace) {
			w.LaunchForm = []store.LaunchField{{Key: "project", Label: "Project", Type: "text", Required: true, Default: "x"}}
		}, nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ws := stagingWorkspace()
			tt.mut(ws)
			pr := r
			if tt.pol != nil {
				pr = policy.Resolve(tt.pol, nil, nil)
			}
			_, _, reason := stageable(ws, pr)
			if (tt.reason == "") != (reason == "") || !strings.Contains(reason, tt.reason) {
				t.Fatalf("reason %q, want %q", reason, tt.reason)
			}
		})
	}
	// A single user-choice network is used as is.
	ws := stagingWorkspace()
	ws.NetworkChoice, ws.Networks = "user", []string{"lab"}
	network, _, reason := stageable(ws, r)
	if reason != "" || network == nil || *network != "lab" {
		t.Fatalf("single network: %v %q", network, reason)
	}
}

func TestStagedEgress(t *testing.T) {
	r := policy.Resolve(policy.Values{policy.InternetAccess: false, policy.WebFilter: "f", policy.EgressGateway: "g"}, nil, nil)
	if f, g := stagedEgress(r); f != "" || g != "" {
		t.Errorf("offline sessions got egress %q %q", f, g)
	}
	r = policy.Resolve(policy.Values{policy.InternetAccess: true, policy.WebFilter: "f", policy.EgressGateway: "g"}, nil, nil)
	if f, g := stagedEgress(r); f != "f" || g != "g" {
		t.Errorf("egress %q %q", f, g)
	}
}

func TestProfileExcluded(t *testing.T) {
	ex := []string{".cache", ".local/share/Trash/", "/Downloads"}
	for name, want := range map[string]bool{
		"config/":                          false,
		"config/.cache":                    true,
		"config/.cache/thumbnails/a.png":   true,
		"./config/.cache/x":                true,
		"config/.cachefoo":                 false,
		"config/.local/share/Trash/files":  true,
		"config/.local/share/applications": false,
		"config/Downloads/big.iso":         true,
		"config/Desktop/notes.txt":         false,
	} {
		if got := excluded(name, ex); got != want {
			t.Errorf("excluded(%q) = %v, want %v", name, got, want)
		}
	}
}

func tarOf(t *testing.T, files map[string]string) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	_ = tw.WriteHeader(&tar.Header{Name: "config/", Typeflag: tar.TypeDir, Mode: 0o755})
	for _, n := range names {
		body := files[n]
		if err := tw.WriteHeader(&tar.Header{Name: n, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body)),
			Uid: 911, Gid: 911}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	return &buf
}

func TestFilterProfile(t *testing.T) {
	v := ProfileStorage{Bucket: "b"}
	v.normalize()
	if v.Prefix != "profiles" || v.MaxSizeMB != 2048 || len(v.Exclude) != len(DefaultProfileExclude) {
		t.Fatalf("defaults %+v", v)
	}
	src := tarOf(t, map[string]string{
		"config/Desktop/notes.txt":          "hello",
		"config/.cache/big":                 strings.Repeat("x", 1000),
		"config/.local/share/Trash/old":     "trash",
		"config/.config/rclone/rclone.conf": "token",
		"config/.bashrc":                    "alias ll='ls -l'",
	})
	var out bytes.Buffer
	if err := filterProfile(src, &out, v); err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(&out)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	got := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		got[h.Name] = string(b)
		if h.Typeflag == tar.TypeReg && h.Uid != 911 {
			t.Errorf("%s lost its owner", h.Name)
		}
	}
	want := map[string]string{"config/": "", "config/Desktop/notes.txt": "hello", "config/.bashrc": "alias ll='ls -l'"}
	if len(got) != len(want) {
		t.Fatalf("archive holds %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}

	// Excluded files do not count toward the size limit; the rest does.
	small := ProfileStorage{MaxSizeMB: 1, Exclude: []string{".cache"}}
	src = tarOf(t, map[string]string{"config/.cache/big": strings.Repeat("x", 2<<20), "config/a": "a"})
	if err := filterProfile(src, io.Discard, small); err != nil {
		t.Fatalf("excluded data counted: %v", err)
	}
	src = tarOf(t, map[string]string{"config/big": strings.Repeat("x", 2<<20)})
	if err := filterProfile(src, io.Discard, small); !errors.Is(err, errProfileTooLarge) {
		t.Fatalf("err %v, want errProfileTooLarge", err)
	}
}

func TestProfileKey(t *testing.T) {
	v := ProfileStorage{Prefix: "tenant/profiles"}
	if got := profileKey(v, "u1", "w1"); got != "tenant/profiles/u1/w1.tar.gz" {
		t.Errorf("key %q", got)
	}
}

func TestSavedAtStop(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { v := t0.Add(d); return &v }
	stopped := &store.Session{ReadyAt: at(0), StoppedAt: at(10 * time.Minute)}
	synced := &store.Profile{Status: "ok", Version: 3, SyncedAt: at(10 * time.Minute)}
	tests := []struct {
		name string
		s    *store.Session
		p    *store.Profile
		want bool
	}{
		{"saved when it stopped", stopped, synced, true},
		{"never stopped (ready or crashed)", &store.Session{ReadyAt: at(0)}, synced, false},
		{"the upload at stop failed", stopped, &store.Profile{Status: "error", Version: 3, SyncedAt: at(-time.Hour)}, false},
		{"last saved before this run", stopped, &store.Profile{Status: "ok", Version: 3, SyncedAt: at(-time.Minute)}, false},
		{"never saved", stopped, &store.Profile{Status: "ok"}, false},
		{"never ready", &store.Session{StoppedAt: at(time.Minute)}, synced, false},
	}
	for _, tt := range tests {
		if got := savedAtStop(tt.s, tt.p); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestZoneSessionDomain(t *testing.T) {
	for _, c := range []struct {
		z    store.Zone
		want string
	}{
		{store.Zone{}, ""},
		{store.Zone{SessionDomain: "Desk.EU.example.com."}, "desk.eu.example.com"},
		{store.Zone{PublicURL: "https://eu.example.com:8443"}, "eu.example.com"},
		{store.Zone{PublicURL: "https://eu.example.com", SessionDomain: "s.eu.example.com"}, "s.eu.example.com"},
		{store.Zone{PublicURL: "://bad"}, ""},
	} {
		if got := zoneSessionDomain(&c.z); got != c.want {
			t.Errorf("%+v: got %q, want %q", c.z, got, c.want)
		}
	}
}
