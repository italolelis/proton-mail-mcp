// Package quota limits how many writes of a kind happen per sliding window, shared across MCP
// sessions and safe for concurrent callers.
package quota

import (
	"sync"
	"time"
)

// Limiter counts events per key in a sliding window. It is in memory: a restart resets it.
type Limiter struct {
	now    func() time.Time
	mu     sync.Mutex
	events map[string][]time.Time
}

// New returns a Limiter reading the time from now (time.Now in production).
func New(now func() time.Time) *Limiter {
	return &Limiter{now: now, events: map[string][]time.Time{}}
}

// Allow records one event for key and reports true if fewer than limit events for key fall in
// the last window; otherwise it records nothing and reports false.
func (l *Limiter) Allow(key string, limit int, window time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	cutoff := now.Add(-window)
	kept := l.events[key][:0]
	for _, t := range l.events[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= limit {
		l.events[key] = kept
		return false
	}
	l.events[key] = append(kept, now)
	return true
}
