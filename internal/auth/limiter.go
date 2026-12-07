package auth

import (
	"container/list"
	"sync"
	"time"
)

const (
	LoginRetryAfter = 6 * time.Second
	loginBurst      = 5
	loginLimit      = 4096
	loginIdle       = loginBurst * LoginRetryAfter
)

// loginLimiter keeps a bounded set of username buckets in order of most recent use.
type loginLimiter struct {
	mu      sync.Mutex
	entries map[string]*list.Element
	recent  list.List
}

type loginBucket struct {
	username         string
	available        int
	lastRefill, seen time.Time
}

func (l *loginLimiter) allow(username string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	for first := l.recent.Front(); first != nil && !first.Value.(*loginBucket).seen.After(now.Add(-loginIdle)); first = l.recent.Front() {
		l.remove(first)
	}

	entry, ok := l.entries[username]
	if !ok {
		if l.entries == nil {
			l.entries = make(map[string]*list.Element)
		}
		if len(l.entries) >= loginLimit {
			l.remove(l.recent.Front())
		}
		entry = l.recent.PushBack(&loginBucket{username: username, available: loginBurst, lastRefill: now})
		l.entries[username] = entry
	}
	bucket := entry.Value.(*loginBucket)
	if refill := now.Sub(bucket.lastRefill) / LoginRetryAfter; refill > 0 {
		bucket.available = min(loginBurst, bucket.available+int(refill))
		bucket.lastRefill = bucket.lastRefill.Add(refill * LoginRetryAfter)
	}
	if bucket.available == loginBurst {
		bucket.lastRefill = now
	}
	bucket.seen = now
	l.recent.MoveToBack(entry)
	if bucket.available == 0 {
		return false
	}
	bucket.available--
	return true
}

func (l *loginLimiter) remove(entry *list.Element) {
	delete(l.entries, entry.Value.(*loginBucket).username)
	l.recent.Remove(entry)
}
