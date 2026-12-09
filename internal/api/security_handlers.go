package api

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"webtopui/internal/gateway"
	"webtopui/internal/policy"
	"webtopui/internal/rbac"
	"webtopui/internal/recordings"
	"webtopui/internal/runtime"
	"webtopui/internal/sessions"
	"webtopui/internal/store"
)

// registerSecurity adds the Phase 3 endpoints owned by the integrator:
// thumbnails, usage, recordings, reports, runtimes and image commits.
func (a *API) registerSecurity(mux *http.ServeMux) {
	h := func(pattern string, fn http.HandlerFunc) { mux.HandleFunc(pattern, fn) }
	perm := a.perm

	h("GET /api/v1/sessions/{id}/thumbnail", a.principal(a.sessionThumbnail))
	h("GET /api/v1/account/usage", a.user(a.myUsage))
	h("GET /api/v1/admin/users/{id}/usage", perm(rbac.UsersView, a.userUsage))

	h("GET /api/v1/admin/recordings", perm(rbac.RecordingsView, a.listRecordings))
	h("GET /api/v1/admin/recordings/{id}", perm(rbac.RecordingsView, a.getRecording))
	h("DELETE /api/v1/admin/recordings/{id}", perm(rbac.RecordingsManage, a.deleteRecording))
	h("POST /api/v1/admin/recordings/{id}/play", perm(rbac.RecordingsView, a.recordingLink(recordings.ModePlay)))
	h("POST /api/v1/admin/recordings/{id}/download", perm(rbac.RecordingsDownload, a.recordingLink(recordings.ModeDownload)))
	h("GET /api/v1/recordings/media/{token}", a.principal(a.recordingMedia))
	h("GET /api/v1/admin/recording-storage", a.anyPerm(a.getRecordingStorage, rbac.RecordingsManage, rbac.SettingsView))
	h("PUT /api/v1/admin/recording-storage", perm(rbac.RecordingsManage, a.putRecordingStorage))
	h("POST /api/v1/admin/recording-storage/test", perm(rbac.RecordingsManage, a.testRecordingStorage))

	h("GET /api/v1/admin/reports/usage", perm(rbac.ReportsView, a.usageReport))
	h("GET /api/v1/admin/reports/concurrency", perm(rbac.ReportsView, a.concurrencyReport))

	h("GET /api/v1/admin/docker-runtimes", perm(rbac.WorkspacesView, a.listDockerRuntimes))
	h("POST /api/v1/admin/sessions/{id}/commit", perm(rbac.SessionsExec, a.commitSession))
	h("GET /api/v1/admin/image-jobs/{id}", perm(rbac.WorkspacesManage, a.getImageJob))
}

// ---- helpers ----

// gatewayName names an egress gateway (cached for 30 s).
func (a *API) gatewayName(ctx context.Context, id string) string {
	a.gwMu.Lock()
	defer a.gwMu.Unlock()
	if a.gwNames == nil || time.Since(a.gwNamesAt) > 30*time.Second {
		if m, err := a.st.GatewayNameMap(ctx); err == nil {
			a.gwNames, a.gwNamesAt = m, time.Now()
		}
	}
	if n, ok := a.gwNames[id]; ok {
		return n
	}
	return "(deleted gateway)"
}

// refsExist checks that the web filters and egress gateways named by
// settings exist (field errors under prefix).
func (a *API) refsExist(w http.ResponseWriter, r *http.Request, v *policy.Values, prefix string) bool {
	if v == nil {
		return true
	}
	f := map[string]string{}
	for _, d := range policy.Defs {
		if d.Type != policy.Ref {
			continue
		}
		id, _ := (*v)[d.Key].(string)
		if id == "" {
			continue
		}
		ok, err := a.st.PolicyRefExists(r.Context(), d.Ref, id)
		if err != nil {
			a.storeError(w, err, "settings")
			return false
		}
		if !ok {
			f[prefix+d.Key] = "no such " + strings.ReplaceAll(d.Ref, "_", " ")
		}
	}
	if len(f) > 0 {
		writeFieldErrors(w, f)
		return false
	}
	return true
}

