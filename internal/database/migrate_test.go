package database

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestSQLiteMigrations(t *testing.T) {
	db, err := Open(t.Context(), "sqlite", filepath.Join(t.TempDir(), "pv.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkMigrations(t, db, "sqlite")
}

func TestPostgresMigrations(t *testing.T) {
	checkMigrations(t, openTestPostgresSchema(t), "postgres")
}

func openTestPostgresSchema(t *testing.T) *sql.DB {
	t.Helper()
	admin := openTestPostgres(t)
	schema := "pv_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	cfg, err := pgx.ParseConfig(os.Getenv("PARCELVAULT_TEST_POSTGRES_DSN"))
	if err != nil {
		t.Fatal("invalid test database configuration")
	}
	cfg.RuntimeParams["search_path"] = schema
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { db.Close() })
	return db
}

func checkMigrations(t *testing.T, db *sql.DB, driver string) {
	t.Helper()
	ctx := t.Context()
	// Simulate a conflicting pre-existing table. A failed migration must
	// preserve it and remain pending so the operator can resolve the conflict.
	if _, err := db.ExecContext(ctx, "CREATE TABLE users (legacy_id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, db, driver); err == nil {
		t.Fatal("expected a schema conflict")
	}
	if _, err := db.ExecContext(ctx, "ALTER TABLE users RENAME TO legacy_users"); err != nil {
		t.Fatal(err)
	}
	p, err := migrationProvider(db, driver)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 1); err != nil {
		t.Fatal(err)
	}
	insert := "INSERT INTO users (id, username, password_hash, created_at) VALUES ($1, 'sample', 'test-hash', '2026-01-01T00:00:00Z')"
	if _, err := db.ExecContext(ctx, insert, "019b76da-a800-7000-8000-000000000001"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, insert, "019b76da-a800-7000-8000-000000000002"); err == nil {
		t.Fatal("duplicate username accepted")
	}
	if _, err := p.UpTo(ctx, 2); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM users").Scan(&count); err != nil || count != 1 {
		t.Fatalf("upgrade from version 1: rows %d, error %v", count, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sessions").Scan(&count); err != nil || count != 0 {
		t.Fatalf("upgrade did not create an empty sessions table: rows %d, error %v", count, err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO sessions (id, user_id, token_hash, expires_at, last_used_at)
		VALUES ('019b76da-a800-7000-8000-000000000002', '019b76da-a800-7000-8000-000000000001', $1, 2000000000000000, 1999000000000000)`, make([]byte, 32)); err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM parcels").Scan(&count); err != nil || count != 0 {
		t.Fatalf("upgrade did not create an empty parcels table: rows %d, error %v", count, err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO parcels (id, owner_id, courier, tracking_number, created_at, updated_at)
		VALUES ('019b76da-a800-7000-8000-000000000003', '019b76da-a800-7000-8000-000000000001',
			'fake', 'SAMPLE1', 2000000000000000, 2000000000000000)`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, db, driver); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM parcels WHERE last_refreshed_at IS NULL").Scan(&count); err != nil || count != 1 {
		t.Fatalf("scheduler migration did not preserve the existing parcel: rows %d, error %v", count, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM refresh_jobs").Scan(&count); err != nil || count != 0 {
		t.Fatalf("scheduler migration did not create an empty queue: rows %d, error %v", count, err)
	}
	if _, err := p.Down(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "SELECT parcel_id FROM refresh_jobs"); err == nil {
		t.Fatal("refresh jobs table survived rollback")
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM parcels WHERE tracking_number = 'SAMPLE1'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("scheduler rollback did not preserve the existing parcel: rows %d, error %v", count, err)
	}
	if _, err := p.Down(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "SELECT id FROM parcels"); err == nil {
		t.Fatal("parcels table survived rollback")
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sessions").Scan(&count); err != nil || count != 1 {
		t.Fatalf("parcel migration and rollback did not preserve the session: rows %d, error %v", count, err)
	}
	if _, err := p.Down(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "SELECT id FROM sessions"); err == nil {
		t.Fatal("sessions table survived rollback")
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM users").Scan(&count); err != nil || count != 1 {
		t.Fatalf("auth rollback did not preserve users: rows %d, error %v", count, err)
	}
	if _, err := p.Down(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "SELECT id FROM users"); err == nil {
		t.Fatal("users table survived rollback")
	}
	if err := Migrate(ctx, db, driver); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO goose_db_version (version_id, is_applied) VALUES (5, TRUE)"); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, db, driver); err == nil {
		t.Fatal("accepted newer schema")
	}
}
