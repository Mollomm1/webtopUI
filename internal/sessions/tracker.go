package sessions

import (
	"sync"
	"time"
)

// Tracker counts open stream connections per session, remembers HTTP
// activity between flushes (PLAN §6.3 activity tracking), and the time of
// the last user input seen on a session's streams (idle disconnect, S6).
type Tracker struct {
	mu        sync.Mutex
	conns     map[string]int
	touched   map[string]struct{}
	lastInput map[string]time.Time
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
	return t.lastInput[id]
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

// Count is the number of open connections of a session.
func (t *Tracker) Count(id string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.conns[id]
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
