package cluster

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"webtopui/internal/store"
)

// leaderLock is the Postgres advisory lock key of the leader.
const leaderLock int64 = 0x7765627475690001 // "webtui" + 1

// replicaHeartbeat records this replica (and purges dead ones when leader).
func (c *Cluster) replicaHeartbeat(ctx context.Context) {
	r := &store.Replica{ID: c.opts.ReplicaID, Hostname: c.opts.Hostname, Version: c.opts.Version,
		AgentAddr: c.advertise(), ZoneID: c.zoneID, Leader: c.leader.Load()}
	if err := c.st.ReplicaHeartbeat(ctx, r); err != nil {
		c.log.Warn("replica heartbeat", "err", err)
	}
	if c.leader.Load() {
		_ = c.st.PurgeReplicas(ctx, replicaMaxAge)
	}
}

// Replicas lists the live manager replicas.
func (c *Cluster) Replicas(ctx context.Context) ([]*store.Replica, error) {
	return c.st.ListReplicas(ctx, replicaMaxAge)
}

// leaderElection holds a session-level advisory lock on a dedicated
// connection: the replica holding it is the leader until the connection
// dies (crash, network) or it shuts down. Others retry every few seconds.
func (c *Cluster) leaderElection() {
	defer c.wg.Done()
	c.replicaHeartbeat(c.ctx)
	for c.ctx.Err() == nil {
		c.tryLead()
		select {
		case <-c.ctx.Done():
			return
		case <-time.After(replicaEvery):
		}
	}
}

func (c *Cluster) tryLead() {
	ctx := c.ctx
	conn, err := c.st.Pool().Acquire(ctx)
	if err != nil {
		return
	}
	var ok bool
	if err := conn.QueryRow(ctx, `select pg_try_advisory_lock($1)`, leaderLock).Scan(&ok); err != nil || !ok {
		conn.Release()
		return
	}
	// The lock lives as long as this connection: take it out of the pool.
	pc := conn.Hijack()
	defer pc.Close(context.Background())
	c.leader.Store(true)
	c.log.Info("this replica is now the leader", "replica", c.opts.ReplicaID)
	c.replicaHeartbeat(ctx)
	lctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	for _, l := range c.leaderFns {
		wg.Add(1)
		go func(l leaderLoop) {
			defer wg.Done()
			run := func() {
				rctx, rcancel := context.WithTimeout(lctx, l.every+time.Minute)
				defer rcancel()
				defer func() {
					if p := recover(); p != nil {
						c.log.Error("leader loop panicked", "loop", l.name, "panic", p)
					}
				}()
				l.fn(rctx)
			}
			run()
			t := time.NewTicker(l.every)
			defer t.Stop()
			for {
				select {
				case <-lctx.Done():
					return
				case <-t.C:
					run()
				}
			}
		}(l)
	}
	// Check the lock connection; losing it ends leadership.
	t := time.NewTicker(replicaEvery)
	for lost := false; !lost; {
		select {
		case <-ctx.Done():
			lost = true
		case <-t.C:
			pctx, pcancel := context.WithTimeout(ctx, 5*time.Second)
			var held bool
			err := pc.QueryRow(pctx, `select exists(select 1 from pg_locks where locktype='advisory' and
				pid=pg_backend_pid() and granted and ((classid::bigint << 32) | objid::bigint) = $1)`, leaderLock).Scan(&held)
			pcancel()
			if err != nil || !held {
				lost = true
			}
		}
	}
	t.Stop()
	cancel()
	wg.Wait()
	c.leader.Store(false)
	if ctx.Err() == nil {
		c.log.Warn("leadership lost", "replica", c.opts.ReplicaID)
	}
	uctx, ucancel := context.WithTimeout(context.Background(), 5*time.Second)
	_, _ = pc.Exec(uctx, `select pg_advisory_unlock($1)`, leaderLock)
	ucancel()
}

// ---- bus ----

// Bus kinds.
const (
	msgScheduler    = "scheduler"
	msgHostsChanged = "hosts"
	msgRevoke       = "revoke"
	// MsgResync is dispatched locally whenever the listener (re)connects:
	// messages sent while it was down are lost, so handlers drop caches.
	MsgResync = "resync"
)

const busChannel = "webtopui_bus"

// Message is one bus message (Postgres NOTIFY payloads are limited to 8000 bytes).
type Message struct {
	From string          `json:"from"`
	Kind string          `json:"kind"`
	ID   string          `json:"id,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
}

// Bus delivers messages to every other replica through LISTEN/NOTIFY.
type Bus struct {
	st   *store.Store
	self string
	log  *slog.Logger

	mu       sync.RWMutex
	handlers map[string][]func(Message)
}

func newBus(st *store.Store, self string, log *slog.Logger) *Bus {
	return &Bus{st: st, self: self, log: log, handlers: map[string][]func(Message){}}
}

// Handle registers fn for messages of kind sent by other replicas.
func (b *Bus) Handle(kind string, fn func(Message)) {
	b.mu.Lock()
	b.handlers[kind] = append(b.handlers[kind], fn)
	b.mu.Unlock()
}

// Publish sends m to the other replicas (best effort).
func (b *Bus) Publish(m Message) {
	if b == nil || b.st == nil {
		return
	}
	m.From = b.self
	payload, err := json.Marshal(m)
	if err != nil || len(payload) > 7900 {
		b.log.Warn("bus message dropped", "kind", m.Kind, "size", len(payload))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := b.st.Pool().Exec(ctx, `select pg_notify($1, $2)`, busChannel, string(payload)); err != nil {
		b.log.Warn("bus publish", "kind", m.Kind, "err", err)
	}
}

func (b *Bus) start(ctx context.Context, wg *sync.WaitGroup) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			b.listen(ctx)
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}
	}()
}

func (b *Bus) listen(ctx context.Context) {
	conn, err := b.st.Pool().Acquire(ctx)
	if err != nil {
		return
	}
	pc := conn.Hijack()
	defer pc.Close(context.Background())
	if _, err := pc.Exec(ctx, `listen `+busChannel); err != nil {
		return
	}
	// Messages missed while the listener was down: tell handlers to resync.
	b.dispatch(Message{Kind: MsgResync})
	for {
		n, err := pc.WaitForNotification(ctx)
		if err != nil {
			if ctx.Err() == nil {
				b.log.Warn("bus listener reconnecting", "err", err)
			}
			return
		}
		var m Message
		if json.Unmarshal([]byte(n.Payload), &m) != nil || m.From == b.self {
			continue
		}
		b.dispatch(m)
	}
}

func (b *Bus) dispatch(m Message) {
	b.mu.RLock()
	hs := append([]func(Message){}, b.handlers[m.Kind]...)
	b.mu.RUnlock()
	for _, h := range hs {
		h(m)
	}
}
