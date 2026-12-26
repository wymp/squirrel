package auth

import (
	"sync"
	"time"
)

// Limiter slows down password guessing. After FreeAttempts failures in a row, a client must wait before each further
// attempt, the wait doubling up to MaxDelay. Across all clients, more than GlobalLimit failures in GlobalWindow locks
// the login for everyone for GlobalLockout, which stops a guessing attack spread across many addresses. The owner can
// still get in with physical access (the admin recovery token, S25).
type Limiter struct {
	FreeAttempts  int
	BaseDelay     time.Duration
	MaxDelay      time.Duration
	GlobalLimit   int
	GlobalWindow  time.Duration
	GlobalLockout time.Duration

	now func() time.Time

	mu         sync.Mutex
	clients    map[string]*clientState
	failures   []time.Time // recent failures from anyone
	lockedTill time.Time
}

type clientState struct {
	failures  int
	nextTry   time.Time
	lastTouch time.Time
}

// NewLimiter returns a limiter with the dashboard's defaults.
func NewLimiter() *Limiter {
	return &Limiter{
		FreeAttempts:  5,
		BaseDelay:     time.Minute,
		MaxDelay:      time.Hour,
		GlobalLimit:   50,
		GlobalWindow:  time.Hour,
		GlobalLockout: 15 * time.Minute,
		now:           time.Now,
		clients:       map[string]*clientState{},
	}
}

// Allow reports whether client may try a password now, or how long until it may.
func (l *Limiter) Allow(client string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Before(l.lockedTill) {
		return false, l.lockedTill.Sub(now)
	}
	if c := l.clients[client]; c != nil && now.Before(c.nextTry) {
		return false, c.nextTry.Sub(now)
	}
	return true, 0
}

// Failure records a wrong password from client.
func (l *Limiter) Failure(client string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.gcLocked(now)

	c := l.clients[client]
	if c == nil {
		c = &clientState{}
		l.clients[client] = c
	}
	c.failures++
	c.lastTouch = now
	if over := c.failures - l.FreeAttempts + 1; over > 0 {
		delay := l.BaseDelay
		for i := 1; i < over && delay < l.MaxDelay; i++ {
			delay *= 2
		}
		c.nextTry = now.Add(min(delay, l.MaxDelay))
	}

	l.failures = append(l.failures, now)
	if len(l.failures) > l.GlobalLimit {
		l.lockedTill = now.Add(l.GlobalLockout)
		l.failures = nil
	}
}

// Success clears client's failures.
func (l *Limiter) Success(client string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.clients, client)
}

// gcLocked forgets failures older than the global window and clients idle for longer than the longest delay.
func (l *Limiter) gcLocked(now time.Time) {
	keep := l.failures[:0]
	for _, t := range l.failures {
		if now.Sub(t) < l.GlobalWindow {
			keep = append(keep, t)
		}
	}
	l.failures = keep
	for k, c := range l.clients {
		if now.Sub(c.lastTouch) > 2*l.MaxDelay && now.After(c.nextTry) {
			delete(l.clients, k)
		}
	}
}
