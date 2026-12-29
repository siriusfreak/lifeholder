package dunning

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// CheckResult counts what one run did.
type CheckResult struct {
	Found   int
	Updated int
	Removed int
	Linked  int
	Paid    int
	Stale   int
	Opened  int
}

// mailLookback bounds the emails read: an older Mahnung that was never handled is time-barred
// soon or already in the documents.
const mailLookback = 3 * 365

// bookingYears bounds the bookings a payment is looked for in.
const bookingYears = 5

type parsed struct {
	key   string
	src   string
	text  SourceText
	facts Facts
}

// read classifies the caller's own documents and emails by the household's law; ok reports per
// source whether it could be read (a failing source never removes its letters). Without a law
// nothing is read, and no source counts as read: the letters found under a law stay.
func (s *Service) read(ctx context.Context, sc scope.Scope, law dunninglaw.Law, today time.Time) (found []parsed, docsOK, mailOK bool) {
	if _, neutral := law.(neutralLaw); neutral {
		return nil, false, false
	}
	people, err := s.memberNames(ctx, sc)
	if err != nil {
		s.logger.WarnContext(ctx, "dunning: member names unavailable", "err", err)
	}
	docIDs := map[uuid.UUID]bool{}
	if s.docs != nil {
		ds, err := s.docs.DunningDocuments(ctx, sc)
		if err != nil {
			s.logger.WarnContext(ctx, "dunning: documents unavailable", "err", err)
		} else {
			docsOK = true
			for _, d := range ds {
				if _, _, ok := law.Classify(d.Subject, d.Text); !ok {
					continue
				}
				docIDs[d.ID] = true
				found = append(found, parsed{key: "document:" + d.ID.String(), src: SourceDocument, text: d,
					facts: law.Parse(ReadInput{Subject: d.Subject, Text: d.Text, Issuer: d.Issuer, Date: d.Date, Received: d.Received,
						Total: d.Total, Deadline: d.Deadline, People: people})})
			}
		}
	}
	if s.mail != nil {
		ms, err := s.mail.DunningMails(ctx, sc, today.AddDate(0, 0, -mailLookback))
		if err != nil {
			s.logger.WarnContext(ctx, "dunning: mail unavailable", "err", err)
		} else {
			mailOK = true
			for _, m := range ms {
				if slices.ContainsFunc(m.DocumentIDs, func(id uuid.UUID) bool { return docIDs[id] }) {
					continue // the attachment is the letter; it was read as a document
				}
				if _, _, ok := law.Classify(m.Subject, m.Text); !ok {
					continue
				}
				found = append(found, parsed{key: "mail:" + m.ID.String(), src: SourceMail, text: m,
					facts: law.Parse(ReadInput{Subject: m.Subject, Text: m.Text, Issuer: m.Issuer, Date: m.Date, Received: m.Received,
						People: people})})
			}
		}
	}
	return found, docsOK, mailOK
}