// securityWarnings flags workspace setups Phase 3 features cannot enforce.
func (a *API) securityWarnings(ctx context.Context, w *store.Workspace, sources []policy.Values) []policy.Warning {
	var out []policy.Warning
	controlled, recorded := false, false
	for _, v := range sources {
		if s, _ := v[policy.WebFilter].(string); s != "" {
			controlled = true
		}
		if s, _ := v[policy.EgressGateway].(string); s != "" {
			controlled = true
		}
		if b, _ := v[policy.Recording].(bool); b {
			recorded = true
		}
	}
	if controlled && len(w.Networks) > 0 {
		out = append(out, policy.Warning{Key: policy.WebFilter, Message: "Sessions with a web filter or an egress gateway may only join internal Docker networks; a network with a route out makes their launch fail."})
	}
	if recorded && w.Family == policy.FamilyCustom {
		out = append(out, policy.Warning{Key: policy.Recording, Message: "Recording needs a LinuxServer Selkies image (2.3 or newer); custom images without its recording API fail to launch while recording is on."})
	}
	if w.Runtime == runtime.GVisorRuntime {
		out = append(out, policy.Warning{Key: "runtime", Message: "gVisor intercepts every system call: video encoding is slower and some apps (Electron, some browsers' own sandboxes) may not start. Test the image before rolling it out."})
	}
	if w.Runtime != "" && a.mgr != nil {
		if ok, err := a.mgr.Runtime().HasRuntime(ctx, w.Runtime); err == nil && !ok {
			out = append(out, policy.Warning{Key: "runtime", Message: "Docker on this host has no runtime named " + w.Runtime + "; sessions will fail to start."})
		}
	}
	return out
}

// principalID names the caller for media links.
func principalID(c *reqCtx) string {
	if c.key != nil {
		return "key:" + c.key.ID
	}
	if c.user != nil {
		return "user:" + c.user.ID
	}
	return ""
}

// ---- thumbnails ----

func (a *API) sessionThumbnail(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	s, _, _, ok := a.loadSession(w, r, c, needRead)
	if !ok {
		return
	}
	b, at, err := a.mgr.Thumbnail(r.Context(), s)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "no screenshot available")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=10")
	w.Header().Set("Last-Modified", at.UTC().Format(http.TimeFormat))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(b)
}

// ---- usage ----

type usageLimitJSON struct {
	Period           string     `json:"period"`
	LimitSeconds     int64      `json:"limit_seconds"`
	UsedSeconds      int64      `json:"used_seconds"`
	RemainingSeconds *int64     `json:"remaining_seconds"`
	ResetsAt         *time.Time `json:"resets_at"`
}

type usageStatusJSON struct {
	Scope    string           `json:"scope"`
	Pool     string           `json:"pool"`
	Timezone string           `json:"timezone"`
	Limits   []usageLimitJSON `json:"limits"`
	Exceeded bool             `json:"exceeded"`
}

func toUsageJSON(st *sessions.UsageStatus) usageStatusJSON {
	j := usageStatusJSON{Scope: st.Scope, Pool: st.PoolName, Timezone: st.Timezone, Exceeded: st.Exceeded,
		Limits: []usageLimitJSON{}}
	for _, l := range st.Limits {
		lj := usageLimitJSON{Period: l.Period, LimitSeconds: l.LimitSeconds, UsedSeconds: l.UsedSeconds, ResetsAt: l.ResetsAt}
		if rem := l.Remaining(); rem >= 0 {
			lj.RemainingSeconds = &rem
		}
		j.Limits = append(j.Limits, lj)
	}
	return j
}

func (a *API) myUsage(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	st, err := a.mgr.Usage(r.Context(), c.user.ID)
	if err != nil {
		a.storeError(w, err, "usage")
		return
	}
	writeJSON(w, http.StatusOK, toUsageJSON(st))
}

func (a *API) userUsage(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	u, err := a.st.GetUser(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "user")
		return
	}
	st, err := a.mgr.Usage(r.Context(), u.ID)
	if err != nil {
		a.storeError(w, err, "usage")
		return
	}
	writeJSON(w, http.StatusOK, toUsageJSON(st))
}

// ---- recordings ----

type recordingJSON struct {
	ID            string     `json:"id"`
	SessionID     string     `json:"session_id"`
	UserID        *string    `json:"user_id"`
	Username      string     `json:"username"`
	WorkspaceName string     `json:"workspace_name"`
	Seq           int        `json:"seq"`
	Status        string     `json:"status"`
	Storage       string     `json:"storage"`
	StartedAt     time.Time  `json:"started_at"`
	EndedAt       *time.Time `json:"ended_at"`
	DurationMS    int64      `json:"duration_ms"`
	Frames        int64      `json:"frames"`
	SizeBytes     int64      `json:"size_bytes"`
	Width         int        `json:"width"`
	Height        int        `json:"height"`
	Error         string     `json:"error"`
	ExpiresAt     *time.Time `json:"expires_at"`
	DeletedAt     *time.Time `json:"deleted_at"`
}

