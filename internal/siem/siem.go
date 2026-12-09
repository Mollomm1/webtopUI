// Package siem forwards the audit log and session events to external
// collectors: syslog (RFC 5424), Splunk HEC and generic HTTP.
//
// Every sink has two cursors (the last audit_log.id and session_events.id it
// received). The forwarder polls both tables past the cursors, sends a
// batch, then advances the cursors: delivery is at least once, in id order
// per table. A failing sink keeps its cursors and is retried with an
// exponential backoff. See docs/adr/0021-siem-forwarding.md.
package siem

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/store"
)

const (
	pollInterval = 2 * time.Second
	kickDelay    = 250 * time.Millisecond // a kick waits this long so a burst goes out as one batch
	batchSize    = 500
	maxRounds    = 20 // batches per sink per run before yielding to the next poll
	gapGrace     = 10 * time.Second
	maxBackoff   = 5 * time.Minute
	sendTimeout  = 60 * time.Second
)

type sender interface {
	send(ctx context.Context, evs []Event) error
	close()
}

// Forwarder delivers new audit entries and session events to every enabled sink.
type Forwarder struct {
	st   *store.Store
	keys *auth.Keys
	log  *slog.Logger

	kick chan struct{}

	mu        sync.Mutex
	host      string
	active    func() bool
	sinks     map[string]*sinkState
	lastDBErr time.Time
	wg        sync.WaitGroup
}

// sinkState is the forwarder's memory of a sink. failures, retryAt and snd
// belong to the delivery goroutine while busy is set.
type sinkState struct {
	version  time.Time // updated_at the sender was built for
	snd      sender
	busy     bool
	failures int
	retryAt  time.Time
}

func (s *sinkState) closeSender() {
	if s.snd != nil {
		s.snd.close()
		s.snd = nil
	}
}

func New(st *store.Store, keys *auth.Keys, log *slog.Logger) *Forwarder {
	host, _ := os.Hostname()
	if log == nil {
		log = slog.Default()
	}
	return &Forwarder{st: st, keys: keys, log: log, host: host, kick: make(chan struct{}, 1), sinks: map[string]*sinkState{}}
}

// SetHost sets the host name events carry (syslog HOSTNAME, HEC host, the
// event's "host"). It defaults to the machine's host name.
func (f *Forwarder) SetHost(h string) {
	f.mu.Lock()
	f.host = h
	f.mu.Unlock()
}

// SetActive gates deliveries: with several manager replicas only the
// leader forwards (ADR 0029), so a sink does not get every event once per
// replica. A change of leader can repeat a batch (delivery is at least once).
func (f *Forwarder) SetActive(fn func() bool) {
	f.mu.Lock()
	f.active = fn
	f.mu.Unlock()
}

func (f *Forwarder) isActive() bool {
	f.mu.Lock()
	fn := f.active
	f.mu.Unlock()
	return fn == nil || fn()
}

func (f *Forwarder) hostName() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.host
}

// Kick makes the forwarder look for new events and sink changes now instead
// of at the next poll (every 2 s). It never blocks; calling it after an
// audit write or a sink change shortens the delay.
func (f *Forwarder) Kick() {
	if f == nil {
		return
	}
	select {
	case f.kick <- struct{}{}:
	default:
	}
}

// Start runs the forwarder until ctx ends (call it in a goroutine). It
// waits for running deliveries before it returns.
func (f *Forwarder) Start(ctx context.Context) {
	t := time.NewTicker(pollInterval)
	defer t.Stop()
	for {
		if f.isActive() {
			f.run(ctx)
		}
		select {
		case <-ctx.Done():
			f.wg.Wait()
			f.mu.Lock()
			for _, s := range f.sinks {
				s.closeSender()
			}
			f.mu.Unlock()
			return
		case <-t.C:
		case <-f.kick:
			select {
			case <-ctx.Done():
			case <-time.After(kickDelay):
			}
		}
	}
}

// run loads the sinks and starts a delivery for every enabled sink that is
// idle and not backing off. Sinks are re-read on every run, so changes take
// effect at the next poll; an edited sink starts afresh (new connection, no
// backoff).
func (f *Forwarder) run(ctx context.Context) {
	sinks, err := f.st.ListSIEMSinks(ctx)
	if err != nil {
		if ctx.Err() == nil && time.Since(f.lastDBErr) > time.Minute {
			f.lastDBErr = time.Now()
			f.log.Warn("siem: cannot load sinks", "err", err)
		}
		return
	}
	now := time.Now()
	seen := map[string]bool{}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range sinks {
		seen[s.ID] = true
		st := f.sinks[s.ID]
		if st == nil {
			st = &sinkState{version: s.UpdatedAt}
			f.sinks[s.ID] = st
		}
		if st.busy {
			continue
		}
		if !st.version.Equal(s.UpdatedAt) {
			st.closeSender()
			st.version, st.failures, st.retryAt = s.UpdatedAt, 0, time.Time{}
		}
		if !s.Enabled {
			st.closeSender()
			continue
		}
		if now.Before(st.retryAt) {
			continue
		}
		st.busy = true
		f.wg.Add(1)
		go func(s *store.SIEMSink, st *sinkState) {
			defer f.wg.Done()
			f.deliver(ctx, s, st)
			f.mu.Lock()
			st.busy = false
			f.mu.Unlock()
		}(s, st)
	}
	for id, st := range f.sinks {
		if !seen[id] && !st.busy {
			st.closeSender()
			delete(f.sinks, id)
		}
	}
}

