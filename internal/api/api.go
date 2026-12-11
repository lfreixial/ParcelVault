// Package api serves the HTTP contract.
package api

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/lfreixial/ParcelVault/internal/auth"
	"github.com/lfreixial/ParcelVault/internal/parcels"
	"github.com/lfreixial/ParcelVault/internal/scheduler"
	"github.com/lfreixial/ParcelVault/internal/version"
)

func New(ready func(context.Context) bool, authService *auth.Service, parcelStore *parcels.Store, refreshes *scheduler.Scheduler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", readOnly(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}))
	mux.HandleFunc("GET /readyz", readOnly(func(w http.ResponseWriter, r *http.Request) {
		if !ready(r.Context()) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	}))
	mux.HandleFunc("GET /api/v1/version", readOnly(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"version": version.Version})
	}))
	for _, path := range []string{"/healthz", "/readyz", "/api/v1/version"} {
		mux.HandleFunc(path, methodNotAllowed("GET, HEAD"))
	}
	registerAuth(mux, authService)
	registerParcels(mux, authService, parcelStore)
	registerRefresh(mux, authService, refreshes)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		problem(w, http.StatusNotFound)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

func readOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if requireEmptyBody(w, r) {
			next(w, r)
		}
	}
}

func methodNotAllowed(allow string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Allow", allow)
		problem(w, http.StatusMethodNotAllowed)
	}
}

func requireEmptyBody(w http.ResponseWriter, r *http.Request) bool {
	if hasBody(r) {
		problem(w, http.StatusRequestEntityTooLarge)
		return false
	}
	return true
}

func hasBody(r *http.Request) bool {
	return r.ContentLength != 0 || len(r.TransferEncoding) != 0
}

func problem(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/problem+json")
	writeJSON(w, status, struct {
		Title  string `json:"title"`
		Status int    `json:"status"`
	}{http.StatusText(status), status})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
