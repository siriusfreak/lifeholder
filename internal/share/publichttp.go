package share

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

// PublicPrefix is where links live, outside /api and outside the session (next to /ics/). The
// gateway route that skips OIDC for /ics/ needs this prefix too.
const PublicPrefix = "/share/"

// redactedToken replaces the token in the path before observability sees the request: the token is
// the link's only credential and must not land in the access log, metrics or trace attributes.
const redactedToken = "{token}"

type tokenKey struct{}

// RedactPath must wrap the whole HTTP stack outside observability.HTTP. It moves the token into the
// request context and hands on a request whose path names {token} instead.
func RedactPath(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest, ok := strings.CutPrefix(r.URL.Path, PublicPrefix)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		token, tail, _ := strings.Cut(rest, "/")
		if tail != "" {
			tail = "/" + tail
		}
		p := PublicPrefix + redactedToken + tail
		r2 := r.WithContext(context.WithValue(r.Context(), tokenKey{}, token))
		u := *r.URL
		u.Path, u.RawPath, u.RawQuery = p, "", ""
		r2.URL = &u
		r2.RequestURI = p
		next.ServeHTTP(w, r2)
	})
}

// pageCSP: inline styles only; forms post back to this origin; nothing else loads.
const pageCSP = "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

// fileCSP for a delivered file: a summary page may render (inline styles), but runs nothing.
const fileCSP = "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; sandbox"

// PublicRoutes mounts the link pages.
func PublicRoutes(mux *http.ServeMux, svc *Service, logger *slog.Logger) {
	h := &publicHandler{svc: svc, logger: logger, builds: make(chan struct{}, maxBuilds)}
	// HEAD is answered without touching the link: Go's "GET" pattern would also serve HEAD, and mail
	// scanners and link previews that probe with HEAD must not count as an opening.
	mux.HandleFunc("HEAD /share/{token}", h.head)
	mux.HandleFunc("GET /share/{token}", h.page)
	mux.HandleFunc("POST /share/{token}/unlock", h.unlock)
	mux.HandleFunc("POST /share/{token}/files/{item}", h.file)
	mux.HandleFunc("POST /share/{token}/all.zip", h.zip)
}

type publicHandler struct {
	svc    *Service
	logger *slog.Logger
	// builds caps the downloads read, stamped and held in memory at once (a file up to 100 MB, a ZIP up
	// to 300 MB): parallel requests on a forwarded link must not run the home server out of memory.
	builds chan struct{}
}

// maxBuilds downloads are prepared at once; buildWait is how long another one waits for a turn.
const maxBuilds = 2

var buildWait = 20 * time.Second

// acquire waits for a build slot; false means busy (or the client went away) and the caller answers 503.
func (h *publicHandler) acquire(r *http.Request) bool {
	t := time.NewTimer(buildWait)
	defer t.Stop()
	select {
	case h.builds <- struct{}{}:
		return true
	case <-t.C:
		return false
	case <-r.Context().Done():
		return false
	}
}

func (h *publicHandler) release() { <-h.builds }

func (h *publicHandler) busy(w http.ResponseWriter, r *http.Request, token string) {
	t := textsFor(h.svc.Lang(r.Context(), token))
	w.Header().Set("Retry-After", "30")
	h.render(w, http.StatusServiceUnavailable, pageData{T: t, Heading: t.Files, Text: t.Busy})
}

// head answers a probe with the page's headers only: no lookup, no log, no counter.
func (h *publicHandler) head(w http.ResponseWriter, r *http.Request) {
	_ = tokenOf(r)
	baseHeaders(w, pageCSP)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
}

func tokenOf(r *http.Request) string {
	if t, ok := r.Context().Value(tokenKey{}).(string); ok {
		return t
	}
	t := r.PathValue("token")
	// Defence in depth for a mount without RedactPath: the access log reads r.URL after the handler.
	r.URL.Path = strings.Replace(r.URL.Path, t, redactedToken, 1)
	r.URL.RawPath = ""
	return t
}

