package invest

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// How both APIs read a request and what each person may learn from an answer: /api/invest (http*.go)
// and lifeholder.invest.v1 (rpc*.go) call these, so the web app sees the same whichever it uses.

// listScopeOf reads a list scope ("" = all).
func listScopeOf(s string) (ListScope, error) {
	if s == "" {
		return ListAll, nil
	}
	if !ListScope(s).Valid() {
		return "", fmt.Errorf("%w: scope", ErrInvalid)
	}
	return ListScope(s), nil
}

// yearOr reads a tax year (nil = the current one).
func yearOr(p *int, now time.Time) (int, error) {
	if p == nil {
		return now.Year(), nil
	}
	if *p < 2000 || *p > 2100 {
		return 0, fmt.Errorf("%w: year", ErrInvalid)
	}
	return *p, nil
}

// eventFilter reads the filters of the event list (limit 0 = the default).
func eventFilter(ls ListScope, account *uuid.UUID, kind string, year *int, cursor string, limit int, now time.Time) (EventFilter, error) {
	f := EventFilter{Scope: ls, AccountID: account, Cursor: cursor}
	if kind != "" {
		if !EventKind(kind).Valid() {
			return f, fmt.Errorf("%w: kind", ErrInvalid)
		}
		f.Kind = EventKind(kind)
	}
	if year != nil {
		y, err := yearOr(year, now)
		if err != nil {
			return f, err
		}
		f.Year = y
	}
	if limit < 0 || limit > 500 {
		return f, fmt.Errorf("%w: limit", ErrInvalid)
	}
	f.Limit = limit
	return f, nil
}

// decimalOf reads a decimal string a person sent.
func decimalOf(field, s string) (decimal.Decimal, error) {
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero, fmt.Errorf("%w: %s", ErrInvalid, field)
	}
	return d, nil
}

// setOption reads one of an upload's fields (REST's multipart parts, the RPCs' ImportOptions) into
// f: at most 200 bytes, trimmed; an ISIN and a currency in upper case.
func (f *ImportFile) setOption(name, raw string) error {
	if len(raw) > 200 {
		return fmt.Errorf("%w: %s", ErrInvalid, name)
	}
	v := strings.TrimSpace(raw)
	switch name {
	case "isin":
		f.ISIN = strings.ToUpper(v)
	case "name":
		f.Name = truncate(v, 200)
	case "currency":
		f.Currency = strings.ToUpper(v)
	case "date_order":
		if v = strings.ToLower(v); v != "" && v != DateDMY && v != DateMDY {
			return fmt.Errorf("%w: date_order", ErrInvalid)
		}
		f.DateOrder = v
	case "date":
		f.Date = nil
		if v != "" {
			d, err := time.Parse(time.DateOnly, v)
			if err != nil {
				return fmt.Errorf("%w: date", ErrInvalid)
			}
			f.Date = &d
		}
	case "tax_paid":
		if v != "" && v != TaxPaidSold && v != TaxPaidPayroll {
			return fmt.Errorf("%w: tax_paid", ErrInvalid)
		}
		f.TaxPaid = v
	case "broker":
		if v != "" && !Broker(v).Valid() {
			return fmt.Errorf("%w: broker", ErrInvalid)
		}
		f.Broker = Broker(v)
	default:
		return fmt.Errorf("%w: %s", ErrInvalid, name)
	}
	return nil
}

// uploadOptions are the form fields setOption reads.
var uploadOptions = []string{"isin", "name", "currency", "broker", "date_order", "date", "tax_paid"}

