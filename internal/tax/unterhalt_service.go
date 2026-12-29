package tax

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	taskport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Use cases of the Unterhalt register and the donation candidates (§9.35). Every one runs in the
// caller's scope over the caller's own rows; the spouse can neither read nor change them.

// UnterhaltTasks creates and closes the owner's private checklist to-dos (tasks/port).
type UnterhaltTasks interface {
	CreateTask(ctx context.Context, s scope.Scope, t taskport.NewTask) (uuid.UUID, bool, error)
	CloseTask(ctx context.Context, s scope.Scope, dedupeKey string) (bool, error)
}

// WithUnterhaltTasks wires the tasks module for the checklist to-dos (nil = none).
func (s *Service) WithUnterhaltTasks(t UnterhaltTasks) *Service {
	s.unterhaltTasks = t
	return s
}

// unterhaltMinSingle: a single transfer of at least this much makes a recipient a candidate.
var unterhaltMinSingle = dec("500")

// UnterhaltRefreshStats reports a refresh.
type UnterhaltRefreshStats struct {
	Recipients int
	Payments   int
	Donations  int
	Pruned     int64
}

// RefreshUnterhalt detects transfers abroad and donations on the caller's own bookings of year,
// records them, keeps the checklist to-dos in step and queues an evaluation.
func (s *Service) RefreshUnterhalt(ctx context.Context, sc scope.Scope, year int) (UnterhaltRefreshStats, error) {
	if _, ok := UnterhaltParamsFor(year); !ok {
		return UnterhaltRefreshStats{}, fmt.Errorf("%w: %d", ErrUnsupported, year)
	}
	var st UnterhaltRefreshStats
	from, to := yearBounds(year)
	var outflows []Outflow
	if s.sources.Outflows != nil {
		var err error
		// OwnOnly: the owner's own bookings, never the spouse's (§9.35).
		if outflows, err = s.sources.Outflows.Outflows(ctx, sc, OutflowFilter{From: from, To: to, OwnOnly: true}); err != nil {
			return st, err
		}
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st = UnterhaltRefreshStats{}
		if err := s.unterhalt.LockRefresh(ctx, tx, sc.UserID); err != nil {
			return err
		}
		members, err := listMembers(ctx, tx)
		if err != nil {
			return err
		}
		var self []string
		for _, m := range members {
			self = append(self, m.DisplayName)
		}
		// Recipients the owner confirmed: every transfer to them counts, below the threshold too.
		existing, err := s.unterhalt.ListRecipients(ctx, tx)
		if err != nil {
			return err
		}
		known := map[string]bool{}
		for _, r := range existing {
			if r.Status == RecipientConfirmed {
				known[r.MatchKey] = true
			}
		}
		keep := []uuid.UUID{}
		recipients := map[string]uuid.UUID{}
		for _, h := range detectUnterhalt(outflows, self, unterhaltMinSingle, known) {
			if h.OwnerID != sc.UserID {
				continue
			}
			id, ok := recipients[h.Key]
			if !ok {
				country := h.Country
				if country == "DE" {
					country = ""
				}
				if id, err = s.unterhalt.UpsertRecipientCandidate(ctx, tx, sc, UnterhaltRecipient{MatchKey: h.Key, Label: h.Label,
					IBANCountry: h.Country, IBANTail: h.Tail, Service: h.Service, Country: country}); err != nil {
					return err
				}
				recipients[h.Key] = id
				st.Recipients++
			}
			txID := h.ID
			if err := s.unterhalt.UpsertDetectedPayment(ctx, tx, sc, UnterhaltPayment{RecipientID: id, TransactionID: &txID,
				BookingDate: h.BookingDate, AmountEUR: h.Amount.Abs(), Channel: h.Channel}); err != nil {
				return err
			}
			keep = append(keep, h.ID)
			st.Payments++
		}
		if st.Pruned, err = s.unterhalt.PruneDetectedPayments(ctx, tx, from, to, keep); err != nil {
			return err
		}
		keepDon := []uuid.UUID{}
		for _, h := range detectDonations(outflows) {
			if h.OwnerID != sc.UserID {
				continue
			}
			vis := scope.Private
			if h.Shared {
				vis = scope.Household
			}
			payee := firstNonEmpty(h.MerchantName, h.Name, "—")
			if err := s.unterhalt.UpsertDonation(ctx, tx, sc, Donation{Visibility: vis, TransactionID: h.ID, BookingDate: h.BookingDate,
				AmountEUR: h.Amount.Abs(), Payee: clipRunes(payee, 120), Reason: h.Reason}, h.IBANHash); err != nil {
				return err
			}
			keepDon = append(keepDon, h.ID)
			st.Donations++
		}
		if err := s.unterhalt.PruneDonations(ctx, tx, from, to, keepDon); err != nil {
			return err
		}
		return s.queueEvaluate(ctx, tx, sc, year)
	})
	if err != nil {
		return st, err
	}
	return st, s.syncUnterhaltTasks(ctx, sc, year)
}

