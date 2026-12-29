package httpx

import "net/http"

// Middleware wraps a handler.
type Middleware func(http.Handler) http.Handler

// Chain is an ordered middleware list; the first element is the outermost. Modules receive the
// authenticated chain in Routes and wrap each of their handlers with it.
type Chain []Middleware

// Then wraps h with every middleware in c.
func (c Chain) Then(h http.Handler) http.Handler {
	for i := len(c) - 1; i >= 0; i-- {
		h = c[i](h)
	}
	return h
}

// ThenFunc is Then for a HandlerFunc.
func (c Chain) ThenFunc(f http.HandlerFunc) http.Handler { return c.Then(f) }

// Append returns a new chain with mw added innermost; c is not modified.
func (c Chain) Append(mw ...Middleware) Chain {
	out := make(Chain, 0, len(c)+len(mw))
	return append(append(out, c...), mw...)
}
