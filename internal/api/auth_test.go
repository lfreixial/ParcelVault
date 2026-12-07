package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lfreixial/ParcelVault/internal/auth"
	"github.com/lfreixial/ParcelVault/internal/database"
)

func TestAuthHTTP(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := database.Open(ctx, "sqlite", filepath.Join(dir, "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := database.Migrate(ctx, db, "sqlite"); err != nil {
		t.Fatal(err)
	}
	key, err := auth.LoadSigningKey(filepath.Join(dir, "auth.key"))
	if err != nil {
		t.Fatal(err)
	}
	password := strings.Repeat("p", 20)
	if err := auth.Bootstrap(ctx, db, "local-user", password); err != nil {
		t.Fatal(err)
	}
	h := New(func(context.Context) bool { return true }, auth.New(db, key), nil)
	request := func(method, route, contentType, body, token string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/auth/"+route, strings.NewReader(body))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s got %d, want %d and no-store", method, route, w.Code, want)
		}
		if want >= 400 && (w.Header().Get("Content-Type") != "application/problem+json" ||
			strings.Contains(w.Body.String(), password) || strings.Contains(w.Body.String(), "private-marker")) {
			t.Fatal("unexpected error response")
		}
		return w
	}
	jsonType := "application/json"
	login := `{"username":"local-user","password":"` + password + `"}`
	if w := request("GET", "login", "", "", "", 405); w.Header().Get("Allow") != "POST" {
		t.Fatal("missing POST Allow header")
	}
	request("POST", "login", "", login, "", 415)
	request("POST", "login", jsonType, login+strings.Repeat(" ", maxAuthBody), "", 413)
	request("POST", "login", jsonType, login+`{}`, "", 400)
	request("POST", "login", jsonType, `{"username":"local-user","password":null}`, "", 400)
	w := request("POST", "login", jsonType, `{"username":"local-user","password":"private-marker"}`, "", 400)
	if strings.Contains(w.Body.String(), "15 characters") {
		t.Fatal("login disclosed the bootstrap validation message")
	}
	request("POST", "login", jsonType, `{"username":"local-user","password":"`+password+`","owner_id":"private-marker"}`, "", 400)
	request("POST", "login", jsonType, `{"username":"local-user","password":"wrong-fixture-value"}`, "", 401)
	if w := request("POST", "logout", "", "", "private-marker", 401); w.Header().Get("WWW-Authenticate") == "" {
		t.Fatal("missing bearer challenge")
	}
	tokens := decodeTokens(t, request("POST", "login", jsonType, login, "", 200))
	refresh := `{"refresh_token":"` + tokens.RefreshToken + `"}`
	request("POST", "refresh", jsonType, `{"refresh_token":"private-marker"}`, "", 400)
	rotated := decodeTokens(t, request("POST", "refresh", jsonType, refresh, "", 200))
	if rotated.RefreshToken == tokens.RefreshToken {
		t.Fatal("refresh token did not rotate")
	}
	request("POST", "logout", jsonType, `{}`, rotated.AccessToken, 413)
	if w := request("POST", "logout", "", "", rotated.AccessToken, 204); w.Body.Len() != 0 {
		t.Fatal("logout returned a body")
	}
	request("POST", "refresh", jsonType, `{"refresh_token":"`+rotated.RefreshToken+`"}`, "", 401)
	request("POST", "logout", "", "", rotated.AccessToken, 401)
}

func decodeTokens(t *testing.T, response *httptest.ResponseRecorder) auth.Tokens {
	t.Helper()
	var tokens auth.Tokens
	if err := json.Unmarshal(response.Body.Bytes(), &tokens); err != nil || tokens.AccessToken == "" ||
		tokens.RefreshToken == "" || tokens.TokenType != "Bearer" || tokens.ExpiresIn != 900 {
		t.Fatal("invalid token response")
	}
	return tokens
}
