// Package ratelimit counts events per key (e.g. failed logins per IP address) over a fixed window.
package ratelimit

import (
	"sync"
	"time"
)

type entry struct {
	count   int
	resetAt time.Time
}

// Limiter is safe for concurrent use.
type Limiter struct {
	max     int
	window  time.Duration
	now     func() time.Time
	mux     sync.Mutex
	entries map[string]entry
}

func New(max int, window time.Duration) *Limiter {
	return &Limiter{
		max:     max,
		window:  window,
		now:     time.Now,
		entries: make(map[string]entry),
	}
}

// Allowed reports whether the key is still below its limit. It doesn't count as an event.
func (l *Limiter) Allowed(key string) bool {
	l.mux.Lock()
	defer l.mux.Unlock()

	e, exists := l.entries[key]
	return !exists || !l.now().Before(e.resetAt) || e.count < l.max
}

// Record counts one event for the key. The window starts at the key's first event.
func (l *Limiter) Record(key string) {
	l.mux.Lock()
	defer l.mux.Unlock()

	now := l.now()
	e, exists := l.entries[key]
	if !exists || !now.Before(e.resetAt) {
		// Forget expired keys whenever a new window starts, so the map can't grow forever
		for k, old := range l.entries {
			if !now.Before(old.resetAt) {
				delete(l.entries, k)
			}
		}
		e = entry{resetAt: now.Add(l.window)}
	}
	e.count++
	l.entries[key] = e
}
