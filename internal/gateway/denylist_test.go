package gateway

import (
	"net/url"
	"path"
	"strings"
	"testing"
)

func TestManagerOnlyPath(t *testing.T) {
	deny := []struct{ p, base string }{
		{"/computer-use", "/"},
		{"/computer-use/", "/"},
		{"//computer-use", "/"},
		{"/./computer-use", "/"},
		{"/x/../computer-use", "/"},
		{"/Computer-Use", "/"},
		{"/%63omputer-use", "/"},
		{"/%2563omputer-use", "/"},
		{"/api/computer-use", "/"},
		{"/api//computer-use", "/"},
		{"/record_start", "/"},
		{"/record_stop", "/"},
		{"/record_status", "/"},
		{"/api/recording", "/"},
		{"/api/recording;x=1", "/"},
		{"/s/abcdefghijklmnop/computer-use", "/s/abcdefghijklmnop/"},
		{"/s/abcdefghijklmnop/api/recording", "/s/abcdefghijklmnop/"},
		{"/s/abcdefghijklmnop//record_start", "/s/abcdefghijklmnop/"},
		{"/s/abcdefghijklmnop/x/../record_stop", "/s/abcdefghijklmnop/"},
		{"\\computer-use", "/"},
	}
	for _, c := range deny {
		if !managerOnlyPath(c.p, c.base) {
			t.Errorf("managerOnlyPath(%q, %q) = false, want true", c.p, c.base)
		}
	}
	allow := []struct{ p, base string }{
		{"/", "/"},
		{"/index.html", "/"},
		{"/websocket", "/"},
		{"/api/settings", "/"},
		{"/files/recording.mp4", "/"},
		{"/computer-user", "/"},
		{"/api/recordings-list", "/"},
		{"/s/abcdefghijklmnop/", "/s/abcdefghijklmnop/"},
		{"/s/abcdefghijklmnop/websocket", "/s/abcdefghijklmnop/"},
	}
	for _, c := range allow {
		if managerOnlyPath(c.p, c.base) {
			t.Errorf("managerOnlyPath(%q, %q) = true, want false", c.p, c.base)
		}
	}
}

// FuzzManagerOnlyPath checks that no spelling of a manager-only endpoint a
// path-normalizing server would route to it gets through.
func FuzzManagerOnlyPath(f *testing.F) {
	for _, s := range []string{"/computer-use", "/a/../record_start", "/%2e%2e/api/recording", "//x", "/s/x/"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, p string) {
		// What a lenient server would route to: decoded, cleaned, lowercased.
		d := p
		for i := 0; i < 4; i++ {
			x, err := url.PathUnescape(d)
			if err != nil || x == d {
				break
			}
			d = x
		}
		d = strings.Trim(path.Clean("/"+strings.ToLower(strings.ReplaceAll(d, "\\", "/"))), "/")
		for _, ep := range managerOnly {
			if d == ep && !strings.Contains(p, ";") && !managerOnlyPath(p, "/") {
				t.Fatalf("%q routes to %s but is not refused", p, ep)
			}
		}
	})
}
