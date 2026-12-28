package server

import (
	"strings"
	"sync"
	"time"
)

const (
	loginWindow        = 60 * time.Second
	loginMaxFailures   = 10
	loginLockout       = 3 * time.Minute
	loginMaxTracked    = 2000
	accountWindow      = 15 * time.Minute
	accountMaxFailures = 10
	accountLockout     = 15 * time.Minute
)

type loginAttemptState struct {
	failures    []time.Time
	lockedUntil time.Time
}

type loginRateLimiter struct {
	mu             sync.Mutex
	entries        map[string]*loginAttemptState
	accountEntries map[string]*loginAttemptState
}

func newLoginRateLimiter() *loginRateLimiter {
	return &loginRateLimiter{
		entries:        make(map[string]*loginAttemptState),
		accountEntries: make(map[string]*loginAttemptState),
	}
}

func normalizeAccountKey(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

func (l *loginRateLimiter) IsLocked(ip string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return isAttemptLocked(l.entries, ip, now)
}

func (l *loginRateLimiter) IsAccountLocked(username string, now time.Time) (bool, time.Duration) {
	key := normalizeAccountKey(username)
	if key == "" {
		return false, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return isAttemptLocked(l.accountEntries, key, now)
}

func isAttemptLocked(m map[string]*loginAttemptState, key string, now time.Time) (bool, time.Duration) {
	st, ok := m[key]
	if !ok {
		return false, 0
	}
	if !st.lockedUntil.IsZero() && now.Before(st.lockedUntil) {
		return true, st.lockedUntil.Sub(now)
	}
	return false, 0
}

func (l *loginRateLimiter) RecordFailure(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	recordAttemptFailure(l.entries, ip, now, loginWindow, loginMaxFailures, loginLockout)
}

func (l *loginRateLimiter) RecordAccountFailure(username string, now time.Time) {
	key := normalizeAccountKey(username)
	if key == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.accountEntries == nil {
		l.accountEntries = make(map[string]*loginAttemptState)
	}
	recordAttemptFailure(l.accountEntries, key, now, accountWindow, accountMaxFailures, accountLockout)
}

func recordAttemptFailure(m map[string]*loginAttemptState, key string, now time.Time, window time.Duration, maxFailures int, lockout time.Duration) {
	st, ok := m[key]
	if !ok && len(m) >= loginMaxTracked {
		evictAttemptsLocked(m, now, window)
		if len(m) >= loginMaxTracked {
			for k, candidate := range m {
				if !now.Before(candidate.lockedUntil) { delete(m, k); break }
			}
			if len(m) >= loginMaxTracked { return }
		}
	}
	if !ok {
		st = &loginAttemptState{}
		m[key] = st
	}
	cutoff := now.Add(-window)
	kept := st.failures[:0]
	for _, t := range st.failures {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	kept = append(kept, now)
	st.failures = kept
	if len(st.failures) >= maxFailures {
		st.lockedUntil = now.Add(lockout)
		st.failures = nil
	}
}

func (l *loginRateLimiter) RecordSuccess(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, ip)
}

func (l *loginRateLimiter) RecordAccountSuccess(username string) {
	key := normalizeAccountKey(username)
	if key == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.accountEntries, key)
}

func evictAttemptsLocked(m map[string]*loginAttemptState, now time.Time, window time.Duration) {
	cutoff := now.Add(-window)
	for k, st := range m {
		if !st.lockedUntil.IsZero() && now.Before(st.lockedUntil) {
			continue
		}
		active := false
		for _, t := range st.failures {
			if t.After(cutoff) {
				active = true
				break
			}
		}
		if !active {
			delete(m, k)
		}
	}
}
