package finance

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	financev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Domain values to lifeholder.finance.v1 messages (the RPC side of the http*.go *ToAPI functions;
// the contract test holds the two to the same answers). Money is rounded to cents as the REST API
// writes it.

func moneyOf(d decimal.Decimal, currency string) *commonv1.Money {
	return pmoney.ToProto(pmoney.New(d.Round(2), currency))
}

func optionalMoney(d *decimal.Decimal, currency string) *commonv1.Money {
	if d == nil {
		return nil
	}
	return moneyOf(*d, currency)
}

func eurOf(d decimal.Decimal) *commonv1.Money { return moneyOf(d, "EUR") }

func timestamp(t time.Time) *timestamppb.Timestamp { return timestamppb.New(t) }

func optionalTimestamp(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func optionalDay(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := clock.FormatDate(*t)
	return &s
}

func optionalUUID(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}

// optionalUUIDOf is id as an optional string: the zero id is unset.
func optionalUUIDOf(id uuid.UUID) *string {
	if id == uuid.Nil {
		return nil
	}
	s := id.String()
	return &s
}

// enumOf is the value of E whose short name is s; an unknown s is the zero value.
func enumOf[E interface {
	~int32
	Descriptor() protoreflect.EnumDescriptor
}](s string) E {
	e, _ := protoconv.Enum[E](s)
	return e
}

// optionalEnum is enumOf for an optional field: "" is unset.
func optionalEnum[E interface {
	~int32
	Descriptor() protoreflect.EnumDescriptor
}](s string) *E {
	if s == "" {
		return nil
	}
	e := enumOf[E](s)
	return &e
}

func accountToProto(a Account, sc scope.Scope) *financev1.Account {
	out := &financev1.Account{Id: a.ID.String(), OwnerId: a.OwnerID.String(), IsMine: a.OwnerID == sc.UserID,
		Visibility: scope.VisibilityToProto(a.Visibility), Name: a.Name, BankName: optional(a.BankName), Iban: optional(a.IBAN),
		Currency: a.Currency, Source: enumOf[financev1.AccountSource](string(a.Source)), Balance: optionalMoney(a.Balance, a.Currency),
		BalanceAt: optionalDay(a.BalanceAt), ConnectionId: optionalUUID(a.ConnectionID),
		ConnectionStatus:  optionalEnum[financev1.ConnectionStatus](string(a.ConnectionStatus)),
		ConsentValidUntil: optionalTimestamp(a.ConsentUntil), LastSyncedAt: optionalTimestamp(a.LastSyncedAt),
		LastSyncError: optional(a.LastSyncError), TransactionCount: int32(a.TxCount), Kind: enumOf[financev1.AccountKind](string(a.Kind)),
		KindManual: a.KindManual, LinkedCount: int32(a.LinkedCount), CreatedAt: timestamp(a.CreatedAt), UpdatedAt: timestamp(a.UpdatedAt),
		SourceKey: string(a.Source)}
	return out
}

func pairToProto(p *TxPair) *financev1.TxPair {
	if p == nil {
		return nil
	}
	out := &financev1.TxPair{Id: p.ID.String(), Kind: enumOf[financev1.PairKind](string(p.Kind)), Role: enumOf[financev1.PairRole](p.Role),
		TransactionId: p.OtherID.String(), AccountId: p.OtherAccountID.String(), AccountName: p.OtherAccountName,
		AccountKind: enumOf[financev1.AccountKind](string(p.OtherAccountKind)), BankName: optional(p.OtherBankName),
		BookingDate: clock.FormatDate(p.OtherDate), Amount: moneyOf(p.OtherAmount, p.OtherCurrency), Name: p.OtherName}
	if p.Manual {
		out.Manual = &p.Manual
	}
	return out
}

func brokerLinkToProto(l *TxBrokerLink) *financev1.TxBrokerLink {
	if l == nil {
		return nil
	}
	out := &financev1.TxBrokerLink{Id: l.ID.String(), EventId: l.EventID.String(), Manual: l.Manual}
	if l.Broker != "" {
		out.Broker = optionalEnum[financev1.Broker](l.Broker)
		out.BrokerKey = optional(l.Broker)
		label := l.AccountLabel
		out.AccountLabel = &label
	}
	if l.Date != nil {
		out.Date = optionalDay(l.Date)
		out.Amount = moneyOf(l.Amount, l.Currency)
	}
	return out
}

func txToProto(t Transaction, sc scope.Scope) *financev1.Transaction {
	// A local, not t.Pair as an argument: archtest's requeue heuristic reads a selector argument
	// as a callback and would take it for Service.Pair.
	other := t.Pair
	return &financev1.Transaction{Id: t.ID.String(), OwnerId: t.OwnerID.String(), IsMine: t.OwnerID == sc.UserID,
		Visibility: scope.VisibilityToProto(t.Visibility), AccountId: t.AccountID.String(), AccountName: t.AccountName,
		BookingDate: clock.FormatDate(t.BookingDate), ValueDate: optionalDay(t.ValueDate), Amount: moneyOf(t.Amount, t.Currency),
		Counterparty: t.Counterparty, DisplayName: t.DisplayName, NameSource: optionalEnum[financev1.NameSource](string(t.NameSource)),
		ReceiptCount: int32(t.ReceiptCount), CounterpartyIban: optional(t.CounterpartyIBAN), Purpose: t.Purpose,
		Merchant: t.MerchantName, Category: optional(t.CategoryKey),
		CategorySource:     optionalEnum[financev1.CategorySource](string(t.CategorySource)),
		CategoryConfidence: t.CategoryConfidence, SuggestedCategory: optional(t.SuggestedCategory),
		TaxTag: optionalEnum[financev1.TaxTag](string(t.TaxTag)), NeedsReview: t.NeedsReview, IsTransfer: t.IsTransfer,
		Pair: pairToProto(other), BrokerLink: brokerLinkToProto(t.BrokerLink),
		PairOverride: optionalEnum[financev1.PairOverride](string(t.PairOverride)),
		PairHint:     optionalEnum[financev1.PairHint](t.PairHint),
		Source:       enumOf[financev1.TransactionSource](string(t.Source)), CreatedAt: timestamp(t.CreatedAt),
		HiddenBy: optionalEnum[financev1.HiddenBy](string(t.HiddenBy)), TaxTagKey: optional(string(t.TaxTag)),
		SourceKey: string(t.Source), HiddenFrom: idStrings(t.HiddenFrom)}
}

func hideRuleToProto(r HideRule) *financev1.HideRule {
	return &financev1.HideRule{Id: r.ID.String(), Field: enumOf[financev1.HideRuleField](string(r.Field)),
		Op: enumOf[financev1.HideRuleOp](string(r.Op)), Value: r.Value, Label: r.Label, Hidden: int32(r.Hidden),
		CreatedAt: timestamp(r.CreatedAt), HiddenFrom: idStrings(r.HiddenFrom)}
}

// idStrings are ids as strings (nil for none).
func idStrings(ids []uuid.UUID) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}

func txsToProto(ts []Transaction, sc scope.Scope) []*financev1.Transaction {
	out := make([]*financev1.Transaction, len(ts))
	for i, t := range ts {
		out[i] = txToProto(t, sc)
	}
	return out
}

func ruleToProto(r Rule, sc scope.Scope) *financev1.Rule {
	r, mine := ruleForViewer(r, sc)
	out := &financev1.Rule{Id: r.ID.String(), OwnerId: r.OwnerID.String(), IsMine: mine, Visibility: scope.VisibilityToProto(r.Visibility),
		Name: r.Name, Field: enumOf[financev1.RuleField](string(r.Field)), Op: enumOf[financev1.RuleOp](string(r.Op)), Value: r.Value,
		Category: r.CategoryKey, TaxTag: optionalEnum[financev1.TaxTag](string(r.TaxTag)),
		Status: enumOf[financev1.RuleStatus](string(r.Status)), Direction: enumOf[financev1.RuleDirection](string(r.Direction)),
		AccountId: optionalUUID(r.AccountID), AccountName: optional(r.AccountName), Priority: int32(r.Priority), Hits: int32(r.Hits),
		AppliedAt: optionalTimestamp(r.AppliedAt), CreatedAt: timestamp(r.CreatedAt), TaxTagKey: optional(string(r.TaxTag))}
	if r.AmountMin != nil {
		v := r.AmountMin.StringFixed(2)
		out.AmountMin = &v
	}
	if r.AmountMax != nil {
		v := r.AmountMax.StringFixed(2)
		out.AmountMax = &v
	}
	return out
}

func optionalRuleToProto(r *Rule, sc scope.Scope) *financev1.Rule {
	if r == nil {
		return nil
	}
	return ruleToProto(*r, sc)
}

func rulesToProto(rs []Rule, sc scope.Scope) []*financev1.Rule {
	out := make([]*financev1.Rule, len(rs))
	for i, r := range rs {
		out[i] = ruleToProto(r, sc)
	}
	return out
}

func ruleMatchesToProto(ms []RuleMatch) []*financev1.RuleMatch {
	out := make([]*financev1.RuleMatch, len(ms))
	for i, m := range ms {
		out[i] = &financev1.RuleMatch{Id: m.ID.String(), BookingDate: clock.FormatDate(m.Date), Amount: moneyOf(m.Amount, m.Currency),
			Name: m.Name, AccountName: m.AccountName, Category: optional(m.Category),
			CategorySource: optionalEnum[financev1.CategorySource](string(m.Source)), NeedsReview: m.Review,
			Outcome: enumOf[financev1.RuleMatchOutcome](m.Outcome)}
	}
	return out
}

func healthToProto(h AccountHealth, me uuid.UUID) *financev1.AccountHealth {
	out := &financev1.AccountHealth{AccountId: h.AccountID.String(), IsMine: h.OwnerID == me, Shared: h.Shared,
		Status: enumOf[financev1.HealthStatus](string(h.Status)), CheckedAt: timestamp(h.CheckedAt),
		Reported: optionalMoney(h.Reported, h.Currency), ReportedAt: optionalDay(h.ReportedAt), Computed: optionalMoney(h.Computed, h.Currency),
		Drift: optionalMoney(h.Drift, h.Currency), DriftSince: optionalTimestamp(h.DriftSince), LastSyncedAt: optionalTimestamp(h.LastSyncedAt),
		StaleSince: optionalTimestamp(h.StaleSince), GapSince: optionalDay(h.GapSince), Duplicates: int32(h.Duplicates),
		Monitored: h.Monitored}
	if h.GapSince != nil {
		d := int32(h.GapDays)
		out.GapDays = &d
	}
	return out
}

func debitToProto(d DebitAlert, me uuid.UUID) *financev1.DebitAlert {
	return &financev1.DebitAlert{Id: d.ID.String(), IsMine: d.OwnerID == me, Shared: d.Shared, AccountId: d.AccountID.String(),
		AccountName: d.AccountName, TransactionId: d.TransactionID.String(), BookingDate: clock.FormatDate(d.BookingDate), Name: d.Name,
		Amount: moneyOf(d.Amount, d.Currency), Median: optionalMoney(d.Median, d.Currency),
		Reason: enumOf[financev1.DebitAlertReason](string(d.Reason)), ReturnBy: clock.FormatDate(d.ReturnBy), WithMandate: d.WithMandate,
		Dismissed: d.Dismissed}
}

func bulkResultToProto(r BulkEditResult) *financev1.BulkResult {
	return &financev1.BulkResult{RunId: r.RunID.String(), Matched: int32(r.Matched), Changed: int32(r.Changed),
		Unchanged: int32(r.Unchanged), Locked: int32(r.Locked), Split: int32(r.Split), Forbidden: int32(r.Forbidden)}
}

func bulkOpToProto(o BulkOp) *financev1.BulkOp {
	return &financev1.BulkOp{Kind: enumOf[financev1.BulkOpKind](string(o.Kind)), Category: optional(o.Category),
		TaxTag: optionalEnum[financev1.TaxTag](string(o.TaxTag))}
}

func splitPartToProto(p SplitPart, currency string) *financev1.SplitPart {
	out := &financev1.SplitPart{Category: p.Category, Amount: moneyOf(p.Amount, currency), Remainder: p.Remainder,
		TaxTag: optionalEnum[financev1.TaxTag](string(p.TaxTag)), PersonId: optionalUUIDOf(p.PersonID),
		TaxTagKey: optional(string(p.TaxTag))}
	if p.Label != "" {
		l := p.Label
		out.Label = &l
		out.Source = optionalEnum[financev1.SplitPartSource](p.Source)
		out.SourceId = optionalUUIDOf(p.SourceID)
	}
	if p.ItemIndex >= 0 {
		i := int32(p.ItemIndex)
		out.ItemIndex = &i
	}
	return out
}

func txSplitToProto(ts TxSplit) *financev1.TxSplit {
	out := &financev1.TxSplit{CanEdit: ts.CanEdit, Parts: make([]*financev1.SplitPart, 0, len(ts.Parts)), LabelsMine: ts.LabelsMine,
		LabelsShared: ts.LabelsShared, LabelsHidden: ts.LabelsHidden, PreviousCategory: optional(ts.PrevCategory),
		Suggestions: make([]*financev1.SplitSuggestion, 0, len(ts.Suggestions))}
	if len(ts.Parts) > 0 {
		by := ts.ByMe
		out.ByMe = &by
	}
	for _, p := range ts.Parts {
		out.Parts = append(out.Parts, splitPartToProto(p, ts.Currency))
	}
	for _, sg := range ts.Suggestions {
		x := &financev1.SplitSuggestion{Source: enumOf[financev1.SplitSuggestionSource](sg.Source), SourceId: sg.SourceID.String(),
			Merchant: sg.Merchant, IsMine: sg.Mine, ItemsTotal: moneyOf(sg.ItemsTotal, ts.Currency), Exceeds: sg.Exceeds,
			NetLines: int32(sg.NetLines), Parts: make([]*financev1.SplitPart, 0, len(sg.Parts))}
		for _, p := range sg.Parts {
			x.Parts = append(x.Parts, splitPartToProto(p, ts.Currency))
		}
		out.Suggestions = append(out.Suggestions, x)
	}
	return out
}

func reconciliationToProto(r Reconciliation) *financev1.Reconciliation {
	return &financev1.Reconciliation{Id: r.ID.String(), AccountId: r.AccountID.String(), AccountName: r.AccountName, ByMe: r.ByMe,
		Shared: r.Shared, ImportId: optionalUUID(r.ImportID), AsOf: clock.FormatDate(r.AsOf), Statement: moneyOf(r.Statement, r.Currency),
		Computed: moneyOf(r.Computed, r.Currency), Difference: moneyOf(r.Difference(), r.Currency),
		Basis: enumOf[financev1.ReconciliationBasis](r.Basis), Bookings: int32(r.Bookings),
		Status: enumOf[financev1.ReconcileStatus](string(r.Status)), Source: enumOf[financev1.ReconciliationSource](r.Source),
		Note: optional(r.Note), Drift: moneyOf(r.Drift, r.Currency), DriftCount: int32(r.DriftCount),
		UnlockReason: optional(r.UnlockReason), UnlockedAt: optionalTimestamp(r.UnlockedAt), CreatedAt: timestamp(r.CreatedAt)}
}

func txLockToProto(l TxLock) *financev1.TxLock {
	out := &financev1.TxLock{Locked: l.Locked, CanEdit: l.CanEdit, ReconciliationId: optionalUUID(l.ReconciliationID),
		AsOf: optionalDay(l.AsOf)}
	if l.Unlocked != nil {
		out.Unlocked = &financev1.TxUnlock{Reason: l.Unlocked.Reason, At: timestamp(l.Unlocked.At), ByMe: l.Unlocked.ByMe}
	}
	return out
}

func noAutoToProto(e NoAutoEntry) *financev1.MerchantNoAuto {
	return &financev1.MerchantNoAuto{Id: e.ID.String(), Field: enumOf[financev1.MerchantField](string(e.Field)), Value: e.Value,
		Label: e.Label, CreatedAt: timestamp(e.CreatedAt)}
}

func viewToProto(v SavedView) (*financev1.SavedView, error) {
	filter, err := structpb.NewStruct(v.Filter)
	if err != nil {
		return nil, err
	}
	return &financev1.SavedView{Id: v.ID.String(), Module: enumOf[financev1.ViewModule](string(v.Module)), Name: v.Name,
		Filter: filter, Pinned: v.Pinned, IsMine: v.IsMine, Visibility: scope.VisibilityToProto(v.Visibility),
		CreatedAt: timestamp(v.CreatedAt)}, nil
}
