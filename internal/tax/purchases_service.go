package tax

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	purport "github.com/siriusfreak/lifeholder/internal/taxpurchases/port"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Use cases of the Purchases view (spec §8): the year's register with its tax view, a person's
// decision on a line (one transaction: line, item, asset), bulk decisions by merchant, merchant
// memory and re-classification.

// RefResolver turns record keys into titled in-app links in the caller's scope (refs.Registry,
// late-bound in main). Keys the caller may not see are absent from the result.
type RefResolver interface {
	Resolve(ctx context.Context, tx pgx.Tx, keys []refs.Key) ([]refs.Ref, error)
}

// ExtractionShare lets the owner share the receipt behind an accepted item (mail/port).
type ExtractionShare interface {
	ShareExtraction(ctx context.Context, s scope.Scope, id uuid.UUID, v scope.Visibility) error
}

// ErrAlreadyInReturn: the payment behind a line already backs an item of the same family (I7).
var ErrAlreadyInReturn = errors.New("tax: this payment is already in the return")

// Why a line cannot be accepted; each is an ErrInvalid with its own problem code, so the UI says
// the reason instead of "invalid request".
var (
	ErrLineNotDeductible = fmt.Errorf("%w: the line's category is not deductible", ErrInvalid)
	ErrLineNeedsEUR      = fmt.Errorf("%w: enter the EUR amount first", ErrInvalid)
	ErrLineUnpaid        = fmt.Errorf("%w: not paid", ErrInvalid)
	ErrLineRefunded      = fmt.Errorf("%w: refunded", ErrInvalid)
	// ErrLineConfirmWorkUse: the default 100 % of furniture or a peripheral needs the person's
	// «≥ 90 % for work» confirmation, which the accept carries as an explicit work_share.
	ErrLineConfirmWorkUse = fmt.Errorf("%w: confirm the work share (at least 90 %% for work) first", ErrInvalid)
)

// DuplicateError names the item that already holds the payment (uuid.Nil when only the household
// index knows it).
type DuplicateError struct{ ItemID uuid.UUID }

func (e *DuplicateError) Error() string { return ErrAlreadyInReturn.Error() + ": " + e.ItemID.String() }

func (e *DuplicateError) Unwrap() error { return ErrAlreadyInReturn }

// WithRefs sets the evidence resolver and the receipt sharer.
func (s *Service) WithRefs(r RefResolver, share ExtractionShare) *Service {
	s.refs, s.sharer = r, share
	return s
}

// resolveEvidence fills title and link of evidence the caller may see and marks the rest hidden
// (only where a resolver knows the kind; an unknown kind stays as it is). The owner's display name
// goes with a hidden entry («из почты Anna»).
func (s *Service) resolveEvidence(ctx context.Context, tx pgx.Tx, links []*EvidenceLink) error {
	if s.refs == nil || len(links) == 0 {
		return nil
	}
	byKind := map[string][]refs.Key{}
	var kinds []string
	for _, l := range links {
		if _, ok := byKind[l.Kind]; !ok {
			kinds = append(kinds, l.Kind)
		}
		byKind[l.Kind] = append(byKind[l.Kind], refs.Key{Kind: l.Kind, ID: l.ToID})
	}
	found := map[refs.Key]refs.Ref{}
	known := map[string]bool{}
	for _, k := range kinds {
		rs, err := s.refs.Resolve(ctx, tx, byKind[k])
		if errors.Is(err, refs.ErrUnknownKind) {
			continue
		}
		if err != nil {
			return err
		}
		known[k] = true
		for _, r := range rs {
			found[r.Key()] = r
		}
	}
	members, err := listMembers(ctx, tx)
	if err != nil {
		return err
	}
	names := map[uuid.UUID]string{}
	for _, m := range members {
		names[m.ID] = m.DisplayName
	}
	for _, l := range links {
		l.OwnerName = names[l.OwnerID]
		if !known[l.Kind] {
			continue
		}
		if r, ok := found[refs.Key{Kind: l.Kind, ID: l.ToID}]; ok {
			l.Title, l.URL = r.Title, r.URL
		} else {
			l.Hidden = true
		}
	}
	return nil
}

// resolveItems resolves the evidence of items in place and drops the register ids (purchase
// line, insurance) the caller cannot see: a shared item of the spouse's private purchase carries
// no id of it (hidden evidence never carries an id).
func (s *Service) resolveItems(ctx context.Context, tx pgx.Tx, items []Item) error {
	var links []*EvidenceLink
	var lineIDs, insIDs []uuid.UUID
	for i := range items {
		for j := range items[i].Evidence {
			links = append(links, &items[i].Evidence[j])
		}
		if items[i].PurchaseLineID != nil {
			lineIDs = append(lineIDs, *items[i].PurchaseLineID)
		}
		if items[i].InsuranceID != nil {
			insIDs = append(insIDs, *items[i].InsuranceID)
		}
	}
	visible := map[uuid.UUID]bool{}
	for _, q := range []struct {
		read func(context.Context, pgx.Tx, []uuid.UUID) ([]uuid.UUID, error)
		ids  []uuid.UUID
	}{{s.purchases.VisibleLineIDs, lineIDs}, {s.insurance.VisibleIDs, insIDs}} {
		if len(q.ids) == 0 {
			continue
		}
		ids, err := q.read(ctx, tx, q.ids)
		if err != nil {
			return err
		}
		for _, id := range ids {
			visible[id] = true
		}
	}
	for i := range items {
		if id := items[i].PurchaseLineID; id != nil && !visible[*id] {
			items[i].PurchaseLineID = nil
		}
		if id := items[i].InsuranceID; id != nil && !visible[*id] {
			items[i].InsuranceID = nil
		}
	}
	return s.resolveEvidence(ctx, tx, links)
}

