//go:build integration

// Package integration runs real Selkies images to check that the policy
// translator's output is enforced (spike S3, PLAN §8 / risk R1), and that
// the workspace graphics settings reach Selkies (ADR 0012), and that Selkies
// secure mode behaves as sharing relies on (spike S2, ADR 0014).
//
//	WEBTOPUI_TEST_IMAGE=lscr.io/linuxserver/webtop:ubuntu-xfce \
//	  go test -tags integration ./test/integration/ -run Policy -v
//	WEBTOPUI_TEST_RENDER_NODE=/dev/dri/renderD128 \
//	  go test -tags integration ./test/integration/ -run Graphics -v
//	go test -tags integration ./test/integration/ -run SecureMode -v
package integration

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"webtopui/internal/docker"
	"webtopui/internal/policy"
	"webtopui/internal/runtime"
	"webtopui/internal/sessions"
)

type want struct {
	value  any
	locked *bool // nil = do not check
}

var (
	yes = func() *bool { b := true; return &b }()
	no  = func() *bool { b := false; return &b }()
)

var cases = []struct {
	name   string
	values policy.Values
	expect map[string]want
}{
	{"defaults", policy.Values{}, map[string]want{
		"enable_clipboard":        {"true", nil},
		"clipboard_in_enabled":    {true, nil},
		"clipboard_out_enabled":   {true, nil},
		"clipboard_seamless":      {true, yes},
		"file_transfers":          {[]any{"upload", "download"}, nil},
		"printing_enabled":        {true, yes},
		"audio_enabled":           {true, yes},
		"microphone_enabled":      {false, yes},
		"webcam_enabled":          {false, yes},
		"ui_sidebar_show_webcam":  {false, nil},
		"gamepad_enabled":         {true, yes},
		"enable_sharing":          {true, yes},
		"enable_shared":           {false, yes},
		"enable_collab":           {false, yes},
		"ui_sidebar_show_apps":    {false, nil},
		"ui_sidebar_show_sharing": {false, nil},
		"command_enabled":         {false, yes},
	}},
	{"locked_down", policy.Values{
		policy.ClipboardUp: false, policy.ClipboardDown: false, policy.Uploads: false, policy.Downloads: false,
		policy.Printing: false, policy.Audio: false, policy.Microphone: true, policy.Webcam: false,
		policy.Gamepad: false, policy.HardenDesktop: true,
	}, map[string]want{
		"enable_clipboard":          {"false", nil},
		"clipboard_in_enabled":      {false, nil},
		"clipboard_out_enabled":     {false, nil},
		"file_transfers":            {[]any{}, nil},
		"ui_sidebar_show_files":     {false, nil},
		"ui_sidebar_show_clipboard": {false, nil},
		"printing_enabled":          {false, yes},
		"audio_enabled":             {false, yes},
		"microphone_enabled":        {false, yes},
		"webcam_enabled":            {false, yes},
		"gamepad_enabled":           {false, yes},
		"command_enabled":           {false, yes},
	}},
	{"clipboard_in_upload_only", policy.Values{policy.ClipboardDown: false, policy.Downloads: false}, map[string]want{
		"enable_clipboard":      {"in", nil},
		"clipboard_in_enabled":  {true, nil},
		"clipboard_out_enabled": {false, nil},
		"file_transfers":        {[]any{"upload"}, nil},
	}},
	{"clipboard_out_download_only", policy.Values{policy.ClipboardUp: false, policy.Uploads: false,
		policy.Microphone: true, policy.Webcam: true, policy.AppInstall: true}, map[string]want{
		"enable_clipboard":      {"out", nil},
		"clipboard_in_enabled":  {false, nil},
		"clipboard_out_enabled": {true, nil},
		"file_transfers":        {[]any{"download"}, nil},
		"microphone_enabled":    {true, yes},
		// LinuxServer's init rewrites the webcam switch to a plain "true"
		// when the webcam is allowed, so the user may toggle it.
		"webcam_enabled":       {true, no},
		"ui_sidebar_show_apps": {true, nil},
		"command_enabled":      {true, yes},
	}},
	// Streaming caps and the watermark (Phase 2). The expected values are
	// filled from the server's settings below.
	{"streaming_watermark", policy.Values{policy.StreamingEncoder: "h264enc", policy.MaxFramerate: 30,
		policy.MaxVideoBitrate: 4000, policy.MultiMonitor: false, policy.Watermark: true,
		policy.WatermarkLocation: "bottom_right"}, streamingWant},
	// Kiosk wins over the app installer: no command messages, no Apps panel.
	{"kiosk", policy.Values{policy.Kiosk: true, policy.AppInstall: true}, map[string]want{
		"command_enabled":      {false, yes},
		"ui_sidebar_show_apps": {false, nil},
	}},
}

