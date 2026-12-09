package sessions

import (
	"sync"
	"time"
)

// Tracker counts open stream connections per session, remembers HTTP
// activity between flushes (PLAN §6.3 activity tracking), and the time of
// the last user input seen on a session's streams (idle disconnect, S6).
//
// With several manager replicas, each tracks the streams it proxies and
// publishes them (stream_presence); SetRemote adds the other replicas'
// streams, so the reaper and idle disconnect on the leader see them all.
type Tracker struct {
	mu          sync.Mutex
	conns       map[string]int
	touched     map[string]struct{}
	lastInput   map[string]time.Time
	remote      map[string]int
	remoteInput map[string]time.Time
}

func NewTracker() *Tracker {
	return &Tracker{conns: map[string]int{}, touched: map[string]struct{}{}, lastInput: map[string]time.Time{}}
}

// Open records a new WebSocket connection (connecting counts as input).
func (t *Tracker) Open(id string) {
	t.mu.Lock()
	t.conns[id]++
	t.touched[id] = struct{}{}
	t.lastInput[id] = time.Now()
	t.mu.Unlock()
}

// Input records keyboard, pointer, touch or gamepad input on a session.
func (t *Tracker) Input(id string) {
	t.mu.Lock()
	t.lastInput[id] = time.Now()
	t.mu.Unlock()
}

// LastInput is the time of the latest input (zero when unknown).
func (t *Tracker) LastInput(id string) time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	l := t.lastInput[id]
	if r := t.remoteInput[id]; r.After(l) {
		return r
	}
	return l
}

// SetRemote replaces the streams other replicas reported.
func (t *Tracker) SetRemote(conns map[string]int, inputs map[string]time.Time) {
	t.mu.Lock()
	t.remote, t.remoteInput = conns, inputs
	t.mu.Unlock()
}

// Local returns the open streams and last inputs of this replica.
func (t *Tracker) Local() (map[string]int, map[string]time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	conns := make(map[string]int, len(t.conns))
	inputs := make(map[string]time.Time, len(t.conns))
	for id, n := range t.conns {
		conns[id] = n
		if li, ok := t.lastInput[id]; ok {
			inputs[id] = li
		}
	}
	return conns, inputs
}

// Close records a closed WebSocket connection.
func (t *Tracker) Close(id string) {
	t.mu.Lock()
	if t.conns[id] <= 1 {
		delete(t.conns, id)
	} else {
		t.conns[id]--
	}
	t.touched[id] = struct{}{}
	t.mu.Unlock()
}

// Touch records an HTTP request.
func (t *Tracker) Touch(id string) {
	t.mu.Lock()
	t.touched[id] = struct{}{}
	t.mu.Unlock()
}

// Count is the number of open connections of a session (all replicas).
func (t *Tracker) Count(id string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.conns[id] + t.remote[id]
}

// Drain returns every session with an open connection or activity since the
// last Drain, and resets the activity set.
func (t *Tracker) Drain() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	ids := make([]string, 0, len(t.touched)+len(t.conns))
	for id := range t.conns {
		ids = append(ids, id)
	}
	for id := range t.touched {
		if _, open := t.conns[id]; !open {
			ids = append(ids, id)
		}
	}
	t.touched = map[string]struct{}{}
	return ids
}

// Forget drops a session's counters.
func (t *Tracker) Forget(id string) {
	t.mu.Lock()
	delete(t.conns, id)
	delete(t.touched, id)
	delete(t.lastInput, id)
	t.mu.Unlock()
}

// Total is the number of open connections of all sessions.
func (t *Tracker) Total() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for _, c := range t.conns {
		n += c
	}
	return n
}
