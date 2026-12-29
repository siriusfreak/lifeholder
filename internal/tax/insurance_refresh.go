package tax

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	insport "github.com/siriusfreak/lifeholder/internal/taxinsurance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The insurance register refresh (spec §5.3): for one owner and year, policies are upserted from
// the owner's insurance subscriptions, insurer bookings, insurer mail and insurance documents; the
// bookings that count are recorded (Σ portion ≤ 1 per record across every visible policy) and the
// year amounts are recomputed (manual > certificate > bookings > estimate). Runs in the owner's
// scope; writes the owner's rows (a spouse's household policy only gets the caller's evidence).

// loadInsuranceViews reads the visible policies with their year row and bookings of year.
func (s *Service) loadInsuranceViews(ctx context.Context, tx pgx.Tx, year int) ([]InsuranceView, error) {
	if s.insurance == nil {
		return nil, nil // taxinsurance not wired: no policies
	}
	ins, err := s.insurance.List(ctx, tx, false)
	if err != nil || len(ins) == 0 {
		return nil, err
	}
	years, err := s.insurance.ListYears(ctx, tx, year, nil)
	if err != nil {
		return nil, err
	}
	books, err := s.insurance.ListBookings(ctx, tx, year, nil)
	if err != nil {
		return nil, err
	}
	out := make([]InsuranceView, len(ins))
	index := map[uuid.UUID]int{}
	for i, in := range ins {
		out[i] = InsuranceView{Insurance: in}
		index[in.ID] = i
	}
	for i := range years {
		if j, ok := index[years[i].InsuranceID]; ok {
			out[j].Year = &years[i]
		}
	}
	for _, b := range books {
		if j, ok := index[b.InsuranceID]; ok {
			out[j].Bookings = append(out[j].Bookings, b)
		}
	}
	return out, nil
}

// insuranceWindow is what a year's refresh reads: payments a few days around New Year (§11 Abs. 2
// S. 2) and, for documents, the statements issued the following spring.
func insuranceWindow(year int) (from, to, docTo time.Time) {
	return time.Date(year-1, time.December, 20, 0, 0, 0, 0, time.UTC),
		time.Date(year+1, time.January, 10, 0, 0, 0, 0, time.UTC),
		time.Date(year+1, time.June, 30, 0, 0, 0, 0, time.UTC)
}

// economicYear assigns a payment to its year: a recurring premium paid 22–31 December belongs to
// the year it is due for (the next one, §11 Abs. 2 S. 2 with the 10-day rule); everything else to
// its calendar year.
func economicYear(day time.Time, recurring bool) int {
	if recurring && day.Month() == time.December && day.Day() >= 22 {
		return day.Year() + 1
	}
	return day.Year()
}

// insuranceOutflow reports a booking the register reads: a finance category insurance.*, a
// Vorsorge tax tag, or an insurer by name or purpose (minus the negative patterns).
func insuranceOutflow(o Outflow) bool {
	if o.IsTransfer || isMedicalReimbursement(o) { // a PKV/Beihilfe Leistungsabrechnung is §33, not a BRE (medical.go)
		return false
	}
	if isInsuranceCategory(o.CategoryKey) || o.TaxTag == "vorsorge" {
		return !isInsurerNegative(o.MerchantName, o.Name)
	}
	return isInsurer(o.MerchantName, o.Name) || isInsurer(o.Purpose) && !isInsurerNegative(o.MerchantName, o.Name)
}

// isInsurerNegative reports a text that is never insurance (TK Maxx, Rundfunkbeitrag, ADAC e.V.).
func isInsurerNegative(texts ...string) bool {
	for _, t := range texts {
		n := normMerchant(t)
		for _, neg := range insurerNegatives {
			if neg.MatchString(n) {
				return true
			}
		}
	}
	return false
}

func ibanHash(iban string) string {
	iban = strings.ToUpper(strings.ReplaceAll(iban, " ", ""))
	if iban == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("tax.insurance:" + iban))
	return hex.EncodeToString(sum[:])
}

// insurerNorm is the stored insurer key (tax_insurances.insurer_norm alphabet).
func insurerNorm(s string) string {
	n := normMerchant(s)
	if len(n) > 80 {
		n = strings.Trim(n[:80], ".-")
	}
	return n
}

// InsuranceRefreshStats says what a refresh changed.
type InsuranceRefreshStats struct {
	Created, Updated, Bookings, Rekeyed int
}