// streamingWant is checked for the streaming_watermark case: one encoder,
// "initial,min-max" ranges for frame rate and bitrate, no second screen, and
// the watermark position (the PNG itself is written by startSelkies).
var streamingWant = map[string]want{
	"encoder":            {"h264enc", nil},
	"framerate":          {[]any{float64(8), float64(30)}, nil},
	"video_bitrate":      {[]any{float64(100), float64(4000)}, nil},
	"second_screen":      {false, nil},
	"watermark_location": {float64(4), nil},
	"enable_sharing":     {true, yes},
}

// setup connects to Docker and makes sure the test image is present.
func setup(t *testing.T) (context.Context, *docker.Client, string) {
	t.Helper()
	image := os.Getenv("WEBTOPUI_TEST_IMAGE")
	if image == "" {
		image = "lscr.io/linuxserver/webtop:ubuntu-xfce"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t.Cleanup(cancel) // not defer: parallel subtests run after this function returns
	dc, err := docker.New(ctx, envOr("WEBTOPUI_DOCKER_HOST", "unix:///var/run/docker.sock"))
	if err != nil {
		t.Skipf("docker not available: %v", err)
	}
	if _, err := dc.ImageInspect(ctx, image); err != nil {
		t.Logf("pulling %s", image)
		if err := dc.ImagePull(ctx, image, nil); err != nil {
			t.Fatalf("pull: %v", err)
		}
	}
	return ctx, dc, image
}

func TestPolicyEnforcement(t *testing.T) {
	ctx, dc, image := setup(t)
	var mu sync.Mutex
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			settings := runAndReadSettings(ctx, t, dc, image, tc.name, policy.Env(policy.Resolve(nil, nil, tc.values)), runtime.Graphics{})
			mu.Lock()
			defer mu.Unlock()
			for key, w := range tc.expect {
				raw, ok := settings[key]
				if !ok {
					t.Errorf("%s: missing from the server's settings", key)
					continue
				}
				var s struct {
					Value  any   `json:"value"`
					Locked *bool `json:"locked"`
				}
				_ = json.Unmarshal(raw, &s)
				if !reflect.DeepEqual(normalize(s.Value), w.value) {
					t.Errorf("%s = %#v, want %#v", key, s.Value, w.value)
				}
				if w.locked != nil && (s.Locked == nil || *s.Locked != *w.locked) {
					t.Errorf("%s locked = %v, want %v", key, deref(s.Locked), *w.locked)
				}
			}
		})
	}
}

// TestGraphics checks that Force Wayland reaches Selkies, on the GPU render
// node named by WEBTOPUI_TEST_RENDER_NODE (e.g. /dev/dri/renderD128) when set,
// else in software (ADR 0012).
func TestGraphics(t *testing.T) {
	ctx, dc, image := setup(t)
	g := runtime.Graphics{GPU: runtime.GPUNone, ForceWayland: true}
	if node := os.Getenv("WEBTOPUI_TEST_RENDER_NODE"); node != "" {
		g.GPU, g.Device = runtime.GPUDRI, node
	}
	settings := runAndReadSettings(ctx, t, dc, image, "graphics", policy.Env(policy.Resolve(nil, nil, nil)), g)
	var wayland struct {
		Value any `json:"value"`
	}
	if err := json.Unmarshal(settings["wayland"], &wayland); err != nil || wayland.Value != true {
		t.Errorf("wayland = %s, want true", settings["wayland"])
	}
	t.Logf("GPU %s %s: encoder backends %s", g.GPU, g.Device, settings["encoder_backends"])
}

