package sessions

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"webtopui/internal/store"
)

// WebhookHandler receives Selkies audit events (SELKIES_AUDIT_WEBHOOK_URL)
// at POST /internal/audit/<session id>. Each session has its own bearer
// token. Events carry metadata only (never clipboard or file content) and
// are recorded on the session timeline and in the audit log as
// desktop.<event>. A user with a shell in the session can read the token, so
// these events are informational, not tamper-proof.
func (m *Manager) WebhookHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /internal/audit/{id}", m.auditWebhook)
	return mux
}

type selkiesEvent struct {
	Event string `json:"event"`
	TS    string `json:"ts"`
}

func (m *Manager) auditWebhook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if len(id) != 16 || subtle.ConstantTimeCompare([]byte(tok), []byte(m.auditToken(id))) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if !m.hooks.allow(id) {
		http.Error(w, "rate limited", http.StatusTooManyRequests)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	var ev selkiesEvent
	data := map[string]any{}
	if json.Unmarshal(body, &ev) != nil || json.Unmarshal(body, &data) != nil || ev.Event == "" || len(ev.Event) > 64 {
		http.Error(w, "bad event", http.StatusBadRequest)
		return
	}
	delete(data, "event")
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	s, err := m.st.GetSession(ctx, id)
	if err != nil {
		http.Error(w, "unknown session", http.StatusNotFound)
		return
	}
	action := "desktop." + ev.Event
	_ = m.st.AddEvent(ctx, store.SessionEvent{SessionID: id, Type: action, ActorName: "desktop", Data: data})
	uid := s.UserID
	_ = m.st.Audit(ctx, store.AuditEntry{ActorID: uid, ActorName: s.Username, Action: action, Target: id, Data: data})
	w.WriteHeader(http.StatusNoContent)
}

// rateGate is a per-key token bucket.
type rateGate struct {
	mu      sync.Mutex
	rate    float64 // tokens per second
	burst   float64
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	at     time.Time
}

func newRateGate(perSecond, burst float64) *rateGate {
	return &rateGate{rate: perSecond, burst: burst, buckets: map[string]*bucket{}}
}

func (g *rateGate) allow(key string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	b, ok := g.buckets[key]
	if !ok {
		if len(g.buckets) > 10000 {
			g.buckets = map[string]*bucket{}
		}
		b = &bucket{tokens: g.burst, at: now}
		g.buckets[key] = b
	}
	b.tokens = min(g.burst, b.tokens+now.Sub(b.at).Seconds()*g.rate)
	b.at = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