// insuranceInput is what a refresh read from the providers.
type insuranceInput struct {
	subs      []InsuranceSubscription
	contracts map[uuid.UUID]InsuranceContract // own contracts by subscription id
	outflows  map[uuid.UUID]Outflow
	order     []uuid.UUID // outflow ids by date
	mail      []MailPurchase
	mailByID  map[uuid.UUID]MailPurchase
	docs      []DocumentPurchase
	links     []paymentLink
	docRes    map[uuid.UUID]insuranceDocResult
}

func (s *Service) loadInsuranceInput(ctx context.Context, sc scope.Scope, year int) (insuranceInput, error) {
	in := insuranceInput{outflows: map[uuid.UUID]Outflow{}, mailByID: map[uuid.UUID]MailPurchase{},
		docRes: map[uuid.UUID]insuranceDocResult{}}
	from, to, docTo := insuranceWindow(year)
	src := s.sources
	if src.InsuranceSubs != nil {
		subs, err := src.InsuranceSubs.InsuranceSubscriptions(ctx, sc, year)
		if err != nil {
			return in, fmt.Errorf("tax: insurance subscriptions: %w", err)
		}
		for _, x := range subs {
			if x.OwnerID == sc.UserID {
				in.subs = append(in.subs, x)
			}
		}
	}
	if src.InsuranceContracts != nil {
		cs, err := src.InsuranceContracts.InsuranceContracts(ctx, sc)
		if err != nil {
			return in, fmt.Errorf("tax: insurance contracts: %w", err)
		}
		in.contracts = map[uuid.UUID]InsuranceContract{}
		for _, c := range cs {
			if c.OwnerID == sc.UserID {
				in.contracts[c.ID] = c
			}
		}
	}
	addOutflows := func(os []Outflow) {
		for _, o := range os {
			if _, ok := in.outflows[o.ID]; !ok {
				in.outflows[o.ID] = o
				in.order = append(in.order, o.ID)
			}
		}
	}
	if src.Outflows != nil {
		os, err := src.Outflows.Outflows(ctx, sc, OutflowFilter{From: from, To: to, OwnOnly: true, WithInflows: true})
		if err != nil {
			return in, fmt.Errorf("tax: outflows: %w", err)
		}
		addOutflows(os)
		var missing []uuid.UUID
		for _, x := range in.subs {
			for _, id := range x.TransactionIDs {
				if _, ok := in.outflows[id]; !ok {
					missing = append(missing, id)
				}
			}
		}
		if len(missing) > 0 {
			more, err := src.Outflows.Outflows(ctx, sc, OutflowFilter{IDs: missing, WithInflows: true})
			if err != nil {
				return in, fmt.Errorf("tax: subscription bookings: %w", err)
			}
			addOutflows(more)
		}
	}
	slices.SortStableFunc(in.order, func(a, b uuid.UUID) int {
		return in.outflows[a].BookingDate.Compare(in.outflows[b].BookingDate)
	})
	if src.MailPurchases != nil {
		ms, err := src.MailPurchases.MailPurchases(ctx, sc, MailPurchaseFilter{From: from, To: to})
		if err != nil {
			return in, fmt.Errorf("tax: insurer mail: %w", err)
		}
		var subMail []uuid.UUID
		for _, x := range in.subs {
			subMail = append(subMail, x.ExtractionIDs...)
		}
		for _, m := range ms {
			if isInsurer(m.Merchant) || slices.Contains(subMail, m.ID) {
				in.mail = append(in.mail, m)
				in.mailByID[m.ID] = m
			}
		}
		var missing []uuid.UUID
		for _, id := range subMail {
			if _, ok := in.mailByID[id]; !ok {
				missing = append(missing, id)
			}
		}
		if len(missing) > 0 {
			more, err := src.MailPurchases.MailPurchases(ctx, sc, MailPurchaseFilter{IDs: missing})
			if err != nil {
				return in, fmt.Errorf("tax: subscription mail: %w", err)
			}
			for _, m := range more {
				in.mail = append(in.mail, m)
				in.mailByID[m.ID] = m
			}
		}
	}
	if src.DocPurchases != nil {
		ds, err := src.DocPurchases.DocumentPurchases(ctx, sc, time.Date(year-1, time.December, 1, 0, 0, 0, 0, time.UTC), docTo, nil)
		if err != nil {
			return in, fmt.Errorf("tax: insurance documents: %w", err)
		}
		for _, d := range ds {
			if insuranceDocument(d) {
				in.docs = append(in.docs, d)
			}
		}
	}
	if len(in.mail) > 0 {
		ids := make([]uuid.UUID, len(in.mail))
		for i, m := range in.mail {
			ids[i] = m.ID
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			var err error
			in.links, err = paymentLinks(ctx, tx, ids, nil)
			return err
		}); err != nil {
			return in, err
		}
	}
	return in, nil
}

