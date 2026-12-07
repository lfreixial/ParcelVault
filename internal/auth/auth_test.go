package auth

import (
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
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

func TestSigningKeyCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth", "seed.key")
	type attempt struct {
		key ed25519.PrivateKey
		err error
	}
	results := make(chan attempt, 2)
	for range 2 {
		go func() {
			key, err := LoadSigningKey(path)
			results <- attempt{key, err}
		}()
	}
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || !first.key.Equal(second.key) {
		t.Fatal("concurrent starts did not load the same key")
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("signing key is missing or has the wrong permissions")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSigningKey(path); err == nil {
		t.Fatal("loaded a key readable by other users")
	}
}

func TestAccessTokenValidation(t *testing.T) {
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	s := New(nil, key)
	now := time.Unix(2000000000, 0)
	s.clock = func() time.Time { return now }
	const userID = "019b76da-a800-7000-8000-000000000001"
	const sessionID = "019b76da-a800-7000-8000-000000000002"
	tokens, err := s.signTokens(userID, sessionID, "unused", now, now.Add(time.Minute))
	if err != nil || tokens.ExpiresIn != 60 {
		t.Fatal("access expiry should be capped by the session expiry")
	}
	claims, err := s.verifyAccessToken(tokens.AccessToken)
	if err != nil || claims.Subject != userID || claims.SessionID != sessionID {
		t.Fatal("issued token did not identify its account and session")
	}
	for name, change := range map[string]func(*accessClaims){
		"issuer":    func(c *accessClaims) { c.Issuer = "other" },
		"audience":  func(c *accessClaims) { c.Audience = jwt.ClaimStrings{"other"} },
		"expiry":    func(c *accessClaims) { c.ExpiresAt = nil },
		"issued at": func(c *accessClaims) { c.IssuedAt = nil },
		"subject":   func(c *accessClaims) { c.Subject = "" },
		"session":   func(c *accessClaims) { c.SessionID = "" },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := claims
			change(&invalid)
			token, err := jwt.NewWithClaims(jwt.SigningMethodEdDSA, invalid).SignedString(key)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.verifyAccessToken(token); !errors.Is(err, ErrUnauthorized) {
				t.Fatal("accepted invalid claims")
			}
		})
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodNone, claims).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.verifyAccessToken(token); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("accepted an unsigned token")
	}
	now = now.Add(time.Minute)
	if _, err := s.verifyAccessToken(tokens.AccessToken); !errors.Is(err, ErrUnauthorized) {
		t.Fatal("accepted an expired token")
	}
}

func TestLoginLimits(t *testing.T) {
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	s := New(nil, key)
	for range cap(s.hashSlots) {
		s.hashSlots <- struct{}{}
	}
	if _, err := s.Login(t.Context(), "account", "fixture-password-value"); !errors.Is(err, ErrLoginLimited) {
		t.Fatal("concurrency limit failed")
	}
	<-s.hashSlots
	if !s.limit.AllowN(time.Now(), 5) {
		t.Fatal("expected five initial attempts")
	}
	if _, err := s.Login(t.Context(), "account", "fixture-password-value"); !errors.Is(err, ErrLoginLimited) {
		t.Fatal("rate limit failed")
	}
}