// paramsNear returns the parameters of year, else of the nearest supported year (the GWG limit
// and the like for a line whose year has none).
func paramsNear(year int) Params {
	if p, ok := ParamsFor(year); ok {
		return p
	}
	ys := SupportedYears()
	best := ys[0]
	for _, y := range ys {
		if abs(y-year) < abs(best-year) {
			best = y
		}
	}
	p, _ := ParamsFor(best)
	return p
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// loadLine reads a visible line with its purchase (members and lines) for update.
func (s *Service) loadLine(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Purchase, PurchaseLine, error) {
	l, err := s.purchases.GetPurchaseLine(ctx, tx, id, true)
	if err != nil {
		return Purchase{}, PurchaseLine{}, err
	}
	ps, err := s.purchases.ListPurchases(ctx, tx, PurchaseQuery{IDs: []uuid.UUID{l.PurchaseID}, WithDetail: true})
	if err != nil {
		return Purchase{}, PurchaseLine{}, err
	}
	if len(ps) != 1 {
		return Purchase{}, PurchaseLine{}, ErrNotFound
	}
	return ps[0], l, nil
}

// lineCalcTx computes a stored line's tax view inside a transaction. A line of a class decided
// over several lines (telecom monthly cap, the year's tax advice total) reads the caller's visible
// register around it, so its item says what the rules suggested.
func (s *Service) lineCalcTx(ctx context.Context, tx pgx.Tx, p Purchase, l PurchaseLine) (LineCalc, error) {
	rec, err := s.purchases.MerchantRecurring(ctx, tx, p.MerchantNorm)
	if err != nil {
		return LineCalc{}, err
	}
	lc := calcLine(p, l, rec, paramsNear(p.PaidOn.Year()))
	if !classGroupClass(l) || !lc.Category.IsWK() {
		return lc, nil
	}
	viewer, err := viewerID(ctx, tx)
	if err != nil {
		return LineCalc{}, err
	}
	y := p.PaidOn.Year()
	ps, err := s.purchases.ListPurchases(ctx, tx, PurchaseQuery{FromYear: y - 1, ToYear: y + 1, WithDetail: true})
	if err != nil {
		return LineCalc{}, err
	}
	return classLineCalc(ps, p, l, lc, viewer), nil
}

// registerCalc is lineCalcTx for many stored lines at once, while the register does not change
// (the refresh's resync of accepted items): one query for the merchants' recurrence and one
// register read and class pass per paid year, where lineCalcTx per line reads the whole
// three-year register again for every telecom or tax advice line (O(lines × register)).
type registerCalc struct {
	st        purport.Store
	viewer    uuid.UUID
	recurring map[string]bool
	tx        pgx.Tx
	byYear    map[int]map[uuid.UUID]LineCalc
}

func (s *Service) newRegisterCalc(ctx context.Context, tx pgx.Tx) (*registerCalc, error) {
	r := &registerCalc{st: s.purchases, recurring: map[string]bool{}, tx: tx, byYear: map[int]map[uuid.UUID]LineCalc{}}
	var err error
	if r.viewer, err = viewerID(ctx, tx); err != nil {
		return nil, err
	}
	if r.recurring, err = s.purchases.RecurringMerchants(ctx, tx); err != nil {
		return nil, err
	}
	return r, nil
}

// calc is s.lineCalcTx(ctx, tx, p, l) for a stored line l of the stored purchase p.
func (r *registerCalc) calc(ctx context.Context, p Purchase, l PurchaseLine) (LineCalc, error) {
	lc := calcLine(p, l, r.recurring[p.MerchantNorm], paramsNear(p.PaidOn.Year()))
	if !classGroupClass(l) || !lc.Category.IsWK() {
		return lc, nil
	}
	y := p.PaidOn.Year()
	reg, ok := r.byYear[y]
	if !ok {
		ps, err := r.st.ListPurchases(ctx, r.tx, PurchaseQuery{FromYear: y - 1, ToYear: y + 1, WithDetail: true})
		if err != nil {
			return LineCalc{}, err
		}
		reg = map[uuid.UUID]LineCalc{}
		for _, rl := range registerLines(ps, r.viewer, paramsNear(y)) {
			if classGroupClass(rl.L) {
				reg[rl.L.ID] = rl.C
			}
		}
		r.byYear[y] = reg
	}
	if rc, ok := reg[l.ID]; ok {
		lc.Share, lc.ShareDefault, lc.ConfirmWorkUse = rc.Share, rc.ShareDefault, rc.ConfirmWorkUse
		lc.Deductible, lc.CapCut, lc.AdviceYear, lc.CapDraws = rc.Deductible, rc.CapCut, rc.AdviceYear, rc.CapDraws
	}
	return lc, nil
}

// classLineCalc puts the line (as given, maybe not stored yet) into the register ps and returns its
// tax view after the class rules; lc is its single-line view.
func classLineCalc(ps []Purchase, p Purchase, l PurchaseLine, lc LineCalc, viewer uuid.UUID) LineCalc {
	found := false
	for i := range ps {
		if ps[i].ID != p.ID {
			continue
		}
		found = true
		q := p
		q.Lines = slices.Clone(p.Lines)
		replaced := false
		for j := range q.Lines {
			if q.Lines[j].ID == l.ID {
				q.Lines[j], replaced = l, true
			}
		}
		if !replaced {
			q.Lines = append(q.Lines, l)
		}
		ps[i] = q
	}
	if !found {
		q := p
		q.Lines = []PurchaseLine{l}
		ps = append(ps, q)
	}
	for _, rl := range registerLines(ps, viewer, paramsNear(p.PaidOn.Year())) {
		if rl.L.ID == l.ID {
			lc.Share, lc.ShareDefault, lc.ConfirmWorkUse = rl.C.Share, rl.C.ShareDefault, rl.C.ConfirmWorkUse
			lc.Deductible, lc.CapCut, lc.AdviceYear, lc.CapDraws = rl.C.Deductible, rl.C.CapCut, rl.C.AdviceYear, rl.C.CapDraws
			return lc
		}
	}
	return lc
}

// syncOpts are the owner's sharing choices on a decision.
type syncOpts struct {
	shareToHousehold *bool
	// calc is the line's tax view when the caller computed it already (registerCalc).
	calc *LineCalc
}

// syncLineItem makes the line's item and asset follow its decision (spec §8 PATCH: one
// transaction). accepted ⇒ a confirmed item in the line's tax year (plus an asset for linear AfA);
// pending ⇒ the item goes back to suggested; a reject-like decision rejects it.
func (s *Service) syncLineItem(ctx context.Context, tx pgx.Tx, sc scope.Scope, p Purchase, l PurchaseLine, o syncOpts) (*Item, error) {
	var lc LineCalc
	if o.calc != nil {
		lc = *o.calc
	} else {
		var err error
		if lc, err = s.lineCalcTx(ctx, tx, p, l); err != nil {
			return nil, err
		}
	}
	items, err := itemsByLine(ctx, tx, l.ID)
	if err != nil {
		return nil, err
	}
	var cur *Item
	for i := range items {
		if items[i].Origin != "rule:R018" && items[i].AssetID == nil {
			cur = &items[i]
			break
		}
	}
	asset, err := s.purchases.AssetByLine(ctx, tx, l.ID)
	hasAsset := err == nil
	if err != nil && !isNotFound(err) {
		return nil, err
	}
	dropAsset := func() error {
		if hasAsset && asset.OwnerID == sc.UserID {
			return s.purchases.DeleteAsset(ctx, tx, asset.ID)
		}
		return nil
	}
	if l.Decision != DecisionAccepted {
		if err := dropAsset(); err != nil {
			return nil, err
		}
		if cur == nil {
			return nil, nil
		}
		want := ItemSuggested
		if rejectLike(l.Decision) {
			want = ItemRejected
		}
		if cur.Status != want {
			cur.Status = want
			if err := rewriteItem(ctx, tx, *cur); err != nil {
				return nil, err
			}
			if err := s.publish(ctx, tx, sc, KindItemChanged, SubjectItem, cur.ID, cur.Visibility, "user", nil); err != nil {
				return nil, err
			}
		}
		return cur, nil
	}
	switch {
	case lc.Category == "":
		return nil, ErrLineNotDeductible
	case !lc.KnownAmount:
		return nil, ErrLineNeedsEUR
	case lc.Has(LineFlagUnpaid):
		return nil, ErrLineUnpaid
	case !lc.Base.IsPositive():
		return nil, ErrLineRefunded
	}
	if lc.Category == CatKrankheit && p.OwnerID != sc.UserID {
		return nil, ErrForbidden // §9.36: only the owner accepts a medical line (else a second private item)
	}
	want := lineItem(p, l, lc)
	want.Status = ItemConfirmed
	if cur != nil {
		want.Visibility = cur.Visibility
	}
	if o.shareToHousehold != nil {
		if l.OwnerID != sc.UserID {
			return nil, ErrForbidden
		}
		want.Visibility = scope.Private
		if *o.shareToHousehold {
			want.Visibility = scope.Household
		}
	}
	if want.Visibility == scope.Household && l.Visibility != scope.Household && l.OwnerID != sc.UserID {
		return nil, ErrForbidden
	}
	y, _, err := ensureYear(ctx, tx, sc, lc.TaxYear)
	if err != nil {
		return nil, err
	}
	// I7: the same payment in the same family from another source (another purchase, the spouse's
	// bank-only purchase, a subscription or insurance item) answers 409.
	others, err := itemsByPayment(ctx, tx, y.ID, CategoryFamily(want.Category), paymentPrefixes(p))
	if err != nil {
		return nil, err
	}
	own := map[uuid.UUID]bool{}
	for _, x := range p.Lines {
		own[x.ID] = true
	}
	for _, it := range others {
		if it.PurchaseLineID != nil && own[*it.PurchaseLineID] {
			continue
		}
		return nil, &DuplicateError{ItemID: it.ID}
	}
	// §9.34: the labour of a parsed Nebenkostenabrechnung already in the return as an R080 item is
	// the same payment as a §35a line of the statement's purchase (the R080 item has no payment key).
	if want.Category.Is35a() {
		if id, err := confirmedNKItemOn(ctx, tx, y.ID, p); err != nil {
			return nil, err
		} else if id != uuid.Nil {
			return nil, &DuplicateError{ItemID: id}
		}
	}
	var out Item
	if cur != nil && cur.YearID == y.ID {
		want.ID, want.Origin, want.OriginKey = cur.ID, cur.Origin, cur.OriginKey
		if err := rewriteItem(ctx, tx, want); err != nil {
			return nil, err
		}
		if cur.Visibility != want.Visibility {
			if err := setItemEvidenceVisibility(ctx, tx, cur.ID, want.Visibility); err != nil {
				return nil, err
			}
		}
		out = want
	} else {
		if cur != nil {
			// The tax year moved (delivery date, method): the old year's item goes.
			if cur.OwnerID == sc.UserID {
				if err := deleteOwnItem(ctx, tx, cur.ID); err != nil {
					return nil, err
				}
			} else {
				cur.Status = ItemRejected
				if err := rewriteItem(ctx, tx, *cur); err != nil {
					return nil, err
				}
			}
		}
		id, created, err := newRegisterItem(ctx, tx, sc, y.ID, want)
		if err != nil {
			return nil, err
		}
		if !created {
			return nil, &DuplicateError{}
		}
		want.ID = id
		out = want
	}
	for _, ev := range purchaseEvidence(p) {
		if _, _, err := insertEvidence(ctx, tx, sc, out.Visibility, out.ID, EvidenceKey{Kind: ev.Kind, ID: ev.ID}, ev.Role); err != nil {
			return nil, err
		}
	}
	if lc.Method == DeprLinear {
		a := Asset{Visibility: out.Visibility, LineID: uid(l.ID), Description: truncate(lineDescription(p, l, LineCalc{}), 300),
			AcquiredOn: lc.AcquiredOn, CostEUR: lc.Base, WorkShare: lc.Share, UsefulLifeMonths: lc.Life}
		a.PersonUserID = p.OwnerID
		if out.PersonUserID != nil {
			a.PersonUserID = *out.PersonUserID
		}
		if hasAsset {
			a.ID, a.DisposedOn = asset.ID, asset.DisposedOn
		}
		if _, err := s.purchases.UpsertAsset(ctx, tx, sc, a); err != nil {
			return nil, err
		}
	} else if err := dropAsset(); err != nil {
		return nil, err
	}
	if err := s.publish(ctx, tx, sc, KindItemChanged, SubjectItem, out.ID, out.Visibility, "user", nil); err != nil {
		return nil, err
	}
	return &out, nil
}

// LinePatch is a person's change to a purchase line; nil fields stay.
type LinePatch struct {
	Decision         *LineDecision
	Category         *LineCategory
	Subcategory      *string
	WorkShare        *decimal.Decimal
	PrivateUse       *bool
	PersonUserID     *uuid.UUID
	AmountEUR        *decimal.Decimal
	LabourEUR        *decimal.Decimal
	Depreciation     *string
	UsefulLifeMonths *int
	ShareToHousehold *bool
	ShareReceipt     *bool
}

var subcategoryRe = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)

