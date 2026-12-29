package server

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/emergency"
	"github.com/siriusfreak/lifeholder/internal/finance"
	"github.com/siriusfreak/lifeholder/internal/invest"
	"github.com/siriusfreak/lifeholder/internal/payroll"
	recvport "github.com/siriusfreak/lifeholder/internal/receivables/port"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/packs/de/health"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The ranks of the core's emergency parts (emergency.Part): the registers in their order since R1.
// The order decides between two registers that offer the same source key: the pension module's DRV
// entry (with the newest letter's date) wins over the payslip one.
const (
	emergencyRankAccounts        = 10
	emergencyRankBrokers         = 20
	emergencyRankSubscriptions   = 30
	emergencyRankReceivables     = 40
	emergencyRankEmployers       = 50
	emergencyRankPension         = 60
	emergencyRankPensionPayslips = 70
	emergencyRankHealth          = 80
	emergencyRankDocuments       = 90
	emergencyRankPermits         = 100
	emergencyRankRent            = 110
)

// wireEmergency builds the emergency binder (§9.39). Its registers are the parts the units contribute
// (emergency.Part, bound in the emergency component): read-only adapters, each in the caller's
// scope (RLS: own rows and household ones), that copy an allowlist of non-secret fields only:
// never a sealed value, a register note, a full IBAN, mail text or a mail-sourced document. tasks
// opens the warning, release and review to-dos.
func wireEmergency(d wireDeps, tasks emergency.Tasks) (*emergency.Module, error) {
	return emergency.New(emergency.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Tasks: tasks,
		Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger})
}

func emField(key, value string) emergency.Field { return emergency.Field{Key: key, Value: value} }

func emDate(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.Format("2006-01-02")
}

func emMoney(v decimal.Decimal, cur string) string {
	if cur == "" {
		cur = "EUR"
	}
	return v.StringFixed(2) + " " + strings.ToUpper(cur)
}

func emShared(shared bool) emergency.Field {
	if shared {
		return emField("shared", "yes")
	}
	return emergency.Field{}
}

func ibanTail(iban string) string {
	iban = strings.ReplaceAll(iban, " ", "")
	if len(iban) < 8 {
		return ""
	}
	return "…" + iban[len(iban)-4:]
}

// emergencyAccounts lists the bank accounts, cards, PayPal and Klarna the caller sees: bank, the
// IBAN's last four characters, kind, currency. No balance, no login, no connection or consent data.
type emergencyAccounts struct{ fin *finance.Service }

func (emergencyAccounts) Prefix() string { return emergency.PrefixAccount }

func (a emergencyAccounts) Candidates(ctx context.Context, s scope.Scope) ([]emergency.Candidate, error) {
	accs, err := a.fin.ListAccounts(ctx, s, finance.ListAll)
	if err != nil {
		return nil, err
	}
	out := make([]emergency.Candidate, 0, len(accs))
	for _, x := range accs {
		title := x.Name
		if title == "" {
			title = x.BankName
		}
		shared := x.Visibility == scope.Household
		out = append(out, emergency.Candidate{SourceKey: emergency.SourceKey(emergency.PrefixAccount, x.ID.String()),
			Section: emergency.SectionAccounts, Title: title, OwnerID: x.OwnerID, Shared: shared,
			Fields: []emergency.Field{emField("provider", x.BankName), emField("iban_tail", ibanTail(x.IBAN)),
				emField("account_kind", string(x.Kind)), emField("currency", x.Currency), emShared(shared)}})
	}
	return out, nil
}

// emergencyBrokers lists the broker accounts: broker and account number (no token, no positions).
type emergencyBrokers struct{ inv *invest.Service }

func (emergencyBrokers) Prefix() string { return emergency.PrefixBroker }

func (a emergencyBrokers) Candidates(ctx context.Context, s scope.Scope) ([]emergency.Candidate, error) {
	accs, err := a.inv.ListAccounts(ctx, s, invest.ListAll)
	if err != nil {
		return nil, err
	}
	out := make([]emergency.Candidate, 0, len(accs))
	for _, x := range accs {
		provider := x.Broker.DisplayName()
		title := x.Label
		if title == "" {
			title = provider
		}
		shared := x.Visibility == scope.Household
		out = append(out, emergency.Candidate{SourceKey: emergency.SourceKey(emergency.PrefixBroker, x.ID.String()),
			Section: emergency.SectionBrokers, Title: title, OwnerID: x.OwnerID, Shared: shared,
			Fields: []emergency.Field{emField("provider", provider), emField("account_ref", x.AccountRef),
				emField("currency", x.BaseCurrency), emShared(shared)}})
	}
	return out, nil
}

