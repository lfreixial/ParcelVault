package database

import (
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/lfreixial/ParcelVault/internal/auth"
)

func TestSQLiteAuth(t *testing.T) {
	db, err := Open(t.Context(), "sqlite", filepath.Join(t.TempDir(), "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkAuth(t, db, "sqlite")
}

func TestPostgresAuth(t *testing.T) {
	checkAuth(t, openTestPostgresSchema(t), "postgres")
}

func checkAuth(t *testing.T, db *sql.DB, driver string) {
	t.Helper()
	ctx := t.Context()
	if err := Migrate(ctx, db, driver); err != nil {
		t.Fatal(err)
	}
	password := strings.Repeat("p", 20)
	username := checkBootstrap(t, db, password)
	otherID := addTestUser(t, db, username, "different-account")
	service := auth.New(db)
	const wrongPassword = "incorrect-fixture-password"

	// Nonexistent accounts also have independent buckets.
	for _, name := range []string{username, "unknown-account"} {
		for range 5 {
			if _, err := service.Login(ctx, name, wrongPassword); !errors.Is(err, auth.ErrUnauthorized) {
				t.Fatalf("invalid login returned %v", err)
			}
		}
		if _, err := service.Login(ctx, name, wrongPassword); !errors.Is(err, auth.ErrLoginLimited) {
			t.Fatalf("exhausted login bucket returned %v", err)
		}
	}

	login := func() (string, []byte) {
		t.Helper()
		tokens, err := service.Login(ctx, "different-account", password)
		if err != nil || tokens.ExpiresIn != 30*24*60*60 || tokens.TokenType != "Bearer" {
			t.Fatalf("login for a separate username failed: %v", err)
		}
		raw, err := base64.RawURLEncoding.Strict().DecodeString(tokens.AccessToken)
		if err != nil || len(raw) != 32 {
			t.Fatal("login did not issue a 32-byte opaque token")
		}
		hash := sha256.Sum256(raw)
		return tokens.AccessToken, hash[:]
	}
	token, hash := login()
	var expires, lastUsed int64
	if err := db.QueryRowContext(ctx, `SELECT expires_at, last_used_at FROM sessions WHERE token_hash = $1`, hash).Scan(&expires, &lastUsed); err != nil ||
		expires-lastUsed != (30*24*time.Hour).Microseconds() {
		t.Fatalf("session hash or expiry was not persisted: %v", err)
	}
	restarted := auth.New(db)
	if owner, err := restarted.Authenticate(ctx, token); err != nil || owner != otherID {
		t.Fatalf("valid session after restart failed: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE sessions SET last_used_at = $1 WHERE token_hash = $2`, lastUsed-time.Minute.Microseconds(), hash); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.Authenticate(ctx, token); err != nil {
		t.Fatalf("touching active session failed: %v", err)
	}
	var touched, immediate int64
	if err := db.QueryRowContext(ctx, `SELECT last_used_at FROM sessions WHERE token_hash = $1`, hash).Scan(&touched); err != nil || touched < lastUsed {
		t.Fatalf("activity was not recorded: %v", err)
	}
	if _, err := restarted.Authenticate(ctx, token); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT last_used_at FROM sessions WHERE token_hash = $1`, hash).Scan(&immediate); err != nil || immediate != touched {
		t.Fatalf("session was touched twice within a minute: %v", err)
	}
	if err := restarted.Logout(ctx, token); err != nil {
		t.Fatalf("logout failed: %v", err)
	}
	assertInactive(t, restarted, token)

	expired, expiredHash := login()
	idle, idleHash := login()
	if _, err := db.ExecContext(ctx, `UPDATE sessions SET expires_at = 0 WHERE token_hash = $1`, expiredHash); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE sessions SET last_used_at = $1 WHERE token_hash = $2`,
		time.Now().Add(-7*24*time.Hour).UnixMicro(), idleHash); err != nil {
		t.Fatal(err)
	}
	assertInactive(t, restarted, expired)
	assertInactive(t, restarted, idle)

	login()
	var remaining int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sessions WHERE token_hash IN ($1, $2)`, expiredHash, idleHash).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("login did not purge expired sessions: %v", err)
	}
}

func assertInactive(t *testing.T, service *auth.Service, token string) {
	t.Helper()
	if _, err := service.Authenticate(t.Context(), token); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("inactive session authentication returned %v", err)
	}
	if err := service.Logout(t.Context(), token); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("inactive session logout returned %v", err)
	}
}

func addTestUser(t *testing.T, db *sql.DB, existing, username string) string {
	t.Helper()
	id, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO users (id, username, password_hash, created_at)
		SELECT $1, $2, password_hash, created_at FROM users WHERE username = $3`, id.String(), username, existing); err != nil {
		t.Fatal(err)
	}
	return id.String()
}

func checkBootstrap(t *testing.T, db *sql.DB, password string) string {
	t.Helper()
	ctx := t.Context()
	_, err := db.ExecContext(ctx, `
		INSERT INTO users (id, username, password_hash, created_at)
		VALUES ('019b76da-a800-7000-8000-000000000001', 'existing', 'placeholder', '2026-01-01T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.Bootstrap(ctx, db, "second-user", password); !errors.Is(err, auth.ErrAlreadyBootstrapped) {
		t.Fatalf("bootstrap with existing user returned %v", err)
	}
	if _, err := db.ExecContext(ctx, "DELETE FROM users WHERE username = 'existing'"); err != nil {
		t.Fatal(err)
	}

	type attempt struct {
		username string
		err      error
	}
	results := make(chan attempt, 2)
	start := make(chan struct{})
	for _, username := range []string{"first-choice", "second-choice"} {
		go func() {
			<-start
			results <- attempt{username, auth.Bootstrap(ctx, db, username, password)}
		}()
	}
	close(start)
	success, failure := <-results, <-results
	if success.err != nil {
		success, failure = failure, success
	}
	if success.err != nil || !errors.Is(failure.err, auth.ErrAlreadyBootstrapped) {
		t.Fatalf("wanted one account and one bootstrap denial: %v, %v", success.err, failure.err)
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM users").Scan(&count); err != nil || count != 1 {
		t.Fatalf("wanted one account, got %d: %v", count, err)
	}
	return success.username
}
