package api

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/lfreixial/ParcelVault/internal/auth"
	"github.com/lfreixial/ParcelVault/internal/parcels"
)

const parcelPath = "/api/v1/parcels"

type createParcelRequest struct {
	Courier        string `json:"courier"`
	TrackingNumber string `json:"tracking_number"`
}

type updateParcelRequest struct {
	Courier        *string `json:"courier"`
	TrackingNumber *string `json:"tracking_number"`
}

func registerParcels(mux *http.ServeMux, service *auth.Service, store *parcels.Store) {
	const itemPath = parcelPath + "/{id}"
	mux.HandleFunc("GET "+parcelPath, requireAccount(service, func(w http.ResponseWriter, r *http.Request, owner string) {
		if requireEmptyBody(w, r) {
			listParcels(w, r, store, owner)
		}
	}))
	mux.HandleFunc("POST "+parcelPath, requireAccount(service, func(w http.ResponseWriter, r *http.Request, owner string) {
		request, ok := decodeJSON[createParcelRequest](w, r, maxJSONBody)
		if !ok {
			return
		}
		p, err := store.Create(r.Context(), owner, request.Courier, request.TrackingNumber)
		if err == nil {
			w.Header().Set("Location", parcelPath+"/"+p.ID)
		}
		writeParcelResult(w, http.StatusCreated, p, err)
	}))
	mux.HandleFunc("GET "+itemPath, requireAccount(service, func(w http.ResponseWriter, r *http.Request, owner string) {
		if requireEmptyBody(w, r) {
			p, err := store.Get(r.Context(), owner, r.PathValue("id"))
			writeParcelResult(w, http.StatusOK, p, err)
		}
	}))
	mux.HandleFunc("PATCH "+itemPath, requireAccount(service, func(w http.ResponseWriter, r *http.Request, owner string) {
		request, ok := decodeJSON[updateParcelRequest](w, r, maxJSONBody)
		if !ok {
			return
		}
		changes := parcels.Changes{Courier: request.Courier, TrackingNumber: request.TrackingNumber}
		p, err := store.Update(r.Context(), owner, r.PathValue("id"), changes)
		writeParcelResult(w, http.StatusOK, p, err)
	}))
	mux.HandleFunc("DELETE "+itemPath, requireAccount(service, func(w http.ResponseWriter, r *http.Request, owner string) {
		if requireEmptyBody(w, r) {
			writeParcelResult(w, http.StatusNoContent, nil, store.Delete(r.Context(), owner, r.PathValue("id")))
		}
	}))
	registerParcelFallback(mux, service, parcelPath, "GET, POST")
	registerParcelFallback(mux, service, itemPath, "GET, PATCH, DELETE")
}

func registerParcelFallback(mux *http.ServeMux, service *auth.Service, path, allow string) {
	fallback := requireAccount(service, func(w http.ResponseWriter, r *http.Request, _ string) {
		methodNotAllowed(allow)(w, r)
	})
	mux.HandleFunc(path, fallback)
	mux.HandleFunc("HEAD "+path, fallback)
}

func requireAccount(service *auth.Service, next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			bearerChallenge(w)
			return
		}
		owner, err := service.Authenticate(r.Context(), token)
		switch {
		case errors.Is(err, auth.ErrUnauthorized):
			bearerChallenge(w)
		case err != nil:
			problem(w, http.StatusInternalServerError)
		default:
			next(w, r, owner)
		}
	}
}

func listParcels(w http.ResponseWriter, r *http.Request, store *parcels.Store, owner string) {
	params, err := url.ParseQuery(r.URL.RawQuery)
	limit := 20
	if err != nil || len(params["limit"]) > 1 || len(params["cursor"]) > 1 {
		problem(w, http.StatusBadRequest)
		return
	}
	if params.Has("limit") {
		limit, err = strconv.Atoi(params.Get("limit"))
		if err != nil {
			problem(w, http.StatusBadRequest)
			return
		}
	}
	page, err := store.List(r.Context(), owner, limit, params.Get("cursor"))
	writeParcelResult(w, http.StatusOK, page, err)
}

func writeParcelResult(w http.ResponseWriter, status int, result any, err error) {
	switch {
	case errors.Is(err, parcels.ErrInvalid):
		problem(w, http.StatusBadRequest)
	case errors.Is(err, parcels.ErrNotFound):
		problem(w, http.StatusNotFound)
	case errors.Is(err, parcels.ErrConflict):
		problem(w, http.StatusConflict)
	case err != nil:
		problem(w, http.StatusInternalServerError)
	case status == http.StatusNoContent:
		w.WriteHeader(status)
	default:
		writeJSON(w, status, result)
	}
}