func (f *Forwarder) newSender(s *store.SIEMSink) (sender, error) {
	c, err := parseConfig(s.Config)
	if err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	secret, err := openSecret(f.keys, s)
	if err != nil {
		return nil, err
	}
	host := f.hostName()
	switch s.Kind {
	case KindSyslog:
		return newSyslogSender(c, host, os.Getpid()), nil
	case KindSplunkHEC:
		return newHECSender(c, secret, host)
	case KindHTTP:
		return newHTTPSender(c, secret), nil
	}
	return nil, fmt.Errorf("unknown sink kind %q", s.Kind)
}

// deliver sends what s has not received yet, batch by batch.
func (f *Forwarder) deliver(ctx context.Context, s *store.SIEMSink, st *sinkState) {
	if st.snd == nil {
		snd, err := f.newSender(s)
		if err != nil {
			f.failed(ctx, s, st, err)
			return
		}
		st.snd = snd
	}
	audit, events := s.AuditCursor, s.EventCursor
	host := f.hostName()
	for round := 0; round < maxRounds; round++ {
		recs, more, err := f.collect(ctx, audit, events, s.IncludeSessionEvents)
		if err != nil {
			if ctx.Err() == nil {
				f.log.Warn("siem: cannot read events", "sink", s.Name, "err", err)
			}
			return
		}
		if len(recs) == 0 {
			return
		}
		evs := make([]Event, len(recs))
		for i, r := range recs {
			evs[i] = toEvent(r, host)
		}
		sctx, cancel := context.WithTimeout(ctx, sendTimeout)
		err = st.snd.send(sctx, evs)
		cancel()
		if err != nil {
			f.failed(ctx, s, st, err)
			return
		}
		for _, r := range recs {
			if r.Stream == "audit" {
				audit = max(audit, r.ID)
			} else {
				events = max(events, r.ID)
			}
		}
		if err := f.st.SIEMSinkDelivered(context.WithoutCancel(ctx), s.ID, audit, events, int64(len(recs))); err != nil {
			f.log.Warn("siem: cannot save the sink position", "sink", s.Name, "err", err)
			return
		}
		if st.failures > 0 {
			f.log.Info("siem: sink recovered", "sink", s.Name, "failures", st.failures)
		}
		st.failures, st.retryAt = 0, time.Time{}
		if !more {
			return
		}
	}
}

// collect reads the next batch past the cursors. more reports a full batch
// (there may be more to send right away).
func (f *Forwarder) collect(ctx context.Context, audit, events int64, withEvents bool) ([]*store.LogRecord, bool, error) {
	a, err := f.st.AuditAfter(ctx, audit, batchSize)
	if err != nil {
		return nil, false, err
	}
	ac := contiguous(audit, a, gapGrace)
	more := len(a) == batchSize && len(ac) == len(a)
	var ec []*store.LogRecord
	if withEvents {
		e, err := f.st.SessionEventsAfter(ctx, events, batchSize)
		if err != nil {
			return nil, false, err
		}
		ec = contiguous(events, e, gapGrace)
		more = more || (len(e) == batchSize && len(ec) == len(e))
	}
	return mergeRecords(ac, ec), more, nil
}

func backoff(failures int) time.Duration {
	d := pollInterval
	for i := 1; i < failures && d < maxBackoff; i++ {
		d *= 2
	}
	return min(d, maxBackoff)
}

func (f *Forwarder) failed(ctx context.Context, s *store.SIEMSink, st *sinkState, err error) {
	if ctx.Err() != nil { // shutting down
		return
	}
	st.closeSender()
	st.failures++
	wait := backoff(st.failures)
	st.retryAt = time.Now().Add(wait)
	f.log.Warn("siem: delivery failed", "sink", s.Name, "kind", s.Kind, "err", err, "failures", st.failures,
		"retry_in", wait.String())
	if err := f.st.SIEMSinkFailed(context.WithoutCancel(ctx), s.ID, err.Error()); err != nil {
		f.log.Warn("siem: cannot save the sink error", "sink", s.Name, "err", err)
	}
}

// ErrNotRunning is returned by Test on a nil Forwarder.
var ErrNotRunning = errors.New("log forwarding is not running")

// Test sends one test event (type "test", action "siem_sink.test") to s now,
// whether it is enabled or not, and returns how long it took. It does not
// touch the sink's delivery state. Over UDP syslog success only means the
// datagram was sent.
func (f *Forwarder) Test(ctx context.Context, s *store.SIEMSink) (time.Duration, error) {
	if f == nil {
		return 0, ErrNotRunning
	}
	snd, err := f.newSender(s)
	if err != nil {
		return 0, err
	}
	defer snd.close()
	start := time.Now()
	err = snd.send(ctx, []Event{testEvent(s, f.hostName())})
	return time.Since(start), err
}
