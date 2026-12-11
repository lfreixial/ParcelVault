package database

import (
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lfreixial/ParcelVault/internal/api"
	"github.com/lfreixial/ParcelVault/internal/auth"
	"github.com/lfreixial/ParcelVault/internal/parcels"
	"github.com/lfreixial/ParcelVault/internal/scheduler"
)

func TestSQLiteScheduler(t *testing.T) {
	db, err := Open(t.Context(), "sqlite", filepath.Join(t.TempDir(), "scheduler.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkScheduler(t, db, "sqlite")
}

func TestPostgresScheduler(t *testing.T) {
	checkScheduler(t, openTestPostgresSchema(t), "postgres")
}

type providerFunc func(context.Context, string) (scheduler.Result, error)

func (providerFunc) Courier() string { return "fake" }

func (p providerFunc) Track(ctx context.Context, number string) (scheduler.Result, error) {
	return p(ctx, number)
}

func checkScheduler(t *testing.T, db *sql.DB, driver string) {
	t.Helper()
	ctx := t.Context()
	if err := Migrate(ctx, db, driver); err != nil {
		t.Fatal(err)
	}
	const password = "scheduler-fixture-password"
	if err := auth.Bootstrap(ctx, db, "refresh-owner", password); err != nil {
		t.Fatal(err)
	}
	other := addTestUser(t, db, "refresh-owner", "refresh-other")
	sessions := auth.New(db)
	owner, err := sessions.Login(ctx, "refresh-owner", password)
	if err != nil {
		t.Fatal(err)
	}
	ownerID, err := sessions.Authenticate(ctx, owner.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	otherToken, err := sessions.Login(ctx, "refresh-other", password)
	if err != nil {
		t.Fatal(err)
	}
	store := parcels.New(db)
	create := func(t *testing.T, courier, tracking string) parcels.Parcel {
		t.Helper()
		p, err := store.Create(t.Context(), ownerID, courier, tracking)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	enqueue := func(t *testing.T, s *scheduler.Scheduler, p parcels.Parcel) {
		t.Helper()
		if err := s.Enqueue(t.Context(), ownerID, p.ID); err != nil {
			t.Fatal(err)
		}
	}
	step := func(t *testing.T, s *scheduler.Scheduler) {
		t.Helper()
		if err := s.Step(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	read := func(t *testing.T, p parcels.Parcel) parcels.Parcel {
		t.Helper()
		stored, err := store.Get(t.Context(), ownerID, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		return stored
	}
	const fake = "fake"
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	t.Run("authorisation and deduplication", func(t *testing.T) {
		fakeParcel := create(t, fake, "API1")
		unsupported := create(t, "other", "API2")
		calls := 0
		provider := providerFunc(func(_ context.Context, number string) (scheduler.Result, error) {
			calls++
			if number != fakeParcel.TrackingNumber {
				t.Fatal("worker loaded the wrong parcel details")
			}
			return scheduler.Result{Status: "in_transit"}, nil
		})
		s := scheduler.New(db, provider, clock)
		h := api.New(func(context.Context) bool { return true }, sessions, store, s)
		request := func(method, id, token, body string, expect int) {
			t.Helper()
			r := httptest.NewRequest(method, "/api/v1/parcels/"+id+"/refresh", strings.NewReader(body))
			if token != "" {
				r.Header.Set("Authorization", "Bearer "+token)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != expect || (expect >= 400 && w.Header().Get("Content-Type") != "application/problem+json") {
				t.Fatalf("refresh returned HTTP %d, want %d", w.Code, expect)
			}
			if expect == 405 && w.Header().Get("Allow") != "POST" {
				t.Fatal("missing refresh Allow header")
			}
		}
		request("POST", fakeParcel.ID, "", "", 401)
		request("POST", fakeParcel.ID, otherToken.AccessToken, "", 404)
		request("POST", "invalid", owner.AccessToken, "", 404)
		request("POST", unsupported.ID, owner.AccessToken, "", 422)
		request("POST", fakeParcel.ID, owner.AccessToken, "{}", 413)
		request("GET", fakeParcel.ID, owner.AccessToken, "", 405)
		if err := scheduler.New(db, nil, clock).Enqueue(t.Context(), ownerID, fakeParcel.ID); !errors.Is(err, scheduler.ErrUnavailable) {
			t.Fatalf("disabled provider accepted refresh: %v", err)
		}
		for range 2 {
			request("POST", fakeParcel.ID, owner.AccessToken, "", 202)
		}
		if calls != 0 || read(t, fakeParcel).Status != "unknown" {
			t.Fatal("refresh request ran the provider synchronously")
		}
		if err := s.Enqueue(t.Context(), other, fakeParcel.ID); !errors.Is(err, scheduler.ErrNotFound) {
			t.Fatalf("scheduler accepted work for another account: %v", err)
		}
		step(t, s)
		step(t, s)
		stored := read(t, fakeParcel)
		if calls != 1 || stored.Status != "in_transit" || stored.LastRefreshedAt == nil || !stored.LastRefreshedAt.Equal(now) {
			t.Fatal("repeated requests did not produce one cached result")
		}
	})

	t.Run("backoff preserves cache", func(t *testing.T) {
		now = now.Add(10 * time.Minute)
		p := create(t, fake, "RETRY1")
		calls := 0
		provider := providerFunc(func(context.Context, string) (scheduler.Result, error) {
			calls++
			switch calls {
			case 2:
				return scheduler.Result{RetryAfter: 45 * time.Second}, errors.New("provider unavailable")
			case 3:
				return scheduler.Result{}, errors.New("provider unavailable")
			default:
				return scheduler.Result{Status: "out_for_delivery"}, nil
			}
		})
		s := scheduler.New(db, provider, clock)
		enqueue(t, s, p)
		step(t, s)
		first := read(t, p)
		if first.LastRefreshedAt == nil {
			t.Fatal("first refresh did not set last successful refresh")
		}
		enqueue(t, s, p)
		step(t, s)
		cached := read(t, p)
		if cached.Status != first.Status || cached.LastRefreshedAt == nil || !cached.LastRefreshedAt.Equal(*first.LastRefreshedAt) {
			t.Fatal("failed refresh changed the cached status")
		}
		now = now.Add(44 * time.Second)
		step(t, s)
		if calls != 2 {
			t.Fatal("retry ran before Retry-After")
		}
		now = now.Add(time.Second)
		step(t, s)
		now = now.Add(29 * time.Second)
		step(t, s)
		if calls != 3 {
			t.Fatal("second retry ran before exponential delay")
		}
		now = now.Add(time.Second)
		step(t, s)
		if stored := read(t, p); calls != 4 || stored.LastRefreshedAt == nil || !stored.LastRefreshedAt.Equal(now) {
			t.Fatal("retry did not recover after its delay")
		}
	})

	t.Run("recover expired leases and reject stale results", func(t *testing.T) {
		now = now.Add(10 * time.Minute)
		p := create(t, fake, "RESTART1")
		crashed, cancel := context.WithCancel(t.Context())
		defer cancel()
		interrupted := scheduler.New(db, providerFunc(func(context.Context, string) (scheduler.Result, error) {
			cancel()
			return scheduler.Result{}, context.Canceled
		}), clock)
		enqueue(t, interrupted, p)
		if err := interrupted.Step(crashed); !errors.Is(err, context.Canceled) {
			t.Fatalf("interrupted worker returned %v", err)
		}
		calls := 0
		restarted := scheduler.New(db, providerFunc(func(context.Context, string) (scheduler.Result, error) {
			calls++
			return scheduler.Result{Status: "delivered"}, nil
		}), clock)
		step(t, restarted)
		if calls != 0 {
			t.Fatal("restarted worker took a live lease")
		}
		now = now.Add(30 * time.Second)
		step(t, restarted)
		if calls != 1 || read(t, p).Status != "delivered" {
			t.Fatal("restarted worker failed to recover the expired lease")
		}

		stale := scheduler.New(db, providerFunc(func(context.Context, string) (scheduler.Result, error) {
			now = now.Add(31 * time.Second)
			step(t, restarted)
			return scheduler.Result{Status: "delayed"}, nil
		}), clock)
		enqueue(t, stale, p)
		step(t, stale)
		if calls != 2 || read(t, p).Status != "delivered" {
			t.Fatal("stale worker overwrote a result after its job was reclaimed")
		}
	})

	t.Run("edits invalidate in-flight refresh", func(t *testing.T) {
		now = now.Add(10 * time.Minute)
		p := create(t, fake, "EDIT1")
		s := scheduler.New(db, scheduler.DemoProvider{}, clock)
		enqueue(t, s, p)
		step(t, s)
		editing := scheduler.New(db, providerFunc(func(context.Context, string) (scheduler.Result, error) {
			newTracking := "EDIT2"
			if _, err := store.Update(t.Context(), ownerID, p.ID, parcels.Changes{TrackingNumber: &newTracking}); err != nil {
				t.Fatal(err)
			}
			return scheduler.Result{Status: "delivered"}, nil
		}), clock)
		enqueue(t, editing, p)
		step(t, editing)
		if current := read(t, p); current.LastRefreshedAt != nil || current.Status != "unknown" || current.TrackingNumber != "EDIT2" {
			t.Fatal("stale provider result was applied to edited tracking details")
		}
	})

	t.Run("workers do not share live jobs", func(t *testing.T) {
		now = now.Add(10 * time.Minute)
		p := create(t, fake, "CONCURRENT1")
		started, release := make(chan struct{}), make(chan struct{})
		s := scheduler.New(db, providerFunc(func(ctx context.Context, _ string) (scheduler.Result, error) {
			close(started)
			select {
			case <-release:
				return scheduler.Result{Status: "in_transit"}, nil
			case <-ctx.Done():
				return scheduler.Result{}, ctx.Err()
			}
		}), clock)
		enqueue(t, s, p)
		done := make(chan error, 1)
		worker, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		go func() { done <- s.Step(worker) }()
		defer func() {
			close(release)
			if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		}()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("worker did not claim a job")
		}
		otherCalls := 0
		other := scheduler.New(db, providerFunc(func(context.Context, string) (scheduler.Result, error) {
			otherCalls++
			return scheduler.Result{Status: "delivered"}, nil
		}), clock)
		enqueue(t, other, p)
		step(t, other)
		if otherCalls != 0 {
			t.Fatal("another worker ran the provider for a live lease")
		}
	})

	t.Run("quota persists across restart", func(t *testing.T) {
		now = now.Truncate(time.Minute).Add(10 * time.Minute)
		calls := 0
		provider := providerFunc(func(context.Context, string) (scheduler.Result, error) {
			calls++
			return scheduler.Result{Status: "in_transit"}, nil
		})
		s := scheduler.New(db, provider, clock)
		for i := range 11 {
			enqueue(t, s, create(t, fake, "QUOTA"+strconv.Itoa(i)))
		}
		for range 10 {
			step(t, s)
		}
		restarted := scheduler.New(db, provider, clock)
		step(t, restarted)
		now = now.Add(59 * time.Second)
		step(t, restarted)
		if calls != 10 {
			t.Fatal("courier quota was exceeded")
		}
		now = now.Add(time.Second)
		step(t, restarted)
		if calls != 11 {
			t.Fatal("deferred parcel did not run after the quota window reset")
		}
	})
}