func toRecordingJSON(x *store.Recording) recordingJSON {
	return recordingJSON{ID: x.ID, SessionID: x.SessionID, UserID: x.UserID, Username: x.Username,
		WorkspaceName: x.WorkspaceName, Seq: x.Seq, Status: x.Status, Storage: x.Storage, StartedAt: x.StartedAt,
		EndedAt: x.EndedAt, DurationMS: x.DurationMS, Frames: x.Frames, SizeBytes: x.SizeBytes, Width: x.Width,
		Height: x.Height, Error: x.Error, ExpiresAt: x.ExpiresAt, DeletedAt: x.DeletedAt}
}

func parseTimeParam(r *http.Request, k string) (*time.Time, string) {
	v := r.URL.Query().Get(k)
	if v == "" {
		return nil, ""
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return nil, "must be an RFC 3339 time"
	}
	return &t, ""
}

func (a *API) listRecordings(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	q := r.URL.Query()
	f := store.RecordingFilter{SessionID: q.Get("session_id"), UserID: q.Get("user_id"), Query: q.Get("q"),
		Status: q.Get("status"), Limit: queryInt(r, "limit", 50, 1, 500), Offset: queryInt(r, "offset", 0, 0, 1<<30)}
	fields := map[string]string{}
	var msg string
	if f.From, msg = parseTimeParam(r, "from"); msg != "" {
		fields["from"] = msg
	}
	if f.To, msg = parseTimeParam(r, "to"); msg != "" {
		fields["to"] = msg
	}
	switch f.Status {
	case "", store.RecRecording, store.RecProcessing, store.RecAvailable, store.RecFailed, store.RecDeleted:
	default:
		fields["status"] = "unknown status"
	}
	if len(fields) > 0 {
		writeFieldErrors(w, fields)
		return
	}
	items, total, err := a.st.ListRecordings(r.Context(), f)
	if err != nil {
		a.storeError(w, err, "recordings")
		return
	}
	out := make([]recordingJSON, 0, len(items))
	for _, x := range items {
		out = append(out, toRecordingJSON(x))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "total": total})
}

func (a *API) loadRecording(w http.ResponseWriter, r *http.Request) (*store.Recording, bool) {
	rec, err := a.st.GetRecording(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "recording not found")
			return nil, false
		}
		a.storeError(w, err, "recording")
		return nil, false
	}
	return rec, true
}

func (a *API) getRecording(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if rec, ok := a.loadRecording(w, r); ok {
		writeJSON(w, http.StatusOK, toRecordingJSON(rec))
	}
}