// parseSkipRows reads «1,5,7» (event indices of the preview).
func parseSkipRows(s string) ([]int, error) {
	var out []int
	for f := range strings.SplitSeq(s, ",") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		n, err := strconv.Atoi(f)
		if err != nil {
			return nil, fmt.Errorf("%w: skip_rows", ErrInvalid)
		}
		if out, err = addSkipRow(out, n); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func addSkipRow(rows []int, n int) ([]int, error) {
	if n < 0 || len(rows) >= maxSkipRows {
		return nil, fmt.Errorf("%w: skip_rows", ErrInvalid)
	}
	return append(rows, n), nil
}

// lotFields is an acquisition lot as a person sends it: decimals as strings, empty = not given.
type lotFields struct {
	AcquiredOn                          time.Time
	Quantity                            string
	Price, Total, Fees, FXRate, CostEUR *string
	Currency, Note                      *string
	PayslipID                           *uuid.UUID
	UnknownCost                         bool
}

func lotDecimal(p *string, field string, i int) (*decimal.Decimal, error) {
	if p == nil || *p == "" {
		return nil, nil
	}
	v, err := decimal.NewFromString(*p)
	if err != nil {
		return nil, lotErr(i, field)
	}
	return &v, nil
}

// lotInputs reads 1..MaxLots lots.
func lotInputs(in []lotFields) ([]LotInput, error) {
	if len(in) == 0 || len(in) > MaxLots {
		return nil, fmt.Errorf("%w: 1..%d lots", ErrInvalid, MaxLots)
	}
	out := make([]LotInput, len(in))
	for i, l := range in {
		q, err := decimal.NewFromString(l.Quantity)
		if err != nil {
			return nil, lotErr(i, "quantity")
		}
		li := LotInput{AcquiredOn: l.AcquiredOn, Quantity: q, Currency: deref(l.Currency), Note: deref(l.Note),
			PayslipID: l.PayslipID, UnknownCost: l.UnknownCost}
		for _, f := range []struct {
			src  *string
			dst  **decimal.Decimal
			name string
		}{{l.Price, &li.Price, "price"}, {l.Total, &li.Total, "total"}, {l.Fees, &li.Fees, "fees"},
			{l.FXRate, &li.FXRate, "fx_rate"}, {l.CostEUR, &li.CostEUR, "cost_eur"}} {
			if *f.dst, err = lotDecimal(f.src, f.name, i); err != nil {
				return nil, err
			}
		}
		out[i] = li
	}
	return out, nil
}

// ---- answers ----

// lotsSummary is a transfer_in's lots in one line.
type lotsSummary struct {
	Count                         int
	CostEUR, UnknownQuantity      decimal.Decimal
	FirstAcquiredOn, LastAcquired time.Time
}

func summarizeLots(lots []TransferLot) *lotsSummary {
	if len(lots) == 0 {
		return nil
	}
	out := lotsSummary{Count: len(lots), CostEUR: lotsCostEUR(lots), FirstAcquiredOn: lots[0].AcquiredOn, LastAcquired: lots[0].AcquiredOn}
	for _, l := range lots {
		if !l.CostKnown {
			out.UnknownQuantity = out.UnknownQuantity.Add(l.Quantity)
		}
		if l.AcquiredOn.Before(out.FirstAcquiredOn) {
			out.FirstAcquiredOn = l.AcquiredOn
		}
		if l.AcquiredOn.After(out.LastAcquired) {
			out.LastAcquired = l.AcquiredOn
		}
	}
	return &out
}

// eventExtras are what an event's answer adds to the stored event.
type eventExtras struct {
	Lots     *lotsSummary // a transfer_in's lots
	Internal bool         // the other side is known (Linked, LinkedAccount)
	Inferred bool         // a transfer out of an equity plan the import inferred
}

func extrasOf(e Event) eventExtras {
	out := eventExtras{Internal: e.Linked != nil && e.LinkedAccount != nil, Inferred: IsInferredPlanTransfer(e.SourceID, e.Kind)}
	if e.Kind == KindTransferIn {
		out.Lots = summarizeLots(e.Lots)
	}
	return out
}

// Only the owner learns that a transfer is one side of an internal transfer: for the spouse (who
// may see a shared receiving account but not the private sending one) the inherited lots are the
// transfer's lots, without their origin or the sending side's notes.

// transferView is what the caller learns of a transfer.
type transferView struct {
	Mine, Editable, Manual, Internal, FromPlan bool
	Currencies                                 []string
	Lots                                       []transferLotView
}

type transferLotView struct {
	TransferLot
	Inherited     bool       // owner only
	SourcePayslip *uuid.UUID // owner only
	Origin        string     // owner only: where an inherited lot's cost came from
}

func viewTransfer(e Event, sc scope.Scope) transferView {
	mine := e.OwnerID == sc.UserID
	out := transferView{Mine: mine, Editable: mine && !e.Internal(), Manual: e.IsManualTransfer(), Internal: mine && e.Internal(),
		FromPlan: mine && e.Internal() && e.FromPlan, Currencies: []string{"EUR"}, Lots: make([]transferLotView, len(e.Lots))}
	seen := map[string]bool{"EUR": true}
	if e.Instrument != nil {
		for _, c := range []string{e.Instrument.Currency, e.Currency} {
			if currencyPattern.MatchString(c) && !seen[c] {
				seen[c] = true
				out.Currencies = append(out.Currencies, c)
			}
		}
	}
	for i, l := range e.Lots {
		v := transferLotView{TransferLot: l, Inherited: mine && l.Inherited()}
		if l.Inherited() && !mine {
			v.Note = ""
		}
		if mine && l.SourcePayslipID != nil {
			id := *l.SourcePayslipID
			v.SourcePayslip = &id
		}
		if mine && l.Inherited() {
			v.Origin = l.OriginSource
		}
		out.Lots[i] = v
	}
	return out
}

// openLotView is an open lot valued at its position's price. Only the owner learns that a lot came
// from another of their IBKR accounts (and which event there first acquired it): the spouse sees a
// shared receiving account's internal lots as plain transferred units, without the sending side's
// notes, so nothing hints at a private account.
type openLotView struct {
	OpenLot
	HoldingDays             int
	Internal                bool       // owner only
	SourceEvent             *uuid.UUID // owner only
	Cost, Value, Unrealized *decimal.Decimal
}

func viewOpenLots(p Position, now time.Time, mine bool) []openLotView {
	out := make([]openLotView, len(p.Lots))
	today := dateOnly(now)
	for i, l := range p.Lots {
		v := openLotView{OpenLot: l, HoldingDays: max(int(today.Sub(dateOnly(l.Acquired)).Hours()/24), 0), Internal: mine && l.Internal}
		if l.Internal && !mine {
			v.Kind, v.Note = KindTransferIn, ""
		}
		if l.Internal && mine && l.SourceEvent != nil {
			src := *l.SourceEvent
			v.SourceEvent = &src
		}
		known := l.CostSource != CostUnknown
		if known {
			c := l.CostEUR
			v.Cost = &c
		}
		if p.PriceEUR != nil {
			value := p.PriceEUR.Mul(l.Quantity).Round(2)
			v.Value = &value
			if known {
				u := value.Sub(l.CostEUR)
				v.Unrealized = &u
			}
		}
		out[i] = v
	}
	return out
}

// ibkrOverview sums the connections up for one-line displays (overview, sources card): the one that
// needs attention, else the one that synced last (Lead, nil without connections); covered is the
// range every connection covers (nil when one has none).
type ibkrOverview struct {
	Lead     *IBKRConnection
	From, To *time.Time
}

// statusRank orders connection states by how much they need the owner.
func statusRank(c IBKRConnection) int {
	switch {
	case c.Status == IBKRNeedsToken:
		return 3
	case c.Status == IBKRError || c.ErrorCode != "":
		return 2
	}
	return 1
}

func overviewOf(cs []IBKRConnection) ibkrOverview {
	if len(cs) == 0 {
		return ibkrOverview{}
	}
	lead := cs[0]
	var from, to *time.Time
	for i, c := range cs {
		r, lr := statusRank(c), statusRank(lead)
		if r > lr || (r == lr && c.LastSyncAt != nil && (lead.LastSyncAt == nil || c.LastSyncAt.After(*lead.LastSyncAt))) {
			lead = c
		}
		if i == 0 || c.CoveredFrom == nil || (from != nil && c.CoveredFrom.After(*from)) {
			from = c.CoveredFrom
		}
		if i == 0 || c.CoveredTo == nil || (to != nil && c.CoveredTo.Before(*to)) {
			to = c.CoveredTo
		}
	}
	out := ibkrOverview{Lead: &lead}
	if from != nil && to != nil {
		out.From, out.To = from, to
	}
	return out
}

// ibkrAccountRef is an account a connection's query covers and the broker account the sync made.
type ibkrAccountRef struct {
	Ref     string
	Account *Account
}

func connectionAccounts(c IBKRConnection) []ibkrAccountRef {
	byRef := map[string]Account{}
	for _, a := range c.Accounts {
		byRef[a.AccountRef] = a
	}
	out := make([]ibkrAccountRef, len(c.AccountRefs))
	for i, ref := range c.AccountRefs {
		out[i] = ibkrAccountRef{Ref: ref}
		if a, ok := byRef[ref]; ok {
			out[i].Account = &a
		}
	}
	return out
}

// coveredRange is a connection's covered days, only when both ends are known.
func coveredRange(c IBKRConnection) (from, to *time.Time) {
	if c.CoveredFrom != nil && c.CoveredTo != nil {
		return c.CoveredFrom, c.CoveredTo
	}
	return nil, nil
}

// equatePlusBookable says whether CommitImport would book an allocations preview as it stands.
func equatePlusBookable(p EquatePlusPreview) bool {
	switch {
	case p.Transfer != nil:
		return p.Transfer.Date != nil && p.Transfer.ISIN != ""
	case p.Vest != nil:
		return p.Vest.Bookable() && vestPlanError(*p.Vest) == nil
	}
	return false
}

// planDateSource is a vest's or transfer's date source as both APIs name it.
func planDateSource(s string) string {
	if s == DateNone {
		return "none"
	}
	return s
}
