package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"webtopui/internal/rbac"
	"webtopui/internal/siem"
	"webtopui/internal/store"
)

// registerSIEM adds the /admin/siem-sinks endpoints.
func (a *API) registerSIEM(mux *http.ServeMux) {
	h := func(pattern string, fn http.HandlerFunc) { mux.HandleFunc(pattern, fn) }
	h("GET /api/v1/admin/siem-sinks", a.anyPerm(a.listSIEMSinks, rbac.SIEMManage, rbac.SettingsView))
	h("POST /api/v1/admin/siem-sinks", a.perm(rbac.SIEMManage, a.createSIEMSink))
	h("GET /api/v1/admin/siem-sinks/{id}", a.anyPerm(a.getSIEMSink, rbac.SIEMManage, rbac.SettingsView))
	h("PATCH /api/v1/admin/siem-sinks/{id}", a.perm(rbac.SIEMManage, a.updateSIEMSink))
	h("DELETE /api/v1/admin/siem-sinks/{id}", a.perm(rbac.SIEMManage, a.deleteSIEMSink))
	h("POST /api/v1/admin/siem-sinks/{id}/test", a.perm(rbac.SIEMManage, a.testSIEMSink))
}

type siemSinkJSON struct {
	ID                   string         `json:"id"`
	Name                 string         `json:"name"`
	Kind                 string         `json:"kind"`
	Enabled              bool           `json:"enabled"`
	Config               map[string]any `json:"config"`
	SecretSet            bool           `json:"secret_set"`
	IncludeSessionEvents bool           `json:"include_session_events"`
	SentTotal            int64          `json:"sent_total"`
	Pending              int64          `json:"pending"`
	LastSuccessAt        *time.Time     `json:"last_success_at"`
	LastError            string         `json:"last_error"`
	LastErrorAt          *time.Time     `json:"last_error_at"`
	CreatedAt            time.Time      `json:"created_at"`
	UpdatedAt            time.Time      `json:"updated_at"`
}

func toSIEMSinkJSON(s *store.SIEMSink) siemSinkJSON {
	j := siemSinkJSON{ID: s.ID, Name: s.Name, Kind: s.Kind, Enabled: s.Enabled, Config: s.Config,
		SecretSet: s.SecretEnc != nil, IncludeSessionEvents: s.IncludeSessionEvents, SentTotal: s.SentTotal,
		Pending: s.Pending, LastSuccessAt: s.LastSuccessAt, LastError: s.LastError, LastErrorAt: s.LastErrorAt,
		CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt}
	if j.Config == nil {
		j.Config = map[string]any{}
	}
	return j
}

type siemSinkInput struct {
	Name                 *string          `json:"name"`
	Kind                 *string          `json:"kind"`
	Enabled              *bool            `json:"enabled"`
	Config               *map[string]any  `json:"config"`
	Secret               nullable[string] `json:"secret"`
	IncludeSessionEvents *bool            `json:"include_session_events"`
}

