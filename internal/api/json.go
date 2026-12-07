package api

import (
	"encoding/json/v2"
	"errors"
	"io"
	"mime"
	"net/http"
)

const maxJSONBody = 8 << 10

// decodeJSON reads one JSON value into T. Member names are case-sensitive, and
// unknown or duplicate members, invalid UTF-8 and trailing data are rejected.
// An explicit null leaves the field at its zero value, as if it were omitted.
func decodeJSON[T any](w http.ResponseWriter, r *http.Request, max int64) (T, bool) {
	var value T
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		problem(w, http.StatusUnsupportedMediaType)
		return value, false
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, max))
	var sizeError *http.MaxBytesError
	if errors.As(err, &sizeError) {
		problem(w, http.StatusRequestEntityTooLarge)
		return value, false
	}
	if err != nil || json.Unmarshal(data, &value, json.RejectUnknownMembers(true)) != nil {
		problem(w, http.StatusBadRequest)
		return value, false
	}
	return value, true
}
