package mail

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Application mails for the tax trips register (Bewerbungskosten, roadmap T08; ARCHITECTURE.md
// §9.38). A deterministic scan of the caller's own mailbox, like ReturnSignals: subject and sender
// decide, only the id, day, kind and sender domain leave the module. Job alerts and newsletters
// («Neue Jobs für dich», «Job alert») are not applications and never match.

// ApplicationReader implements port.ApplicationMail over the caller's own emails.
type ApplicationReader struct{ db DB }

var _ port.ApplicationMail = ApplicationReader{}

// ApplicationMail returns the reader (wired into tax in server).
func (m *Module) ApplicationMail() port.ApplicationMail { return ApplicationReader{db: m.deps.DB} }

// maxApplicationScan bounds the emails one scan reads.
const maxApplicationScan = 3000

// The application patterns are the pack's (mail.patterns, rules.go): applications.sql_words
// preselects in SQL (a Postgres regular expression) and ReadApplicationSignal decides with sent (a
// sent or received application), interview (an invitation), noise (alerts, newsletters, recruiting
// for the reader's own team; rejections are still applications, which the sent mail counts) and
// reply («Re:», «AW:», «WG:», «Fwd:»: a reply or forward in a thread repeats an application the
// thread's first mail counted, or is the reader's own answer). A tenancy application («Ihre
// Bewerbung für Wohnung Nr. …», a letting portal's «Danke für Ihre Bewerbung») is not a job
// application: housing words in the subject (housing), or a letting portal or landlord as the
// sender (housing_domain, matched on the sender's domain).

// isHousingApplication reports a tenancy application by its subject or the sender's domain.
func isHousingApplication(subject, domain string) bool {
	l := lex()
	return l.pattern(patAppHousing).MatchString(subject) || (domain != "" && l.pattern(patHousingDomain).MatchString(domain))
}

// ReadApplicationSignal classifies one mail by its subject (a rejection is not counted: the
// application was confirmed by an earlier mail).
func ReadApplicationSignal(subject string) (string, bool) {
	l := lex()
	switch {
	case l.pattern(patAppReply).MatchString(subject), l.pattern(patAppNoise).MatchString(subject),
		l.pattern(patAppHousing).MatchString(subject):
		return "", false
	case l.pattern(patAppInterview).MatchString(subject):
		return port.ApplicationInterview, true
	case l.pattern(patAppSent).MatchString(subject):
		return port.ApplicationSent, true
	}
	return "", false
}

// ApplicationSignals implements port.ApplicationMail.
func (r ApplicationReader) ApplicationSignals(ctx context.Context, s scope.Scope, from, to time.Time) ([]port.ApplicationSignal, error) {
	words := lex().sql[patApplicationWords]
	if words == "" {
		return nil, nil // no pack words: nothing to preselect
	}
	var out []port.ApplicationSignal
	err := r.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT e.id, e.subject, e.from_addr, e.internal_at FROM emails e
			WHERE e.owner_id = lh_user_id() AND e.internal_at >= $1 AND e.internal_at < $2
			  AND (e.kind IS NULL OR e.kind NOT IN ('newsletter', 'offer', 'discount', 'payslip_notice'))
			  AND e.subject ~* $3
			ORDER BY e.internal_at, e.id LIMIT $4`, from, to, words, maxApplicationScan)
		if err != nil {
			return err
		}
		defer rows.Close()
		// One portal's identical subject twice within a month is one application (a portal resends
		// its confirmation, «Ihre Bewerbung wird berücksichtigt!»).
		seen := map[string]time.Time{}
		for rows.Next() {
			var id uuid.UUID
			var subject, fromAddr string
			var at time.Time
			if err := rows.Scan(&id, &subject, &fromAddr, &at); err != nil {
				return err
			}
			kind, ok := ReadApplicationSignal(subject)
			dom := senderDomain(fromAddr)
			if !ok || isHousingApplication(subject, dom) {
				continue
			}
			key := kind + "|" + dom + "|" + strings.ToLower(strings.Join(strings.Fields(subject), " "))
			if prev, dup := seen[key]; dup && at.Sub(prev) < 31*24*time.Hour {
				continue
			}
			seen[key] = at
			out = append(out, port.ApplicationSignal{EmailID: id, ReceivedAt: at, Kind: kind, Domain: dom})
		}
		return rows.Err()
	})
	return out, err
}