// memberNames are the household members' display names: a creditor read as "… und <member>" is
// cut back to the creditor (see dropPeople).
func (s *Service) memberNames(ctx context.Context, sc scope.Scope) ([]string, error) {
	var out []string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT display_name FROM users WHERE display_name <> ''`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	return out, err
}

// applyFacts writes what the run read onto l.
func applyFacts(l *Letter, p parsed) {
	f := p.facts
	id := p.text.ID
	l.Source, l.SourceID, l.SourceKey = p.src, &id, p.key
	l.Stage, l.Level, l.Title, l.Creditor, l.Collector, l.Reference = f.Stage, f.Level, clip(f.Title), clip(f.Creditor),
		clip(f.Collector), f.Reference
	if len(l.Reference) > 80 {
		l.Reference = l.Reference[:80]
	}
	l.InvoiceRefs, l.CustomerRefs, l.IBAN = nonNil(f.InvoiceRefs), nonNil(f.CustomerRefs), f.IBAN
	if l.IBAN != "" && !ibanRe.MatchString(l.IBAN) {
		l.IBAN = ""
	}
	l.LetterDate, l.ReceivedOn = civilPtr(f.LetterDate), civilPtr(p.text.Received)
	l.ClaimDate, l.DueDate, l.PayBy = civilPtr(f.ClaimDate), civilPtr(f.DueDate), civilPtr(f.PayBy)
	l.Principal, l.Interest, l.InterestRate, l.DunningFees, l.CollectionFees, l.OtherFees, l.Total = f.Principal, f.Interest,
		f.InterestRate, f.DunningFees, f.CollectionFees, f.OtherFees, f.Total
	if l.InterestRate != nil && !l.InterestRate.LessThan(decimal.NewFromInt(100)) {
		l.InterestRate = nil
	}
	l.FlatFee40, l.PublicLaw = f.FlatFee40, f.PublicLaw
	if l.Currency == "" {
		l.Currency = "EUR"
	}
}

// fingerprint is the state a run may change (facts, status, snapshot, links).
func fingerprint(l Letter) string {
	ds := func(p *decimal.Decimal) string {
		if p == nil {
			return "-"
		}
		return p.String()
	}
	ts := func(p *time.Time) string {
		if p == nil {
			return "-"
		}
		return p.Format(time.DateOnly)
	}
	var links []string
	for _, x := range l.Links {
		links = append(links, fmt.Sprintf("%s/%s/%s/%t", x.Role, x.ToKind, x.ToID, x.Manual))
	}
	slices.Sort(links)
	return strings.Join([]string{l.Stage, fmt.Sprint(l.Level), l.Title, l.Creditor, l.Collector, l.Reference,
		strings.Join(l.InvoiceRefs, ","), strings.Join(l.CustomerRefs, ","), l.IBAN, ts(l.LetterDate), ts(l.ReceivedOn),
		ts(l.ClaimDate), ts(l.DueDate), ts(l.PayBy), ds(l.Principal), ds(l.Interest), ds(l.InterestRate), ds(l.DunningFees),
		ds(l.CollectionFees), ds(l.OtherFees), ds(l.Total), fmt.Sprint(l.FlatFee40, l.PublicLaw), l.Status, ts(l.StatusOn),
		fmt.Sprint(l.StatusAuto, l.KeepOpen), l.StaleReason, l.Snap.PaymentBasis, fmt.Sprint(l.Snap.PaymentCount), ts(l.Snap.PaymentOn), ds(l.Snap.PaymentAmount), l.Snap.PaymentName, l.Snap.PaymentAccount,
		l.Snap.InvoiceTitle, ts(l.Snap.InvoiceDate), ds(l.Snap.InvoiceTotal), l.Snap.ContractName, strings.Join(links, ";")}, "|")
}

// Check is one member's run in their scope: read the caller's own documents and mail, record or
// refresh the letters, link the invoice, contract and payment, and sync the to-dos.
func (s *Service) Check(ctx context.Context, sc scope.Scope) (CheckResult, error) {
	var res CheckResult
	today := s.today()
	rules := s.rules(ctx, sc)
	law, _ := s.law(ctx, sc)
	found, docsOK, mailOK := s.read(ctx, sc, law, today)

	var invs []Invoice
	if s.invoices != nil {
		var err error
		if invs, err = s.invoices.Invoices(ctx, sc); err != nil {
			return res, err
		}
	}
	var contracts []Contract
	if s.contracts != nil {
		var err error
		if contracts, err = s.contracts.Contracts(ctx, sc); err != nil {
			return res, err
		}
	}
	var bookings []finport.Booking
	if s.bookings != nil {
		var err error
		if bookings, err = s.bookings.Bookings(ctx, sc, finport.BookingFilter{Since: today.AddDate(-bookingYears, 0, 0)}); err != nil {
			return res, err
		}
	}
	texts := map[string]string{}
	for _, p := range found {
		texts[p.key] = p.text.Subject + "\n" + p.text.Text
	}

	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		paidLinks, err := invoicePayments(ctx, tx, invs)
		if err != nil {
			return err
		}
		ls, err := listLetters(ctx, tx, true)
		if err != nil {
			return err
		}
		byKey := map[string]int{}
		for i, l := range ls {
			if l.SourceKey != "" {
				byKey[l.SourceKey] = i
			}
		}
		// 1. New letters and letters read again.
		seen := map[string]bool{}
		for _, p := range found {
			seen[p.key] = true
			if i, ok := byKey[p.key]; ok {
				l := &ls[i]
				if l.FactsManual || l.Status == StatusDismissed {
					continue
				}
				before := fingerprint(*l)
				applyFacts(l, p)
				if fingerprint(*l) != before {
					if err := saveLetter(ctx, tx, *l); err != nil {
						return err
					}
					res.Updated++
				}
				continue
			}
			l := Letter{Status: StatusOpen, Currency: "EUR"}
			applyFacts(&l, p)
			id, created, err := insertLetter(ctx, tx, sc, l)
			if err != nil {
				return err
			}
			if created {
				l.ID, l.OwnerID, l.CreatedAt = id, sc.UserID, time.Now()
				ls = append(ls, l)
				if err := s.publish(ctx, tx, sc, id, "ingest"); err != nil {
					return err
				}
				res.Found++
			}
		}
		// 2. Letters whose document or email is gone (deleted, purged with the mailbox), while the
		// owner did nothing with them.
		var keep []Letter
		for _, l := range ls {
			gone := !seen[l.SourceKey] && l.Status == StatusOpen && !l.FactsManual &&
				((l.Source == SourceDocument && docsOK) || (l.Source == SourceMail && mailOK))
			if gone && l.ID != uuid.Nil {
				if err := deleteLetter(ctx, tx, l.ID); err != nil {
					return err
				}
				if l.TaskKey != "" {
					s.closeKeys(ctx, sc, []string{l.TaskKey})
				}
				res.Removed++
				continue
			}
			keep = append(keep, l)
		}
		// 3. Links and payments.
		sure := map[uuid.UUID]bool{}
		before := map[uuid.UUID]string{}
		for i := range keep {
			l := &keep[i]
			if l.Status == StatusDismissed {
				continue
			}
			before[l.ID] = fingerprint(*l)
			ok, err := s.link(ctx, tx, sc, l, invs, contracts, bookings, paidLinks, texts[l.SourceKey], today, &res)
			if err != nil {
				return err
			}
			sure[l.ID] = ok
		}
		// 4. The run's own statuses: paid, archived (stale), open again.
		settle(law, rules, keep, sure, today, &res)
		for i := range keep {
			l := &keep[i]
			if l.Status == StatusDismissed {
				continue
			}
			if fingerprint(*l) != before[l.ID] {
				if err := saveLetter(ctx, tx, *l); err != nil {
					return err
				}
				if err := s.publish(ctx, tx, sc, l.ID, "ingest"); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	return res, s.SyncTasks(ctx, sc)
}

// choosePayment picks the claim's payment among the caller's bookings (pure): the surest candidate,
// else (none, or only a name match) a finished instalment plan. sure: the receipt matching's, found by
// a reference or the IBAN, the debit after a payment reminder, a finished instalment plan, or of the
// claim with the letter's fees — a booking found by the name and the principal alone may be another
// bill of the same creditor.
func choosePayment(l Letter, inv *Invoice, bs []finport.Booking, invoicePaid map[uuid.UUID]bool, today time.Time) (*Payment, bool) {
	p := pickPayment(paymentCandidates(l, inv, bs, invoicePaid, today))
	if p == nil || p.Score <= 2 {
		if ins := instalments(l, inv, bs, today); ins != nil {
			p = ins
		}
	}
	if p == nil {
		return nil, false
	}
	return p, p.Score >= 3 || !baseAmount(l, inv, p.Amount)
}

// link (re)computes the letter's automatic invoice, contract and payment links (a manual payment
// link stays); sure reports whether the payment found settles the claim by itself (settle decides
// the status).
func (s *Service) link(ctx context.Context, tx pgx.Tx, sc scope.Scope, l *Letter, invs []Invoice, cs []Contract,
	bs []finport.Booking, paidLinks map[uuid.UUID][]uuid.UUID, text string, today time.Time, res *CheckResult) (bool, error) {
	setRole := func(role string, to *Link) error {
		old, had := l.link(role)
		if had && old.Manual {
			return nil
		}
		if to == nil && !had || to != nil && had && old.ToID == to.ToID && old.ToKind == to.ToKind {
			return nil
		}
		if err := setLink(ctx, tx, sc, l.ID, role, to); err != nil {
			return err
		}
		l.Links = slices.DeleteFunc(l.Links, func(x Link) bool { return x.Role == role })
		if to != nil {
			l.Links = append(l.Links, *to)
			res.Linked++
		}
		return nil
	}

	inv := matchInvoice(*l, invs)
	if inv != nil {
		if err := setRole(RoleInvoice, &Link{ToKind: inv.Kind, ToID: inv.ID, Role: RoleInvoice}); err != nil {
			return false, err
		}
		t := inv.Total
		l.Snap.InvoiceTitle, l.Snap.InvoiceDate, l.Snap.InvoiceTotal = inv.Title, civilPtr(inv.Date), &t
	} else {
		if err := setRole(RoleInvoice, nil); err != nil {
			return false, err
		}
		l.Snap.InvoiceTitle, l.Snap.InvoiceDate, l.Snap.InvoiceTotal = "", nil, nil
	}

	if c := matchContract(*l, cs, text); c != nil {
		if err := setRole(RoleContract, &Link{ToKind: "subscription", ToID: c.ID, Role: RoleContract}); err != nil {
			return false, err
		}
		l.Snap.ContractName = nonEmpty(c.Name, c.Merchant)
	} else {
		if err := setRole(RoleContract, nil); err != nil {
			return false, err
		}
		l.Snap.ContractName = ""
	}

	invoicePaid := map[uuid.UUID]bool{}
	if inv != nil {
		for _, t := range paidLinks[inv.ID] {
			invoicePaid[t] = true
		}
	}
	// sure: the payment is the owner's pick or settles the claim by itself (choosePayment).
	sure := false
	if old, ok := l.link(RolePayment); ok && old.Manual {
		sure = true
		for _, b := range bs {
			if b.ID == old.ToID {
				setPaymentSnap(l, Payment{TxID: b.ID, Date: civil(b.BookingDate), Amount: b.Amount.Abs(), Name: b.Name,
					Account: b.AccountName, Basis: BasisManual})
			}
		}
	} else {
		p, ok := choosePayment(*l, inv, bs, invoicePaid, today)
		sure = ok
		if p != nil {
			if err := setRole(RolePayment, &Link{ToKind: "transaction", ToID: p.TxID, Role: RolePayment}); err != nil {
				return false, err
			}
			setPaymentSnap(l, *p)
		} else {
			if err := setRole(RolePayment, nil); err != nil {
				return false, err
			}
			setPaymentSnap(l, Payment{})
		}
	}
	return sure, nil
}
