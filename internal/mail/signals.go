package mail

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Mail signals (roadmap X6, port.Signal): the deterministic readers other modules ask for the
// caller's own mails of one purpose. What such a mail looks like is the household's pack's
// (pack.Provide[port.Signals]: packs/de/mail for Germany); the readers here run those patterns in
// the mailbox owner's own scope (lh_user_id(), §9.11) and hand over only what the purpose needs.
// A household whose pack contributes none reads none (the country-neutral default).

// signalSource answers the signals of one purpose for the caller's household.
type signalSource func(ctx context.Context, s scope.Scope, p port.SignalPurpose) []port.Signal

// packSignals reads the signals of the household's pack (nil resolver: none).
func packSignals(packs pack.Resolver) signalSource {
	return func(ctx context.Context, s scope.Scope, p port.SignalPurpose) []port.Signal {
		set, ok := pack.Get[port.Signals](ctx, packs, s)
		if !ok {
			return nil
		}
		return signalsOf(set.MailSignals(), p)
	}
}

// fixedSignals answers the given signals for every household (tests).
func fixedSignals(ss ...port.Signal) signalSource {
	return func(_ context.Context, _ scope.Scope, p port.SignalPurpose) []port.Signal { return signalsOf(ss, p) }
}

// CheckPackSignals runs port.CheckSignals over the mail signals each enabled pack contributes
// (pack.Provide[port.Signals]), so a pack with a broken signal stops the start naming the pack and
// the signal, as a refused catalogue entry does: above all a tax-notice signal without a verified
// sender, which would let any DMARC-passing domain open a to-do with made-up deadlines. The
// composition root calls it right after the packs are enabled (roadmap X6, final review of wave 6).
func CheckPackSignals(set *pack.Set) error {
	var errs []error
	for _, p := range set.Packs() {
		if ss, ok := pack.Contribution[port.Signals](p); ok {
			errs = append(errs, checkPackSignals(p.ID(), ss))
		}
	}
	return errors.Join(errs...)
}

// checkPackSignals checks the signals pack id contributes.
func checkPackSignals(id string, ss port.Signals) error {
	if err := port.CheckSignals(ss.MailSignals()); err != nil {
		return fmt.Errorf("pack %s: mail signals: %w", id, err)
	}
	return nil
}

// signalsOf are the signals of purpose p that pass port.CheckSignals on their own. The start
// checks the enabled packs' signals (CheckPackSignals); the readers still refuse a bad one here,
// for a resolver the start did not check (a host that skips the check, a test's), so a tax-notice
// signal without a verified sender never reads a mail.
func signalsOf(ss []port.Signal, p port.SignalPurpose) []port.Signal {
	var out []port.Signal
	for _, s := range ss {
		if s.Purpose == p && port.CheckSignals([]port.Signal{s}) == nil {
			out = append(out, s)
		}
	}
	return out
}

// signalArgs are a purpose's signals as the arrays the readers' queries unnest: sender, verified
// sender, subject and body patterns, "" for none.
type signalArgs struct {
	sender, subject, body []string
	verified              []bool
}

func argsOf(ss []port.Signal) signalArgs {
	var a signalArgs
	for _, s := range ss {
		a.sender = append(a.sender, s.Sender)
		a.verified = append(a.verified, s.VerifiedSender)
		a.subject = append(a.subject, s.Subject)
		a.body = append(a.body, s.Body)
	}
	return a
}

// signalMatch is the condition over emails e that one of the signals in $2..$5 matches: its sender
// (when set; verified by DMARC when it says so) and its subject or the head of the body.
const signalMatch = `EXISTS (SELECT 1 FROM unnest($2::text[], $3::bool[], $4::text[], $5::text[]) AS sig(sender, verified, subj, body)
	WHERE (sig.sender = '' OR lower(e.from_addr) ~ sig.sender) AND (NOT sig.verified OR e.sender_verified)
	  AND ((sig.subj <> '' AND e.subject ~* sig.subj) OR (sig.body <> '' AND left(e.body_text, 2000) ~* sig.body)))`

// ELSTER notice mails for the tax module (ARCHITECTURE.md §9.64): the caller's own emails in which
// the tax office says a notice lies in its postbox (port.SignalTaxNotice). Nothing leaves but the
// id, the date and the subject, to the owner's own run.

