package httpx

import (
	"maps"
	"net/http"
	"slices"
	"sync"
)

// Health backs /healthz (process alive) and /readyz (serving). Readiness is the AND of named
// toggles: "migrations" until migrations finish, "shutdown" flipped off on SIGTERM so the gateway
// drains before SSE streams close, and anything else the composition root wants.
type Health struct {
	mu      sync.RWMutex
	toggles map[string]bool
}

// NewHealth starts with all named toggles not ready.
func NewHealth(names ...string) *Health {
	h := &Health{toggles: map[string]bool{}}
	for _, n := range names {
		h.toggles[n] = false
	}
	return h
}

// Set marks a toggle ready or not; unknown names are added.
func (h *Health) Set(name string, ready bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.toggles[name] = ready
}

// Ready reports whether every toggle is ready.
func (h *Health) Ready() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, ok := range h.toggles {
		if !ok {
			return false
		}
	}
	return true
}

// Healthz always answers 200 while the process can serve HTTP.
func (h *Health) Healthz() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
}

// Readyz answers 200 when ready, else 503 with the names of the toggles that are not.
func (h *Health) Readyz() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.RLock()
		toggles := maps.Clone(h.toggles)
		h.mu.RUnlock()
		var waiting []string
		for name, ok := range toggles {
			if !ok {
				waiting = append(waiting, name)
			}
		}
		slices.Sort(waiting)
		if len(waiting) > 0 {
			WriteJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "not_ready", "waiting": waiting})
			return
		}
		WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
}
