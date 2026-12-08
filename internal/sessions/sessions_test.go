package sessions

import (
	"bytes"
	"image/png"
	"strings"
	"testing"
	"time"

	"webtopui/internal/store"
)

func TestTemplateExpand(t *testing.T) {
	v := TemplateVars{Username: "alice", UserID: "u1", Email: "a@x.org", WorkspaceID: "w1", SessionID: "s1",
		Attributes: map[string]string{"dept": "sales", "bad": "../etc"}}
	for _, tc := range []struct {
		in, want string
		safe     bool
		err      bool
	}{
		{"/home/{username}/{attr:dept}", "/home/alice/sales", true, false},
		{"vol-{user_id}-{workspace_id}", "vol-u1-w1", true, false},
		{"Hello {email} in {session_id}", "Hello a@x.org in s1", false, false},
		{"/x/{attr:bad}", "", true, true},      // traversal in a path
		{"{attr:bad}", "../etc", false, false}, // fine in file content
		{"/x/{attr:missing}", "", true, true},
		{"/x/{nope}", "", true, true},
	} {
		got, err := v.Expand(tc.in, tc.safe)
		if (err != nil) != tc.err || (!tc.err && got != tc.want) {
			t.Errorf("Expand(%q, %v) = %q, %v", tc.in, tc.safe, got, err)
		}
	}
	if CheckTemplate("/a/{username}/{attr:x}") != nil || CheckTemplate("{unknown}") == nil || CheckTemplate("{attr}") == nil {
		t.Error("CheckTemplate")
	}
}

func TestMappingRules(t *testing.T) {
	r := MappingRules{BindRoots: []string{"/srv/share"}, ReservedVolumePrefix: "webtopui-"}
	bad := []store.VolumeMapping{
		{SourceType: "volume", Source: "data", Target: "/etc/x"},
		{SourceType: "volume", Source: "data", Target: "relative"},
		{SourceType: "volume", Source: "data", Target: "/"},
		{SourceType: "volume", Source: "", Target: "/data"},
		{SourceType: "bind", Source: "/srv/share", Target: "/data"}, // the root itself
		{SourceType: "bind", Source: "/srv/other", Target: "/data"},
		{SourceType: "bind", Source: "/srv/share/../../etc", Target: "/data"},
		{SourceType: "nfs", Source: "x", Target: "/data"},
	}
	for _, v := range bad {
		v := v
		if r.CheckVolume(&v) == nil {
			t.Errorf("accepted %+v", v)
		}
	}
	ok := store.VolumeMapping{SourceType: "bind", Source: "/srv/share/{username}", Target: "/home/{username}/share"}
	if err := r.CheckVolume(&ok); err != nil {
		t.Errorf("rejected %+v: %v", ok, err)
	}
	if (MappingRules{}).CheckVolume(&ok) == nil {
		t.Error("bind mappings must be off without bind roots")
	}

	vars := TemplateVars{Username: "usr", UserID: "u1"}
	ms := []*store.Mapping{
		{Name: "a", Kind: "volume", Volume: &store.VolumeMapping{SourceType: "volume", Source: "team-{user_id}", Target: "/data"}},
		{Name: "b", Kind: "volume", Volume: &store.VolumeMapping{SourceType: "volume", Source: "other", Target: "/data"}},
		{Name: "c", Kind: "file", File: &store.FileMapping{Target: "/config/hello-{username}.txt", Content: "hi {username}", Owner: "user"}},
	}
	mounts, files, err := r.Render(ms, vars)
	if err != nil {
		t.Fatal(err)
	}
	if len(mounts) != 1 || mounts[0].Source != "other" || mounts[0].Target != "/data" {
		t.Errorf("later mapping must win per target: %+v", mounts)
	}
	if len(files) != 1 || files[0].Path != "/config/hello-usr.txt" || string(files[0].Content) != "hi usr" || files[0].UID != 911 {
		t.Errorf("files: %+v", files)
	}
	// A template can land a target in a denied directory only after expansion.
	sneaky := []*store.Mapping{{Name: "s", Kind: "volume", Volume: &store.VolumeMapping{SourceType: "volume", Source: "x",
		Target: "/{username}"}}}
	if _, _, err := r.Render(sneaky, vars); err == nil {
		t.Error("expanded target /usr accepted")
	}
	reserved := []*store.Mapping{{Name: "r", Kind: "volume", Volume: &store.VolumeMapping{SourceType: "volume",
		Source: "webtopui-profile-x", Target: "/data"}}}
	if _, _, err := r.Render(reserved, vars); err == nil {
		t.Error("reserved volume accepted")
	}
}

func TestLaunchFormValues(t *testing.T) {
	form := []store.LaunchField{
		{Key: "project", Type: "text", Required: true, MaxLength: 10, Env: "PROJECT"},
		{Key: "size", Type: "select", Options: []string{"s", "m"}, Default: "s", Env: "SIZE"},
		{Key: "gpu", Type: "checkbox", Env: "GPU"},
	}
	out, errs := LaunchFormValues(form, map[string]string{"project": "demo", "gpu": "true", "extra": "x"})
	if len(errs) != 0 || out["project"] != "demo" || out["size"] != "s" || out["gpu"] != "true" || out["extra"] != "" {
		t.Errorf("out %v errs %v", out, errs)
	}
	_, errs = LaunchFormValues(form, map[string]string{"project": "", "size": "xl"})
	if errs["launch_values.project"] == "" || errs["launch_values.size"] == "" {
		t.Errorf("errs %v", errs)
	}
	_, errs = LaunchFormValues(form, map[string]string{"project": "a\nb"})
	if errs["launch_values.project"] == "" {
		t.Error("multi-line value accepted")
	}
	_, errs = LaunchFormValues(form, map[string]string{"project": strings.Repeat("x", 11)})
	if errs["launch_values.project"] == "" {
		t.Error("over-long value accepted")
	}
}

func TestReservedEnv(t *testing.T) {
	for _, k := range []string{"PASSWORD", "CUSTOM_USER", "SELKIES_MASTER_TOKEN", "SELKIES_ENABLE_SHARING", "SUBFOLDER", "TZ"} {
		if !ReservedEnv(k) {
			t.Errorf("%s must be reserved", k)
		}
	}
	if ReservedEnv("MY_APP_SETTING") || !ValidEnvName("MY_APP_SETTING") || ValidEnvName("1BAD") || ValidEnvName("A-B") {
		t.Error("env name checks")
	}
}

func TestWatermarkPNG(t *testing.T) {
	b, err := WatermarkPNG("alice", "203.0.113.7", time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() < 100 || img.Bounds().Dy() < 20 {
		t.Fatalf("watermark too small: %v", img.Bounds())
	}
	// Mostly transparent, with some visible text pixels.
	var opaque, clear int
	for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
		for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
			if _, _, _, a := img.At(x, y).RGBA(); a == 0 {
				clear++
			} else {
				opaque++
			}
		}
	}
	if opaque == 0 || clear < opaque {
		t.Errorf("unexpected watermark coverage: %d opaque, %d clear", opaque, clear)
	}
}

func TestRateGate(t *testing.T) {
	g := newRateGate(1, 3)
	n := 0
	for i := 0; i < 10; i++ {
		if g.allow("s") {
			n++
		}
	}
	if n != 3 || !g.allow("other") {
		t.Errorf("burst allowed %d", n)
	}
}