func baseHeaders(w http.ResponseWriter, csp string) {
	h := w.Header()
	h.Set("Content-Security-Policy", csp)
	h.Set("Cache-Control", "private, no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("X-Content-Type-Options", "nosniff")
}

func unlockOf(r *http.Request) string {
	if c, err := r.Cookie(unlockCookie); err == nil {
		return c.Value
	}
	return ""
}

func (h *publicHandler) render(w http.ResponseWriter, status int, d pageData) {
	baseHeaders(w, pageCSP)
	var buf bytes.Buffer
	if err := writePage(&buf, d); err != nil {
		h.logger.Error("share: page render failed", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// fail renders the page for an error: unknown token 404, ended link 410, PIN form 401, else 500.
func (h *publicHandler) fail(w http.ResponseWriter, r *http.Request, token string, err error, wrong bool) {
	switch {
	case errors.Is(err, ErrNotFound) && token != "":
		t := textsFor(h.svc.Lang(r.Context(), token))
		if _, _, rerr := h.svc.resolve(r.Context(), token); rerr == nil {
			// A known link without that item: the list is one click away.
			h.render(w, http.StatusNotFound, pageData{T: t, Heading: t.NotFoundTitle, Text: t.Empty})
			return
		}
		h.render(w, http.StatusNotFound, pageData{T: t, Heading: t.NotFoundTitle, Text: t.NotFoundText})
	case errors.Is(err, ErrNotFound):
		t := textsFor("de")
		h.render(w, http.StatusNotFound, pageData{T: t, Heading: t.NotFoundTitle, Text: t.NotFoundText})
	case errors.Is(err, ErrEnded):
		t := textsFor(h.svc.Lang(r.Context(), token))
		h.render(w, http.StatusGone, pageData{T: t, Heading: t.EndedTitle, Text: t.EndedText})
	case errors.Is(err, ErrZipTooBig):
		t := textsFor(h.svc.Lang(r.Context(), token))
		h.render(w, http.StatusRequestEntityTooLarge, pageData{T: t, Heading: t.Files, Text: t.ZipTooBig})
	case errors.Is(err, ErrPINRequired), errors.Is(err, ErrBadPIN):
		t := textsFor(h.svc.Lang(r.Context(), token))
		h.render(w, http.StatusUnauthorized, pageData{T: t, Base: PublicPrefix + token, PIN: true, Wrong: wrong})
	default:
		h.logger.ErrorContext(r.Context(), "share: link request failed", "error", err)
		baseHeaders(w, pageCSP)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func (h *publicHandler) page(w http.ResponseWriter, r *http.Request) {
	token := tokenOf(r)
	sess, err := h.svc.Enter(r.Context(), token, unlockOf(r), ClientPrefix(r))
	if err != nil {
		h.fail(w, r, token, err, false)
		return
	}
	p, err := h.svc.Page(r.Context(), sess)
	if err != nil {
		h.fail(w, r, token, err, false)
		return
	}
	h.render(w, http.StatusOK, pageData{T: textsFor(p.Lang), Base: PublicPrefix + token, Page: &p})
}

func (h *publicHandler) unlock(w http.ResponseWriter, r *http.Request) {
	token := tokenOf(r)
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := r.ParseForm(); err != nil {
		h.fail(w, r, token, ErrBadPIN, true)
		return
	}
	cookie, err := h.svc.Unlock(r.Context(), token, r.PostForm.Get("pin"), ClientPrefix(r))
	if err != nil {
		h.fail(w, r, token, err, errors.Is(err, ErrBadPIN))
		return
	}
	if cookie != "" {
		http.SetCookie(w, &http.Cookie{Name: unlockCookie, Value: cookie, Path: PublicPrefix + token,
			MaxAge: int(unlockTTL.Seconds()), HttpOnly: true, Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https",
			SameSite: http.SameSiteLaxMode})
	}
	baseHeaders(w, pageCSP)
	http.Redirect(w, r, PublicPrefix+token, http.StatusSeeOther)
}

func (h *publicHandler) file(w http.ResponseWriter, r *http.Request) {
	token := tokenOf(r)
	item, err := uuid.Parse(r.PathValue("item"))
	if err != nil {
		h.fail(w, r, token, ErrNotFound, false)
		return
	}
	sess, err := h.svc.Enter(r.Context(), token, unlockOf(r), ClientPrefix(r))
	if err != nil {
		h.fail(w, r, token, err, false)
		return
	}
	if !h.acquire(r) {
		h.busy(w, r, token)
		return
	}
	defer h.release()
	f, err := h.svc.File(r.Context(), sess, item)
	if err != nil {
		h.fail(w, r, token, err, false)
		return
	}
	baseHeaders(w, fileCSP)
	disp := "attachment"
	if f.Inline {
		disp = "inline"
	}
	w.Header().Set("Content-Type", f.MIMEType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": f.Name}))
	_, _ = w.Write(f.Body)
}

func (h *publicHandler) zip(w http.ResponseWriter, r *http.Request) {
	token := tokenOf(r)
	sess, err := h.svc.Enter(r.Context(), token, unlockOf(r), ClientPrefix(r))
	if err != nil {
		h.fail(w, r, token, err, false)
		return
	}
	if !h.acquire(r) {
		h.busy(w, r, token)
		return
	}
	defer h.release()
	// The archive is built in memory first: a failure must still be able to answer with a page.
	var buf bytes.Buffer
	if err := h.svc.Zip(r.Context(), sess, &buf); err != nil {
		h.fail(w, r, token, err, false)
		return
	}
	baseHeaders(w, fileCSP)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment",
		map[string]string{"filename": fileName(sess.Bundle().Title, ".zip")}))
	_, _ = w.Write(buf.Bytes())
}
