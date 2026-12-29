package httpx

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
)

// Helpers for oapi-codegen's std-http strict servers, so every module answers request and response
// errors with the same RFC 9457 problems instead of the generator's text/plain defaults.

// RequestError answers a request the generated code could not bind (bad JSON, bad parameter). The
// binder's message names the field and the expected type, never stored data, so it is safe as
// detail; an oversized body becomes 413.
func RequestError(w http.ResponseWriter, r *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		WriteProblem(w, r, http.StatusRequestEntityTooLarge, "too_large", "request body too large")
		return
	}
	WriteProblem(w, r, http.StatusBadRequest, "bad_request", err.Error())
}

// StatusClientClosedRequest is the non-standard status (nginx's 499) answered when the client went
// away before the handler finished. Nobody reads the answer; the status keeps the access log at INFO
// and the request out of the 5xx metrics.
const StatusClientClosedRequest = 499

// ResponseError returns the handler for errors a strict handler returned instead of a response
// object. Those are unexpected (domain errors map to problem responses inside the handler), so the
// client gets a bare 500 and the error goes to the log only.
//
// The exception is a request whose own context ended (the client disconnected) and whose error is
// that ending: the server did nothing wrong, so it is logged at DEBUG and answered 499. A handler's
// own timeout leaves the request context alive and still counts as a server error.
func ResponseError(logger *slog.Logger) func(http.ResponseWriter, *http.Request, error) {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		if clientGone(r, err) {
			logger.DebugContext(r.Context(), "client went away", "route", r.Pattern, "error", err)
			WriteProblem(w, r, StatusClientClosedRequest, "client_closed", "")
			return
		}
		logger.ErrorContext(r.Context(), "handler failed", "route", r.Pattern, "error", err)
		WriteProblem(w, r, http.StatusInternalServerError, "internal", "")
	}
}

// Generated returns c as the single middleware the generated std-http wrapper takes. The wrapper
// applies its Middlewares list innermost-first, the opposite of Chain, so passing the chain's
// elements directly would run auth after CSRF; one composed middleware keeps Chain's order.
func (c Chain) Generated() func(http.Handler) http.Handler {
	return func(h http.Handler) http.Handler { return c.Then(h) }
}

// MaxBody limits request bodies to n bytes; reads beyond it fail with *http.MaxBytesError, which
// RequestError turns into 413.
func MaxBody(n int64) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength > n {
				WriteProblem(w, r, http.StatusRequestEntityTooLarge, "too_large", "request body too large")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, n)
			next.ServeHTTP(w, r)
		})
	}
}

// clientGone reports whether err only says that the request's context ended.
func clientGone(r *http.Request, err error) bool {
	if r.Context().Err() == nil {
		return false
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