// insuranceDocument reports a document the insurance pass reads.
func insuranceDocument(d DocumentPurchase) bool {
	switch strings.ToLower(d.DocType) {
	case "insurance", "contract", "insurance_policy", "insurance_certificate":
		return true
	}
	return strings.EqualFold(d.TaxCategory, "vorsorge") || strings.EqualFold(d.TaxCategory, "Vorsorgeaufwand") ||
		isInsurer(d.IssuerName)
}

// wantBooking is a booking row the refresh wants for the year.
type wantBooking struct {
	InsuranceBooking
	date time.Time
}

// insState is one policy during the refresh.
type insState struct {
	ins      Insurance
	own      bool
	sub      *InsuranceSubscription
	bookings []wantBooking
	cert     *insuranceDocResult
	certDoc  uuid.UUID
	// Private records left uncounted on a household policy (R039 private_sources).
	hiddenCount int
	hiddenEUR   decimal.Decimal
	hiddenDocs  int
}

// RefreshInsurances rebuilds the caller's insurance register for year.
func (s *Service) RefreshInsurances(ctx context.Context, sc scope.Scope, year int) (InsuranceRefreshStats, error) {
	if _, err := s.system(year); err != nil {
		return InsuranceRefreshStats{}, err
	}
	in, err := s.loadInsuranceInput(ctx, sc, year)
	if err != nil {
		return InsuranceRefreshStats{}, err
	}
	if err := s.insuranceDocPass(ctx, sc, &in); err != nil {
		return InsuranceRefreshStats{}, err
	}
	var st InsuranceRefreshStats
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st = InsuranceRefreshStats{}
		if err := s.insurance.LockRefresh(ctx, tx, sc.UserID); err != nil {
			return err
		}
		r := insuranceRefresh{s: s, tx: tx, sc: sc, year: year, in: in, st: &st, states: map[uuid.UUID]*insState{}}
		if err := r.run(ctx); err != nil {
			return err
		}
		n, err := s.rekeyLegacyVorsorge(ctx, tx)
		if err != nil {
			return err
		}
		st.Rekeyed = n
		// Every year's policy items take their policy's status (repairs items of policies
		// confirmed before the items followed them).
		if _, err := syncInsuranceItems(ctx, tx, nil, nil); err != nil {
			return err
		}
		return s.queueEvaluate(ctx, tx, sc, year)
	})
	return st, err
}

type insuranceRefresh struct {
	s      *Service
	tx     pgx.Tx
	sc     scope.Scope
	year   int
	in     insuranceInput
	st     *InsuranceRefreshStats
	states map[uuid.UUID]*insState
	order  []uuid.UUID
	// claimed: bookings already assigned in this run (a subscription's charges are its own).
	claimed map[uuid.UUID]uuid.UUID
	// counted: bank bookings counted on one of the caller's policies by an earlier run.
	counted map[uuid.UUID]uuid.UUID
	// dirty: policies whose facts a document filled in (written back).
	dirty []uuid.UUID
	// contracts: the policies with a contract of the contracts register, applied after the
	// documents (the policy document's own Versicherungsbeginn and number come first).
	contracts []contractOf
}

type contractOf struct {
	st *insState
	c  InsuranceContract
}

func (r *insuranceRefresh) state(in Insurance) *insState {
	if st, ok := r.states[in.ID]; ok {
		return st
	}
	st := &insState{ins: in, own: in.OwnerID == r.sc.UserID}
	r.states[in.ID] = st
	r.order = append(r.order, in.ID)
	return st
}

func (r *insuranceRefresh) run(ctx context.Context) error {
	r.claimed = map[uuid.UUID]uuid.UUID{}
	visible, err := r.s.insurance.List(ctx, r.tx, false)
	if err != nil {
		return err
	}
	for _, in := range visible {
		if in.OwnerID == r.sc.UserID {
			r.state(in)
		}
	}
	if r.counted, err = r.s.insurance.OwnCountedTransactions(ctx, r.tx); err != nil {
		return err
	}
	if err := r.fromSubscriptions(ctx); err != nil {
		return err
	}
	if err := r.fromOutflows(ctx); err != nil {
		return err
	}
	if err := r.fromMail(ctx); err != nil {
		return err
	}
	if err := r.fromDocuments(ctx); err != nil {
		return err
	}
	for _, x := range r.contracts {
		if applyContract(&x.st.ins, x.c) && !slices.Contains(r.dirty, x.st.ins.ID) {
			r.dirty = append(r.dirty, x.st.ins.ID)
		}
	}
	return r.write(ctx)
}

