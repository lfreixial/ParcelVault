package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"reflect"
	"unicode/utf8"
)

const maxJSONBody = 8 << 10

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
	if err != nil || !utf8.Valid(data) {
		problem(w, http.StatusBadRequest)
		return value, false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&value) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF ||
		!validJSONFields(data, reflect.TypeFor[T]()) {
		problem(w, http.StatusBadRequest)
		return value, false
	}
	return value, true
}

// Request fields are case-sensitive and reject explicit nulls, including in partial updates.
func validJSONFields(data []byte, schema reflect.Type) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return false
	}
	for field := range schema.Fields() {
		name := field.Tag.Get("json")
		if raw, ok := fields[name]; ok {
			if bytes.Equal(raw, []byte("null")) {
				return false
			}
			delete(fields, name)
		}
	}
	return len(fields) == 0
}