// UnterhaltView is the register of a year as the owner sees it, with the calculation.
type UnterhaltView struct {
	Year       int
	Params     UnterhaltParams
	Recipients []UnterhaltRecipient
	Years      map[uuid.UUID]UnterhaltYear
	Payments   []UnterhaltPayment
	Settings   UnterhaltSettings
	Result     UnterhaltResult
	Potential  UnterhaltResult
	NetIncome  *decimal.Decimal // what the Opfergrenze uses
	Accepted   map[uuid.UUID]Item
	Donations  []Donation
	Covered    map[uuid.UUID]bool            // donation bookings already in the return or the register
	Receipts   map[uuid.UUID]bool            // donation bookings with a Zuwendungsbestätigung of the amount
	Effects    map[uuid.UUID]decimal.Decimal // estimated tax saving per group
	Viewer     uuid.UUID
}

// UnterhaltOverview computes the caller's register for year.
func (s *Service) UnterhaltOverview(ctx context.Context, sc scope.Scope, year int) (UnterhaltView, error) {
	up, ok := UnterhaltParamsFor(year)
	if !ok {
		return UnterhaltView{}, fmt.Errorf("%w: %d", ErrUnsupported, year)
	}
	snap, err := s.Snapshot(ctx, sc, year)
	if err != nil {
		return UnterhaltView{}, err
	}
	rc := NewRuleContext(snap)
	f := snap.Facts.Unterhalt
	v := UnterhaltView{Year: year, Params: up, Recipients: f.Recipients, Years: map[uuid.UUID]UnterhaltYear{},
		Payments: f.Payments, Settings: f.Settings, Accepted: map[uuid.UUID]Item{}, Covered: map[uuid.UUID]bool{},
		Receipts: map[uuid.UUID]bool{}, Effects: map[uuid.UUID]decimal.Decimal{}, Viewer: sc.UserID}
	for _, y := range f.Years {
		v.Years[y.RecipientID] = y
	}
	in, _ := rc.unterhaltInput(false)
	v.Result, v.NetIncome = ComputeUnterhalt(in), in.NetIncome
	in.Assume = true
	v.Potential = ComputeUnterhalt(in)
	for _, g := range v.Result.Groups {
		if it := rc.acceptedUnterhalt(g); it != nil {
			v.Accepted[g.Key] = *it
		} else if g.Final.IsPositive() {
			v.Effects[g.Key] = rc.unterhaltSaving(g.Final)
		}
	}
	for _, d := range f.Donations {
		v.Donations = append(v.Donations, d)
		v.Covered[d.TransactionID] = rc.donationCovered(d.TransactionID)
		v.Receipts[d.TransactionID] = rc.donationReceipt(d)
	}
	return v, nil
}

// RecipientPatch changes a recipient; nil fields stay.
type RecipientPatch struct {
	Label          *string
	Status         *string
	Relation       *Relation
	Country        *string
	Laendergruppe  *int
	BirthYear      *int
	Exemption      *Exemption
	Kindergeld     *bool
	AssetsOK       **bool
	HouseholdGroup *string
	HouseholdSize  *int
}