func (r *insuranceRefresh) create(ctx context.Context, in Insurance) (*insState, error) {
	if in.PolicyholderUserID == nil {
		in.PolicyholderUserID = &r.sc.UserID
	}
	if in.Visibility == "" {
		in.Visibility = scope.Household
	}
	in.Name = truncate(firstNonEmpty(strings.TrimSpace(in.Name), in.Insurer), 120)
	in.Insurer = truncate(strings.TrimSpace(in.Insurer), 120)
	if in.Insurer == "" {
		in.Insurer = in.Name
	}
	if in.InsurerNorm == "" {
		in.InsurerNorm = insurerNorm(in.Insurer)
	}
	if in.TypeSource == "" {
		in.TypeSource = "rule"
	}
	if in.Status == "" {
		in.Status = InsuranceDetected
	}
	id, err := r.s.insurance.Insert(ctx, r.tx, r.sc, in)
	if err != nil {
		return nil, err
	}
	in.ID, in.OwnerID, in.HouseholdID = id, r.sc.UserID, r.sc.HouseholdID
	r.st.Created++
	return r.state(in), nil
}

// book records that rec counts (or only proves) for a policy in its economic year.
func (r *insuranceRefresh) book(st *insState, kind string, id uuid.UUID, amount decimal.Decimal, day time.Time,
	recurring, evidence bool, vis scope.Visibility) {
	y := economicYear(day, recurring)
	if kind == memberTransaction {
		r.claimed[id] = st.ins.ID
	}
	if y != r.year {
		return
	}
	for _, b := range st.bookings {
		if b.SubjectKind == kind && b.SubjectID == id {
			return
		}
	}
	st.bookings = append(st.bookings, wantBooking{InsuranceBooking: InsuranceBooking{InsuranceID: st.ins.ID,
		SubjectKind: kind, SubjectID: id, Year: y, Portion: decimal.NewFromInt(1), AmountEUR: amount.Round(2),
		EvidenceOnly: evidence || !st.own, Visibility: vis}, date: day})
}

// paidNear reports a counted booking of the policy within ±10 days of day with the same amount.
func (st *insState) paidNear(day time.Time, amount decimal.Decimal) bool {
	for _, b := range st.bookings {
		if b.SubjectKind != memberTransaction || b.EvidenceOnly {
			continue
		}
		d := b.date.Sub(day)
		if d < 0 {
			d = -d
		}
		if d <= 10*24*time.Hour && b.AmountEUR.Equal(amount.Round(2)) {
			return true
		}
	}
	return false
}

func premium(o Outflow) decimal.Decimal { return o.Amount.Neg() }

// outflowVis is a booking's visibility: household only on a household account (spec §2.2).
func outflowVis(o Outflow) scope.Visibility {
	if o.Shared {
		return scope.Household
	}
	return scope.Private
}

func (r *insuranceRefresh) fromSubscriptions(ctx context.Context) error {
	for i := range r.in.subs {
		x := &r.in.subs[i]
		var st *insState
		for _, id := range r.order {
			if s := r.states[id]; s.ins.SubscriptionID != nil && *s.ins.SubscriptionID == x.ID {
				st = s
				break
			}
		}
		c, isContract := r.in.contracts[x.ID]
		if st == nil {
			insurer := firstNonEmpty(c.Insurer, x.Merchant, x.Name)
			typ, _ := detectInsuranceType(insurer, x.Name)
			var err error
			st, err = r.create(ctx, Insurance{Insurer: insurer, Name: x.Name, Type: typ, SubscriptionID: &x.ID,
				CreditorID: truncate(x.CreditorID, 40), MandateRef: truncate(x.MandateRef, 40), Origin: "subscription",
				Visibility: x.Visibility})
			if err != nil {
				return err
			}
		}
		st.sub = x
		if isContract {
			r.contracts = append(r.contracts, contractOf{st: st, c: c})
		}
		recurring := x.Cadence != "" && x.Cadence != "yearly" || len(x.TransactionIDs) >= 3
		for _, id := range x.TransactionIDs {
			o, ok := r.in.outflows[id]
			if !ok {
				continue
			}
			r.book(st, memberTransaction, o.ID, premium(o), o.BookingDate, recurring, false, outflowVis(o))
		}
		for _, id := range x.ExtractionIDs {
			m, ok := r.in.mailByID[id]
			if !ok || m.Date == nil || m.Total == nil {
				continue
			}
			r.book(st, memberExtraction, m.ID, *m.Total, *m.Date, recurring, st.paidNear(*m.Date, *m.Total), m.Visibility)
		}
	}
	return nil
}