func (p LinePatch) validate() error {
	switch {
	case p.Decision != nil && !p.Decision.Valid():
		return fmt.Errorf("%w: decision", ErrInvalid)
	case p.Category != nil && (!p.Category.Valid() || *p.Category == LineUnclassified):
		return fmt.Errorf("%w: category", ErrInvalid)
	case p.Subcategory != nil && *p.Subcategory != "" && !subcategoryRe.MatchString(*p.Subcategory):
		return fmt.Errorf("%w: subcategory", ErrInvalid)
	case p.WorkShare != nil && (p.WorkShare.IsNegative() || p.WorkShare.GreaterThan(decimal.NewFromInt(1))):
		return fmt.Errorf("%w: work share", ErrInvalid)
	case p.AmountEUR != nil && (!p.AmountEUR.IsPositive() || p.AmountEUR.GreaterThan(decimal.NewFromInt(1_000_000))):
		return fmt.Errorf("%w: amount", ErrInvalid)
	case p.LabourEUR != nil && p.LabourEUR.IsNegative():
		return fmt.Errorf("%w: labour", ErrInvalid)
	case p.Depreciation != nil && *p.Depreciation != "" && !slices.Contains([]string{DeprImmediate, DeprGWG, DeprOneYear, DeprLinear}, *p.Depreciation):
		return fmt.Errorf("%w: depreciation", ErrInvalid)
	case p.UsefulLifeMonths != nil && (*p.UsefulLifeMonths < 12 || *p.UsefulLifeMonths > 600):
		return fmt.Errorf("%w: useful life", ErrInvalid)
	}
	return nil
}