func (p RecipientPatch) apply(r *UnterhaltRecipient) error {
	if p.Label != nil {
		l := strings.TrimSpace(*p.Label)
		if n := len([]rune(l)); n == 0 || n > 120 {
			return fmt.Errorf("%w: label", ErrInvalid)
		}
		r.Label = l
	}
	if p.Status != nil {
		switch *p.Status {
		case RecipientCandidate, RecipientConfirmed, RecipientDismissed:
			r.Status = *p.Status
		default:
			return fmt.Errorf("%w: status", ErrInvalid)
		}
	}
	if p.Relation != nil {
		if !p.Relation.Valid() {
			return fmt.Errorf("%w: relation", ErrInvalid)
		}
		r.Relation = *p.Relation
	}
	if p.Country != nil {
		c := strings.ToUpper(strings.TrimSpace(*p.Country))
		if c != "" && (len(c) != 2 || c[0] < 'A' || c[0] > 'Z' || c[1] < 'A' || c[1] > 'Z') {
			return fmt.Errorf("%w: country", ErrInvalid)
		}
		r.Country = c
	}
	if p.Laendergruppe != nil {
		if *p.Laendergruppe < 0 || *p.Laendergruppe > 4 {
			return fmt.Errorf("%w: laendergruppe", ErrInvalid)
		}
		r.Laendergruppe = *p.Laendergruppe
	}
	if p.BirthYear != nil {
		if *p.BirthYear != 0 && (*p.BirthYear < 1900 || *p.BirthYear > 2100) {
			return fmt.Errorf("%w: birth_year", ErrInvalid)
		}
		r.BirthYear = *p.BirthYear
	}
	if p.Exemption != nil {
		if !p.Exemption.Valid() {
			return fmt.Errorf("%w: exemption", ErrInvalid)
		}
		r.Exemption = *p.Exemption
	}
	if p.Kindergeld != nil {
		r.Kindergeld = *p.Kindergeld
	}
	if p.AssetsOK != nil {
		r.AssetsOK = *p.AssetsOK
	}
	if p.HouseholdGroup != nil {
		g := strings.TrimSpace(*p.HouseholdGroup)
		if len([]rune(g)) > 60 {
			return fmt.Errorf("%w: household_group", ErrInvalid)
		}
		r.HouseholdGroup = g
	}
	if p.HouseholdSize != nil {
		if *p.HouseholdSize < 0 || *p.HouseholdSize > 30 {
			return fmt.Errorf("%w: household_size", ErrInvalid)
		}
		r.HouseholdSize = *p.HouseholdSize
	}
	return nil
}

// CreateUnterhaltRecipient adds a supported person by hand (confirmed); patch sets the facts.
func (s *Service) CreateUnterhaltRecipient(ctx context.Context, sc scope.Scope, year int, label string, p RecipientPatch) (uuid.UUID, error) {
	label = strings.TrimSpace(label)
	if n := len([]rune(label)); n == 0 || n > 120 {
		return uuid.Nil, fmt.Errorf("%w: label", ErrInvalid)
	}
	var id uuid.UUID
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if id, err = s.unterhalt.InsertManualRecipient(ctx, tx, sc, label); err != nil {
			return err
		}
		r, err := s.unterhalt.GetRecipient(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := p.apply(&r); err != nil {
			return err
		}
		if err := s.unterhalt.UpdateRecipient(ctx, tx, r); err != nil {
			return err
		}
		return s.queueUnterhaltEvaluate(ctx, tx, sc, year)
	})
	return id, err
}

// UpdateUnterhaltRecipient changes the caller's recipient.
func (s *Service) UpdateUnterhaltRecipient(ctx context.Context, sc scope.Scope, year int, id uuid.UUID, p RecipientPatch) error {
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := s.unterhalt.GetRecipient(ctx, tx, id)
		if err != nil {
			return err
		}
		before := r
		if err := p.apply(&r); err != nil {
			return err
		}
		// Leaving the confirmed state or the household group takes an accepted amount out of the
		// joint return in the same step: it no longer matches any household (re-accept afterwards).
		if before.Status == RecipientConfirmed && (r.Status != RecipientConfirmed || r.HouseholdGroup != before.HouseholdGroup) {
			if err := s.withdrawRecipientItems(ctx, tx, sc, id); err != nil {
				return err
			}
		}
		if err := s.unterhalt.UpdateRecipient(ctx, tx, r); err != nil {
			return err
		}
		return s.queueUnterhaltEvaluate(ctx, tx, sc, year)
	})
	if err != nil {
		return err
	}
	return s.syncUnterhaltTasks(ctx, sc, year)
}