// ElsterReader implements port.ElsterNotices over the caller's own emails.
type ElsterReader struct {
	db      DB
	signals signalSource
}

var _ port.ElsterNotices = ElsterReader{}

// ElsterMail returns the reader (wired into tax in server).
func (m *Module) ElsterMail() port.ElsterNotices {
	return ElsterReader{db: m.deps.DB, signals: packSignals(m.deps.Packs)}
}

// maxElsterScan bounds the emails one scan reads.
const maxElsterScan = 50

// ElsterNotices implements port.ElsterNotices. From is forgeable: a tax-notice signal names its
// sender and requires it verified (DMARC pass, emails.sender_verified; port.CheckSignals), so a
// spoofed notice opens no to-do with made-up deadlines.
func (r ElsterReader) ElsterNotices(ctx context.Context, s scope.Scope, since time.Time) ([]port.ElsterNoticeItem, error) {
	ss := r.signals(ctx, s, port.SignalTaxNotice)
	if len(ss) == 0 {
		return nil, nil
	}
	a := argsOf(ss)
	var out []port.ElsterNoticeItem
	err := r.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT e.id, e.internal_at, e.subject
			FROM emails e
			WHERE e.owner_id = lh_user_id() AND e.internal_at >= $1 AND e.sender_verified
			  AND `+signalMatch+`
			ORDER BY e.internal_at DESC, e.id LIMIT $6`, since, a.sender, a.verified, a.subject, a.body, maxElsterScan)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var it port.ElsterNoticeItem
			if err := rows.Scan(&it.EmailID, &it.ReceivedAt, &it.Subject); err != nil {
				return err
			}
			out = append(out, it)
		}
		return rows.Err()
	})
	return out, err
}

// Dunning mails for «Mahnungen» (ARCHITECTURE.md §9.42): the caller's own emails a dunning signal
// matches (port.SignalDunning). Newsletters, offers and discounts never count, nor does the
// owner's own sent mail (a Widerspruch they wrote). Only the mailbox owner's run reads them.

// DunningReader implements port.DunningMail over the caller's own emails.
type DunningReader struct {
	db      DB
	signals signalSource
}

var _ port.DunningMail = DunningReader{}

// DunningMail returns the reader (wired into dunning in server).
func (m *Module) DunningMail() port.DunningMail {
	return DunningReader{db: m.deps.DB, signals: packSignals(m.deps.Packs)}
}

// maxDunningScan bounds the emails one scan reads; maxDunningBody the body handed over.
const (
	maxDunningScan = 500
	maxDunningBody = 12000
)

// DunningMails implements port.DunningMail.
func (r DunningReader) DunningMails(ctx context.Context, s scope.Scope, since time.Time) ([]port.DunningMailItem, error) {
	ss := r.signals(ctx, s, port.SignalDunning)
	if len(ss) == 0 {
		return nil, nil
	}
	a := argsOf(ss)
	var out []port.DunningMailItem
	err := r.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT e.id, e.internal_at, e.subject, e.from_name, e.from_addr, left(e.body_text, $6),
				(SELECT COALESCE(array_agg(a.document_id ORDER BY a.part_index), '{}') FROM email_attachments a
				  WHERE a.email_id = e.id AND a.document_id IS NOT NULL)
			FROM emails e
			WHERE e.owner_id = lh_user_id() AND e.internal_at >= $1
			  AND (e.kind IS NULL OR e.kind NOT IN ('newsletter', 'offer', 'discount', 'payslip_notice', 'shipping'))
			  AND `+signalMatch+`
			  AND NOT EXISTS (SELECT 1 FROM google_accounts g WHERE g.id = e.account_id AND lower(g.email) = lower(e.from_addr))
			ORDER BY e.internal_at DESC, e.id LIMIT $7`, since, a.sender, a.verified, a.subject, a.body, maxDunningBody, maxDunningScan)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var it port.DunningMailItem
			var fromAddr string
			var docs []uuid.UUID
			if err := rows.Scan(&it.EmailID, &it.ReceivedAt, &it.Subject, &it.FromName, &fromAddr, &it.Text, &docs); err != nil {
				return err
			}
			if it.FromName == "" {
				it.FromName = senderDomain(fromAddr)
			}
			it.DocumentIDs = docs
			out = append(out, it)
		}
		return rows.Err()
	})
	return out, err
}
