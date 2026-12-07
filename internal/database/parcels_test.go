package database

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/lfreixial/ParcelVault/internal/api"
	"github.com/lfreixial/ParcelVault/internal/auth"
	"github.com/lfreixial/ParcelVault/internal/parcels"
)

func TestSQLiteParcels(t *testing.T) {
	db, err := Open(t.Context(), "sqlite", filepath.Join(t.TempDir(), "parcels.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkParcels(t, db, "sqlite")
}

func TestPostgresParcels(t *testing.T) {
	checkParcels(t, openTestPostgresSchema(t), "postgres")
}

func checkParcels(t *testing.T, db *sql.DB, driver string) {
	t.Helper()
	ctx := t.Context()
	if err := Migrate(ctx, db, driver); err != nil {
		t.Fatal(err)
	}
	password := strings.Repeat("p", 20)
	if err := auth.Bootstrap(ctx, db, "parcel-owner", password); err != nil {
		t.Fatal(err)
	}
	second, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO users (id, username, password_hash, created_at)
		SELECT $1, 'other-owner', password_hash, created_at FROM users WHERE username = 'parcel-owner'`, second.String()); err != nil {
		t.Fatal(err)
	}
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	authService := auth.New(db, key)
	login := func(name string) string {
		t.Helper()
		tokens, err := authService.Login(ctx, name, password)
		if err != nil {
			t.Fatal(err)
		}
		return tokens.AccessToken
	}
	alice, bob := login("parcel-owner"), login("other-owner")
	handler := api.New(func(context.Context) bool { return true }, authService, parcels.New(db))
	const route = "/api/v1/parcels"
	request := func(method, path, token, body, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	expect := func(w *httptest.ResponseRecorder, status int, out any) {
		t.Helper()
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("got status %d, want %d with no-store", w.Code, status)
		}
		if out != nil {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	bobPage := parcels.Page{}
	expect(request("GET", route, "", "", ""), 401, nil)
	expect(request("POST", route, alice, `{"courier":"example","tracking_number":"SAMPLE1","owner_id":"other"}`, ""), 400, nil)
	const create = `{"courier":"example","tracking_number":"SAMPLE1"}`
	created := make(chan *httptest.ResponseRecorder, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			created <- request("POST", route, alice, create, "test-key")
		}()
	}
	close(start)
	var first, retry parcels.Parcel
	w, other := <-created, <-created
	expect(w, 201, &first)
	expect(other, 201, &retry)
	id, err := uuid.Parse(first.ID)
	if err != nil || id.Version() != 7 || first.ID != retry.ID ||
		w.Header().Get("Location") != route+"/"+first.ID || first.Status != "unknown" {
		t.Fatal("expected one UUIDv7 parcel with local status and a stable location")
	}
	expect(request("POST", route, alice, `{"courier":"example","tracking_number":"DIFFERENT"}`, "test-key"), 409, nil)
	var bobParcel parcels.Parcel
	expect(request("POST", route, bob, create, "test-key"), 201, &bobParcel)
	if bobParcel.ID == first.ID {
		t.Fatal("create keys are not scoped by owner")
	}
	expect(request("GET", route+"/"+first.ID, bob, "", ""), 404, nil)
	expect(request("PATCH", route+"/"+first.ID, bob, `{"courier":"other"}`, ""), 404, nil)
	expect(request("DELETE", route+"/"+first.ID, bob, "", ""), 404, nil)
	expect(request("GET", route, bob, "", ""), 200, &bobPage)
	if len(bobPage.Items) != 1 || bobPage.Items[0].ID != bobParcel.ID {
		t.Fatal("list exposed a parcel belonging to another account")
	}

	var newest, updated parcels.Parcel
	expect(request("POST", route, alice, create, ""), 201, &newest)
	expect(request("GET", route+"?cursor=invalid", alice, "", ""), 400, nil)
	expect(request("GET", route+"?limit=101", alice, "", ""), 400, nil)
	expect(request("GET", route+"/not-a-uuid", alice, "", ""), 404, nil)
	page := parcels.Page{}
	expect(request("GET", route+"?limit=1", alice, "", ""), 200, &page)
	if len(page.Items) != 1 || page.Items[0].ID != newest.ID || page.NextCursor == "" {
		t.Fatal("incorrect first page")
	}
	var secondPage parcels.Page
	expect(request("GET", route+"?limit=1&cursor="+page.NextCursor, alice, "", ""), 200, &secondPage)
	if len(secondPage.Items) != 1 || secondPage.Items[0].ID != first.ID || secondPage.NextCursor != "" {
		t.Fatal("incorrect last page")
	}
	expect(request("PATCH", route+"/"+first.ID, alice, `{"courier":"changed"}`, ""), 200, &updated)
	if updated.Courier != "changed" || updated.TrackingNumber != first.TrackingNumber || updated.UpdatedAt.Before(first.UpdatedAt) {
		t.Fatal("patch changed fields it did not receive or returned an older timestamp")
	}
	expect(request("GET", route+"/"+first.ID, alice, "", ""), 200, &updated)
	if updated.Courier != "changed" {
		t.Fatal("updated parcel was not persisted")
	}
	expect(request("DELETE", route+"/"+first.ID, alice, "", ""), 204, nil)
	expect(request("GET", route+"/"+first.ID, alice, "", ""), 404, nil)
	expect(request("POST", "/api/v1/auth/logout", alice, "", ""), 204, nil)
	expect(request("GET", route, alice, "", ""), 401, nil)
}
