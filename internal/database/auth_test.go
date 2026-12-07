package database

import (
	"crypto/ed25519"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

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
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	service := auth.New(db, key)
	for _, name := range []string{username, "unknown-account"} {
		_, err := service.Login(ctx, name, strings.Repeat("q", 20))
		if !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatalf("invalid login returned %v", err)
		}
	}
	first, err := service.Login(ctx, username, password)
	if err != nil || first.ExpiresIn != 900 || first.TokenType != "Bearer" {
		t.Fatalf("valid login failed: %v", err)
	}
	control, err := service.Login(ctx, username, password)
	if err != nil {
		t.Fatal(err)
	}
	var rawCount int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM refresh_tokens WHERE token_hash = $1",
		first.RefreshToken).Scan(&rawCount); err != nil || rawCount != 0 {
		t.Fatalf("cleartext refresh token found or storage check failed: %v", err)
	}

	t.Run("concurrent rotation", func(t *testing.T) {
		type attempt struct {
			tokens auth.Tokens
			err    error
		}
		results := make(chan attempt, 2)
		start := make(chan struct{})
		for range 2 {
			go func() {
				<-start
				tokens, err := service.Refresh(t.Context(), first.RefreshToken)
				results <- attempt{tokens, err}
			}()
		}
		close(start)
		success, failure := <-results, <-results
		if success.err != nil {
			success, failure = failure, success
		}
		if success.err != nil || !errors.Is(failure.err, auth.ErrUnauthorized) {
			t.Fatalf("wanted one rotation and one replay denial: %v, %v", success.err, failure.err)
		}
		if success.tokens.RefreshToken == first.RefreshToken {
			t.Fatal("rotation reused the original token")
		}
		if _, err := service.Refresh(t.Context(), success.tokens.RefreshToken); !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatalf("refresh after replay returned %v", err)
		}
		if err := service.Logout(t.Context(), success.tokens.AccessToken); !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatalf("access after replay returned %v", err)
		}
	})

	// A restart and a replay in the first session must leave the other session usable.
	restarted := auth.New(db, key)
	if err := restarted.Logout(ctx, control.AccessToken); err != nil {
		t.Fatalf("logout of separate session after restart: %v", err)
	}
	if _, err := restarted.Refresh(ctx, control.RefreshToken); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("refresh after logout returned %v", err)
	}

	expiring, err := restarted.Login(ctx, username, password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE sessions SET expires_at = 0 WHERE revoked_at IS NULL"); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.Refresh(ctx, expiring.RefreshToken); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("refresh after expiry returned %v", err)
	}
	if err := restarted.Logout(ctx, expiring.AccessToken); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("access after session expiry returned %v", err)
	}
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