// emergencySubscriptions lists the contracts register and the running subscriptions with what a
// Kündigung needs: numbers, the company's address, the amount, the term, the notice and the next
// cancellation day. The subscription's notes and the receipts' product names (mail) stay out.
type emergencySubscriptions struct{ subs *subscriptions.Service }

func (emergencySubscriptions) Prefix() string { return emergency.PrefixSubscription }

func subscriptionSection(x subscriptions.Subscription) emergency.Section {
	switch {
	case x.Category == "insurance":
		return emergency.SectionInsurance
	case x.Category == "rent":
		return emergency.SectionHousing
	case x.IsContract():
		return emergency.SectionContracts
	}
	return emergency.SectionSubscriptions
}

func noticeText(t subscriptions.Terms) string {
	if t.NoticeValue <= 0 {
		return ""
	}
	unit := map[subscriptions.NoticeUnit]string{subscriptions.NoticeDays: "day", subscriptions.NoticeWeeks: "week",
		subscriptions.NoticeMonths: "month"}[t.NoticeUnit]
	if unit == "" {
		return ""
	}
	s := strconv.Itoa(t.NoticeValue) + " " + unit
	if t.NoticeMonthEnd {
		s += " monthend"
	}
	return s
}

func (a emergencySubscriptions) Candidates(ctx context.Context, s scope.Scope) ([]emergency.Candidate, error) {
	subs, err := a.subs.List(ctx, s, subscriptions.ListFilter{Scope: subscriptions.ListAll})
	if err != nil {
		return nil, err
	}
	out := make([]emergency.Candidate, 0, len(subs))
	for _, x := range subs {
		if x.Status == subscriptions.StatusIgnored || x.MergedInto != nil ||
			(x.Status == subscriptions.StatusSuggested && !x.IsContract()) {
			continue
		}
		shared := x.Visibility == scope.Household
		fs := []emergency.Field{emField("category", string(x.Category)), emField("status", string(x.Status)),
			emField("contract_no", x.ContractNumber), emField("customer_no", x.CustomerNumber),
			emField("address", strings.Join(strings.Fields(x.ProviderAddress), " ")),
			emField("start", emDate(x.Terms.Start)), emField("end", emDate(x.TermEnd)),
			emField("notice", noticeText(x.Terms)), emShared(shared)}
		if !x.Amount.IsZero() {
			fs = append(fs, emField("amount", emMoney(x.Amount, x.Currency)), emField("cadence", string(x.Cadence)))
		}
		if x.Merchant != "" && !strings.EqualFold(x.Merchant, x.Name) {
			fs = append(fs, emField("provider", x.Merchant))
		}
		if x.CancelSentOn == nil && !x.AnyTime && x.Status.Counts() {
			fs = append(fs, emField("cancel_by", emDate(x.CancelBy)))
		}
		if x.CancelEffective != nil {
			fs = append(fs, emField("cancel_effective", emDate(x.CancelEffective)))
		}
		out = append(out, emergency.Candidate{SourceKey: emergency.SourceKey(emergency.PrefixSubscription, x.ID.String()),
			Section: subscriptionSection(x), Title: x.Name, OwnerID: x.OwnerID, Shared: shared, Fields: fs})
	}
	return out, nil
}

// emergencyReceivables lists the open money owed to the household: the Kaution under housing, the
// rest under claims (who owes, how much, by when, the claim deadline).
type emergencyReceivables struct{ recv recvport.Reader }

func (emergencyReceivables) Prefix() string { return emergency.PrefixReceivable }

