package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/lfreixial/ParcelVault/internal/database"
	"github.com/lfreixial/ParcelVault/internal/parcels"
)

const fixtureOwner = "019b76da-a800-7000-8000-000000000001"

func TestRetryDelay(t *testing.T) {
	for failures, seconds := range []int{15, 30, 60, 120, 240, 480, 900, 900} {
		if got, want := retryDelay(failures), time.Duration(seconds)*time.Second; got != want {
			t.Errorf("retryDelay(%d) = %v, want %v", failures, got, want)
		}
	}
}

func TestExpiredLeaseRecovery(t *testing.T) {
	open, parcel := refreshFixture(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	db := open()
	first := New(db, DemoProvider{}, clock)
	ctx := t.Context()
	if err := first.Enqueue(ctx, fixtureOwner, parcel.ID); err != nil {
		t.Fatal(err)
	}
	stale, err := first.claim(ctx)
	if err != nil || stale == nil {
		t.Fatalf("initial claim: job present %t, error %v", stale != nil, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db = open()
	restarted := New(db, DemoProvider{}, clock)
	now = now.Add(30*time.Second - time.Microsecond)
	if job, err := restarted.claim(ctx); err != nil || job != nil {
		t.Fatalf("claim before expiry: job present %t, error %v", job != nil, err)
	}
	now = now.Add(time.Microsecond)
	current, err := restarted.claim(ctx)
	if err != nil || current == nil {
		t.Fatalf("claim at expiry: job present %t, error %v", current != nil, err)
	}
	if current.parcelID != parcel.ID || current.token == stale.token {
		t.Fatal("recovered job did not receive a fresh lease token")
	}
	if err := restarted.retry(ctx, stale, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := restarted.complete(ctx, stale, "delayed"); err != nil {
		t.Fatal(err)
	}
	store := parcels.New(db)
	cached, err := store.Get(ctx, fixtureOwner, parcel.ID)
	if err != nil || cached.Status != "unknown" || cached.LastRefreshedAt != nil {
		t.Fatalf("stale completion changed the cache: status %q, error %v", cached.Status, err)
	}
	if err := restarted.complete(ctx, current, "delivered"); err != nil {
		t.Fatal(err)
	}
	cached, err = store.Get(ctx, fixtureOwner, parcel.ID)
	if err != nil || cached.Status != "delivered" || cached.LastRefreshedAt == nil || !cached.LastRefreshedAt.Equal(now) {
		t.Fatalf("recovered lease did not update the cache: status %q, error %v", cached.Status, err)
	}
}

func TestRetryAndQuotaSurviveReopen(t *testing.T) {
	open, parcel := refreshFixture(t)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	db := open()
	ctx := t.Context()
	// Fill nine slots so the failed provider call consumes the final slot.
	if _, err := db.ExecContext(ctx, `INSERT INTO courier_usage (courier, window_start, consumed)
		VALUES ('fake', $1, 9)`, now.UnixMicro()); err != nil {
		t.Fatal(err)
	}
	calls := 0
	provider := retryProvider(func(context.Context, string) (Result, error) {
		calls++
		if calls == 1 {
			return Result{RetryAfter: 45 * time.Second}, errors.New("temporary provider failure")
		}
		return Result{Status: "in_transit"}, nil
	})
	first := New(db, provider, clock)
	if err := first.Enqueue(ctx, fixtureOwner, parcel.ID); err != nil {
		t.Fatal(err)
	}
	step := func(s *Scheduler) {
		t.Helper()
		if err := s.Step(ctx); err != nil {
			t.Fatal(err)
		}
	}
	step(first)
	if calls != 1 {
		t.Fatalf("initial provider calls = %d, want 1", calls)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db = open()
	restarted := New(db, provider, clock)
	var due int64
	var failures int
	checkJob := func(wantDue time.Time) {
		t.Helper()
		err := db.QueryRowContext(ctx, `SELECT due_at, failures FROM refresh_jobs
			WHERE parcel_id = $1 AND lease_until IS NULL AND lease_token IS NULL`, parcel.ID).Scan(&due, &failures)
		if err != nil || due != wantDue.UnixMicro() || failures != 1 {
			t.Fatalf("queued retry: due %v, failures %d, error %v", time.UnixMicro(due).UTC(), failures, err)
		}
	}
	retryAt := now.Add(45 * time.Second)
	resetAt := now.Add(time.Minute)
	checkJob(retryAt)
	now = retryAt.Add(-time.Microsecond)
	step(restarted)
	checkJob(retryAt)
	now = retryAt
	step(restarted)
	checkJob(resetAt)
	now = resetAt.Add(-time.Microsecond)
	step(restarted)
	if calls != 1 {
		t.Fatalf("provider calls before quota reset = %d, want 1", calls)
	}
	now = resetAt
	step(restarted)
	if calls != 2 {
		t.Fatalf("provider calls after quota reset = %d, want 2", calls)
	}
}

type retryProvider func(context.Context, string) (Result, error)

func (retryProvider) Courier() string { return "fake" }

func (p retryProvider) Track(ctx context.Context, trackingNumber string) (Result, error) {
	return p(ctx, trackingNumber)
}

func refreshFixture(t *testing.T) (func() *sql.DB, parcels.Parcel) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scheduler.db")
	open := func() *sql.DB {
		t.Helper()
		db, err := database.Open(t.Context(), "sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	db := open()
	defer db.Close()
	if err := database.Migrate(t.Context(), db, "sqlite"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO users (id, username, password_hash, created_at)
		VALUES ($1, 'scheduler-owner', 'unused', '2026-01-01T00:00:00Z')`, fixtureOwner); err != nil {
		t.Fatal(err)
	}
	parcel, err := parcels.New(db).Create(t.Context(), fixtureOwner, "fake", "SAMPLE1")
	if err != nil {
		t.Fatal(err)
	}
	return open, parcel
}
