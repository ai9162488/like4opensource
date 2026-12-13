// Package feed carries activity events from the engine to the UI.
package feed

import (
	"sync"
	"time"
)

// Event types.
const (
	TypeDone    = "done"
	TypeFailed  = "failed"
	TypeSkipped = "skipped"
	TypeWait    = "wait"
	TypeState   = "state"
)

// Event is one activity entry.
type Event struct {
	At                      time.Time
	UID, Name, Kind, Target string
	Note                    string
	Amount                  float64
	Type                    string // done failed skipped wait state
}

// Sink receives events.
type Sink interface {
	Emit(Event)
}

// RingCap is the number of events a Ring keeps.
const RingCap = 500

// Ring is a goroutine-safe fixed-size buffer of recent events.
type Ring struct {
	mu    sync.Mutex
	buf   [RingCap]Event
	start int // index of the oldest event
	n     int
}

// NewRing returns an empty ring.
func NewRing() *Ring { return &Ring{} }

// Emit appends an event, dropping the oldest when full. A zero At is set to now.
func (r *Ring) Emit(e Event) {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.n < RingCap {
		r.buf[(r.start+r.n)%RingCap] = e
		r.n++
		return
	}
	r.buf[r.start] = e
	r.start = (r.start + 1) % RingCap
}

// Recent returns up to n events, newest first.
func (r *Ring) Recent(n int) []Event { return r.collect("", n) }

// ForUID returns up to n events of one account, newest first.
func (r *Ring) ForUID(uid string, n int) []Event { return r.collect(uid, n) }

func (r *Ring) collect(uid string, n int) []Event {
	if n <= 0 {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Event
	for i := r.n - 1; i >= 0 && len(out) < n; i-- {
		e := r.buf[(r.start+i)%RingCap]
		if uid == "" || e.UID == uid {
			out = append(out, e)
		}
	}
	return out
}

// Fanout forwards each event to every sink.
type Fanout []Sink

// Emit implements Sink.
func (f Fanout) Emit(e Event) {
	for _, s := range f {
		s.Emit(e)
	}
}
