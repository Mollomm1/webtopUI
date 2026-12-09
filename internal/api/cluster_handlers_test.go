package api

import (
	"strings"
	"testing"

	"webtopui/internal/store"
)

func TestCheckLabels(t *testing.T) {
	ok := []map[string]string{
		nil,
		{"ssd": "yes"},
		{"gpu.vendor": "nvidia", "region/rack": "r1", "a": ""},
	}
	for _, m := range ok {
		if msg := checkLabels(m, false); msg != "" {
			t.Errorf("checkLabels(%v) = %q", m, msg)
		}
	}
	bad := []map[string]string{
		{"SSD": "yes"},
		{"-x": "1"},
		{"x-": "1"},
		{"a b": "1"},
		{"k": "line\nbreak"},
		{"k": strings.Repeat("v", 129)},
		{strings.Repeat("k", 65): "v"},
	}
	for _, m := range bad {
		if checkLabels(m, true) == "" {
			t.Errorf("accepted %v", m)
		}
	}
	many := map[string]string{}
	for i := 0; i < 33; i++ {
		many[strings.Repeat("k", i+1)] = "v"
	}
	if checkLabels(many, false) == "" {
		t.Error("accepted 33 labels")
	}
	// "*" (any value) is for workspace requirements, not host labels.
	if checkLabels(map[string]string{"gpu": "*"}, false) == "" || checkLabels(map[string]string{"gpu": "*"}, true) != "" {
		t.Error("wildcard handling")
	}
}

func TestZoneInput(t *testing.T) {
	str := func(s string) *string { return &s }
	yes := true
	z := &store.Zone{}
	f := zoneInput{Name: str(" Europe "), PublicURL: str("https://eu.webtop.example.com/"),
		SessionDomain: str("EU.webtop.example.com."), IsDefault: &yes}.apply(z)
	if len(f) != 0 {
		t.Fatalf("errors %v", f)
	}
	if z.Name != "Europe" || z.PublicURL != "https://eu.webtop.example.com" || z.SessionDomain != "eu.webtop.example.com" ||
		z.ImagePrepull != "all" || !z.IsDefault || z.WorkspaceIDs == nil {
		t.Fatalf("zone %+v", z)
	}
	for name, in := range map[string]zoneInput{
		"name":           {Name: str("")},
		"public_url":     {Name: str("x"), PublicURL: str("https://eu.example.com/webtop")},
		"session_domain": {Name: str("x"), SessionDomain: str("*.eu.example.com")},
		"image_prepull":  {Name: str("x"), ImagePrepull: str("some")},
	} {
		if f := in.apply(&store.Zone{}); f[name] == "" {
			t.Errorf("%s: errors %v", name, f)
		}
	}
	// The default zone stays the default until another zone takes over.
	no := false
	def := &store.Zone{Name: "Default", IsDefault: true}
	if f := (zoneInput{IsDefault: &no}).apply(def); f["is_default"] == "" {
		t.Error("unset the default zone")
	}
}

func TestStorageTargets(t *testing.T) {
	for target, want := range map[string]bool{
		"/config/Drive":            true,
		"/config/{username}/Cloud": true,
		"/mnt/team":                true,
		"/":                        false,
		"/config":                  false,
		"/config/":                 false,
		"relative":                 false,
		"/config/../etc":           false,
	} {
		if got := validTarget(target); got != want {
			t.Errorf("validTarget(%q) = %v", target, got)
		}
	}
	for name, want := range map[string]string{"Team drive": "Team drive", "a/b": "a-b", "..": "Storage", " ": "Storage"} {
		if got := safeFolder(name); got != want {
			t.Errorf("safeFolder(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestProfileStorageInput(t *testing.T) {
	sk := "secret"
	in := profileStorageInput{Endpoint: "http://seaweedfs:8333", Bucket: "profiles", AccessKeyID: "ak",
		Secret: nullable[string]{Set: true, V: &sk}, PathStyle: true, Prefix: "/tenant/", Exclude: []string{".cache"}}
	v, secret, f := in.settings()
	if len(f) != 0 || secret == nil || *secret != "secret" || v.Region != "us-east-1" || v.Prefix != "tenant" {
		t.Fatalf("settings %+v %v %v", v, secret, f)
	}
	// Clearing the secret: null.
	in.Secret = nullable[string]{Set: true}
	if _, secret, _ := in.settings(); secret == nil || *secret != "" {
		t.Fatal("null does not clear the secret")
	}
	// Left out: keep.
	in.Secret = nullable[string]{}
	if _, secret, _ := in.settings(); secret != nil {
		t.Fatal("a left-out secret is changed")
	}
	for name, bad := range map[string]profileStorageInput{
		"endpoint":    {Bucket: "b", Endpoint: "seaweedfs:8333"},
		"max_size_mb": {MaxSizeMB: -1},
		"exclude":     {Exclude: []string{"../etc"}},
	} {
		if _, _, f := bad.settings(); f[name] == "" {
			t.Errorf("%s accepted: %v", name, f)
		}
	}
}