func (a *API) deleteRecording(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	rec, ok := a.loadRecording(w, r)
	if !ok {
		return
	}
	switch rec.Status {
	case store.RecRecording, store.RecProcessing:
		writeError(w, http.StatusConflict, "wrong_state", "the recording is still being written")
		return
	case store.RecDeleted:
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := a.recs.Delete(r.Context(), rec); err != nil {
		a.storeError(w, err, "recording")
		return
	}
	if err := a.st.MarkRecordingDeleted(r.Context(), rec.ID); err != nil {
		a.storeError(w, err, "recording")
		return
	}
	a.audit(r, c, "recording.delete", rec.ID, map[string]any{"session_id": rec.SessionID, "user": rec.Username,
		"seq": rec.Seq})
	w.WriteHeader(http.StatusNoContent)
}

// mediaTTL is how long play and download links work.
const mediaTTL = time.Hour

func (a *API) recordingLink(mode string) handler {
	return func(w http.ResponseWriter, r *http.Request, c *reqCtx) {
		rec, ok := a.loadRecording(w, r)
		if !ok {
			return
		}
		if rec.Status != store.RecAvailable {
			writeError(w, http.StatusConflict, "not_available", "this recording has no video to "+mode+" ("+rec.Status+")")
			return
		}
		exp := time.Now().Add(mediaTTL).Truncate(time.Second)
		tok := a.recs.MediaToken(rec.ID, mode, principalID(c), exp)
		a.audit(r, c, "recording."+mode, rec.ID, map[string]any{"session_id": rec.SessionID, "user": rec.Username,
			"workspace": rec.WorkspaceName, "seq": rec.Seq})
		writeJSON(w, http.StatusOK, map[string]any{"url": "/api/v1/recordings/media/" + url.PathEscape(tok),
			"expires_at": exp})
	}
}

func (a *API) recordingMedia(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	link, err := a.recs.ParseMediaToken(r.PathValue("token"), time.Now())
	if err != nil || link.Principal != principalID(c) {
		writeError(w, http.StatusNotFound, "not_found", "this link is invalid or has expired")
		return
	}
	// The permission may have been revoked since the link was made.
	need := rbac.RecordingsView
	if link.Mode == recordings.ModeDownload {
		need = rbac.RecordingsDownload
	}
	if !c.can(need) {
		writeError(w, http.StatusForbidden, "forbidden", "missing permission "+need)
		return
	}
	rec, err := a.st.GetRecording(r.Context(), link.RecordingID)
	if err != nil || rec.Status != store.RecAvailable {
		writeError(w, http.StatusNotFound, "not_found", "recording not found")
		return
	}
	if err := a.recs.Serve(w, r, rec, link.Mode == recordings.ModeDownload); err != nil {
		if errors.Is(err, recordings.ErrGone) {
			writeError(w, http.StatusNotFound, "gone", err.Error())
			return
		}
		a.storeError(w, err, "recording")
	}
}

// ---- recording storage ----

type recordingS3JSON struct {
	Endpoint    string `json:"endpoint"`
	Region      string `json:"region"`
	Bucket      string `json:"bucket"`
	AccessKeyID string `json:"access_key_id"`
	SecretSet   bool   `json:"secret_set"`
	PathStyle   bool   `json:"path_style"`
}

func (a *API) recordingStorageJSON(v recordings.Settings) map[string]any {
	return map[string]any{"backend": v.Backend, "local_path": a.recs.LocalDir(), "path_template": v.PathTemplate,
		"segment_minutes": v.SegmentMinutes, "fps": v.FPS,
		"s3": recordingS3JSON{Endpoint: v.S3.Endpoint, Region: v.S3.Region, Bucket: v.S3.Bucket,
			AccessKeyID: v.S3.AccessKeyID, SecretSet: len(v.S3.SecretEnc) > 0, PathStyle: v.S3.PathStyle}}
}

func (a *API) getRecordingStorage(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	v, err := a.recs.Settings(r.Context())
	if err != nil {
		a.storeError(w, err, "settings")
		return
	}
	writeJSON(w, http.StatusOK, a.recordingStorageJSON(v))
}

type recordingStorageInput struct {
	Backend *string `json:"backend"`
	S3      *struct {
		Endpoint        *string `json:"endpoint"`
		Region          *string `json:"region"`
		Bucket          *string `json:"bucket"`
		AccessKeyID     *string `json:"access_key_id"`
		SecretAccessKey *string `json:"secret_access_key"`
		PathStyle       *bool   `json:"path_style"`
	} `json:"s3"`
	PathTemplate   *string `json:"path_template"`
	SegmentMinutes *int    `json:"segment_minutes"`
	FPS            *int    `json:"fps"`
}

// apply merges in into v and validates the result.
func (a *API) applyRecordingStorage(in recordingStorageInput, v *recordings.Settings) map[string]string {
	f := map[string]string{}
	if in.Backend != nil {
		if *in.Backend != recordings.BackendLocal && *in.Backend != recordings.BackendS3 {
			f["backend"] = "must be local or s3"
		}
		v.Backend = *in.Backend
	}
	if s := in.S3; s != nil {
		set := func(dst *string, src *string) {
			if src != nil {
				*dst = strings.TrimSpace(*src)
			}
		}
		set(&v.S3.Endpoint, s.Endpoint)
		set(&v.S3.Region, s.Region)
		set(&v.S3.Bucket, s.Bucket)
		set(&v.S3.AccessKeyID, s.AccessKeyID)
		if s.PathStyle != nil {
			v.S3.PathStyle = *s.PathStyle
		}
		if s.SecretAccessKey != nil {
			if *s.SecretAccessKey == "" {
				v.S3.SecretEnc = nil
			} else {
				v.S3.SecretEnc = a.recs.SealSecret(*s.SecretAccessKey)
			}
		}
	}
	if in.PathTemplate != nil {
		v.PathTemplate = strings.TrimSpace(*in.PathTemplate)
	}
	if err := recordings.ValidateTemplate(v.PathTemplate); err != nil {
		f["path_template"] = err.Error()
	}
	if in.SegmentMinutes != nil {
		v.SegmentMinutes = *in.SegmentMinutes
		if v.SegmentMinutes < 5 || v.SegmentMinutes > 720 {
			f["segment_minutes"] = "5 to 720"
		}
	}
	if in.FPS != nil {
		v.FPS = *in.FPS
		if v.FPS < 1 || v.FPS > 30 {
			f["fps"] = "1 to 30"
		}
	}
	if v.Backend == recordings.BackendS3 {
		if v.S3.Bucket == "" {
			f["s3.bucket"] = "required"
		}
		if v.S3.Region == "" && v.S3.Endpoint == "" {
			f["s3.region"] = "required (or an endpoint)"
		}
		if v.S3.Endpoint != "" {
			if u, err := url.Parse(v.S3.Endpoint); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				f["s3.endpoint"] = "must be an http(s) URL"
			}
		}
		if v.S3.AccessKeyID == "" {
			f["s3.access_key_id"] = "required"
		}
		if len(v.S3.SecretEnc) == 0 {
			f["s3.secret_access_key"] = "required"
		}
	}
	if len(f) == 0 {
		return nil
	}
	return f
}

