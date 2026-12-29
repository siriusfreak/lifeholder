package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"

	"github.com/siriusfreak/lifeholder/sdk/apicommon"
)

// WriteJSON writes v as JSON with the given status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ProblemContentType is the RFC 9457 media type.
const ProblemContentType = "application/problem+json"

// WriteProblem writes an RFC 9457 problem. code is a stable machine-readable key the UI maps to a
// localized message; detail must never contain secrets or other users' data.
func WriteProblem(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	WriteProblemValue(w, r, apicommon.NewProblem(status, code, detail))
}

// WriteProblemValue writes p, filling Instance from the request path.
func WriteProblemValue(w http.ResponseWriter, r *http.Request, p apicommon.Problem) {
	if p.Instance == nil && r != nil {
		path := r.URL.Path
		p.Instance = &path
	}
	w.Header().Set("Content-Type", ProblemContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(int(p.Status))
	_ = json.NewEncoder(w).Encode(p)
}

// MaxJSONBody bounds request bodies decoded by DecodeJSON.
const MaxJSONBody = 1 << 20

// ErrBadRequest wraps every DecodeJSON failure.
var ErrBadRequest = errors.New("bad request")

// DecodeJSON decodes exactly one JSON value into dst, rejecting unknown fields, other content
// types and oversized bodies.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		return fmt.Errorf("%w: content type must be application/json", ErrBadRequest)
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxJSONBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: trailing data after JSON value", ErrBadRequest)
	}
	return nil
}
