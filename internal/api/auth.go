package api

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lfreixial/ParcelVault/internal/auth"
)

const maxAuthBody = 8 << 10

func registerAuth(mux *http.ServeMux, service *auth.Service) {
	mux.HandleFunc("/api/v1/auth/login", postOnly(func(w http.ResponseWriter, r *http.Request) {
		fields, ok := readAuthFields(w, r, "username", "password")
		if !ok {
			return
		}
		tokens, err := service.Login(r.Context(), fields[0], fields[1])
		writeAuthTokens(w, tokens, err)
	}))
	mux.HandleFunc("/api/v1/auth/refresh", postOnly(func(w http.ResponseWriter, r *http.Request) {
		fields, ok := readAuthFields(w, r, "refresh_token")
		if !ok {
			return
		}
		tokens, err := service.Refresh(r.Context(), fields[0])
		writeAuthTokens(w, tokens, err)
	}))
	mux.HandleFunc("/api/v1/auth/logout", postOnly(func(w http.ResponseWriter, r *http.Request) {
		if hasBody(r) {
			problem(w, http.StatusRequestEntityTooLarge)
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
	}))
}

func postOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			problem(w, http.StatusMethodNotAllowed)
			return
		}
		next(w, r)
	}
}

func readAuthFields(w http.ResponseWriter, r *http.Request, names ...string) ([]string, bool) {
	fields, ok := readJSONFields(w, r)
	if !ok {
		return nil, false
	}
	if len(fields) != len(names) {
		problem(w, http.StatusBadRequest)
		return nil, false
	}
	values := make([]string, 0, len(names))
	for _, name := range names {
		if fields[name] == nil {
			problem(w, http.StatusBadRequest)
			return nil, false
		}
		values = append(values, *fields[name])
	}
	return values, true
}

func readJSONFields(w http.ResponseWriter, r *http.Request) (map[string]*string, bool) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		problem(w, http.StatusUnsupportedMediaType)
		return nil, false
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxAuthBody))
	var sizeError *http.MaxBytesError
	if errors.As(err, &sizeError) {
		problem(w, http.StatusRequestEntityTooLarge)
		return nil, false
	}
	var fields map[string]*string
	if err != nil || !utf8.Valid(data) || json.Unmarshal(data, &fields) != nil || fields == nil {
		problem(w, http.StatusBadRequest)
		return nil, false
	}
	return fields, true
}

func writeAuthTokens(w http.ResponseWriter, tokens auth.Tokens, err error) {
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, tokens)
	case errors.Is(err, auth.ErrInvalidCredentials), errors.Is(err, auth.ErrInvalidRefresh):
		problem(w, http.StatusBadRequest)
	case errors.Is(err, auth.ErrUnauthorized):
		problem(w, http.StatusUnauthorized)
	case errors.Is(err, auth.ErrLoginLimited):
		w.Header().Set("Retry-After", strconv.Itoa(int(auth.LoginRetryAfter/time.Second)))
		problem(w, http.StatusTooManyRequests)
	default:
		problem(w, http.StatusInternalServerError)
	}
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
