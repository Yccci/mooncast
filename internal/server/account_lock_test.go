package server

import (
	"testing"
	"time"
)

func TestAccountCooldownAcrossAddresses(t *testing.T) {
	limiter := newLoginRateLimiter()
	now := time.Now()
	for i := 0; i < accountMaxFailures; i++ {
		limiter.RecordAccountFailure(" Alice ", now)
	}
	if locked, _ := limiter.IsAccountLocked("alice", now); !locked { t.Fatal("account not locked") }
	if locked, _ := limiter.IsAccountLocked("bob", now); locked { t.Fatal("unrelated account locked") }
	if locked, _ := limiter.IsAccountLocked("alice", now.Add(accountLockout+time.Second)); locked {
		t.Fatal("lockout did not expire")
	}
}
