package admin

import (
	"crypto/sha256"
	"strings"
	"sync"
	"time"
)

const (
	maxLoginAttempts = 5
	loginWindow      = 15 * time.Minute
	maxThrottleKeys  = 10000
)

type throttleKey [sha256.Size]byte

type attempts struct {
	count int
	first time.Time
}

// throttle limits sign-in attempts per normalized e-mail within loginWindow. An attempt is reserved
// under the mutex before its password check, so concurrent requests cannot all pass the limit.
// Keys are hashes: neither the e-mail nor any IP address is stored. Memory is bounded by evicting
// the window that started first.
type throttle struct {
	mu      sync.Mutex
	entries map[throttleKey]*attempts
}

func newThrottle() *throttle {
	return &throttle{entries: map[throttleKey]*attempts{}}
}

func keyFor(email string) throttleKey {
	return sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email))))
}

// reserve counts one attempt and reports whether it may proceed.
func (t *throttle) reserve(email string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	k := keyFor(email)
	a := t.active(k, now)
	if a != nil && a.count >= maxLoginAttempts {
		return false
	}
	if a == nil {
		if len(t.entries) >= maxThrottleKeys {
			t.evictOldest()
		}
		a = &attempts{first: now}
		t.entries[k] = a
	}
	a.count++
	return true
}

// success clears the window for email after a verified sign-in.
func (t *throttle) success(email string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.entries, keyFor(email))
}

// active returns the live window for k and drops it when it has expired. Callers hold mu.
func (t *throttle) active(k throttleKey, now time.Time) *attempts {
	a, ok := t.entries[k]
	if !ok {
		return nil
	}
	if now.Sub(a.first) >= loginWindow {
		delete(t.entries, k)
		return nil
	}
	return a
}

// evictOldest removes the window that started first. Callers hold mu.
func (t *throttle) evictOldest() {
	var (
		oldest     throttleKey
		oldestTime time.Time
		found      bool
	)
	for k, a := range t.entries {
		if !found || a.first.Before(oldestTime) {
			oldest, oldestTime, found = k, a.first, true
		}
	}
	if found {
		delete(t.entries, oldest)
	}
}