// withdrawRecipientItems deletes every accepted Unterhalt item a recipient's year rows point at
// (all years) and unlinks the other persons of those households (ON DELETE SET NULL).
func (s *Service) withdrawRecipientItems(ctx context.Context, tx pgx.Tx, sc scope.Scope, recipient uuid.UUID) error {
	list, err := s.unterhalt.AcceptedItems(ctx, tx, recipient)
	if err != nil {
		return err
	}
	for _, a := range list {
		if err := deleteOwnItem(ctx, tx, a.Item); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, sc, KindItemChanged, SubjectItem, a.Item, scope.Household, "user", nil); err != nil {
			return err
		}
		if err := s.queueUnterhaltEvaluate(ctx, tx, sc, a.Year); err != nil {
			return err
		}
	}
	return nil
}

// DeleteUnterhaltRecipient removes a recipient added by hand (a detected one is dismissed instead,
// or it would come back with the next refresh).
func (s *Service) DeleteUnterhaltRecipient(ctx context.Context, sc scope.Scope, year int, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := s.unterhalt.GetRecipient(ctx, tx, id)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(r.MatchKey, "manual:") {
			return fmt.Errorf("%w: a detected recipient is dismissed, not deleted", ErrInvalid)
		}
		if err := s.withdrawRecipientItems(ctx, tx, sc, id); err != nil {
			return err
		}
		if err := s.unterhalt.DeleteRecipient(ctx, tx, id); err != nil {
			return err
		}
		return s.queueUnterhaltEvaluate(ctx, tx, sc, year)
	})
}

// UnterhaltYearPatch changes a recipient's year; nil fields stay.
type UnterhaltYearPatch struct {
	IncomeEUR     *decimal.Decimal
	IncomeKind    *IncomeKind
	KVPVEUR       *decimal.Decimal
	CoPayersEUR   *decimal.Decimal
	Erklaerung    *bool
	ErklaerungDoc **uuid.UUID
	Proof         *bool
	Beduerftig    *bool
	ErwerbProof   *bool
}

func validEUR(d *decimal.Decimal) bool {
	return d == nil || (!d.IsNegative() && d.LessThan(decimal.NewFromInt(10_000_000)))
}

// SetUnterhaltYear stores the caller's facts of a recipient's year and closes the checklist to-dos
// that are done.
func (s *Service) SetUnterhaltYear(ctx context.Context, sc scope.Scope, year int, id uuid.UUID, p UnterhaltYearPatch) error {
	if _, ok := UnterhaltParamsFor(year); !ok {
		return fmt.Errorf("%w: %d", ErrUnsupported, year)
	}
	if !validEUR(p.IncomeEUR) || !validEUR(p.KVPVEUR) || !validEUR(p.CoPayersEUR) {
		return fmt.Errorf("%w: amount", ErrInvalid)
	}
	if p.IncomeKind != nil && !p.IncomeKind.Valid() {
		return fmt.Errorf("%w: income_kind", ErrInvalid)
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := s.unterhalt.GetRecipient(ctx, tx, id); err != nil {
			return err
		}
		y, err := s.unterhalt.GetYear(ctx, tx, id, year)
		if err != nil {
			return err
		}
		set := func(dst *decimal.Decimal, v *decimal.Decimal) {
			if v != nil {
				*dst = v.Round(2)
			}
		}
		set(&y.IncomeEUR, p.IncomeEUR)
		set(&y.KVPVEUR, p.KVPVEUR)
		set(&y.CoPayersEUR, p.CoPayersEUR)
		if p.IncomeKind != nil {
			y.IncomeKind = *p.IncomeKind
		}
		for _, b := range []struct {
			dst *bool
			v   *bool
		}{{&y.Erklaerung, p.Erklaerung}, {&y.Proof, p.Proof}, {&y.Beduerftig, p.Beduerftig}, {&y.ErwerbProof, p.ErwerbProof}} {
			if b.v != nil {
				*b.dst = *b.v
			}
		}
		if p.ErklaerungDoc != nil {
			if d := *p.ErklaerungDoc; d != nil {
				// The document must be one the caller can open (RLS).
				ok, err := s.unterhalt.DocumentVisible(ctx, tx, *d)
				if err != nil {
					return err
				}
				if !ok {
					return fmt.Errorf("%w: document", ErrNotFound)
				}
			}
			y.ErklaerungDoc = *p.ErklaerungDoc
		}
		if err := s.unterhalt.PutYear(ctx, tx, sc, y); err != nil {
			return err
		}
		return s.queueUnterhaltEvaluate(ctx, tx, sc, year)
	})
	if err != nil {
		return err
	}
	return s.syncUnterhaltTasks(ctx, sc, year)
}