func (a *API) putRecordingStorage(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in recordingStorageInput
	if !decode(w, r, &in) {
		return
	}
	v, err := a.recs.Settings(r.Context())
	if err != nil {
		a.storeError(w, err, "settings")
		return
	}
	if f := a.applyRecordingStorage(in, &v); f != nil {
		writeFieldErrors(w, f)
		return
	}
	if err := a.recs.SaveSettings(r.Context(), v); err != nil {
		a.storeError(w, err, "settings")
		return
	}
	a.audit(r, c, "recording_storage.update", "recording-storage", map[string]any{"backend": v.Backend,
		"bucket": v.S3.Bucket, "endpoint": v.S3.Endpoint, "path_template": v.PathTemplate,
		"segment_minutes": v.SegmentMinutes, "fps": v.FPS})
	writeJSON(w, http.StatusOK, a.recordingStorageJSON(v))
}

func (a *API) testRecordingStorage(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in recordingStorageInput
	if !decode(w, r, &in) {
		return
	}
	v, err := a.recs.Settings(r.Context())
	if err != nil {
		a.storeError(w, err, "settings")
		return
	}
	if f := a.applyRecordingStorage(in, &v); f != nil {
		writeFieldErrors(w, f)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	start := time.Now()
	err = a.recs.Test(ctx, v)
	res := map[string]any{"ok": err == nil, "message": "Storage works.", "latency_ms": time.Since(start).Milliseconds()}
	if err != nil {
		res["message"] = err.Error()
	}
	writeJSON(w, http.StatusOK, res)
}

// ---- reports ----

// reportPeriod reads from/to (default: the last 30 days).
func reportPeriod(w http.ResponseWriter, r *http.Request) (time.Time, time.Time, bool) {
	to, from := time.Now(), time.Time{}
	f := map[string]string{}
	if t, msg := parseTimeParam(r, "to"); msg != "" {
		f["to"] = msg
	} else if t != nil {
		to = *t
	}
	if t, msg := parseTimeParam(r, "from"); msg != "" {
		f["from"] = msg
	} else if t != nil {
		from = *t
	} else {
		from = to.AddDate(0, 0, -30)
	}
	if len(f) == 0 {
		if !from.Before(to) {
			f["from"] = "must be before to"
		} else if to.Sub(from) > 400*24*time.Hour {
			f["to"] = "at most 400 days after from"
		}
	}
	if len(f) > 0 {
		writeFieldErrors(w, f)
		return from, to, false
	}
	return from, to, true
}

func wantCSV(r *http.Request) bool { return r.URL.Query().Get("format") == "csv" }

func writeCSV(w http.ResponseWriter, name string, rows [][]string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	cw := csv.NewWriter(w)
	for _, row := range rows {
		for i, v := range row { // keep spreadsheet formulas out of exported data
			if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
				if _, err := strconv.ParseFloat(v, 64); err != nil {
					row[i] = "'" + v
				}
			}
		}
		_ = cw.Write(row)
	}
	cw.Flush()
}