func (a emergencyReceivables) Candidates(ctx context.Context, s scope.Scope) ([]emergency.Candidate, error) {
	rs, err := a.recv.OpenReceivables(ctx, s)
	if err != nil {
		return nil, err
	}
	out := make([]emergency.Candidate, 0, len(rs))
	for _, r := range rs {
		sec := emergency.SectionClaims
		if r.Kind == recvport.KindDeposit {
			sec = emergency.SectionHousing
		}
		fs := []emergency.Field{emField("receivable_kind", r.Kind), emField("status", r.Status),
			emField("counterparty", r.Counterparty), emField("expected_by", emDate(r.ExpectedBy)),
			emField("claim_deadline", emDate(r.ClaimDeadline)), emShared(r.Shared)}
		if r.Amount != nil {
			fs = append(fs, emField("amount", emMoney(*r.Amount, r.Currency)))
		}
		title := r.Title
		if title == "" {
			title = r.Counterparty
		}
		out = append(out, emergency.Candidate{SourceKey: emergency.SourceKey(emergency.PrefixReceivable, r.ID.String()),
			Section: sec, Title: title, OwnerID: r.OwnerID, Shared: r.Shared, Fields: fs})
	}
	return out, nil
}

// ownSlips are the caller's own canonical payslips of this and last year.
func ownSlips(ctx context.Context, pay *payroll.Service, s scope.Scope, now time.Time) ([]payroll.Payslip, error) {
	var out []payroll.Payslip
	for _, y := range []int{now.Year() - 1, now.Year()} {
		ps, err := pay.Payslips(ctx, s, y, payroll.ListMine)
		if err != nil {
			return nil, err
		}
		for _, p := range ps {
			if p.OwnerID == s.UserID && p.Status == payroll.SlipCanonical {
				out = append(out, p)
			}
		}
	}
	return out, nil
}

// emergencyEmployers names the caller's employers from their own payslips (the last month paid,
// whether a Betriebsrente runs through the employer). No salary figures.
type emergencyEmployers struct {
	pay *payroll.Service
	now func() time.Time
	loc *time.Location
}

func (emergencyEmployers) Prefix() string { return emergency.PrefixEmployer }

func (a emergencyEmployers) Candidates(ctx context.Context, s scope.Scope) ([]emergency.Candidate, error) {
	slips, err := ownSlips(ctx, a.pay, s, a.now().In(a.loc))
	if err != nil {
		return nil, err
	}
	type emp struct {
		name string
		last time.Time
		bav  bool
	}
	by := map[string]*emp{}
	var keys []string
	for _, p := range slips {
		name := strings.Join(strings.Fields(p.Employer), " ")
		if name == "" {
			continue
		}
		k := strings.ToLower(name)
		e := by[k]
		if e == nil {
			e = &emp{name: name}
			by[k] = e
			keys = append(keys, k)
		}
		if p.Period.After(e.last) {
			e.last = p.Period
		}
		if p.BAV != nil && p.BAV.IsPositive() {
			e.bav = true
		}
	}
	slices.Sort(keys)
	out := make([]emergency.Candidate, 0, len(keys))
	for _, k := range keys {
		e := by[k]
		fs := []emergency.Field{emField("provider", e.name), emField("last_payslip", emDate(&e.last))}
		if e.bav {
			fs = append(fs, emField("bav", "yes"))
		}
		out = append(out, emergency.Candidate{SourceKey: emergency.SourceKey(emergency.PrefixEmployer, k),
			Section: emergency.SectionIncome, Title: e.name, OwnerID: s.UserID, Fields: fs})
	}
	return out, nil
}

// emergencyPension proposes the Deutsche Rentenversicherung when the caller's own payslips carry RV
// contributions (statutory pension insurance; the Witwenrente is applied for there).
type emergencyPension struct {
	pay *payroll.Service
	now func() time.Time
	loc *time.Location
}

func (emergencyPension) Prefix() string { return emergency.PrefixPension }

func (a emergencyPension) Candidates(ctx context.Context, s scope.Scope) ([]emergency.Candidate, error) {
	slips, err := ownSlips(ctx, a.pay, s, a.now().In(a.loc))
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(slips, func(p payroll.Payslip) bool { return p.RV != nil && p.RV.IsPositive() }) {
		return nil, nil
	}
	return []emergency.Candidate{{SourceKey: emergency.SourceKey(emergency.PrefixPension, "drv"),
		Section: emergency.SectionPension, Title: "Deutsche Rentenversicherung", OwnerID: s.UserID,
		Fields: []emergency.Field{emField("provider", "Deutsche Rentenversicherung"),
			emField("phone", "0800 1000 4800"), emField("website", "www.deutsche-rentenversicherung.de")}}}, nil
}

