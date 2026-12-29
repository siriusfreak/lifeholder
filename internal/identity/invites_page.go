package identity

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// The invite link (<origin>/invite/<token>): a public page that tells the invitee which address to sign in
// with, before when. It reads the invite by its token's hash as the system role and changes nothing: the
// acceptance is the first sign-in of that address (AcceptInvite). A link that names no open invite answers
// 404 with the same page for every reason, so the page tells a stranger nothing but that.

// PublicRoutes implements module.PublicRouter.
func (m *Module) PublicRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /invite/{token}", m.svc.invitePage)
}

// InviteView is what the invite page shows.
type InviteView struct {
	Email     string
	ExpiresAt time.Time
	// Locale is the household's default language, the page's.
	Locale i18n.Locale
}

// MaxInviteToken bounds a token read from a link (newInviteToken's are 43 characters).
const MaxInviteToken = 128

// OpenInvite reads the open invite of a link's token (ErrNotFound for anything else: unknown, accepted,
// revoked, expired).
func (s *Service) OpenInvite(ctx context.Context, token string) (InviteView, error) {
	if token == "" || len(token) > MaxInviteToken {
		return InviteView{}, ErrNotFound
	}
	var v InviteView
	var stored *string
	err := s.db.AsSystem(ctx, "identity: the invite of a link", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT i.email, i.expires_at, h.locale_default FROM household_invites i
			JOIN households h ON h.id = i.household_id
			WHERE i.token_hash = $1 AND i.accepted_at IS NULL AND i.revoked_at IS NULL AND i.expires_at > $2`,
			InviteTokenHash(token), s.clock.Now()).Scan(&v.Email, &v.ExpiresAt, &stored)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return InviteView{}, ErrNotFound
	}
	if err != nil {
		return InviteView{}, err
	}
	def := s.cfg.Defaults.Locale
	if stored != nil {
		def = *stored
	}
	v.Locale = s.cfg.Locales.Resolve(i18n.Locale(def))
	return v, nil
}

var invitePageTexts = map[string]i18n.Text{
	"title":   texts.Message("invitation_to_lifeholder"),
	"body":    texts.Message("you_are_invited_to_join_a"),
	"expires": texts.Message("the_invitation_is_open_until"),
	"signin":  texts.Message("sign_in"),
	"gone":    texts.Message("this_invitation_is_not_valid_any"),
}

var invitePage = template.Must(template.New("invite").Parse(`<!doctype html>
<html lang="{{.Lang}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex"><title>{{.Title}}</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:32rem;margin:4rem auto;padding:0 1rem;color:#222}
.email{font-weight:600;word-break:break-all}a.button{display:inline-block;margin-top:1rem;padding:.5rem 1rem;border-radius:.4rem;background:#2b5cb8;color:#fff;text-decoration:none}</style>
</head><body><h1>{{.Title}}</h1>
{{if .Email}}<p>{{.Body}}</p><p class="email">{{.Email}}</p><p>{{.Expires}} {{.Until}}.</p><a class="button" href="/">{{.SignIn}}</a>
{{else}}<p>{{.Gone}}</p>{{end}}
</body></html>`))

// redactedInviteToken stands for the token in the path the access log records.
const redactedInviteToken = "{token}"

// redactInviteToken rewrites r's path so the access log, which reads r.URL after the handler, records
// /invite/{token}: the token names an invited address to whoever holds it (as the share links' tokenOf
// does; the route label of metrics and traces is the pattern already).
func redactInviteToken(r *http.Request, token string) {
	if token == "" || r.URL == nil {
		return
	}
	r.URL.Path = strings.Replace(r.URL.Path, token, redactedInviteToken, 1)
	r.URL.RawPath = ""
}

// invitePage answers GET /invite/{token}.
func (s *Service) invitePage(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Content-Type", "text/html; charset=utf-8")
	token := r.PathValue("token")
	redactInviteToken(r, token)
	v, err := s.OpenInvite(r.Context(), token)
	status := http.StatusOK
	switch {
	case errors.Is(err, ErrNotFound):
		status = http.StatusNotFound
		v = InviteView{Locale: s.cfg.Locales.Resolve(i18n.Locale(s.cfg.Defaults.Locale))}
	case err != nil:
		s.logger.ErrorContext(r.Context(), "identity: invite page", "error", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	t := func(k string) string { return invitePageTexts[k].Pick(v.Locale) }
	until := v.ExpiresAt.UTC().Format("2 January 2006, 15:04 UTC")
	if v.Locale.Language() == "ru" {
		until = v.ExpiresAt.UTC().Format("02.01.2006 15:04 UTC")
	}
	w.WriteHeader(status)
	if err := invitePage.Execute(w, map[string]string{"Lang": string(v.Locale.Language()), "Title": t("title"),
		"Body": t("body"), "Email": v.Email, "Expires": t("expires"), "Until": until, "SignIn": t("signin"), "Gone": t("gone")}); err != nil {
		s.logger.WarnContext(r.Context(), "identity: invite page write", "error", err)
	}
}