// applySIEMSink validates in onto s (a new sink when s.ID == "").
func (a *API) applySIEMSink(in siemSinkInput, s *store.SIEMSink) map[string]string {
	f := map[string]string{}
	if s.ID == "" {
		if in.Kind == nil || (*in.Kind != siem.KindSyslog && *in.Kind != siem.KindSplunkHEC && *in.Kind != siem.KindHTTP) {
			f["kind"] = "must be syslog, splunk_hec or http"
			return f
		}
		s.Kind = *in.Kind
	} else if in.Kind != nil && *in.Kind != s.Kind {
		f["kind"] = "cannot be changed"
	}
	if in.Name != nil {
		s.Name = strings.TrimSpace(*in.Name)
	}
	if s.Name == "" || len([]rune(s.Name)) > 64 {
		f["name"] = "1-64 characters"
	}
	if in.Enabled != nil {
		s.Enabled = *in.Enabled
	}
	if in.IncludeSessionEvents != nil {
		s.IncludeSessionEvents = *in.IncludeSessionEvents
	}
	cfg := s.Config
	if in.Config != nil {
		cfg = *in.Config
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	norm, err := siem.ValidateConfig(s.Kind, cfg)
	if err != nil {
		f["config"] = err.Error()
	} else {
		s.Config = norm
	}
	if in.Secret.Set {
		if in.Secret.V == nil || *in.Secret.V == "" {
			s.SecretEnc = nil
		} else if len(*in.Secret.V) > 4096 {
			f["secret"] = "at most 4096 characters"
		} else {
			s.SecretEnc = siem.SealSecret(a.keys, *in.Secret.V)
		}
	}
	if err == nil && s.SecretEnc == nil && siem.NeedsSecret(s.Kind, s.Config) {
		if s.Kind == siem.KindSplunkHEC {
			f["secret"] = "required: the HEC token"
		} else {
			f["secret"] = "required with auth " + s.Config["auth"].(string)
		}
	}
	if len(f) == 0 {
		return nil
	}
	return f
}

func (a *API) listSIEMSinks(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ss, err := a.st.ListSIEMSinks(r.Context())
	if err != nil {
		a.storeError(w, err, "sinks")
		return
	}
	out := make([]siemSinkJSON, 0, len(ss))
	for _, s := range ss {
		out = append(out, toSIEMSinkJSON(s))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) getSIEMSink(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	s, err := a.st.GetSIEMSink(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "sink")
		return
	}
	writeJSON(w, http.StatusOK, toSIEMSinkJSON(s))
}

func (a *API) createSIEMSink(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in siemSinkInput
	if !decode(w, r, &in) {
		return
	}
	s := &store.SIEMSink{Enabled: true, IncludeSessionEvents: true, Config: map[string]any{}}
	if f := a.applySIEMSink(in, s); f != nil {
		writeFieldErrors(w, f)
		return
	}
	s, err := a.st.CreateSIEMSink(r.Context(), s)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeSIEMNameConflict(w)
			return
		}
		a.storeError(w, err, "sink")
		return
	}
	a.audit(r, c, "siem_sink.create", s.Name, map[string]any{"id": s.ID, "kind": s.Kind, "enabled": s.Enabled})
	a.siem.Kick()
	writeJSON(w, http.StatusCreated, toSIEMSinkJSON(s))
}

func (a *API) updateSIEMSink(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in siemSinkInput
	if !decode(w, r, &in) {
		return
	}
	s, err := a.st.GetSIEMSink(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "sink")
		return
	}
	if f := a.applySIEMSink(in, s); f != nil {
		writeFieldErrors(w, f)
		return
	}
	s, err = a.st.UpdateSIEMSink(r.Context(), s)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeSIEMNameConflict(w)
			return
		}
		a.storeError(w, err, "sink")
		return
	}
	a.audit(r, c, "siem_sink.update", s.Name, map[string]any{"id": s.ID, "kind": s.Kind, "enabled": s.Enabled,
		"secret_changed": in.Secret.Set})
	a.siem.Kick()
	writeJSON(w, http.StatusOK, toSIEMSinkJSON(s))
}

func (a *API) deleteSIEMSink(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	s, err := a.st.GetSIEMSink(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "sink")
		return
	}
	if err := a.st.DeleteSIEMSink(r.Context(), s.ID); err != nil {
		a.storeError(w, err, "sink")
		return
	}
	a.audit(r, c, "siem_sink.delete", s.Name, map[string]any{"id": s.ID, "kind": s.Kind, "sent_total": s.SentTotal})
	a.siem.Kick()
	w.WriteHeader(http.StatusNoContent)
}

func writeSIEMNameConflict(w http.ResponseWriter) {
	writeJSON(w, http.StatusConflict, apiError{Error: "a sink with this name already exists", Code: "conflict",
		Fields: map[string]string{"name": "already used by another sink"}})
}

type siemTestResult struct {
	OK        bool   `json:"ok"`
	Message   string `json:"message"`
	LatencyMS int64  `json:"latency_ms"`
}

func (a *API) testSIEMSink(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	s, err := a.st.GetSIEMSink(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "sink")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	took, err := a.siem.Test(ctx, s)
	res := siemTestResult{OK: err == nil, LatencyMS: took.Milliseconds()}
	switch {
	case err != nil:
		res.Message = err.Error()
	case s.Kind == siem.KindSyslog && s.Config["protocol"] == "udp":
		res.Message = "Test event sent over UDP (syslog over UDP has no acknowledgement: check that it arrived)."
	default:
		res.Message = "Test event delivered."
	}
	a.audit(r, c, "siem_sink.test", s.Name, map[string]any{"id": s.ID, "kind": s.Kind, "ok": res.OK})
	writeJSON(w, http.StatusOK, res)
}
