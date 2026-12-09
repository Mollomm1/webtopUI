package egress

import (
	"html/template"
	"net/http"
)

var pageTmpl = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex"><title>{{.Title}}</title>
<style>
:root{color-scheme:light dark}
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;
font-family:system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;background:#f4f5f7;color:#1f2933}
main{max-width:38rem;margin:16px;padding:28px 32px;background:#fff;border-radius:12px;box-shadow:0 1px 4px rgba(0,0,0,.1)}
h1{font-size:1.3rem;margin:0 0 12px}
p{line-height:1.5;margin:10px 0}
code{background:#eceff3;padding:1px 6px;border-radius:4px;word-break:break-all}
.msg{white-space:pre-wrap;border-left:3px solid #c2410c;padding-left:12px}
small{color:#5f6b7a}
@media (prefers-color-scheme:dark){body{background:#111418;color:#e4e7eb}main{background:#1b1f25}code{background:#2a3038}small{color:#9aa5b1}}
</style></head><body><main>
<h1>{{.Title}}</h1>
<p>{{.Lead}} <code>{{.Host}}</code></p>
{{if .Message}}<p class="msg">{{.Message}}</p>{{end}}
{{if .Detail}}<p><small>{{.Detail}}</small></p>{{end}}
</main></body></html>
`))

type page struct {
	Title, Lead, Host, Message, Detail string
}

func render(w http.ResponseWriter, code int, pg page) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(code)
	_ = pageTmpl.Execute(w, pg)
}

// blockPage answers a blocked request.
func blockPage(w http.ResponseWriter, p *Policy, d Decision) {
	render(w, http.StatusForbidden, page{Title: "This site is blocked",
		Lead: "The web filter of this session does not allow", Host: d.Host,
		Message: p.BlockMessage, Detail: "Reason: " + reasonText(d) + "."})
}

// errorPage answers a request the proxy could not forward.
func errorPage(w http.ResponseWriter, code int, title, host, detail string) {
	render(w, code, page{Title: title, Lead: "While connecting to", Host: host, Detail: detail})
}

func reasonText(d Decision) string {
	switch d.Reason {
	case ReasonDenyList:
		return "the site is on the block list (" + d.Rule + ")"
	case ReasonCategory:
		if d.Rule == "unavailable" {
			return "site categories could not be checked"
		}
		return "the site is in the blocked category " + d.Rule
	case ReasonDefault:
		return "the site is not on the list of allowed sites"
	}
	return d.Reason
}