// outflowGroup is the bookings of one insurer account (creditor + mandate, else IBAN, else name).
type outflowGroup struct {
	// alt is the insurer key of the raw counterparty name: the policy may have been created
	// before finance gave the booking its merchant name, or the other way round.
	key, creditor, mandate, iban, norm, alt, name string
	ids                                           []uuid.UUID
}

func (r *insuranceRefresh) fromOutflows(ctx context.Context) error {
	groups := map[string]*outflowGroup{}
	var keys []string
	for _, id := range r.in.order {
		o := r.in.outflows[id]
		if _, ok := r.claimed[id]; ok || !insuranceOutflow(o) {
			continue
		}
		name := firstNonEmpty(o.MerchantName, o.Name)
		g := outflowGroup{creditor: truncate(o.CreditorID, 40), mandate: truncate(o.MandateRef, 40),
			iban: ibanHash(o.CounterpartyIBAN), norm: insurerNorm(name), name: name,
			alt: insurerNorm(firstNonEmpty(o.Name, o.MerchantName))}
		switch {
		case g.creditor != "":
			g.key = "c:" + g.creditor + "|" + g.mandate
		case g.iban != "":
			g.key = "i:" + g.iban
		default:
			g.key = "n:" + g.norm
		}
		if cur, ok := groups[g.key]; ok {
			cur.ids = append(cur.ids, id)
			continue
		}
		g.ids = []uuid.UUID{id}
		groups[g.key] = &g
		keys = append(keys, g.key)
	}
	for _, k := range keys {
		g := groups[k]
		st := r.matchGroup(g)
		if st == nil {
			texts := make([]string, 0, len(g.ids))
			for _, id := range g.ids {
				texts = append(texts, r.in.outflows[id].Purpose)
			}
			typ, _ := detectInsuranceType(g.name, texts...)
			// A policy paid from a private account is private (spec §2.2): the spouse learns
			// neither the insurer nor the premiums.
			vis := scope.Household
			for _, id := range g.ids {
				if outflowVis(r.in.outflows[id]) != scope.Household {
					vis = scope.Private
				}
			}
			var err error
			st, err = r.create(ctx, Insurance{Insurer: g.name, Name: g.name, Type: typ, InsurerNorm: g.norm,
				CreditorID: g.creditor, MandateRef: g.mandate, CounterpartyIBANHash: g.iban, Origin: "transaction",
				Visibility: vis})
			if err != nil {
				return err
			}
		}
		recurring := len(g.ids) >= 3 || st.sub != nil
		for _, id := range g.ids {
			o := r.in.outflows[id]
			r.book(st, memberTransaction, o.ID, premium(o), o.BookingDate, recurring, false, outflowVis(o))
		}
	}
	return nil
}

// matchGroup finds the caller's policy of an outflow group: by creditor and mandate, by IBAN, else
// by insurer when the policy has no stronger key.
func (r *insuranceRefresh) matchGroup(g *outflowGroup) *insState {
	// A booking stays with the policy an earlier run counted it on.
	for _, id := range g.ids {
		if st, ok := r.states[r.counted[id]]; ok && st.own {
			return st
		}
	}
	for _, pass := range []func(Insurance) bool{
		func(in Insurance) bool {
			return g.creditor != "" && in.CreditorID == g.creditor && in.MandateRef == g.mandate
		},
		func(in Insurance) bool { return g.iban != "" && in.CounterpartyIBANHash == g.iban },
		func(in Insurance) bool {
			return g.creditor == "" && (in.InsurerNorm == g.norm || in.InsurerNorm == g.alt) && in.CreditorID == "" &&
				in.Status != InsuranceDismissed
		},
	} {
		for _, id := range r.order {
			st := r.states[id]
			if st.own && pass(st.ins) {
				return st
			}
		}
	}
	return nil
}

// visibleByInsurer returns the policy a mail or document of an insurer belongs to: the caller's
// own first, else a household one of the spouse (no twins across spouses, §2.2).
func (r *insuranceRefresh) visibleByInsurer(ctx context.Context, norm, typ string) (*insState, error) {
	pick := func(cands []*insState) *insState {
		for _, c := range cands {
			if typ != "" && typ != InsUnknown && c.ins.Type == typ {
				return c
			}
		}
		if len(cands) > 0 {
			return cands[0]
		}
		return nil
	}
	var own []*insState
	for _, id := range r.order {
		if st := r.states[id]; st.own && st.ins.InsurerNorm == norm && st.ins.Status != InsuranceDismissed {
			own = append(own, st)
		}
	}
	if st := pick(own); st != nil {
		return st, nil
	}
	vis, err := r.s.insurance.VisibleByInsurer(ctx, r.tx, norm)
	if err != nil {
		return nil, err
	}
	var other []*insState
	for _, in := range vis {
		if in.OwnerID != r.sc.UserID {
			other = append(other, r.state(in))
		}
	}
	return pick(other), nil
}

