// Package server wires the HTTP surface: session origins (gateway), the
// /api/v1 API, path-mode session routes, health checks and the embedded SPA.
package server

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"webtopui/internal/api"
	"webtopui/internal/config"
	"webtopui/internal/gateway"
	"webtopui/internal/store"
)

type Server struct {
	cfg   *config.Config
	api   *api.API
	gw    *gateway.Gateway
	st    *store.Store
	log   *slog.Logger
	spa   fs.FS
	index []byte
	csp   string
	mux   *http.ServeMux
	caPEM []byte
}

// SetCA publishes the local CA certificate at /ca.crt (selfsigned TLS mode).
func (s *Server) SetCA(pem []byte) { s.caPEM = pem }

func (s *Server) caCert(w http.ResponseWriter, r *http.Request) {
	if len(s.caPEM) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/x-x509-ca-cert")
	w.Header().Set("Content-Disposition", `attachment; filename="webtopui-ca.crt"`)
	_, _ = w.Write(s.caPEM)
}

func New(cfg *config.Config, a *api.API, gw *gateway.Gateway, st *store.Store, spa fs.FS, log *slog.Logger) *Server {
	s := &Server{cfg: cfg, api: a, gw: gw, st: st, spa: spa, log: log, mux: http.NewServeMux()}
	s.index, _ = fs.ReadFile(spa, "index.html")
	frameSrc := "'self'"
	if cfg.Routing.Mode == config.RoutingSubdomain {
		frameSrc = cfg.Public.Scheme + "://*." + cfg.Routing.SessionDomain
		if p := cfg.Public.Port(); p != "" {
			frameSrc += ":" + p
		}
	}
	s.csp = strings.Join([]string{
		"default-src 'self'",
		"script-src 'self'",
		"style-src 'self' 'unsafe-inline'",
		"img-src 'self' data: https: http:",
		"font-src 'self' data:",
		"connect-src 'self'",
		"frame-src " + frameSrc,
		"frame-ancestors 'none'",
		"base-uri 'self'",
		"form-action 'self'",
		"object-src 'none'",
	}, "; ")

	a.Register(s.mux)
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok\n"))
	})
	s.mux.HandleFunc("GET /readyz", s.readyz)
	s.mux.HandleFunc("GET /metrics", s.api.Metrics())
	s.mux.HandleFunc("GET /ca.crt", s.caCert)
	s.mux.HandleFunc("GET /manifest.webmanifest", s.manifest)
	if cfg.Routing.Mode == config.RoutingPath {
		s.mux.HandleFunc("/s/{id}/", s.pathSession)
		s.mux.HandleFunc("/s/{id}", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, r.URL.Path+"/", http.StatusMovedPermanently)
		})
	}
	s.mux.HandleFunc("/", s.serveSPA)
	return s
}

// Handler is the root handler: session origins go to the gateway, the rest to the mux.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, ok := s.gw.SessionIDFromHost(r.Host); ok {
			s.gw.ServeSubdomain(w, r, id)
			return
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		if !strings.HasPrefix(r.URL.Path, "/s/") {
			h.Set("X-Frame-Options", "DENY")
		}
		if s.cfg.Secure() {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.st.Pool().Ping(ctx); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write([]byte("ready\n"))
}

// pathSession serves /s/<id>/... in path mode. Like a session origin, it is
// opened through a one-time connect link that sets a desk cookie scoped to
// the session's path (shares and shadows have no dashboard login of the
// session's owner).
func (s *Server) pathSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !gateway.ValidSessionID(id) {
		http.NotFound(w, r)
		return
	}
	s.gw.ServePath(w, r, id)
}

// manifest is the PWA manifest, named after the branding.
func (s *Server) manifest(w http.ResponseWriter, r *http.Request) {
	b := s.api.Branding(r.Context())
	color := b.PrimaryColor
	if color == "" {
		color = "#0f172a"
	}
	m := map[string]any{
		"name": b.ProductName, "short_name": b.ProductName, "start_url": "/", "scope": "/", "display": "standalone",
		"background_color": "#0f172a", "theme_color": color,
		"icons": []map[string]string{
			{"src": "/icons/icon-192.png", "sizes": "192x192", "type": "image/png"},
			{"src": "/icons/icon-512.png", "sizes": "512x512", "type": "image/png"},
			{"src": "/icons/icon-maskable-512.png", "sizes": "512x512", "type": "image/png", "purpose": "maskable"},
			{"src": "/icons/icon.svg", "sizes": "any", "type": "image/svg+xml"},
		},
	}
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Header().Set("Cache-Control", "no-cache")
	_ = json.NewEncoder(w).Encode(m)
}

func (s *Server) serveSPA(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h := w.Header()
	h.Set("Content-Security-Policy", s.csp)
	p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if p != "" && p != "index.html" {
		if f, err := s.spa.Open(p); err == nil {
			st, err := f.Stat()
			f.Close()
			if err == nil && !st.IsDir() {
				if strings.HasPrefix(p, "assets/") {
					h.Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					h.Set("Cache-Control", "no-cache")
				}
				http.ServeFileFS(w, r, s.spa, p)
				return
			}
		}
		// Unknown asset paths are real 404s; everything else is a client route.
		if strings.HasPrefix(p, "assets/") || path.Ext(p) != "" {
			http.NotFound(w, r)
			return
		}
	}
	h.Set("Cache-Control", "no-cache")
	h.Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(s.index)
}
