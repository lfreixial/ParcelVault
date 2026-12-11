package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lfreixial/ParcelVault/internal/auth"
	"github.com/lfreixial/ParcelVault/internal/database"
	"github.com/lfreixial/ParcelVault/internal/parcels"
	"github.com/lfreixial/ParcelVault/internal/scheduler"
)

func TestRefreshAuthorisation(t *testing.T) {
	ctx := t.Context()
	db, err := database.Open(ctx, "sqlite", filepath.Join(t.TempDir(), "refresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := database.Migrate(ctx, db, "sqlite"); err != nil {
		t.Fatal(err)
	}
	const password = "refresh-fixture-password"
	if err := auth.Bootstrap(ctx, db, "refresh-owner", password); err != nil {
		t.Fatal(err)
	}
	otherID, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO users (id, username, password_hash, created_at)
		SELECT $1, 'other-account', password_hash, created_at FROM users WHERE username = 'refresh-owner'`, otherID.String()); err != nil {
		t.Fatal(err)
	}
	sessions := auth.New(db)
	owner, err := sessions.Login(ctx, "refresh-owner", password)
	if err != nil {
		t.Fatal(err)
	}
	other, err := sessions.Login(ctx, "other-account", password)
	if err != nil {
		t.Fatal(err)
	}
	ownerID, err := sessions.Authenticate(ctx, owner.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	store := parcels.New(db)
	parcel, err := store.Create(ctx, ownerID, "fake", "SAMPLE1")
	if err != nil {
		t.Fatal(err)
	}
	h := New(func(context.Context) bool { return true }, sessions, store, scheduler.New(db, scheduler.DemoProvider{}, time.Now))
	path := parcelPath + "/" + parcel.ID + "/refresh"
	post := func(path, token, body string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("POST returned %d, want %d", w.Code, want)
		}
	}
	post(path, other.AccessToken, "", http.StatusNotFound)
	post(path+"?owner_id="+ownerID, other.AccessToken, "", http.StatusNotFound)
	post(path, other.AccessToken, `{"owner_id":"`+ownerID+`"}`, http.StatusRequestEntityTooLarge)

	post("/api/v1/auth/logout", owner.AccessToken, "", http.StatusNoContent)
	post(path, owner.AccessToken, "", http.StatusUnauthorized)
	var queued int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM refresh_jobs WHERE parcel_id = $1", parcel.ID).Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("rejected requests left %d jobs, error %v", queued, err)
	}
	owner, err = sessions.Login(ctx, "refresh-owner", password)
	if err != nil {
		t.Fatal(err)
	}
	post(path, owner.AccessToken, "", http.StatusAccepted)
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM refresh_jobs WHERE parcel_id = $1", parcel.ID).Scan(&queued); err != nil || queued != 1 {
		t.Fatalf("accepted request left %d jobs, error %v", queued, err)
	}
}
