package catalog

import (
	"regexp"
	"strings"
	"testing"
)

func TestBuiltinRegistry(t *testing.T) {
	r, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	entries := r.Entries()
	if len(entries) == 0 {
		t.Fatal("empty registry")
	}
	id := regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	seenDesktop := false
	for i, e := range entries {
		if !id.MatchString(e.ID) || e.Name == "" || e.Description == "" {
			t.Errorf("%q: id, name and description are required", e.ID)
		}
		if !strings.HasPrefix(e.Image, "lscr.io/linuxserver/") || !strings.Contains(e.Image, ":") {
			t.Errorf("%s: image %q must be a tagged LinuxServer image", e.ID, e.Image)
		}
		if e.Family != "webtop" && e.Family != "app" {
			t.Errorf("%s: family %q", e.ID, e.Family)
		}
		if len(e.Categories) == 0 || len(e.Architectures) == 0 {
			t.Errorf("%s: categories and architectures are required", e.ID)
		}
		if !strings.HasPrefix(e.ThumbnailURL, "https://") {
			t.Errorf("%s: thumbnail %q must be https", e.ID, e.ThumbnailURL)
		}
		switch e.Wayland {
		case WaylandYes, WaylandNo, WaylandOnly:
		case "":
			if e.Family == "webtop" {
				t.Errorf("%s: desktops must say whether they support Wayland", e.ID)
			}
		default:
			t.Errorf("%s: wayland %q", e.ID, e.Wayland)
		}
		// Desktops are listed first.
		if e.Family == "webtop" {
			if i > 0 && !seenDesktop {
				t.Errorf("%s: desktops must sort before apps", e.ID)
			}
			seenDesktop = true
		}
		if got, ok := r.Get(e.ID); !ok || got.Image != e.Image {
			t.Errorf("Get(%s) = %v, %v", e.ID, got, ok)
		}
	}
	if _, ok := r.Get("no-such-entry"); ok {
		t.Error("Get of an unknown id succeeded")
	}
	id1 := "webtop-ubuntu-mate"
	if e, ok := r.ForImage(&id1, "lscr.io/linuxserver/webtop:ubuntu-mate"); !ok || e.Wayland != WaylandNo {
		t.Errorf("ForImage(ubuntu-mate) = %v, %v", e, ok)
	}
	if _, ok := r.ForImage(&id1, "lscr.io/linuxserver/webtop:ubuntu-xfce"); ok {
		t.Error("ForImage matched a workspace whose image was changed")
	}
	if _, ok := r.ForImage(nil, "lscr.io/linuxserver/webtop:ubuntu-mate"); ok {
		t.Error("ForImage matched a custom workspace")
	}
}
