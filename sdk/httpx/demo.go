package httpx

import (
	"context"
	"errors"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DemoPath is the demo's sign-in page (AUTH_MODE=demo): GET lists the members, POST signs in as one.
const DemoPath = "/auth/demo"

// DemoMember is a household member the demo sign-in offers.
type DemoMember struct {
	Scope scope.Scope
	Email string
	Name  string // display name; may be empty
}

// DemoMembers lists the members the demo sign-in offers (identity.Service): the configured
// household members that exist, in the household's order.
type DemoMembers interface {
	DemoMembers(ctx context.Context) ([]DemoMember, error)
}

// DemoConfig configures the demo sign-in.
type DemoConfig struct {
	// PublicOrigin is the app's origin; https, or http on loopback (config).
	PublicOrigin string
	// Origins are the browser origins the sign-in form may be posted from (PUBLIC_ORIGIN and
	// ALLOWED_ORIGINS): a cross-site form cannot sign someone in as a member of its choosing.
	Origins    Origins
	SessionTTL time.Duration
	Members    DemoMembers
	Sessions   SessionStore
	Sealer     Sealer
	Logger     *slog.Logger
	Now        func() time.Time
}

// Demo is the sign-in of a demo installation (AUTH_MODE=demo, LIFEHOLDER_DEMO=1): no provider and
// no password, a page that lists the seeded members and starts a session as the one picked. The
// session has the login's cookie name, store and lifetime, sealed for the demo alone (demoSessionAD):
// a demo session never opens the app in another mode. Bearer tokens are never accepted.
type Demo struct {
	cfg    DemoConfig
	cookie sessionCookie
}

// maxDemoForm bounds the sign-in form's body.
const maxDemoForm = 4 << 10

// NewDemo checks cfg and builds the demo sign-in.
func NewDemo(cfg DemoConfig) (*Demo, error) {
	switch {
	case cfg.PublicOrigin == "" || cfg.Members == nil || cfg.Sessions == nil || cfg.Sealer == nil:
		return nil, errors.New("httpx: demo sign-in needs a public origin, members, sessions and a sealer")
	case cfg.SessionTTL <= 0:
		return nil, errors.New("httpx: demo sign-in needs a session lifetime")
	}
	u, err := url.Parse(cfg.PublicOrigin)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("httpx: demo sign-in needs an http(s) public origin")
	}
	if len(cfg.Origins.list) == 0 {
		cfg.Origins = NewOrigins(cfg.PublicOrigin)
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Demo{cfg: cfg, cookie: newSessionCookie(u.Scheme == "https", demoSessionAD, cfg.Sealer, cfg.Sessions, cfg.Now)}, nil
}

// Mount registers the sign-in page, its form and /auth/logout, outside the authenticated chain.
func (d *Demo) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET "+DemoPath, d.page)
	mux.HandleFunc("POST "+DemoPath, d.signIn)
	mux.HandleFunc("GET "+LogoutPath, d.logout)
}

// Middleware authenticates by the demo session alone: a request with a bearer token is refused
// (401) whatever the token, so no provider's or proxy's token can stand in for the sign-in, and a
// request without a session is 401, which sends the web app to the sign-in page.
func (d *Demo) Middleware(users UserResolver, logger *slog.Logger) Middleware {
	return Authenticate(noBearer{}, users, logger, WithSessions(d))
}

// AuthenticateSession implements SessionAuthenticator.
func (d *Demo) AuthenticateSession(r *http.Request) (Session, bool, error) {
	return d.cookie.authenticate(r)
}

// ErrNoBearer is the verdict on every bearer token in demo mode.
var ErrNoBearer = errors.New("httpx: bearer tokens are not accepted in demo mode")

// noBearer refuses every token.
type noBearer struct{}

func (noBearer) Verify(context.Context, string) (Claims, error) { return Claims{}, ErrNoBearer }

func (d *Demo) page(w http.ResponseWriter, r *http.Request) {
	members, err := d.cfg.Members.DemoMembers(r.Context())
	if err != nil {
		d.cfg.Logger.ErrorContext(r.Context(), "demo sign-in: list members", "error", err)
		d.write(w, `<p>The members could not be listed. Try again in a minute.</p>`, http.StatusInternalServerError)
		return
	}
	var b strings.Builder
	b.WriteString(`<h1>lifeholder demo</h1><p class="note">Demo mode: synthetic data. Everyone who can open this page ` +
		`can sign in as any member, without a password. Never put real data in here.</p>`)
	if len(members) == 0 {
		b.WriteString(`<p>No members yet. Run <code>lifeholder seed-demo</code> first.</p>`)
		d.write(w, b.String(), http.StatusOK)
		return
	}
	back := html.EscapeString(safeReturn(r.URL.Query().Get("return_to")))
	b.WriteString(`<p>Sign in as:</p><ul>`)
	for _, m := range members {
		name := m.Name
		if name == "" {
			name = m.Email
		}
		b.WriteString(`<li><form method="post" action="` + DemoPath + `"><input type="hidden" name="member" value="` +
			m.Scope.UserID.String() + `"><input type="hidden" name="return_to" value="` + back + `"><button type="submit">` +
			html.EscapeString(name) + `</button> <span class="email">` + html.EscapeString(m.Email) + `</span></form></li>`)
	}
	b.WriteString(`</ul>`)
	d.write(w, b.String(), http.StatusOK)
}