func (r *insuranceRefresh) fromMail(ctx context.Context) error {
	linked := map[uuid.UUID][]uuid.UUID{}
	for _, l := range r.in.links {
		if l.FromKind == memberExtraction && l.Role == rolePayment {
			linked[l.FromID] = append(linked[l.FromID], l.TxID)
		}
	}
	for _, m := range r.in.mail {
		if m.Date == nil {
			continue
		}
		done := false
		for _, st := range r.states {
			for _, b := range st.bookings {
				if b.SubjectKind == memberExtraction && b.SubjectID == m.ID {
					done = true
				}
			}
		}
		if done {
			continue
		}
		// Payment-linked: proof of a booking that counts on its policy.
		for _, txID := range linked[m.ID] {
			if insID, ok := r.claimed[txID]; ok {
				r.book(r.states[insID], memberExtraction, m.ID, decimal.Zero, *m.Date, false, true, m.Visibility)
				done = true
				break
			}
		}
		if done {
			continue
		}
		texts := make([]string, 0, len(m.Items))
		for _, it := range m.Items {
			texts = append(texts, it.Desc)
		}
		typ, _ := detectInsuranceType(m.Merchant, texts...)
		st, err := r.visibleByInsurer(ctx, insurerNorm(m.Merchant), typ)
		if err != nil {
			return err
		}
		if st == nil {
			if st, err = r.create(ctx, Insurance{Insurer: m.Merchant, Name: insuranceName(m.Merchant, typ), Type: typ,
				Origin: "mail", Visibility: m.Visibility}); err != nil {
				return err
			}
		}
		amount := decimal.Zero
		if m.Total != nil {
			amount = *m.Total
		}
		evidence := m.Total == nil || st.paidNear(*m.Date, amount)
		r.book(st, memberExtraction, m.ID, amount, *m.Date, false, evidence, m.Visibility)
	}
	return nil
}

// insuranceName is a policy's default name: the insurer. The type has its own localized label in
// every view; a raw type key ("Muster Versicherung · haftpflicht") in the name would show untranslated.
func insuranceName(insurer, _ string) string {
	return insurer
}

func (r *insuranceRefresh) fromDocuments(ctx context.Context) error {
	for _, d := range r.in.docs {
		res, hasRes := r.in.docRes[d.ID]
		insurer := firstNonEmpty(res.Insurer, d.IssuerName, d.Title)
		if insurer == "" {
			continue
		}
		typ := ""
		if hasRes && res.InsType != "" && res.InsType != InsUnknown && res.Confidence >= 0.7 && ValidInsuranceType(res.InsType) {
			typ = res.InsType
		}
		detected, _ := detectInsuranceType(insurer, d.Title)
		st, err := r.visibleByInsurer(ctx, insurerNorm(insurer), firstNonEmpty(typ, detected))
		if err != nil {
			return err
		}
		if st == nil {
			if !hasRes || typ == "" || res.DocKind == "kuendigung" {
				continue
			}
			if st, err = r.create(ctx, Insurance{Insurer: insurer, Name: insuranceName(insurer, typ), Type: typ,
				TypeSource: "document", Origin: "document", Visibility: d.Visibility}); err != nil {
				return err
			}
		}
		day := time.Date(r.year, time.June, 30, 0, 0, 0, 0, time.UTC)
		r.book(st, memberDocument, d.ID, decimal.Zero, day, false, true, d.Visibility)
		if !hasRes {
			continue
		}
		// A private document's facts and figures never reach a policy the spouse can read (the
		// spouse's, or the caller's household one): it stays proof until it is shared.
		if d.Visibility != scope.Household && (!st.own || st.ins.Visibility == scope.Household) {
			st.hiddenDocs++
			continue
		}
		r.applyDocument(st, d, res, typ)
	}
	return nil
}

