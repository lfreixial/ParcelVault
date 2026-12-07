package auth

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCredentialValidation(t *testing.T) {
	for _, tc := range []struct {
		username, password, reason string
	}{
		{"local-user", "12345678901234", "at least 15 characters"},
		{"local-user", strings.Repeat("é", 513), "at most 1024 UTF-8 bytes"},
		{"local-user", "sample\nfixture-password", "single line of valid UTF-8 text"},
		{"Local-user", "sample-fixture-password", "username must be"},
	} {
		err := ValidateCredentials(tc.username, tc.password)
		if !errors.Is(err, ErrInvalidCredentials) || !strings.Contains(err.Error(), tc.reason) ||
			strings.Contains(err.Error(), tc.password) {
			t.Errorf("expected sanitized validation message for %q", tc.reason)
		}
	}
	if err := ValidateCredentials("local-user", strings.Repeat("é", 15)); err != nil {
		t.Fatal("valid username and 15-character password rejected")
	}
}

func TestLoginLimiter(t *testing.T) {
	var limiter loginLimiter
	now := time.Unix(2000000000, 0)
	for range loginBurst {
		if !limiter.allow("account", now) {
			t.Fatal("initial burst was too small")
		}
	}
	if limiter.allow("account", now.Add(LoginRetryAfter-time.Millisecond)) {
		t.Fatal("bucket refilled too early")
	}
	refilled := now.Add(LoginRetryAfter)
	if !limiter.allow("account", refilled) || limiter.allow("account", refilled) {
		t.Fatal("expected exactly one additional attempt")
	}
	if !limiter.allow("other", refilled) {
		t.Fatal("one username exhausted another user's attempts")
	}
	for i := range loginLimit + 10 {
		limiter.allow("unknown-"+strconv.Itoa(i), refilled)
	}
	if len(limiter.entries) != loginLimit || limiter.recent.Len() != loginLimit {
		t.Fatal("username buckets grew past the capacity")
	}
	limiter.allow("new", refilled.Add(loginIdle))
	if len(limiter.entries) != 1 {
		t.Fatal("idle username buckets were not removed")
	}
}

func TestPasswordCheckWaitsForCapacity(t *testing.T) {
	s := New(nil)
	for range cap(s.hashSlots) {
		s.hashSlots <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if _, err := s.Login(ctx, "account", "fixture-password-value"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting for hash capacity returned %v", err)
	}
}