// applyLinePatch changes a loaded line in one transaction and syncs its item.
func (s *Service) applyLinePatch(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, pt LinePatch) (Purchase, PurchaseLine, error) {
	p, l, err := s.loadLine(ctx, tx, id)
	if err != nil {
		return p, l, err
	}
	mine := l.OwnerID == sc.UserID
	if (pt.ShareToHousehold != nil || pt.ShareReceipt != nil || pt.AmountEUR != nil) && !mine {
		return p, l, ErrForbidden
	}
	if !mine && (l.Class.Category == LineKrankheit || (pt.Category != nil && *pt.Category == LineKrankheit)) {
		return p, l, ErrForbidden // medical lines are their owner's alone (§9.36): no spouse decision, no second item
	}
	if pt.AmountEUR != nil {
		if err := s.purchases.SetLineAmount(ctx, tx, l.ID, pt.AmountEUR.Round(2)); err != nil {
			return p, l, err
		}
	}
	if pt.Category != nil || pt.Subcategory != nil {
		c := l.Class
		if pt.Category != nil {
			c.Category = *pt.Category
			if pt.Subcategory == nil {
				c.Subcategory = ""
			}
		}
		if pt.Subcategory != nil {
			c.Subcategory = *pt.Subcategory
		}
		c.Confidence, c.Classifier, c.Version, c.Reason = conf("1"), classifierUser, classVersion, ""
		if _, err := s.purchases.SetLineClass(ctx, tx, l.ID, c); err != nil {
			return p, l, err
		}
	}
	v := LineVerdict{Decision: l.Decision, PersonUserID: l.PersonUserID, WorkShare: l.WorkShare,
		Depreciation: l.Depreciation, UsefulLifeMonths: l.UsefulLifeMonth, LabourEUR: l.LabourEUR}
	if pt.Decision != nil {
		v.Decision = *pt.Decision
	}
	if pt.PrivateUse != nil {
		if *pt.PrivateUse {
			v.Decision = DecisionPrivate
		} else if v.Decision == DecisionPrivate {
			v.Decision = DecisionPending
		}
	}
	if pt.PersonUserID != nil {
		members, err := listMembers(ctx, tx)
		if err != nil {
			return p, l, err
		}
		if !slices.ContainsFunc(members, func(m member) bool { return m.ID == *pt.PersonUserID }) {
			return p, l, ErrNotAMember
		}
		v.PersonUserID = pt.PersonUserID
	}
	if pt.WorkShare != nil {
		v.WorkShare = pt.WorkShare
	}
	if pt.Depreciation != nil {
		v.Depreciation = *pt.Depreciation
	}
	if pt.UsefulLifeMonths != nil {
		v.UsefulLifeMonths = pt.UsefulLifeMonths
	}
	if pt.LabourEUR != nil {
		v.LabourEUR = pt.LabourEUR
	}
	if err := s.purchases.SetLineVerdict(ctx, tx, l.ID, sc.UserID, s.clock.Now(), v); err != nil {
		return p, l, err
	}
	if p, l, err = s.loadLine(ctx, tx, id); err != nil {
		return p, l, err
	}
	// A line moved out of the deductible categories cannot stay accepted.
	if l.Decision == DecisionAccepted && lineItemCategory(l.Class.Category) == "" {
		v.Decision = DecisionRejected
		if err := s.purchases.SetLineVerdict(ctx, tx, l.ID, sc.UserID, s.clock.Now(), v); err != nil {
			return p, l, err
		}
		l.Decision = DecisionRejected
	}
	_, err = s.syncLineItem(ctx, tx, sc, p, l, syncOpts{shareToHousehold: pt.ShareToHousehold})
	return p, l, err
}