// AddUnterhaltPayment records a payment typed by hand (e.g. from an account that is not
// connected). Cash is accepted but never counts from VZ 2025 (§33a Abs. 1 S. 12).
func (s *Service) AddUnterhaltPayment(ctx context.Context, sc scope.Scope, year int, p UnterhaltPayment) (uuid.UUID, error) {
	if !validChannel(p.Channel) || !p.AmountEUR.IsPositive() || !validEUR(&p.AmountEUR) || p.BookingDate.IsZero() {
		return uuid.Nil, fmt.Errorf("%w: payment", ErrInvalid)
	}
	p.AmountEUR = p.AmountEUR.Round(2)
	var id uuid.UUID
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := s.unterhalt.GetRecipient(ctx, tx, p.RecipientID); err != nil {
			return err
		}
		var err error
		if id, err = s.unterhalt.InsertManualPayment(ctx, tx, sc, p); err != nil {
			return err
		}
		return s.queueUnterhaltEvaluate(ctx, tx, sc, year)
	})
	return id, err
}

// UnterhaltPaymentPatch changes a payment; nil fields stay.
type UnterhaltPaymentPatch struct {
	RecipientID *uuid.UUID
	Channel     *string
	Excluded    *bool
}

// UpdateUnterhaltPayment moves a payment to another recipient, sets its channel (a payment
// service's transfer to an e-wallet, Rn. 19) or excludes it.
func (s *Service) UpdateUnterhaltPayment(ctx context.Context, sc scope.Scope, year int, id uuid.UUID, p UnterhaltPaymentPatch) error {
	if p.Channel != nil && !validChannel(*p.Channel) {
		return fmt.Errorf("%w: channel", ErrInvalid)
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		pay, err := s.unterhalt.GetPayment(ctx, tx, id)
		if err != nil {
			return err
		}
		if p.RecipientID != nil {
			if _, err := s.unterhalt.GetRecipient(ctx, tx, *p.RecipientID); err != nil {
				return err
			}
			pay.RecipientID = *p.RecipientID
		}
		if p.Channel != nil {
			pay.Channel = *p.Channel
		}
		if p.Excluded != nil {
			pay.Excluded = *p.Excluded
		}
		if err := s.unterhalt.UpdatePayment(ctx, tx, pay); err != nil {
			return err
		}
		return s.queueUnterhaltEvaluate(ctx, tx, sc, year)
	})
}

// DeleteUnterhaltPayment removes a payment typed by hand.
func (s *Service) DeleteUnterhaltPayment(ctx context.Context, sc scope.Scope, year int, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := s.unterhalt.DeleteManualPayment(ctx, tx, id); err != nil {
			return err
		}
		return s.queueUnterhaltEvaluate(ctx, tx, sc, year)
	})
}

// SetUnterhaltSettings stores the caller's Opfergrenze inputs for year (NetIncome nil = from the
// wage data).
func (s *Service) SetUnterhaltSettings(ctx context.Context, sc scope.Scope, st UnterhaltSettings) error {
	if _, ok := UnterhaltParamsFor(st.Year); !ok {
		return fmt.Errorf("%w: %d", ErrUnsupported, st.Year)
	}
	if !validEUR(st.NetIncomeEUR) || st.Children < 0 || st.Children > 20 {
		return fmt.Errorf("%w: settings", ErrInvalid)
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := s.unterhalt.PutSettings(ctx, tx, sc, st); err != nil {
			return err
		}
		return s.queueUnterhaltEvaluate(ctx, tx, sc, st.Year)
	})
}

// ErrUnterhaltNotReady: the household's amount cannot be moved (facts missing or nothing deductible).
var ErrUnterhaltNotReady = fmt.Errorf("%w: unterhalt not ready", ErrInvalid)

const unterhaltItemDescription = "Unterhalt §33a Abs. 1 EStG (Anlage Unterhalt)"