func (a *API) usageReport(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	from, to, ok := reportPeriod(w, r)
	if !ok {
		return
	}
	groupBy := r.URL.Query().Get("group_by")
	switch groupBy {
	case "":
		groupBy = "user"
	case "user", "workspace", "image", "group", "day":
	default:
		writeFieldErrors(w, map[string]string{"group_by": "one of user, workspace, image, group, day"})
		return
	}
	loc := a.cfg.UsageLoc
	if loc == nil {
		loc = time.UTC
	}
	rows, err := a.st.UsageReport(r.Context(), from, to, groupBy, loc)
	if err != nil {
		a.storeError(w, err, "report")
		return
	}
	// Totals count each running second once (a session spans days; a user
	// may be in several groups).
	totals := rows
	if groupBy == "group" || groupBy == "day" {
		if totals, err = a.st.UsageReport(r.Context(), from, to, "user", loc); err != nil {
			a.storeError(w, err, "report")
			return
		}
	}
	var totalSecs int64
	totalSessions := 0
	for _, x := range totals {
		totalSecs += x.Seconds
		totalSessions += x.Sessions
	}
	if wantCSV(r) {
		out := [][]string{{groupBy, "label", "hours", "seconds", "sessions", "users"}}
		for _, x := range rows {
			out = append(out, []string{x.Key, x.Label, fmt.Sprintf("%.2f", float64(x.Seconds)/3600),
				strconv.FormatInt(x.Seconds, 10), strconv.Itoa(x.Sessions), strconv.Itoa(x.Users)})
		}
		writeCSV(w, fmt.Sprintf("usage-by-%s-%s-%s.csv", groupBy, from.Format("20060102"), to.Format("20060102")), out)
		return
	}
	jr := make([]map[string]any, 0, len(rows))
	for _, x := range rows {
		jr = append(jr, map[string]any{"key": x.Key, "label": x.Label, "seconds": x.Seconds, "sessions": x.Sessions,
			"users": x.Users})
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": from, "to": to, "group_by": groupBy, "rows": jr,
		"total_seconds": totalSecs, "total_sessions": totalSessions})
}

// concurrencyPoint is one bucket of the concurrency report.
type concurrencyPoint struct {
	T    time.Time `json:"t"`
	Peak int       `json:"peak"`
	Avg  float64   `json:"avg"`
}

// concurrency sweeps spans into buckets of size step starting at start.
func concurrency(spans []store.Span, start, end time.Time, step func(time.Time) time.Time) []concurrencyPoint {
	type ev struct {
		t time.Time
		d int
	}
	evs := make([]ev, 0, 2*len(spans))
	for _, s := range spans {
		if s.End.After(s.Start) {
			evs = append(evs, ev{s.Start, 1}, ev{s.End, -1})
		}
	}
	sort.Slice(evs, func(i, j int) bool {
		if evs[i].t.Equal(evs[j].t) {
			return evs[i].d < evs[j].d // ends before starts at the same instant
		}
		return evs[i].t.Before(evs[j].t)
	})
	var out []concurrencyPoint
	level, i := 0, 0
	for b := start; b.Before(end); {
		next := step(b)
		if next.After(end) {
			next = end
		}
		for i < len(evs) && !evs[i].t.After(b) {
			level += evs[i].d
			i++
		}
		peak, integral, cur, t := level, 0.0, level, b
		for i < len(evs) && evs[i].t.Before(next) {
			integral += float64(cur) * evs[i].t.Sub(t).Seconds()
			cur += evs[i].d
			t = evs[i].t
			peak = max(peak, cur)
			i++
		}
		integral += float64(cur) * next.Sub(t).Seconds()
		level = cur
		avg := 0.0
		if d := next.Sub(b).Seconds(); d > 0 {
			avg = float64(int(integral/d*100+0.5)) / 100
		}
		out = append(out, concurrencyPoint{T: b, Peak: peak, Avg: avg})
		b = next
	}
	return out
}