// applyDocument takes a certificate's figures and the policy facts a document states.
func (r *insuranceRefresh) applyDocument(st *insState, d DocumentPurchase, res insuranceDocResult, typ string) {
	changed := false
	in := &st.ins
	if typ != "" && in.Type == InsUnknown && in.TypeSource != "user" {
		in.Type, in.TypeSource, changed = typ, "document", true
	}
	annual := parseDec(res.AnnualPremium)
	if in.KfzHaftpflichtShare == nil && annual != nil && annual.IsPositive() {
		if hp := parseDec(res.HaftpflichtPart); hp != nil && !hp.GreaterThan(*annual) {
			v := hp.Div(*annual).Round(4)
			in.KfzHaftpflichtShare, changed = &v, true
		}
	}
	if in.RechtsschutzWorkShare == nil && annual != nil && annual.IsPositive() {
		if ar := parseDec(res.ArbeitsrechtPart); ar != nil && !ar.GreaterThan(*annual) {
			v := ar.Div(*annual).Round(4)
			in.RechtsschutzWorkShare, changed = &v, true
		}
	}
	if in.ContractStart == nil && res.ContractStart != "" {
		if t, err := time.Parse(time.DateOnly, res.ContractStart); err == nil {
			in.ContractStart, changed = &t, true
		}
	}
	if in.PolicyRefTail == "" && policyTail.MatchString(res.PolicyRefTail) {
		in.PolicyRefTail, changed = res.PolicyRefTail, true
	}
	if changed && !slices.Contains(r.dirty, in.ID) {
		r.dirty = append(r.dirty, in.ID)
	}
	certKinds := []string{"beitragsbescheinigung", "jahresmitteilung", "beitragsrechnung"}
	if res.Year == r.year && slices.Contains(certKinds, res.DocKind) && annual != nil && annual.IsPositive() {
		res := res
		st.cert, st.certDoc = &res, d.ID
	}
}

func parseDec(s string) *decimal.Decimal {
	if s == "" {
		return nil
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return nil
	}
	return &d
}

// write stores the policies' bookings and year rows.
func (r *insuranceRefresh) write(ctx context.Context) error {
	for _, id := range r.dirty {
		st := r.states[id]
		if err := r.s.insurance.Update(ctx, r.tx, st.ins); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		r.st.Updated++
	}
	var keep []EvidenceKey
	var keepIns []uuid.UUID
	for _, id := range r.order {
		st := r.states[id]
		var paid, refund decimal.Decimal
		count := 0
		for i := range st.bookings {
			b := &st.bookings[i]
			// A private record counts only on a private policy: on a household one its amount would
			// reach the spouse through the year row and the items (spec §2.2, T-RLS-8).
			if st.own && st.ins.Visibility == scope.Household && b.Visibility != scope.Household && !b.EvidenceOnly {
				b.EvidenceOnly = true
				st.hiddenCount++
				st.hiddenEUR = st.hiddenEUR.Add(b.AmountEUR)
			}
			_, err := r.s.insurance.UpsertBooking(ctx, r.tx, r.sc, b.InsuranceBooking)
			if errors.Is(err, ErrPortionExceeded) {
				// Counted on another visible policy already (the spouse's, or a split): proof only.
				b.EvidenceOnly = true
				_, err = r.s.insurance.UpsertBooking(ctx, r.tx, r.sc, b.InsuranceBooking)
			}
			if err != nil {
				return err
			}
			keep = append(keep, EvidenceKey{Kind: b.SubjectKind, ID: b.SubjectID})
			keepIns = append(keepIns, st.ins.ID)
			r.st.Bookings++
			if b.EvidenceOnly {
				continue
			}
			count++
			if b.AmountEUR.IsNegative() {
				refund = refund.Add(b.AmountEUR.Neg())
			} else {
				paid = paid.Add(b.AmountEUR)
			}
		}
		if !st.own {
			continue
		}
		y := InsuranceYear{InsuranceID: st.ins.ID, Year: r.year, Visibility: st.ins.Visibility, BookingsCount: count,
			RefundEUR: refund}
		if count > 0 {
			y.PaidBookingsEUR = &paid
		}
		if count == 0 && st.sub != nil && st.sub.Active && r.year == r.s.clock.Now().Year() {
			if n := periodsPerYear(st.sub.Cadence); n > 0 {
				est := st.sub.Amount.Mul(decimal.NewFromInt(int64(n))).Round(2)
				y.EstimatedEUR = &est
			}
		}
		if count > 0 && st.ins.Type == InsRuerup {
			// A Basisrente standing order: the year's amount expected by 31.12. (the bookings stay the
			// counted amount; the Basisrente room subtracts the rest, R030/R130).
			if rest := scheduledRest(st.bookings, st.sub, r.year, r.s.clock.Now()); rest.IsPositive() {
				est := paid.Add(rest)
				y.EstimatedEUR = &est
			}
		}
		if st.cert != nil {
			y.CertifiedEUR = parseDec(st.cert.AnnualPremium)
			y.CertifiedBasisEUR = parseDec(st.cert.BasisShareAmount)
			doc := st.certDoc
			y.CertifiedDocumentID = &doc
			if rf := parseDec(st.cert.RefundAmount); rf != nil && rf.IsPositive() && refund.IsZero() {
				y.RefundEUR = *rf
			}
		}
		if count == 0 && y.EstimatedEUR == nil && y.CertifiedEUR == nil {
			if _, err := r.s.insurance.FindYear(ctx, r.tx, st.ins.ID, r.year); errors.Is(err, ErrNotFound) {
				continue
			} else if err != nil {
				return err
			}
		}
		if _, err := r.s.insurance.UpsertYear(ctx, r.tx, r.sc, y); err != nil {
			return err
		}
	}
	return r.s.insurance.DeleteStaleBookings(ctx, r.tx, r.year, keep, keepIns)
}