// AcceptUnterhalt moves the deductible amount of the supported household recipient belongs to into
// the joint return: one household tax item (confirmed, the caller as the person who bore it) with
// the amount only — no name, no transfers, no evidence links. A second call updates the amount.
func (s *Service) AcceptUnterhalt(ctx context.Context, sc scope.Scope, year int, recipient uuid.UUID) (Item, error) {
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, _, err := ensureYear(ctx, tx, sc, year)
		return err
	}); err != nil {
		return Item{}, err
	}
	snap, err := s.Snapshot(ctx, sc, year)
	if err != nil {
		return Item{}, err
	}
	rc := NewRuleContext(snap)
	res, ok := rc.UnterhaltResult()
	if !ok {
		return Item{}, fmt.Errorf("%w: %d", ErrUnsupported, year)
	}
	g, ok := res.Group(recipient)
	if !ok {
		return Item{}, ErrNotFound
	}
	if g.Pending || !g.Final.IsPositive() {
		return Item{}, ErrUnterhaltNotReady
	}
	var out Item
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		y, err := findYear(ctx, tx, year, false)
		if err != nil {
			return err
		}
		// The item the group's year rows already point at (any member's: a person may have joined the
		// household since); further ones of the group are deleted (accepted_item_id is ON DELETE SET
		// NULL, so no year row keeps pointing at them).
		var cur Item
		err = ErrNotFound
		ids := rc.unterhaltItemIDs(g)
		for _, iid := range ids {
			if it, gerr := getItem(ctx, tx, iid, true); gerr == nil && it.OwnerID == sc.UserID && it.Category == CatUnterhalt {
				if err == nil {
					if derr := deleteOwnItem(ctx, tx, it.ID); derr != nil {
						return derr
					}
					continue
				}
				cur, err = it, nil
			} else if gerr != nil && !isNotFound(gerr) {
				return gerr
			}
		}
		var id uuid.UUID
		switch {
		case err == nil:
			cur.Amount, cur.Status, cur.Visibility = g.Final, ItemConfirmed, scope.Household
			cur.Description, cur.Category, cur.PersonUserID = unterhaltItemDescription, CatUnterhalt, uid(sc.UserID)
			cur.DeductibleShare = decimal.NewFromInt(1)
			if err := rewriteItem(ctx, tx, cur); err != nil {
				return err
			}
			id = cur.ID
		case err == nil || isNotFound(err):
			var created bool
			if id, created, err = insertItem(ctx, tx, newItemRow{scope: sc, visibility: scope.Household, yearID: y.ID,
				person: uid(sc.UserID), category: CatUnterhalt, desc: unterhaltItemDescription, amount: g.Final,
				share: decimal.NewFromInt(1), status: ItemConfirmed, origin: "rule:R086", originKey: unterhaltOriginKey()}); err != nil {
				return err
			}
			if !created {
				return fmt.Errorf("%w: unterhalt item exists", ErrInvalid)
			}
		default:
			return err
		}
		for _, p := range g.Persons {
			yr, err := s.unterhalt.GetYear(ctx, tx, p.ID, year)
			if err != nil {
				return err
			}
			yr.AcceptedItemID = &id
			if err := s.unterhalt.PutYear(ctx, tx, sc, yr); err != nil {
				return err
			}
		}
		if out, err = getItem(ctx, tx, id, false); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, sc, KindItemChanged, SubjectItem, id, scope.Household, "user", nil); err != nil {
			return err
		}
		return s.queueUnterhaltEvaluate(ctx, tx, sc, year)
	})
	return out, err
}

// WithdrawUnterhalt takes the household's amount out of the joint return again (owner only).
func (s *Service) WithdrawUnterhalt(ctx context.Context, sc scope.Scope, year int, recipient uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		yr, err := s.unterhalt.GetYear(ctx, tx, recipient, year)
		if err != nil {
			return err
		}
		if _, err := s.unterhalt.GetRecipient(ctx, tx, recipient); err != nil {
			return err
		}
		if yr.AcceptedItemID == nil {
			return ErrNotFound
		}
		item := *yr.AcceptedItemID
		if err := deleteOwnItem(ctx, tx, item); err != nil {
			return err
		}
		if err := s.unterhalt.ClearAccepted(ctx, tx, item); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, sc, KindItemChanged, SubjectItem, item, scope.Household, "user", nil); err != nil {
			return err
		}
		return s.queueUnterhaltEvaluate(ctx, tx, sc, year)
	})
}

