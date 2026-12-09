package sessions

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
	"time"

	"webtopui/internal/docker"
	"webtopui/internal/policy"
)

func TestPeriodStarts(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Skip("no tzdata")
	}
	// Sunday 2026-03-29 23:30 in Paris (DST started that morning).
	now := time.Date(2026, 3, 29, 23, 30, 0, 0, paris)
	starts, next := periodStarts(now.UTC(), paris)
	want := map[string]time.Time{
		PeriodDay:   time.Date(2026, 3, 29, 0, 0, 0, 0, paris),
		PeriodWeek:  time.Date(2026, 3, 23, 0, 0, 0, 0, paris), // Monday
		PeriodMonth: time.Date(2026, 3, 1, 0, 0, 0, 0, paris),
	}
	for k, w := range want {
		if !starts[k].Equal(w) {
			t.Errorf("start %s = %v, want %v", k, starts[k], w)
		}
	}
	if !next[PeriodDay].Equal(time.Date(2026, 3, 30, 0, 0, 0, 0, paris)) {
		t.Errorf("next day = %v", next[PeriodDay])
	}
	if !next[PeriodWeek].Equal(time.Date(2026, 3, 30, 0, 0, 0, 0, paris)) {
		t.Errorf("next week = %v", next[PeriodWeek])
	}
	if !next[PeriodMonth].Equal(time.Date(2026, 4, 1, 0, 0, 0, 0, paris)) {
		t.Errorf("next month = %v", next[PeriodMonth])
	}
	if _, ok := next[PeriodTotal]; ok {
		t.Error("total has no next period")
	}
	// A Monday is its own week start.
	mon := time.Date(2026, 3, 30, 8, 0, 0, 0, time.UTC)
	s, _ := periodStarts(mon, time.UTC)
	if !s[PeriodWeek].Equal(time.Date(2026, 3, 30, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("monday week start = %v", s[PeriodWeek])
	}
}

func TestUsagePool(t *testing.T) {
	groups := []policy.GroupValues{{ID: "g1", Name: "eng"}, {ID: "g2", Name: "ops"}}
	r := policy.Resolved{
		Values: policy.Values{policy.UsageLimitScope: policy.UsageScopeGroup, policy.UsageHoursWeek: 10},
		Source: map[string]string{policy.UsageHoursWeek: "group:ops"},
	}
	pool, name := usagePool(r, "u1", groups)
	if pool.GroupID != "g2" || pool.UserID != "u1" || name != "ops" {
		t.Errorf("group pool = %+v %q", pool, name)
	}
	// Limit from the system settings: there is no group pool.
	r.Source[policy.UsageHoursWeek] = "system"
	if pool, _ := usagePool(r, "u1", groups); pool.GroupID != "" {
		t.Errorf("system limit gave group pool %+v", pool)
	}
	// Scope user.
	r.Values[policy.UsageLimitScope] = policy.UsageScopeUser
	r.Source[policy.UsageHoursWeek] = "group:ops"
	if pool, _ := usagePool(r, "u1", groups); pool.GroupID != "" {
		t.Errorf("user scope gave group pool %+v", pool)
	}
}

func TestUsageLimitError(t *testing.T) {
	reset := time.Date(2026, 3, 30, 0, 0, 0, 0, time.UTC)
	e := &UsageLimitError{Period: PeriodWeek, Limit: 10 * time.Hour, ResetsAt: &reset, Pool: "ops"}
	if got := e.Error(); got != "group ops's week usage limit of 10 hours is used up; it resets 2026-03-30 00:00 UTC" {
		t.Errorf("error = %q", got)
	}
	e = &UsageLimitError{Period: PeriodTotal, Limit: 90 * time.Minute}
	if got := e.Error(); got != "your total usage limit of 1.5 hours is used up" {
		t.Errorf("error = %q", got)
	}
	if (UsageLimit{LimitSeconds: 10, UsedSeconds: 30}).Remaining() != 0 || (UsageLimit{}).Remaining() != -1 {
		t.Error("Remaining")
	}
}

func TestCleanConfig(t *testing.T) {
	src := &docker.Image{}
	src.Config.Env = []string{"PATH=/usr/bin", "PUID=911"}
	src.Config.Cmd = []string{"/init"}
	src.Config.Labels = map[string]string{"org.opencontainers.image.title": "webtop"}
	cfg := cleanConfig(src,
		[]string{"PATH=/usr/bin", "PASSWORD=secret", "PIXELFLUX_CU_TOKEN=abc", "PUID=1000"},
		map[string]string{"webtopui.session": "x", "org.opencontainers.image.title": "webtop"})
	env := strings.Join(cfg.Env, " ")
	if strings.Contains(env, "secret") || strings.Contains(env, "abc") {
		t.Errorf("secrets leaked: %v", cfg.Env)
	}
	for _, want := range []string{"PASSWORD=", "PIXELFLUX_CU_TOKEN=", "PUID=911", "PATH=/usr/bin"} {
		if !strings.Contains(" "+env+" ", " "+want+" ") {
			t.Errorf("env %v lacks %s", cfg.Env, want)
		}
	}
	if v, ok := cfg.Labels["webtopui.session"]; !ok || v != "" {
		t.Errorf("session label not blanked: %v", cfg.Labels)
	}
	if cfg.Labels["org.opencontainers.image.title"] != "webtop" || len(cfg.Cmd) != 1 {
		t.Errorf("source config not kept: %+v", cfg)
	}
}

func TestValidImageRef(t *testing.T) {
	for _, ok := range []string{"registry.example.com/team/desktop:v1", "localhost:5000/x:latest", "desk:1", "desk"} {
		if err := ValidImageRef(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Desk:1", "desk@sha256:abc", "a b:1"} {
		if ValidImageRef(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if registryHost("localhost:5000/x") != "localhost:5000" || registryHost("team/x") != "https://index.docker.io/v1/" ||
		registryHost("ghcr.io/a/b") != "ghcr.io" {
		t.Error("registryHost")
	}
}

func TestDownscale(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	for y := 0; y < 1080; y++ {
		for x := 0; x < 1920; x++ {
			src.Set(x, y, color.RGBA{uint8(x), uint8(y), 0, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	out, err := Downscale(buf.Bytes(), 480)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 480 || b.Dy() != 270 {
		t.Errorf("size = %v", b)
	}
	if _, err := Downscale([]byte("not an image"), 480); err == nil {
		t.Error("garbage accepted")
	}
}