// emergencyHealth offers the caller's Krankenkasse from their health profile (name and
// Krankenversichertennummer; never an amount, a bonus or a diagnosis).
type emergencyHealth struct {
	health *health.Service
	now    func() time.Time
	loc    *time.Location
}

func (emergencyHealth) Prefix() string { return emergency.PrefixHealth }

func (a emergencyHealth) Candidates(ctx context.Context, s scope.Scope) ([]emergency.Candidate, error) {
	o, err := a.health.Overview(ctx, s, a.now().In(a.loc).Year())
	if err != nil {
		return nil, err
	}
	p := o.Profile
	if !p.Saved || strings.TrimSpace(p.InsurerName) == "" {
		return nil, nil
	}
	return []emergency.Candidate{{SourceKey: emergency.SourceKey(emergency.PrefixHealth, "insurer"),
		Section: emergency.SectionHealth, Title: p.InsurerName, OwnerID: s.UserID,
		Fields: []emergency.Field{emField("provider", p.InsurerName), emField("member_no", p.MemberNo)}}}, nil
}

// emergencyDocTypes are the document types worth a place in the index (no receipts, invoices,
// payslips or broker statements).
var emergencyDocTypes = []string{"insurance", "contract", "tax_notice", "bank_letter", "other", documents.DocTypeUnknown}

// emergencyDocuments lists the caller's visible documents of those types by title, type, issuer and
// date — the index the location goes with. Documents that came from mail are left out (§9.11): the
// binder never carries anything of a mailbox.
type emergencyDocuments struct{ docs *documents.Service }

func (emergencyDocuments) Prefix() string { return emergency.PrefixDocument }

func (a emergencyDocuments) Candidates(ctx context.Context, s scope.Scope) ([]emergency.Candidate, error) {
	var out []emergency.Candidate
	for _, dt := range emergencyDocTypes {
		for _, src := range emergencyDocSources {
			docs, err := a.list(ctx, s, dt, src)
			if err != nil {
				return nil, err
			}
			out = append(out, docs...)
		}
	}
	return out, nil
}

// emergencyDocSources are the sources a document may come from to be offered: never mail. Filtering
// by source in the query (not after it) keeps mail from using up the pages, so an old uploaded policy
// is offered however much mail arrived since.
var emergencyDocSources = []documents.Source{documents.SourceUpload, documents.SourceDrive, documents.SourceBroker}

// emergencyDocCandidate is a document as a binder candidate. Its title is the name lists show (own
// title, sender, the model's title, a cleaned file name), never the scanner's raw file name; the
// sender is a field only when it is not the title already.
func emergencyDocCandidate(x documents.Document, dt string) emergency.Candidate {
	title := x.Label()
	shared := x.Visibility == scope.Household
	fs := []emergency.Field{emField("doc_type", dt), emField("doc_date", emDate(x.DocumentDate)), emShared(shared)}
	if x.Issuer != nil && strings.TrimSpace(*x.Issuer) != title {
		fs = append(fs, emField("provider", *x.Issuer))
	}
	return emergency.Candidate{SourceKey: emergency.SourceKey(emergency.PrefixDocument, x.ID.String()),
		Section: emergency.SectionDocuments, Title: title, OwnerID: x.OwnerID, Shared: shared, Fields: fs}
}

// emergencyDocPages bounds the pages read per type and source (MaxLimit each).
const emergencyDocPages = 25

func (a emergencyDocuments) list(ctx context.Context, s scope.Scope, dt string, src documents.Source) ([]emergency.Candidate, error) {
	var out []emergency.Candidate
	cursor := ""
	for range emergencyDocPages {
		page, err := a.docs.List(ctx, s, documents.ListFilter{Scope: documents.ListAll, DocType: dt, Source: src,
			Sort: documents.SortDate, Limit: documents.MaxLimit, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		for _, x := range page.Items {
			if x.Source == documents.SourceGmail {
				continue
			}
			out = append(out, emergencyDocCandidate(x, dt))
		}
		if page.NextCursor == "" {
			return out, nil
		}
		cursor = page.NextCursor
	}
	return out, nil
}