// UpdatePurchaseLine applies a person's change to a line: decision, class, share, person,
// depreciation, labour, an EUR amount (owner), sharing the item into the joint return (owner) and
// sharing the receipt itself (owner; mail's own share, the email never becomes visible).
func (s *Service) UpdatePurchaseLine(ctx context.Context, sc scope.Scope, id uuid.UUID, pt LinePatch) (PurchaseLineView, error) {
	if err := pt.validate(); err != nil {
		return PurchaseLineView{}, err
	}
	var p Purchase
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if pt.Decision != nil && *pt.Decision == DecisionAccepted && pt.WorkShare == nil {
			p0, l0, err := s.loadLine(ctx, tx, id)
			if err != nil {
				return err
			}
			if l0.Decision != DecisionAccepted && l0.WorkShare == nil {
				lc, err := s.lineCalcTx(ctx, tx, p0, l0)
				if err != nil {
					return err
				}
				if lc.ConfirmWorkUse {
					return ErrLineConfirmWorkUse
				}
			}
		}
		var l PurchaseLine
		var err error
		if p, l, err = s.applyLinePatch(ctx, tx, sc, id, pt); err != nil {
			return err
		}
		years := map[int]bool{}
		if err := s.addLineYears(ctx, tx, years, p, l, s.clock.Now()); err != nil {
			return err
		}
		return s.queueEvaluateSet(ctx, tx, sc, years)
	})
	if err != nil {
		return PurchaseLineView{}, err
	}
	if pt.ShareReceipt != nil && *pt.ShareReceipt {
		if s.sharer == nil {
			return PurchaseLineView{}, fmt.Errorf("%w: sharing receipts is not available", ErrInvalid)
		}
		for _, m := range p.Members {
			if m.SubjectKind == memberExtraction && m.OwnerID == sc.UserID && m.Visibility != scope.Household {
				if err := s.sharer.ShareExtraction(ctx, sc, m.SubjectID, scope.Household); err != nil {
					return PurchaseLineView{}, err
				}
			}
		}
	}
	return s.PurchaseLine(ctx, sc, id)
}

// PurchaseLine returns one visible line with its tax view and evidence.
func (s *Service) PurchaseLine(ctx context.Context, sc scope.Scope, id uuid.UUID) (PurchaseLineView, error) {
	var out PurchaseLineView
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		p, l, err := s.loadLine(ctx, tx, id)
		if err != nil {
			return err
		}
		lc, err := s.lineCalcTx(ctx, tx, p, l)
		if err != nil {
			return err
		}
		items, err := itemsByLine(ctx, tx, l.ID)
		if err != nil {
			return err
		}
		views := []PurchaseLineView{{Purchase: p, Line: l, Calc: lc}}
		for _, it := range items {
			if it.AssetID == nil && it.Origin != "rule:R018" {
				views[0].Item = &it
				break
			}
		}
		if err := s.resolveLineEvidence(ctx, tx, views); err != nil {
			return err
		}
		out = views[0]
		return nil
	})
	return out, err
}

// PurchaseLineView is a line as the Purchases view shows it.
type PurchaseLineView struct {
	Purchase Purchase
	Line     PurchaseLine
	Calc     LineCalc
	Item     *Item // the line's item (any year), nil = none
	Evidence []EvidenceLink
	// Dup links the copies of one payment (§9.83); zero when the purchase has none.
	Dup LineDup
}

// resolveLineEvidence fills the evidence of line views from their purchase members.
func (s *Service) resolveLineEvidence(ctx context.Context, tx pgx.Tx, views []PurchaseLineView) error {
	var links []*EvidenceLink
	for i := range views {
		views[i].Evidence = nil
		for _, ev := range purchaseEvidence(views[i].Purchase) {
			views[i].Evidence = append(views[i].Evidence, EvidenceLink{OwnerID: views[i].Purchase.OwnerID, Kind: ev.Kind,
				ToID: ev.ID, Role: ev.Role})
		}
	}
	for i := range views {
		for j := range views[i].Evidence {
			links = append(links, &views[i].Evidence[j])
		}
	}
	return s.resolveEvidence(ctx, tx, links)
}

// PurchaseFilter selects the lines of the Purchases view.
type PurchaseFilter struct {
	Decision      string // pending | accepted | rejected | uncertain | all ("" = all)
	Category      string
	Person        *uuid.UUID
	Merchant      string
	Query         string
	MinConfidence *decimal.Decimal
	IncludeNone   bool
}