func normalize(v any) any {
	if v == nil {
		return []any{} // an empty list is reported as null by some versions
	}
	return v
}

func deref(b *bool) any {
	if b == nil {
		return nil
	}
	return *b
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

const user, pass = "itest", "integration-test-password"

// runAndReadSettings starts the image with env and g's devices and env, waits
// for Selkies, connects to its WebSocket and returns the "settings" object the
// server sends clients.
func runAndReadSettings(ctx context.Context, t *testing.T, dc *docker.Client, image, name string, env map[string]string, g runtime.Graphics) map[string]json.RawMessage {
	t.Helper()
	base := startSelkies(ctx, t, dc, image, name, env, g)
	h := http.Header{}
	h.Set("Authorization", "Basic "+basic(user, pass))
	wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(wctx, "ws://"+base+"/api/websockets", &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatalf("websocket: %v", err)
	}
	defer ws.CloseNow()
	ws.SetReadLimit(16 << 20)
	for {
		typ, data, err := ws.Read(wctx)
		if err != nil {
			t.Fatalf("read settings: %v", err)
		}
		if typ == websocket.MessageText && strings.HasPrefix(string(data), `{"settings"`) {
			var m struct {
				Settings map[string]json.RawMessage `json:"settings"`
			}
			if err := json.Unmarshal(data, &m); err != nil {
				t.Fatal(err)
			}
			if dir := os.Getenv("WEBTOPUI_TEST_FIXTURES"); dir != "" {
				_ = os.WriteFile(dir+"/"+name+".settings.json", data, 0o644)
			}
			return m.Settings
		}
	}
}

// startSelkies creates and starts the image with env (plus g's devices and
// env), writes the watermark the env asks for, waits until Selkies serves its
// client and returns its ip:port.
func startSelkies(ctx context.Context, t *testing.T, dc *docker.Client, image, name string, env map[string]string, g runtime.Graphics) string {
	t.Helper()
	for k, v := range g.Env() {
		env[k] = v
	}
	env["CUSTOM_USER"], env["PASSWORD"], env["START_DOCKER"] = user, pass, "false"
	hc := docker.HostConfig{ShmSize: 1 << 30, Memory: 2 << 30}
	g.Apply(&hc, false)
	var list []string
	for k, v := range env {
		list = append(list, k+"="+v)
	}
	cname := "webtopui-itest-" + strings.ReplaceAll(name, "_", "-")
	_ = dc.ContainerRemove(ctx, cname)
	id, err := dc.ContainerCreate(ctx, cname, docker.ContainerConfig{Image: image, Env: list,
		Labels: map[string]string{"webtopui.itest": "true"}},
		hc, "bridge")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() { _ = dc.ContainerRemove(context.Background(), id) })
	if path := env["SELKIES_WATERMARK_PATH"]; path != "" {
		png, err := sessions.WatermarkPNG("itest", "192.0.2.1", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := dc.CopyToContainer(ctx, id, "/", tarOf(path, png)); err != nil {
			t.Fatalf("write watermark: %v", err)
		}
	}
	if err := dc.ContainerStart(ctx, id); err != nil {
		t.Fatalf("start: %v", err)
	}
	c, err := dc.ContainerInspect(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	ip := c.NetworkSettings.Networks["bridge"].IPAddress
	base := fmt.Sprintf("%s:3000", ip)
	deadline := time.Now().Add(2 * time.Minute)
	for {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+base+"/", nil)
		req.SetBasicAuth(user, pass)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("selkies did not become ready")
		}
		time.Sleep(500 * time.Millisecond)
	}
	return base
}

// tarOf is a tar archive holding one file at path (relative to /).
func tarOf(path string, content []byte) []byte {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Name: strings.TrimPrefix(path, "/"), Mode: 0o644, Size: int64(len(content))})
	_, _ = tw.Write(content)
	_ = tw.Close()
	return buf.Bytes()
}

func basic(u, p string) string {
	return base64.StdEncoding.EncodeToString([]byte(u + ":" + p))
}
