package siem

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"webtopui/internal/store"
)

// Event is what every sink receives for an audit entry or a session event
// (docs/adr/0021-siem-forwarding.md):
//
//	{"type": "audit", "id": 812, "time": "2026-12-09T10:04:05.123456Z",
//	 "host": "webtopui-1", "action": "session.terminate",
//	 "actor": {"id": "6f1c…", "name": "alice"}, "target": "k3j9…",
//	 "ip": "203.0.113.7", "session_id": "k3j9…", "data": {"owner": "bob"}}
//
// type is "audit" (audit_log), "session_event" (session_events, action =
// the event type such as "started", target = session_id) or "test".
// (type, id) is unique and increasing per type, for deduplication.
type Event struct {
	Type      string         `json:"type"`
	ID        int64          `json:"id"`
	Time      time.Time      `json:"time"`
	Host      string         `json:"host"`
	Action    string         `json:"action"`
	Actor     Actor          `json:"actor"`
	Target    string         `json:"target"`
	IP        string         `json:"ip"`
	SessionID string         `json:"session_id"`
	Data      map[string]any `json:"data"`
}

// Actor is who did it: a user (id set), an API key ("api-key:<name>") or
// the system ("system", id null).
type Actor struct {
	ID   *string `json:"id"`
	Name string  `json:"name"`
}

func toEvent(r *store.LogRecord, host string) Event {
	e := Event{Type: r.Stream, ID: r.ID, Time: r.TS.UTC(), Host: host, Action: r.Action,
		Actor: Actor{ID: r.ActorID, Name: r.ActorName}, Target: r.Target, IP: r.IP, SessionID: r.SessionID, Data: r.Data}
	if e.Data == nil {
		e.Data = map[string]any{}
	}
	if e.SessionID == "" {
		if s, ok := e.Data["session_id"].(string); ok {
			e.SessionID = s
		} else if r.Stream == "audit" && strings.HasPrefix(r.Action, "session.") {
			e.SessionID = r.Target
		}
	}
	if e.IP == "" {
		if s, ok := e.Data["ip"].(string); ok {
			e.IP = s
		}
	}
	return e
}

func testEvent(s *store.SIEMSink, host string) Event {
	return Event{Type: "test", Time: time.Now().UTC().Truncate(time.Microsecond), Host: host, Action: "siem_sink.test",
		Actor: Actor{Name: "system"}, Target: s.Name,
		Data: map[string]any{"message": "Test event from webtopUI: the sink " + s.Name + " works.", "sink_id": s.ID}}
}

// mergeRecords orders audit entries and session events of one batch by time.
func mergeRecords(a, b []*store.LogRecord) []*store.LogRecord {
	out := make([]*store.LogRecord, 0, len(a)+len(b))
	out = append(append(out, a...), b...)
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].TS.Equal(out[j].TS) {
			return out[i].TS.Before(out[j].TS)
		}
		if out[i].Stream != out[j].Stream {
			return out[i].Stream == "audit"
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// contiguous returns the rows (ordered by id, all > cursor) that are safe to
// deliver. Ids come from a sequence, so a row with a lower id can still be
// committing while a later one is visible; advancing the cursor past it
// would lose it. The rows stop at the first id gap until the row after the
// gap is older than grace; after that the gap is taken as permanent (a
// rolled-back insert).
func contiguous(cursor int64, rows []*store.LogRecord, grace time.Duration) []*store.LogRecord {
	next := cursor + 1
	for i, r := range rows {
		if r.ID != next && r.Age < grace {
			return rows[:i]
		}
		next = r.ID + 1
	}
	return rows
}

// ---- syslog facility and severity ----

const (
	facUser     = 1
	facAuth     = 4
	facLogAudit = 13

	sevWarning = 4
	sevNotice  = 5
	sevInfo    = 6
)

func isAuthAction(a string) bool {
	for _, p := range []string{"auth.", "account.", "api_key.", "setup.", "user.password", "user.mfa", "user.unlock"} {
		if strings.HasPrefix(a, p) {
			return true
		}
	}
	return false
}

// priority maps an event to a syslog facility and severity:
//   - facility: auth (4) for authentication and credential events, log
//     audit (13) for other audit entries, user (1) for session events;
//   - severity: warning (4) for failures, denials and errors; notice (5) for
//     authentication, changes to users, roles, keys, providers, settings and
//     sinks, deletions, and privileged session actions (exec, shadow,
//     terminate); informational (6) otherwise.
func priority(e Event) (facility, severity int) {
	a := e.Action
	switch {
	case e.Type == "session_event":
		facility = facUser
	case isAuthAction(a):
		facility = facAuth
	default:
		facility = facLogAudit
	}
	switch {
	case strings.Contains(a, "fail"), strings.Contains(a, "denied"), strings.Contains(a, "blocked"),
		strings.Contains(a, "locked"), strings.Contains(a, "error"):
		severity = sevWarning
	case e.Type == "session_event":
		severity = sevInfo
	case isAuthAction(a), strings.HasSuffix(a, ".delete"), strings.HasSuffix(a, ".revoke"),
		strings.HasPrefix(a, "user."), strings.HasPrefix(a, "role."), strings.HasPrefix(a, "auth_provider."),
		strings.HasPrefix(a, "settings."), strings.HasPrefix(a, "siem_sink."), strings.HasPrefix(a, "group."),
		a == "session.exec", a == "session.shadow", a == "session.terminate", strings.HasPrefix(a, "recording."):
		severity = sevNotice
	default:
		severity = sevInfo
	}
	return facility, severity
}

func marshalEvent(e Event) []byte {
	b, err := json.Marshal(e)
	if err != nil { // data with a value JSON cannot hold
		e.Data = map[string]any{"_error": "data not encodable: " + err.Error()}
		b, _ = json.Marshal(e)
	}
	return b
}