// PurchaseOverview is the Purchases view of a year.
type PurchaseOverview struct {
	Year     int
	Lines    []PurchaseLineView
	Persons  []PauschbetragView
	Backfill BackfillState
}

// BackfillState says whether the caller's register was built and how much waits for the LLM.
type BackfillState struct {
	State        string // none | pending | classifying | ready
	Unclassified int
}

func (f PurchaseFilter) match(v PurchaseLineView) bool {
	l, lc := v.Line, v.Calc
	if !f.IncludeNone && (l.Class.Category == LineNone || lc.Has(LineFlagInSubscription)) && f.Category == "" {
		return false
	}
	switch f.Decision {
	case "pending":
		if l.Decision != DecisionPending || lc.Has(LineFlagLowConfidence) {
			return false
		}
	case "accepted":
		if l.Decision != DecisionAccepted {
			return false
		}
	case "rejected":
		if !rejectLike(l.Decision) {
			return false
		}
	case "uncertain":
		if l.Decision != DecisionPending || !lc.Has(LineFlagLowConfidence) {
			return false
		}
	}
	if f.Category != "" && string(l.Class.Category) != f.Category {
		return false
	}
	if f.Person != nil {
		p := linePerson(v.Purchase, l, lc)
		if p == nil || *p != *f.Person {
			return false
		}
	}
	if f.Merchant != "" && v.Purchase.MerchantNorm != f.Merchant {
		return false
	}
	if f.MinConfidence != nil && l.Class.Confidence != nil && l.Class.Confidence.LessThan(*f.MinConfidence) {
		return false
	}
	if q := strings.ToLower(strings.TrimSpace(f.Query)); q != "" {
		if !strings.Contains(strings.ToLower(l.Description), q) && !strings.Contains(strings.ToLower(v.Purchase.Merchant), q) {
			return false
		}
	}
	return true
}

// PurchasesOverview lists the year's register lines in the caller's scope with their tax view
// and the per-person comparison with the Pauschbetrag. A line belongs to the year of its tax year
// (deductible categories) or of its payment (the rest); the spouse's bank-only purchase that the
// caller's own purchase covers is left out (§6.4). persons[] counts only what the caller sees.
func (s *Service) PurchasesOverview(ctx context.Context, sc scope.Scope, year int, f PurchaseFilter) (PurchaseOverview, error) {
	snap, err := s.Snapshot(ctx, sc, year)
	if err != nil {
		return PurchaseOverview{}, err
	}
	rc := NewRuleContext(snap)
	out := PurchaseOverview{Year: year, Persons: rc.Pauschbetrag()}
	byLine := map[uuid.UUID]*Item{}
	for i := range snap.Items {
		it := &snap.Items[i]
		if it.PurchaseLineID != nil && it.AssetID == nil && it.Origin != "rule:R018" {
			if prev, ok := byLine[*it.PurchaseLineID]; !ok || prev.Status == ItemRejected {
				byLine[*it.PurchaseLineID] = it
			}
		}
	}
	for _, rl := range rc.lines {
		inYear := rl.C.TaxYear == year
		if rl.C.Category == "" {
			inYear = rl.P.Year == year
		}
		if !inYear {
			continue
		}
		v := PurchaseLineView{Purchase: *rl.P, Line: rl.L, Calc: rl.C, Item: byLine[rl.L.ID]}
		v.Dup = lineDupOf(rc.dupGroups, rl.P)
		if f.match(v) {
			out.Lines = append(out.Lines, v)
		}
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := s.resolveLineEvidence(ctx, tx, out.Lines); err != nil {
			return err
		}
		confirmed, err := backfillConfirmed(ctx, tx, year)
		if err != nil {
			return err
		}
		n, err := s.purchases.CountUnclassified(ctx, tx, classVersion, []int{year})
		if err != nil {
			return err
		}
		var stored int
		if !confirmed {
			if stored, err = s.purchases.CountOwnPurchases(ctx, tx, year); err != nil {
				return err
			}
		}
		out.Backfill = backfillState(confirmed, stored, n, s.classify.Enabled && s.extractor != nil)
		return nil
	})
	return out, err
}

// backfillState: until the owner confirmed this year's estimate the backfill is offered. An empty
// register has not been collected yet («none»); one the nightly refresh already built ("stored"
// purchases) only waits for the LLM classification of its unclassified lines («pending»), and with
// none of those nothing waits.
func backfillState(confirmed bool, stored, unclassified int, classifyOn bool) BackfillState {
	out := BackfillState{State: "ready", Unclassified: unclassified}
	switch {
	case !confirmed && stored == 0:
		out.State = "none"
	case !confirmed && unclassified > 0:
		out.State = "pending"
	case confirmed && unclassified > 0 && classifyOn:
		out.State = "classifying"
	}
	return out
}

// BulkInput is a decision on every eligible line of one merchant in a year.
type BulkInput struct {
	MerchantNorm     string
	Action           string // accept | reject | ignore_merchant
	Category         *LineCategory
	Subcategory      *string
	WorkShare        *decimal.Decimal
	Remember         bool
	AutoAcceptFuture bool
}

// BulkResult counts the lines changed and names the ones a bulk accept left for a person.
type BulkResult struct {
	Changed int
	Skipped []uuid.UUID
}