func periodsPerYear(cadence string) int {
	switch cadence {
	case "weekly":
		return 52
	case "monthly":
		return 12
	case "quarterly":
		return 4
	case "half_yearly":
		return 2
	case "yearly":
		return 1
	}
	return 0
}

// monthsPerPeriod is the months between two charges of a cadence (0: not a whole-month cadence).
func monthsPerPeriod(cadence string) int {
	switch cadence {
	case "monthly":
		return 1
	case "quarterly":
		return 3
	case "half_yearly":
		return 6
	case "yearly":
		return 12
	}
	return 0
}

// scheduledRest is what a recurring payment still pays in year after its last counted booking, in
// the running year only: the charges of the linked active subscription (its cadence and amount),
// else of the bookings' own pattern — at least three equal amounts a month, a quarter or half a
// year apart. Either way the last booking must not be overdue by two periods (the order stopped,
// or the subscription's Active flag is stale). A Basisrente contribution counts in the year it
// leaves the account (§11 Abs. 2 EStG), so a standing order running to December fills that much of
// the year's Höchstbetrag (§10 Abs. 3 EStG) before any extra payment.
//
// A booking counts for the month it is due in: the date plus ten days, so an Ultimo order booked
// on the 30th one month and on the 2nd of the next (a weekend) stays one month apart, and the
// December charge of the year before booked in its last days counts as January (§11 Abs. 2 S. 2
// EStG's short time around the turn of the year).
func scheduledRest(bookings []wantBooking, sub *InsuranceSubscription, year int, now time.Time) decimal.Decimal {
	if year != now.Year() {
		return decimal.Zero
	}
	var paid []wantBooking
	for _, b := range bookings {
		if b.SubjectKind == memberTransaction && !b.EvidenceOnly && b.AmountEUR.IsPositive() {
			paid = append(paid, b)
		}
	}
	if len(paid) == 0 {
		return decimal.Zero
	}
	slices.SortFunc(paid, func(a, b wantBooking) int { return a.date.Compare(b.date) })
	due := func(t time.Time) int {
		d := t.AddDate(0, 0, 10)
		return min(max(d.Year()*12+int(d.Month())-1, year*12), year*12+11)
	}
	last := paid[len(paid)-1]
	step, amount := 0, decimal.Zero
	switch {
	case sub != nil && sub.Active && monthsPerPeriod(sub.Cadence) > 0 && sub.Amount.IsPositive():
		step, amount = monthsPerPeriod(sub.Cadence), sub.Amount
	case len(paid) >= 3:
		gap := due(paid[1].date) - due(paid[0].date)
		if gap != 1 && gap != 3 && gap != 6 {
			return decimal.Zero
		}
		for k := range paid {
			if k > 0 && due(paid[k].date)-due(paid[k-1].date) != gap || !paid[k].AmountEUR.Equal(last.AmountEUR) {
				return decimal.Zero
			}
		}
		step, amount = gap, last.AmountEUR
	default:
		return decimal.Zero
	}
	nowIdx := now.Year()*12 + int(now.Month()) - 1
	if nowIdx-due(last.date) > 2*step {
		return decimal.Zero // the order stopped
	}
	n := 0
	for m := due(last.date) + step; m <= year*12+11; m += step {
		n++
	}
	return amount.Mul(decimal.NewFromInt(int64(n))).Round(2)
}

// WithInsurance wires taxinsurance's store of the register; i is required (main wires it).
func (s *Service) WithInsurance(i insport.Store) *Service {
	if i == nil {
		panic("tax: WithInsurance(nil)")
	}
	s.insurance = checkedInsuranceStore(i) // the policy types are checked on the way in (vocab_registers.go)
	return s
}