func (a *API) concurrencyReport(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	from, to, ok := reportPeriod(w, r)
	if !ok {
		return
	}
	bucket := r.URL.Query().Get("bucket")
	if bucket == "" {
		bucket = "hour"
	}
	loc := a.cfg.UsageLoc
	if loc == nil {
		loc = time.UTC
	}
	var start time.Time
	var step func(time.Time) time.Time
	switch bucket {
	case "hour":
		start = from.Truncate(time.Hour)
		step = func(t time.Time) time.Time { return t.Add(time.Hour) }
	case "day":
		l := from.In(loc)
		start = time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
		step = func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }
	default:
		writeFieldErrors(w, map[string]string{"bucket": "hour or day"})
		return
	}
	spans, err := a.st.UsageSpans(r.Context(), start, to, 500000)
	if err != nil {
		a.storeError(w, err, "report")
		return
	}
	points := concurrency(spans, start, to, step)
	peak := 0
	var peakAt *time.Time
	for _, p := range points {
		if p.Peak > peak {
			t := p.T
			peak, peakAt = p.Peak, &t
		}
	}
	if wantCSV(r) {
		out := [][]string{{"time", "peak", "average"}}
		for _, p := range points {
			out = append(out, []string{p.T.Format(time.RFC3339), strconv.Itoa(p.Peak), strconv.FormatFloat(p.Avg, 'f', 2, 64)})
		}
		writeCSV(w, fmt.Sprintf("concurrency-%s-%s-%s.csv", bucket, from.Format("20060102"), to.Format("20060102")), out)
		return
	}
	if points == nil {
		points = []concurrencyPoint{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": from, "to": to, "bucket": bucket, "points": points,
		"peak": peak, "peak_at": peakAt})
}

// ---- runtimes and images ----

func (a *API) listDockerRuntimes(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	rts, err := a.mgr.Runtime().Runtimes(r.Context())
	if err != nil {
		a.storeError(w, err, "docker")
		return
	}
	out := make([]map[string]any, 0, len(rts))
	for _, x := range rts {
		out = append(out, map[string]any{"name": x.Name, "label": x.Label, "description": x.Description,
			"available": x.Available, "docker_in_docker": x.DockerInDocker})
	}
	writeJSON(w, http.StatusOK, out)
}

func imageJobJSON(j sessions.ImageJob) map[string]any {
	return map[string]any{"id": j.ID, "session_id": j.SessionID, "image": j.Image, "state": j.State, "step": j.Step,
		"error": j.Error, "started_at": j.StartedAt, "finished_at": j.FinishedAt, "image_id": j.ImageID,
		"workspace_id": j.WorkspaceID}
}

func (a *API) commitSession(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if !c.can(rbac.WorkspacesManage) {
		writeError(w, http.StatusForbidden, "forbidden", "missing permission "+rbac.WorkspacesManage)
		return
	}
	var in struct {
		Image            string `json:"image"`
		Push             bool   `json:"push"`
		RegistryUsername string `json:"registry_username"`
		RegistryPassword string `json:"registry_password"`
		CreateWorkspace  bool   `json:"create_workspace"`
		WorkspaceName    string `json:"workspace_name"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Image = strings.TrimSpace(in.Image)
	if err := sessions.ValidImageRef(in.Image); err != nil {
		writeFieldErrors(w, map[string]string{"image": err.Error()})
		return
	}
	if len(in.WorkspaceName) > 100 {
		writeFieldErrors(w, map[string]string{"workspace_name": "at most 100 characters"})
		return
	}
	id := r.PathValue("id")
	if !gateway.ValidSessionID(id) {
		writeError(w, http.StatusNotFound, "not_found", "session not found")
		return
	}
	s, err := a.st.GetSession(r.Context(), id)
	if err != nil {
		a.storeError(w, err, "session")
		return
	}
	job, err := a.mgr.Commit(r.Context(), s, sessions.CommitRequest{Image: in.Image, Push: in.Push,
		RegistryUser: in.RegistryUsername, RegistryPassword: in.RegistryPassword, CreateWorkspace: in.CreateWorkspace,
		WorkspaceName: in.WorkspaceName, Actor: c.actor()})
	if errors.Is(err, sessions.ErrWrongState) {
		writeError(w, http.StatusConflict, "wrong_state", "only a running or stopped session can be saved as an image")
		return
	}
	if err != nil {
		a.storeError(w, err, "session")
		return
	}
	a.audit(r, c, "session.commit", s.ID, map[string]any{"owner": s.Username, "image": in.Image, "push": in.Push,
		"create_workspace": in.CreateWorkspace, "job_id": job.ID})
	writeJSON(w, http.StatusAccepted, imageJobJSON(*job))
}

func (a *API) getImageJob(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	j, ok := a.mgr.ImageJob(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "no such job (jobs are forgotten when the manager restarts)")
		return
	}
	writeJSON(w, http.StatusOK, imageJobJSON(j))
}