// BulkPurchases applies one decision to a merchant's undecided lines of the year. Items keep the
// line's visibility: a private line never enters the household return by a bulk accept (I5). An
// accept skips lines that need a person's look (Klarna/PayPal §35a, no EUR amount, possible
// duplicate, part of a subscription, uncertain) and returns them.
func (s *Service) BulkPurchases(ctx context.Context, sc scope.Scope, year int, b BulkInput) (BulkResult, error) {
	if _, err := s.system(year); err != nil {
		return BulkResult{}, err
	}
	if !merchantNormRe.MatchString(b.MerchantNorm) {
		return BulkResult{}, fmt.Errorf("%w: merchant", ErrInvalid)
	}
	switch b.Action {
	case "accept", "reject", "ignore_merchant":
	default:
		return BulkResult{}, fmt.Errorf("%w: action", ErrInvalid)
	}
	if b.Category != nil && lineItemCategory(*b.Category) == "" {
		return BulkResult{}, fmt.Errorf("%w: category", ErrInvalid)
	}
	if b.WorkShare != nil && (b.WorkShare.IsNegative() || b.WorkShare.GreaterThan(decimal.NewFromInt(1))) {
		return BulkResult{}, fmt.Errorf("%w: work share", ErrInvalid)
	}
	var res BulkResult
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		res = BulkResult{}
		ps, err := s.purchases.ListPurchases(ctx, tx, PurchaseQuery{FromYear: year - 1, ToYear: year + 1, WithDetail: true})
		if err != nil {
			return err
		}
		var accepted []LineClass
		years := map[int]bool{}       // the years the decided lines reach, evaluated once at the end
		groups := duplicateGroups(ps) // copies of one payment (§9.83)
		for _, rl := range registerLines(ps, sc.UserID, paramsNear(year)) {
			if rl.P.MerchantNorm != b.MerchantNorm || rl.L.Decision != DecisionPending {
				continue
			}
			if rl.C.TaxYear != year && !(rl.C.Category == "" && rl.P.Year == year) {
				continue
			}
			pt := LinePatch{}
			switch b.Action {
			case "accept":
				pt.Decision = ptr(DecisionAccepted)
				pt.Category, pt.Subcategory, pt.WorkShare = b.Category, b.Subcategory, b.WorkShare
				lc := rl.C
				if b.Category != nil {
					// A category the person chose is no longer uncertain.
					l := rl.L
					l.Class = LineClass{Category: *b.Category, Classifier: classifierUser, Confidence: conf("1")}
					if b.Subcategory != nil {
						l.Class.Subcategory = *b.Subcategory
					}
					lc = calcLine(*rl.P, l, false, paramsNear(year))
				}
				// ≥ 90 % work use of a computer or phone needs the person's own confirmation
				// (spec §3.3): a bulk accept without an explicit share leaves it for them.
				if !lc.Suggestable(false) || (lc.ConfirmWorkUse && b.WorkShare == nil) || dupBulkBlocked(groups, *rl.P) {
					res.Skipped = append(res.Skipped, rl.L.ID)
					continue
				}
			default:
				pt.Decision = ptr(DecisionRejected)
			}
			if _, l, err := s.applyLinePatchSavepoint(ctx, tx, sc, rl.L.ID, pt); err != nil {
				var dup *DuplicateError
				if errors.As(err, &dup) || errors.Is(err, ErrInvalid) || errors.Is(err, ErrForbidden) {
					res.Skipped = append(res.Skipped, rl.L.ID)
					continue
				}
				return err
			} else if b.Action == "accept" {
				accepted = append(accepted, l.Class)
			}
			res.Changed++
			if err := s.addLineYears(ctx, tx, years, *rl.P, rl.L, s.clock.Now()); err != nil {
				return err
			}
		}
		if err := s.queueEvaluateSet(ctx, tx, sc, years); err != nil {
			return err
		}
		if !b.Remember && b.Action != "ignore_merchant" {
			return nil
		}
		pref := PurchasePref{MerchantNorm: b.MerchantNorm, Action: "ignore", Category: LineNone}
		if b.Action == "accept" {
			pref = PurchasePref{MerchantNorm: b.MerchantNorm, Action: "classify", WorkShare: b.WorkShare,
				AutoAccept: b.AutoAcceptFuture}
			switch {
			case b.Category != nil:
				pref.Category = *b.Category
				if b.Subcategory != nil {
					pref.Subcategory = *b.Subcategory
				}
			case len(accepted) > 0:
				pref.Category, pref.Subcategory = accepted[0].Category, accepted[0].Subcategory
			default:
				return nil // nothing to learn from
			}
		}
		_, err = s.purchases.UpsertPurchasePref(ctx, tx, sc, pref)
		return err
	})
	return res, err
}

var merchantNormRe = regexp.MustCompile(`^[a-z0-9._-]{1,80}$`)

// applyLinePatchSavepoint applies a patch inside a savepoint: a refused line (a duplicate payment)
// does not abort the bulk transaction.
func (s *Service) applyLinePatchSavepoint(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, pt LinePatch) (Purchase, PurchaseLine, error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return Purchase{}, PurchaseLine{}, err
	}
	p, l, err := s.applyLinePatch(ctx, sp, sc, id, pt)
	if err != nil {
		_ = sp.Rollback(ctx)
		return p, l, err
	}
	return p, l, sp.Commit(ctx)
}

// autoAccept accepts the caller's undecided lines of merchants they opted into (auto_accept
// preference) after a refresh. It keeps the line's visibility (I5) and skips lines that need a
// person's look, like a bulk accept.
func (s *Service) autoAccept(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int) (int, error) {
	prefs, err := s.purchases.ListPurchasePrefs(ctx, tx)
	if err != nil {
		return 0, err
	}
	auto := map[string]PurchasePref{}
	for k, p := range prefs {
		if p.AutoAccept && p.Action == "classify" {
			auto[k] = p
		}
	}
	if len(auto) == 0 {
		return 0, nil
	}
	ps, err := s.purchases.ListPurchases(ctx, tx, PurchaseQuery{Year: year, OwnOnly: true, WithDetail: true})
	if err != nil {
		return 0, err
	}
	n := 0
	groups := duplicateGroups(ps) // never a copy of a payment, nor one already accepted in a copy (§9.83)
	for _, rl := range registerLines(ps, sc.UserID, paramsNear(year)) {
		pref, ok := auto[rl.P.MerchantNorm]
		if !ok || rl.L.Decision != DecisionPending || rl.L.Class.Classifier != classifierPref || !rl.C.Suggestable(false) ||
			dupBulkBlocked(groups, *rl.P) ||
			(rl.C.ConfirmWorkUse && pref.WorkShare == nil) {
			continue
		}
		pt := LinePatch{Decision: ptr(DecisionAccepted), WorkShare: pref.WorkShare}
		if _, _, err := s.applyLinePatchSavepoint(ctx, tx, sc, rl.L.ID, pt); err != nil {
			var dup *DuplicateError
			if errors.As(err, &dup) || errors.Is(err, ErrInvalid) {
				continue
			}
			return n, err
		}
		n++
	}
	return n, nil
}

