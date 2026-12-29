package httpx

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// SPA serves the embedded UI: real files as they are, Vite's content-hashed /assets/* as immutable
// for a year, index.html with no-cache so a deploy is picked up on the next load, and any other
// non-API path as index.html for client-side routing. Unknown /api/* paths get a JSON 404 rather
// than HTML, so a typo in a fetch fails loudly.
func SPA(dist fs.FS) http.Handler {
	files := http.FileServerFS(dist)
	index, indexErr := fs.ReadFile(dist, "index.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			WriteProblem(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "")
			return
		}
		p := path.Clean("/" + r.URL.Path)
		if p == "/api" || strings.HasPrefix(p, "/api/") {
			WriteProblem(w, r, http.StatusNotFound, "not_found", "")
			return
		}
		name := strings.TrimPrefix(p, "/")
		if name != "" && name != "index.html" {
			if st, err := fs.Stat(dist, name); err == nil && !st.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					w.Header().Set("Cache-Control", "no-cache")
				}
				files.ServeHTTP(w, r)
				return
			}
			if strings.HasPrefix(name, "assets/") {
				// A stale page asking for an asset of an older build: 404, not index.html,
				// or the browser would try to execute HTML as a module.
				http.NotFound(w, r)
				return
			}
		}
		if indexErr != nil {
			WriteProblem(w, r, http.StatusNotFound, "ui_not_built", "UI is not built into this binary")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(index)
	})
}