// SetDonationStatus dismisses a donation candidate (or brings it back).
func (s *Service) SetDonationStatus(ctx context.Context, sc scope.Scope, id uuid.UUID, status string) (Donation, error) {
	if status != DonationDetected && status != DonationDismissed {
		return Donation{}, fmt.Errorf("%w: status", ErrInvalid)
	}
	var out Donation
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if out, err = s.unterhalt.SetDonationStatus(ctx, tx, id, status); err != nil {
			return err
		}
		return s.queueUnterhaltEvaluate(ctx, tx, sc, out.BookingDate.Year())
	})
	return out, err
}

func (s *Service) queueUnterhaltEvaluate(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int) error {
	return s.queueEvaluate(ctx, tx, sc, year)
}

// unterhaltTaskKey is the dedupe key of a checklist or receipt to-do.
func unterhaltTaskKey(year int, subject uuid.UUID, item string) string {
	return fmt.Sprintf("tax.unterhalt:%d:%s:%s", year, subject, item)
}

// syncUnterhaltTasks opens a private to-do per missing checklist item of every eligible supported
// person (R087) and per donation above 300 € without a Zuwendungsbestätigung (R089), and closes
// those that are done. Keys are deterministic, so nothing is stored for them.
func (s *Service) syncUnterhaltTasks(ctx context.Context, sc scope.Scope, year int) error {
	if s.unterhaltTasks == nil {
		return nil
	}
	snap, err := s.Snapshot(ctx, sc, year)
	if err != nil {
		return err
	}
	loc := LocaleEN
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		loc, err = callerLocale(ctx, tx)
		return err
	}); err != nil {
		return err
	}
	rc := NewRuleContext(snap)
	in, ok := rc.unterhaltInput(false)
	if !ok {
		return nil
	}
	res := ComputeUnterhalt(in)
	due := unterhaltTaskDue(year, s.clock.Now(), snap.deadlineRules())
	open := map[string]taskport.NewTask{}
	var all []string
	byID := map[uuid.UUID]UnterhaltRecipient{}
	for _, r := range in.Recipients {
		byID[r.ID] = r
		for _, it := range unterhaltChecklist {
			all = append(all, unterhaltTaskKey(year, r.ID, it.key))
		}
	}
	for _, g := range res.Groups {
		for _, p := range g.Persons {
			if p.State != RecipEligible || p.Months == 0 {
				continue
			}
			r := byID[p.ID]
			for _, it := range missingChecklist(r, in.Years[p.ID]) {
				title := say(loc, "unterhalt_task.title", r.Label, say(loc, "unterhalt_check."+it.key))
				notes := say(loc, "unterhalt_task.notes", itoa(year))
				key := unterhaltTaskKey(year, p.ID, it.key)
				open[key] = taskport.NewTask{Title: clipRunes(title, 200), Notes: notes, Due: due, DedupeKey: key,
					Visibility: scope.Private}
			}
		}
	}
	for _, d := range snap.Facts.Unterhalt.Donations {
		if d.OwnerID != sc.UserID {
			continue
		}
		key := unterhaltTaskKey(year, d.TransactionID, "zuwendungsbestaetigung")
		all = append(all, key)
		if !rc.donationNeedsReceipt(d) {
			continue
		}
		title := say(loc, "donation_task.title", d.Payee, FormatEUR(d.AmountEUR, loc))
		open[key] = taskport.NewTask{Title: clipRunes(title, 200), Notes: "§50 Abs. 4 EStDV", Due: due, DedupeKey: key,
			Visibility: d.Visibility}
	}
	keys := make([]string, 0, len(open))
	for k := range open {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if _, _, err := s.unterhaltTasks.CreateTask(ctx, sc, open[k]); err != nil {
			return err
		}
	}
	for _, k := range all {
		if _, wanted := open[k]; wanted {
			continue
		}
		if _, err := s.unterhaltTasks.CloseTask(ctx, sc, k); err != nil {
			return err
		}
	}
	return nil
}

func itoa(n int) string { return fmt.Sprint(n) }
