package sessions

import (
	"context"
	"errors"
	"net"
	"time"

	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// Target is what the gateway needs to proxy a session.
type Target struct {
	SessionID  string
	UserID     string
	Addr       string // ip:port inside the session network
	AuthHeader string // injected Authorization header
	Origin     string // the session's browser origin
	Secure     bool   // Selkies secure mode (per-participant tokens)
	// HostID is the session's Docker host; Dial reaches Addr from this
	// replica (directly, or through the host's agent tunnel).
	HostID string
	Dial   func(ctx context.Context, network, addr string) (net.Conn, error)
	// IdleCutMs refuses desk cookies issued before it (idle disconnect).
	IdleCutMs int64
}

type cachedTarget struct {
	t   *Target
	err error
	at  time.Time
}

// ErrNotReady means the session exists but cannot take connections.
var ErrNotReady = errors.New("session is not ready")

// ErrHostUnreachable means the session is running on a Docker host this
// replica has no tunnel to (the host is down or its agent disconnected).
var ErrHostUnreachable = errors.New("the Docker host of this session is unreachable")

const targetTTL = 3 * time.Second

// Target resolves a ready session, cached briefly so asset bursts do not hit the database.
func (m *Manager) Target(ctx context.Context, id string) (*Target, error) {
	m.mu.Lock()
	c, ok := m.cache[id]
	m.mu.Unlock()
	if ok && time.Since(c.at) < targetTTL {
		return c.t, c.err
	}
	t, err := m.loadTarget(ctx, id)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}
	m.mu.Lock()
	if len(m.cache) > 10000 {
		m.cache = map[string]cachedTarget{}
	}
	m.cache[id] = cachedTarget{t: t, err: err, at: time.Now()}
	m.mu.Unlock()
	return t, err
}

func (m *Manager) loadTarget(ctx context.Context, id string) (*Target, error) {
	s, err := m.st.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if s.State != store.StateReady || s.ContainerIP == nil {
		return nil, ErrNotReady
	}
	h, err := m.authHeader(s)
	if err != nil {
		return nil, err
	}
	drv, err := m.sdriver(s)
	if err != nil {
		return nil, ErrHostUnreachable
	}
	return &Target{
		SessionID:  s.ID,
		UserID:     s.UserID,
		Addr:       runtime.Target(*s.ContainerIP),
		AuthHeader: h,
		Origin:     m.SessionOrigin(ctx, s),
		Secure:     s.Secure(),
		HostID:     s.HostID,
		Dial:       drv.DialContext,
		IdleCutMs:  s.IdleCutMs,
	}, nil
}

func (m *Manager) invalidate(id string) {
	m.mu.Lock()
	delete(m.cache, id)
	m.mu.Unlock()
}
