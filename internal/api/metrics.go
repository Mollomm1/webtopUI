package api

import (
	"crypto/subtle"
	"fmt"
	"io"
	"net/http"
	goruntime "runtime"
	"sort"
	"strings"

	"webtopui/internal/rbac"
	"webtopui/internal/store"
)

// Metrics serves Prometheus metrics at /metrics: to a scraper that sends the
// WEBTOPUI_METRICS_TOKEN as a bearer token, or to an API key or login
// holding metrics.view.
func (a *API) Metrics() http.HandlerFunc {
	authed := a.perm(rbac.MetricsView, func(w http.ResponseWriter, r *http.Request, _ *reqCtx) { a.serveMetrics(w, r) })
	return func(w http.ResponseWriter, r *http.Request) {
		if tok := a.cfg.Metrics.Token; tok != "" {
			if b, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok &&
				subtle.ConstantTimeCompare([]byte(b), []byte(tok)) == 1 {
				a.serveMetrics(w, r)
				return
			}
		}
		authed(w, r)
	}
}

type promWriter struct {
	w    io.Writer
	seen map[string]bool
}

func (p *promWriter) metric(name, typ, help string, values ...store.Labeled) {
	if !p.seen[name] {
		p.seen[name] = true
		fmt.Fprintf(p.w, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
	}
	for _, v := range values {
		fmt.Fprintf(p.w, "%s%s %v\n", name, promLabels(v.Labels), v.Value)
	}
}

func (p *promWriter) single(name, typ, help string, v float64) {
	p.metric(name, typ, help, store.Labeled{Value: v})
}

func promLabels(l map[string]string) string {
	if len(l) == 0 {
		return ""
	}
	keys := make([]string, 0, len(l))
	for k := range l {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		v := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(l[k])
		parts = append(parts, fmt.Sprintf(`%s="%s"`, k, v))
	}
	return "{" + strings.Join(parts, ",") + "}"
}

var sessionStates = []string{"requested", "pulling", "creating", "starting", "ready", "stopping", "stopped", "paused",
	"terminating", "error"}

var recordingStates = []string{store.RecRecording, store.RecProcessing, store.RecAvailable, store.RecFailed,
	store.RecDeleted}

func (a *API) serveMetrics(w http.ResponseWriter, r *http.Request) {
	snap, err := a.st.Metrics(r.Context())
	if err != nil {
		a.storeError(w, err, "metrics")
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	p := &promWriter{w: w, seen: map[string]bool{}}
	p.metric("webtopui_build_info", "gauge", "Version of the running manager.",
		store.Labeled{Labels: map[string]string{"version": a.version}, Value: 1})
	var byState []store.Labeled
	for _, st := range sessionStates {
		byState = append(byState, store.Labeled{Labels: map[string]string{"state": st}, Value: float64(snap.SessionsByState[st])})
	}
	p.metric("webtopui_sessions", "gauge", "Sessions that have not ended, by state.", byState...)
	p.single("webtopui_sessions_created_total", "counter", "Sessions launched since installation.", float64(snap.SessionsCreated))
	conns := 0
	if a.mgr != nil {
		conns = a.mgr.Tracker.Total()
	}
	p.single("webtopui_stream_connections", "gauge", "Open desktop stream connections through the gateway.", float64(conns))
	p.single("webtopui_session_running_seconds_total", "counter", "Running time of all sessions (ready, not paused or stopped).",
		snap.UsageSeconds)
	p.single("webtopui_users", "gauge", "User accounts.", float64(snap.Users))
	p.single("webtopui_users_disabled", "gauge", "Disabled user accounts.", float64(snap.UsersDisabled))
	p.single("webtopui_workspaces", "gauge", "Workspaces.", float64(snap.Workspaces))
	var recs []store.Labeled
	for _, st := range recordingStates {
		recs = append(recs, store.Labeled{Labels: map[string]string{"status": st}, Value: float64(snap.RecordingsByState[st])})
	}
	p.metric("webtopui_recordings", "gauge", "Recording segments by status.", recs...)
	p.single("webtopui_recording_stored_bytes", "gauge", "Size of the recordings kept in storage.", float64(snap.RecordingBytes))
	p.metric("webtopui_egress_gateway_up", "gauge", "1 when an enabled egress gateway is connected.", snap.Gateways...)
	p.metric("webtopui_siem_events_sent_total", "counter", "Events delivered to a SIEM sink.", snap.Sinks...)
	p.metric("webtopui_siem_sink_failing", "gauge", "1 when the last delivery to a SIEM sink failed.", snap.SinkErrors...)
	var ms goruntime.MemStats
	goruntime.ReadMemStats(&ms)
	p.single("go_goroutines", "gauge", "Goroutines of the manager.", float64(goruntime.NumGoroutine()))
	p.single("go_memstats_heap_alloc_bytes", "gauge", "Heap bytes allocated and in use.", float64(ms.HeapAlloc))
	p.single("go_memstats_sys_bytes", "gauge", "Bytes obtained from the OS.", float64(ms.Sys))
}
