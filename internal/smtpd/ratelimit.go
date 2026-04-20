package smtpd

import (
	"sync"
	"time"
)

// perUserRateLimiter is a simple sliding-window limiter keyed by SMTP username.
// Burst equals ratePerMin.
type perUserRateLimiter struct {
	mu         sync.Mutex
	ratePerMin int
	buckets    map[string][]time.Time
}

func newRateLimiter(ratePerMin int) *perUserRateLimiter {
	if ratePerMin <= 0 {
		ratePerMin = 30
	}
	return &perUserRateLimiter{
		ratePerMin: ratePerMin,
		buckets:    make(map[string][]time.Time),
	}
}

// allow returns true if the caller may send one more message now.
func (r *perUserRateLimiter) allow(user string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-time.Minute)
	b := r.buckets[user]
	// Drop entries older than the window.
	trimmed := b[:0]
	for _, t := range b {
		if t.After(cutoff) {
			trimmed = append(trimmed, t)
		}
	}
	if len(trimmed) >= r.ratePerMin {
		r.buckets[user] = trimmed
		return false
	}
	trimmed = append(trimmed, now)
	r.buckets[user] = trimmed
	return true
}