// ReclassifyLine sends one of the caller's undecided lines back to the classifier.
func (s *Service) ReclassifyLine(ctx context.Context, sc scope.Scope, id uuid.UUID) (PurchaseLineView, error) {
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		l, err := s.purchases.GetPurchaseLine(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if l.OwnerID != sc.UserID {
			return ErrForbidden
		}
		if l.Decision != DecisionPending {
			return fmt.Errorf("%w: decided lines keep their class", ErrInvalid)
		}
		if err := s.purchases.ResetLineClass(ctx, tx, id); err != nil {
			return err
		}
		return s.queueClassify(ctx, tx, sc, false)
	})
	if err != nil {
		return PurchaseLineView{}, err
	}
	return s.PurchaseLine(ctx, sc, id)
}

// PurchasePrefs lists the caller's merchant memory.
func (s *Service) PurchasePrefs(ctx context.Context, sc scope.Scope) ([]PurchasePref, error) {
	var out []PurchasePref
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = s.purchases.ListPurchasePrefList(ctx, tx)
		return err
	})
	return out, err
}

// DeletePurchasePref forgets one merchant preference of the caller.
func (s *Service) DeletePurchasePref(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return s.purchases.DeletePurchasePrefByID(ctx, tx, id) })
}

// followItemDecision follows an item decision made in the Items view onto its purchase line and
// lets the line's item and asset follow in turn (a confirmed linear line gets its asset). A
// confirmation that would accept a line still needing the work-use confirmation fails with
// ErrLineConfirmWorkUse (the caller's transaction rolls the item change back).
func (s *Service) followItemDecision(ctx context.Context, tx pgx.Tx, sc scope.Scope, it Item, prev ItemStatus) error {
	if it.InsuranceID != nil && it.Origin == "rule:R036" { // a policy's part: the policy decides (itemStatus)
		return s.followInsuranceDecision(ctx, tx, it, prev)
	}
	if it.PurchaseLineID == nil || it.AssetID != nil || it.Origin == "rule:R018" {
		return nil
	}
	d := DecisionPending
	switch it.Status {
	case ItemConfirmed:
		d = DecisionAccepted
	case ItemRejected:
		d = DecisionRejected
	}
	// Confirming here is accepting the line: the default 100 % of furniture or a peripheral needs
	// the «≥ 90 % for work» confirmation first, as for a single accept (UpdatePurchaseLine).
	if d == DecisionAccepted {
		p0, l0, err := s.loadLine(ctx, tx, *it.PurchaseLineID)
		switch {
		case isNotFound(err):
		case err != nil:
			return err
		case l0.Decision != DecisionAccepted && l0.WorkShare == nil:
			lc, err := s.lineCalcTx(ctx, tx, p0, l0)
			if err != nil {
				return err
			}
			if lc.ConfirmWorkUse {
				return ErrLineConfirmWorkUse
			}
		}
	}
	if err := s.purchases.SetLineDecision(ctx, tx, *it.PurchaseLineID, d, sc.UserID, s.clock.Now()); err != nil {
		return err
	}
	p, l, err := s.loadLine(ctx, tx, *it.PurchaseLineID)
	if isNotFound(err) {
		return nil // the line is the spouse's private one: the item alone changes
	}
	if err != nil {
		return err
	}
	if l.Decision != d {
		return nil
	}
	_, err = s.syncLineItem(ctx, tx, sc, p, l, syncOpts{})
	return err
}

// maxLineYears bounds the years one line's decision re-evaluates.
const maxLineYears = 6

// addLineYears adds the years a purchase line's decision reaches to years: the year of the payment
// (R019 hints there), the line's tax year and every later year up to now (an asset's AfA runs on).
func (s *Service) addLineYears(ctx context.Context, tx pgx.Tx, years map[int]bool, p Purchase, l PurchaseLine, now time.Time) error {
	lc, err := s.lineCalcTx(ctx, tx, p, l)
	if err != nil {
		return err
	}
	from := p.Year
	if lc.TaxYear != 0 && lc.TaxYear < from {
		from = lc.TaxYear
	}
	years[p.Year] = true
	if lc.TaxYear != 0 {
		years[lc.TaxYear] = true
	}
	for y := from; y <= now.Year() && y < from+maxLineYears; y++ {
		years[y] = true
	}
	return nil
}

// queueEvaluateSet queues the evaluation of each year in years, in order (queueEvaluate).
func (s *Service) queueEvaluateSet(ctx context.Context, tx pgx.Tx, sc scope.Scope, years map[int]bool) error {
	return s.queueEvaluateYears(ctx, tx, sc, slices.Sorted(maps.Keys(years))...)
}

// WithPurchaseRegister wires taxpurchases's store of the register (nil: no purchases).
func (s *Service) WithPurchaseRegister(p purport.Store) *Service {
	s.purchases = checkedPurchaseStore(p) // line categories and depreciation are checked on the way in (vocab_registers.go)
	return s
}