func (d *Demo) signIn(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	// A form cannot send the CSRF header: the origin must be ours (or the browser says same-origin).
	if o := r.Header.Get("Origin"); o != "" {
		if !d.cfg.Origins.Allows(o) {
			d.write(w, `<p>This sign-in came from another site.</p>`, http.StatusForbidden)
			return
		}
	} else if r.Header.Get("Sec-Fetch-Site") != "same-origin" {
		d.write(w, `<p>This sign-in came from another site.</p>`, http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxDemoForm)
	if err := r.ParseForm(); err != nil {
		d.write(w, `<p>The sign-in form could not be read.</p>`, http.StatusBadRequest)
		return
	}
	id, err := uuid.Parse(r.PostForm.Get("member"))
	if err != nil {
		d.write(w, `<p>Pick a member.</p>`+d.again(), http.StatusBadRequest)
		return
	}
	members, err := d.cfg.Members.DemoMembers(ctx)
	if err != nil {
		d.cfg.Logger.ErrorContext(ctx, "demo sign-in: list members", "error", err)
		d.write(w, `<p>The sign-in could not be completed.</p>`+d.again(), http.StatusInternalServerError)
		return
	}
	var picked *DemoMember
	for i := range members {
		if members[i].Scope.UserID == id && members[i].Scope.Valid() {
			picked = &members[i]
		}
	}
	if picked == nil {
		d.write(w, `<p>This is not a member of the demo household.</p>`+d.again(), http.StatusForbidden)
		return
	}
	if err := d.cookie.issue(ctx, w, r, picked.Scope.UserID, d.cfg.SessionTTL, nil); err != nil {
		d.cfg.Logger.ErrorContext(ctx, "demo sign-in: create session", "error", err)
		d.write(w, `<p>The sign-in could not be completed.</p>`+d.again(), http.StatusInternalServerError)
		return
	}
	d.cfg.Logger.InfoContext(ctx, "demo sign-in: signed in", "user_id", picked.Scope.UserID)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, safeReturn(r.PostForm.Get("return_to")), http.StatusSeeOther)
}

// logout ends the session and comes back to the member list. As the login's, it ignores
// navigations from other sites.
func (d *Demo) logout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" || site == "same-site" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if s, hash, err := d.cookie.end(r.Context(), r); hash != nil && err == nil {
		d.cfg.Logger.InfoContext(r.Context(), "demo sign-in: signed out", "user_id", s.Scope.UserID)
	} else if err != nil && !errors.Is(err, ErrNoSession) {
		d.cfg.Logger.ErrorContext(r.Context(), "demo sign-out: delete session", "error", err)
	}
	d.cookie.clear(w)
	http.Redirect(w, r, DemoPath, http.StatusSeeOther)
}

func (d *Demo) again() string { return `<p><a href="` + DemoPath + `">Back to the members</a></p>` }

// write answers with a small page; the text comes before the status so the API-code scanner
// (sdk/apperr) does not read page texts as problem codes.
func (d *Demo) write(w http.ResponseWriter, body string, status int) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" ` +
		`content="width=device-width"><title>lifeholder demo</title><style>` + demoStyle + `</style><main>` + body +
		`</main></html>`))
}

// demoStyle is the page's own look: no SPA bundle, no script (the CSP allows inline styles only).
const demoStyle = `body{font:16px/1.5 system-ui,sans-serif;margin:0;background:#f6f5f2;color:#1d1d1b}` +
	`main{max-width:32rem;margin:4rem auto;padding:0 1.25rem}h1{font-size:1.5rem;margin:0 0 1rem}` +
	`.note{background:#fff3cd;border:1px solid #e6c65c;border-radius:.5rem;padding:.75rem 1rem}` +
	`ul{list-style:none;padding:0}li{margin:.5rem 0}form{display:flex;align-items:center;gap:.75rem}` +
	`button{font:inherit;padding:.5rem 1rem;border-radius:.5rem;border:1px solid #888;background:#fff;cursor:pointer}` +
	`.email{color:#666;font-size:.875rem}code{background:#eee;padding:0 .25rem;border-radius:.25rem}` +
	`@media (prefers-color-scheme:dark){body{background:#1b1b1a;color:#eee}button{background:#2a2a28;color:#eee}` +
	`.note{background:#3d3416;border-color:#7a6620}.email{color:#aaa}code{background:#333}}`
