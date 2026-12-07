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

func registerParcels(mux *http.ServeMux, service *auth.Service, store *parcels.Store) {
	mux.HandleFunc(parcelPath, requireAccount(service, func(w http.ResponseWriter, r *http.Request, owner string) {
		switch r.Method {
		case http.MethodGet:
			readOnly(func(w http.ResponseWriter, r *http.Request) {
				listParcels(w, r, store, owner)
			})(w, r)
		case http.MethodPost:
			createParcel(w, r, store, owner)
		default:
			w.Header().Set("Allow", "GET, POST")
			problem(w, http.StatusMethodNotAllowed)
		}
	}))
	mux.HandleFunc(parcelPath+"/{id}", requireAccount(service, func(w http.ResponseWriter, r *http.Request, owner string) {
		id := r.PathValue("id")
		switch r.Method {
		case http.MethodGet:
			readOnly(func(w http.ResponseWriter, r *http.Request) {
				p, err := store.Get(r.Context(), owner, id)
				writeParcelResult(w, http.StatusOK, p, err)
			})(w, r)
		case http.MethodPatch:
			changes, ok := readParcelChanges(w, r)
			if !ok {
				return
			}
			p, err := store.Update(r.Context(), owner, id, changes)
			writeParcelResult(w, http.StatusOK, p, err)
		case http.MethodDelete:
			if hasBody(r) {
				problem(w, http.StatusRequestEntityTooLarge)
				return
			}
			writeParcelResult(w, http.StatusNoContent, nil, store.Delete(r.Context(), owner, id))
		default:
			w.Header().Set("Allow", "GET, PATCH, DELETE")
			problem(w, http.StatusMethodNotAllowed)
		}
	}))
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

func createParcel(w http.ResponseWriter, r *http.Request, store *parcels.Store, owner string) {
	changes, ok := readParcelChanges(w, r)
	if !ok {
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if changes.Courier == nil || changes.TrackingNumber == nil || len(keys) > 1 {
		problem(w, http.StatusBadRequest)
		return
	}
	var key *string
	if len(keys) == 1 {
		key = &keys[0]
	}
	p, err := store.Create(r.Context(), owner, *changes.Courier, *changes.TrackingNumber, key)
	if err == nil {
		w.Header().Set("Location", parcelPath+"/"+p.ID)
	}
	writeParcelResult(w, http.StatusCreated, p, err)
}

func readParcelChanges(w http.ResponseWriter, r *http.Request) (parcels.Changes, bool) {
	fields, ok := readJSONFields(w, r)
	if !ok {
		return parcels.Changes{}, false
	}
	for key, value := range fields {
		if (key != "courier" && key != "tracking_number") || value == nil {
			problem(w, http.StatusBadRequest)
			return parcels.Changes{}, false
		}
	}
	return parcels.Changes{Courier: fields["courier"], TrackingNumber: fields["tracking_number"]}, true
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
