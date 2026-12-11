package api

import (
	"errors"
	"net/http"

	"github.com/lfreixial/ParcelVault/internal/auth"
	"github.com/lfreixial/ParcelVault/internal/scheduler"
)

func registerRefresh(mux *http.ServeMux, service *auth.Service, refreshes *scheduler.Scheduler) {
	const path = parcelPath + "/{id}/refresh"
	mux.HandleFunc("POST "+path, requireAccount(service, func(w http.ResponseWriter, r *http.Request, owner string) {
		if !requireEmptyBody(w, r) {
			return
		}
		switch err := refreshes.Enqueue(r.Context(), owner, r.PathValue("id")); {
		case errors.Is(err, scheduler.ErrNotFound):
			problem(w, http.StatusNotFound)
		case errors.Is(err, scheduler.ErrUnavailable):
			problem(w, http.StatusUnprocessableEntity)
		case err != nil:
			problem(w, http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	registerParcelFallback(mux, service, path, "POST")
}
