package policy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	raw := map[string]any{}
	if err := json.Unmarshal([]byte(`{"clipboard_up": false, "max_sessions_per_user": 3, "keepalive_expiration": 120}`), &raw); err != nil {
		t.Fatal(err)
	}
	v, errs := Validate(ScopeGroup, raw)
	if errs != nil {
		t.Fatalf("unexpected errors: %v", errs)
	}
	if v[ClipboardUp] != false || v[MaxSessionsPerUser] != 3 || v[KeepaliveExpiration] != 120 {
		t.Fatalf("bad values: %#v", v)
	}

	_, errs = Validate(ScopeWorkspace, map[string]any{
		MaxSessionsPerUser:  2.0,   // not allowed at workspace scope
		"nope":              true,  // unknown
		Audio:               "yes", // wrong type
		KeepaliveExpiration: 10.0,  // below min
		SessionTimeLimit:    1.5,   // not whole
	})
	for _, k := range []string{MaxSessionsPerUser, "nope", Audio, KeepaliveExpiration, SessionTimeLimit} {
		if _, ok := errs[k]; !ok {
			t.Errorf("expected error for %s, got %v", k, errs)
		}
	}
}

func TestResolvePriority(t *testing.T) {
	r := Resolve(
		Values{ClipboardUp: false, MaxSessionsPerUser: 5},
		[]GroupValues{
			{Name: "everyone", Priority: 1000, Values: Values{ClipboardUp: true, Audio: false}},
			{Name: "devs", Priority: 10, Values: Values{Audio: true, MaxSessionsPerUser: 9}},
			{Name: "ops", Priority: 10, Values: Values{Audio: false, Sudo: true}},
		},
		Values{Sudo: false, MaxSessionsPerUser: 1}, // max_sessions not allowed at workspace scope: ignored
	)
	cases := map[string]struct {
		v   any
		src string
	}{
		ClipboardUp:        {true, "group:everyone"},
		Audio:              {true, "group:devs"}, // devs and ops tie at 10; name order wins
		MaxSessionsPerUser: {9, "group:devs"},
		Sudo:               {false, "workspace"},
		Printing:           {true, "default"},
		Microphone:         {false, "default"},
	}
	for k, want := range cases {
		if r.Values[k] != want.v || r.Source[k] != want.src {
			t.Errorf("%s = %v (%s), want %v (%s)", k, r.Values[k], r.Source[k], want.v, want.src)
		}
	}
}

func TestSanitizeDropsInvalid(t *testing.T) {
	v := Sanitize(ScopeWorkspace, map[string]any{Audio: true, "removed_key": 1, MaxSessionsPerUser: 2.0, KeepaliveExpiration: 1.0})
	if len(v) != 1 || v[Audio] != true {
		t.Fatalf("got %#v", v)
	}
}

// Golden env outputs (PLAN §8: unit tests for the policy translator).
func TestEnvGolden(t *testing.T) {
	cases := map[string]Values{
		"defaults": {},
		"locked_down": {
			ClipboardUp: false, ClipboardDown: false, Uploads: false, Downloads: false, Printing: false,
			Audio: false, Microphone: true, Webcam: false, Gamepad: false, HardenDesktop: true, Sudo: true,
		},
		"clipboard_in_upload_only": {ClipboardUp: true, ClipboardDown: false, Uploads: true, Downloads: false},
		"clipboard_out_download_only": {ClipboardUp: false, ClipboardDown: true, Uploads: false, Downloads: true,
			Microphone: true, Webcam: true, Sudo: true, AppInstall: true},
		"kiosk": {Kiosk: true},
		"streaming_watermark": {StreamingEncoder: "h264enc", MaxFramerate: 30, MaxVideoBitrate: 4000,
			MultiMonitor: false, Watermark: true, WatermarkLocation: "bottom_right"},
	}
	update := os.Getenv("UPDATE_GOLDEN") != ""
	for name, ws := range cases {
		t.Run(name, func(t *testing.T) {
			env := Env(Resolve(nil, nil, ws))
			got := renderEnv(env)
			path := filepath.Join("testdata", name+".env")
			if update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with UPDATE_GOLDEN=1 to create)", err)
			}
			if got != string(want) {
				t.Errorf("env mismatch for %s\n--- got\n%s\n--- want\n%s", name, got, want)
			}
		})
	}
}

func renderEnv(env map[string]string) string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + env[k] + "\n")
	}
	return b.String()
}

func TestCompatWarnings(t *testing.T) {
	if w := CompatWarnings(FamilyWebtop, Values{}, Values{Kiosk: true}); len(w) != 1 || w[0].Key != Kiosk {
		t.Fatalf("webtop+kiosk: %v", w)
	}
	if w := CompatWarnings(FamilyApp, Values{Kiosk: true}); len(w) != 0 {
		t.Fatalf("app+kiosk: %v", w)
	}
	if w := PathRoutingWarning(Values{Sudo: false}, Values{Sudo: true}); len(w) != 1 || w[0].Key != Sudo {
		t.Errorf("path routing + sudo: %v", w)
	}
	if w := PathRoutingWarning(Values{}); len(w) != 0 {
		t.Errorf("path routing without sudo: %v", w)
	}
	if w := CompatWarnings(FamilyCustom); len(w) != 1 || w[0].Key != "*" {
		t.Fatalf("custom: %v", w)
	}
}

func TestDefsAreConsistent(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range Defs {
		if seen[d.Key] {
			t.Errorf("duplicate key %s", d.Key)
		}
		seen[d.Key] = true
		if _, err := d.normalize(d.Default); err != nil {
			t.Errorf("%s: default %v invalid: %v", d.Key, d.Default, err)
		}
		if len(d.Scopes) == 0 || d.Label == "" || d.Description == "" || d.Category == "" {
			t.Errorf("%s: incomplete definition", d.Key)
		}
	}
	if !reflect.DeepEqual(len(byKey), len(Defs)) {
		t.Error("index out of sync")
	}
}

func TestZeroLabelAndLaunchLayer(t *testing.T) {
	v, errs := Validate(ScopeWorkspace, map[string]any{IdleDisconnect: 0.0, MaxFramerate: 30.0})
	if errs != nil || v[IdleDisconnect] != 0 || v[MaxFramerate] != 30 {
		t.Fatalf("zero-label values: %v %v", v, errs)
	}
	if _, errs := Validate(ScopeWorkspace, map[string]any{IdleDisconnect: 30.0, MaxFramerate: 4.0}); len(errs) != 2 {
		t.Fatalf("values between 0 and min must fail: %v", errs)
	}
	lv, errs := ValidateLaunch(map[string]any{SessionTimeLimit: 600.0, Sudo: true})
	if _, ok := errs[Sudo]; !ok || len(lv) != 1 {
		t.Fatalf("only launch keys may be overridden: %v %v", lv, errs)
	}
	r := ResolveLaunch(nil, nil, Values{SessionTimeLimit: 60}, lv)
	if r.Int(SessionTimeLimit) != 600 || r.Source[SessionTimeLimit] != "launch" {
		t.Fatalf("launch layer: %v %v", r.Values[SessionTimeLimit], r.Source[SessionTimeLimit])
	}
	r = FromValues(Values{Sudo: true})
	if !r.Bool(Sudo) || r.String(KeepaliveAction) != ActionDelete {
		t.Fatalf("FromValues must fill defaults: %v", r.Values)
	}
}
