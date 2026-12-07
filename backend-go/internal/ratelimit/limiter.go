package ratelimit

import (
	"sync"
	"time"

	"golang.org/x/time/rate"
)

type entry struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// KeyedLimiter provides per-key (e.g. IP or session) token-bucket rate limiting
// with periodic eviction so the map stays bounded under public traffic.
type KeyedLimiter struct {
	mu         sync.Mutex
	entries    map[string]*entry
	limit      rate.Limit
	burst      int
	ttl        time.Duration
	maxEntries int
}

func New(ratePerMinute float64, burst int, ttl time.Duration) *KeyedLimiter {
	if ratePerMinute <= 0 {
		ratePerMinute = 12
	}
	if burst <= 0 {
		burst = 5
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	return &KeyedLimiter{
		entries:    make(map[string]*entry),
		limit:      rate.Limit(ratePerMinute / 60.0),
		burst:      burst,
		ttl:        ttl,
		maxEntries: 10000,
	}
}

func (kl *KeyedLimiter) Allow(key string) bool {
	now := time.Now()
	kl.mu.Lock()
	defer kl.mu.Unlock()

	if e, ok := kl.entries[key]; ok {
		e.lastSeen = now
		return e.limiter.Allow()
	}

	if len(kl.entries) >= kl.maxEntries {
		kl.sweepLocked(now)
	}

	lim := rate.NewLimiter(kl.limit, kl.burst)
	kl.entries[key] = &entry{limiter: lim, lastSeen: now}
	return lim.Allow()
}

func (kl *KeyedLimiter) Sweep() {
	kl.mu.Lock()
	defer kl.mu.Unlock()
	kl.sweepLocked(time.Now())
}

func (kl *KeyedLimiter) sweepLocked(now time.Time) {
	cutoff := now.Add(-kl.ttl)
	for k, e := range kl.entries {
		if e.lastSeen.Before(cutoff) {
			delete(kl.entries, k)
		}
	}
}
