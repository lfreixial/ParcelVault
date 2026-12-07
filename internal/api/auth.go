package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lfreixial/ParcelVault/internal/auth"
)

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func registerAuth(mux *http.ServeMux, service *auth.Service) {
	mux.HandleFunc("POST /api/v1/auth/login", func(w http.ResponseWriter, r *http.Request) {
		request, ok := decodeJSON[loginRequest](w, r, maxJSONBody)
		if !ok {
			return
		}
		tokens, err := service.Login(r.Context(), request.Username, request.Password)
		switch {
		case err == nil:
			writeJSON(w, http.StatusOK, tokens)
		case errors.Is(err, auth.ErrInvalidCredentials):
			problem(w, http.StatusBadRequest)
		case errors.Is(err, auth.ErrUnauthorized):
			problem(w, http.StatusUnauthorized)
		case errors.Is(err, auth.ErrLoginLimited):
			w.Header().Set("Retry-After", strconv.Itoa(int(auth.LoginRetryAfter/time.Second)))
			problem(w, http.StatusTooManyRequests)
		default:
			problem(w, http.StatusInternalServerError)
		}
	})
	mux.HandleFunc("POST /api/v1/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if !requireEmptyBody(w, r) {
			return
		}
		token := bearerToken(r)
		if token == "" {
			bearerChallenge(w)
			return
		}
		switch err := service.Logout(r.Context(), token); {
		case errors.Is(err, auth.ErrUnauthorized):
			bearerChallenge(w)
		case err != nil:
			problem(w, http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	mux.HandleFunc("/api/v1/auth/login", methodNotAllowed("POST"))
	mux.HandleFunc("/api/v1/auth/logout", methodNotAllowed("POST"))
}

func bearerChallenge(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="parcelvault"`)
	problem(w, http.StatusUnauthorized)
}

func bearerToken(r *http.Request) string {
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 {
		return ""
	}
	scheme, token, found := strings.Cut(headers[0], " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimLeft(token, " ")
}
