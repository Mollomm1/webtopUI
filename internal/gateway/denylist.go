package gateway

import (
	"net/url"
	"path"
	"strings"
)

// managerOnly are Selkies endpoints only the manager may call (with the
// session's computer-use token): input injection, screenshots and recording
// control. In secure mode the gateway passes a browser's own bearer token
// through, so these are refused by path before proxying.
var managerOnly = []string{
	"computer-use",
	"api/computer-use",
	"record_start",
	"record_stop",
	"record_status",
	"api/recording",
}

// managerOnlyPath reports whether p (a request path under base) names a
// manager-only endpoint, after percent-decoding (repeatedly), dot-segment
// cleaning, duplicate slashes and case are taken out of the picture.
func managerOnlyPath(p, base string) bool {
	for i := 0; i < 4; i++ {
		d, err := url.PathUnescape(p)
		if err != nil || d == p {
			break
		}
		p = d
	}
	p = strings.ToLower(strings.ReplaceAll(p, "\\", "/"))
	// Matrix parameters (";x") end a segment for some routers.
	if i := strings.IndexByte(p, ';'); i >= 0 {
		p = p[:i]
	}
	p = path.Clean("/" + p)
	rel := strings.TrimPrefix(p, strings.ToLower(path.Clean("/"+base)))
	if base == "/" || base == "" {
		rel = p
	}
	rel = strings.Trim(rel, "/")
	for _, ep := range managerOnly {
		if rel == ep || strings.HasPrefix(rel, ep+"/") {
			return true
		}
		// Also refuse it at the root when Selkies serves under a SUBFOLDER
		// (and at any depth for safety: these names are never desktop pages).
		if strings.HasSuffix(rel, "/"+ep) || strings.Contains(rel, "/"+ep+"/") {
			return true
		}
	}
	return false
}
