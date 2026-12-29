package tax

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	extrasport "github.com/siriusfreak/lifeholder/internal/taxextras/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Use cases and store of the medical track (§9.36): the medical view, moving a person's total into
// the joint return, and the Pflege-Pauschbetrag entries (tax_medical_care, always private).

// BonusSource reads the caller's Krankenkasse bonus payouts paid in a year (health/port).
type BonusSource interface {
	BonusPayouts(ctx context.Context, s scope.Scope, paidYear int) ([]BonusPayout, error)
}

// WithBonusPayouts wires the health module's payouts (late: health is built after tax).
func (s *Service) WithBonusPayouts(b BonusSource) *Service {
	s.bonus = b
	return s
}

// medicalFacts gathers the caller's insurer credits and bonus payouts of year (a failing source is
// logged and left out: its findings stay away rather than claim there is nothing). Only Evaluate
// and the medical view call it: the overview and sheet do not need the bookings.
func (s *Service) medicalFacts(ctx context.Context, sc scope.Scope, year int, care []CareEntry) MedicalFacts {
	f := MedicalFacts{Care: care}
	if s.sources.Outflows != nil {
		os, err := s.sources.Outflows.Outflows(ctx, sc, OutflowFilter{From: time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC),
			To: time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC), OwnOnly: true, WithInflows: true})
		switch {
		case err == nil:
			f.CreditsLoaded = true
			for _, o := range os {
				if o.Amount.IsPositive() && o.OwnerID == sc.UserID {
					f.Credits = append(f.Credits, o)
				}
			}
		case !errors.Is(err, context.Canceled):
			s.logger.WarnContext(ctx, "tax: medical credits failed", "error", err)
		}
	}
	if s.bonus != nil {
		bs, err := s.bonus.BonusPayouts(ctx, sc, year)
		switch {
		case err == nil:
			f.Bonus, f.BonusLoaded = bs, true
		case !errors.Is(err, context.Canceled):
			s.logger.WarnContext(ctx, "tax: bonus payouts failed", "error", err)
		}
	}
	return f
}

// MedicalOverview is the caller's medical view of a year.
func (s *Service) MedicalOverview(ctx context.Context, sc scope.Scope, year int) (MedicalOverview, error) {
	snap, err := s.Snapshot(ctx, sc, year)
	if err != nil {
		return MedicalOverview{}, err
	}
	snap.Facts.Medical = s.medicalFacts(ctx, sc, year, snap.Facts.Medical.Care)
	ov := BuildMedicalOverview(NewRuleContext(snap))
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := s.resolveLineEvidence(ctx, tx, ov.Lines); err != nil {
			return err
		}
		var links []*EvidenceLink
		for _, d := range ov.CareDocs {
			ov.CareEvidence = append(ov.CareEvidence, EvidenceLink{OwnerID: d.UserID, Kind: "document", ToID: d.ID,
				Role: "certificate", Title: d.Title})
		}
		for i := range ov.CareEvidence {
			links = append(links, &ov.CareEvidence[i])
		}
		for i := range ov.Refunds {
			for j := range ov.Refunds[i].Evidence {
				links = append(links, &ov.Refunds[i].Evidence[j])
			}
		}
		return s.resolveEvidence(ctx, tx, links)
	})
	return ov, err
}

// ShareMedical moves the caller's confirmed private Krankheitskosten for person into the joint
// return as one household item (no details: no invoices, doctors or evidence links), or updates
// it; share=false removes it. Only the owner of the private items can do this — it acts on the
// caller's own items in their scope, the spouse never reaches them.
func (s *Service) ShareMedical(ctx context.Context, sc scope.Scope, year int, person uuid.UUID, share bool) (MedicalOverview, error) {
	snap, err := s.Snapshot(ctx, sc, year)
	if err != nil {
		return MedicalOverview{}, err
	}
	p, ok := snap.Person(person)
	if !ok {
		return MedicalOverview{}, ErrNotAMember
	}
	sum := snap.medicalPrivateSums()[person]
	if share && !sum.IsPositive() {
		return MedicalOverview{}, fmt.Errorf("%w: no confirmed Krankheitskosten to share", ErrInvalid)
	}
	key := medicalTotalKey(sc.UserID, person)
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, sc, year)
		if err != nil {
			return err
		}
		cur, err := itemByOrigin(ctx, tx, y.ID, originMedicalTotal, key)
		found := err == nil && cur.OwnerID == sc.UserID
		if err != nil && !isNotFound(err) {
			return err
		}
		var id uuid.UUID
		switch {
		case !share && !found:
			return nil
		case !share:
			if err := deleteOwnItem(ctx, tx, cur.ID); err != nil {
				return err
			}
			id = cur.ID
		case found:
			cur.Amount, cur.Status, cur.Visibility = sum, ItemConfirmed, scope.Household
			cur.Description = medicalTotalDescription(p, year)
			if err := rewriteItem(ctx, tx, cur); err != nil {
				return err
			}
			id = cur.ID
		default:
			nid, _, err := insertItem(ctx, tx, newItemRow{scope: sc, visibility: scope.Household, yearID: y.ID, person: &person,
				category: CatKrankheit, desc: medicalTotalDescription(p, year), amount: sum, share: decimal.NewFromInt(1),
				status: ItemConfirmed, origin: originMedicalTotal, originKey: key})
			if err != nil {
				return err
			}
			id = nid
		}
		if err := queueEvaluation(ctx, s.jobs, tx, sc, y, 0, s.clock.Now(), true); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindItemChanged, SubjectItem, id, scope.Household, "user", nil)
	})
	if err != nil {
		return MedicalOverview{}, err
	}
	return s.MedicalOverview(ctx, sc, year)
}

func medicalTotalDescription(p Person, year int) string {
	return truncate(fmt.Sprintf("Krankheitskosten %d (%s)", year, p.DisplayName), 300)
}

// --- care entries ---

// CareInput is a new or changed care entry.
type CareInput struct {
	CaredName  string
	Pflegegrad int
	Helpless   bool
	Carers     int
	AtHome     bool
	Unpaid     bool
	DocumentID *uuid.UUID
	Shared     bool
}

// row is the entry's stored fields.
func (in CareInput) row() extrasport.CareEntry {
	return extrasport.CareEntry{CaredName: in.CaredName, Pflegegrad: in.Pflegegrad, Helpless: in.Helpless,
		Carers: in.Carers, DocumentID: in.DocumentID, Shared: in.Shared}
}

func (in CareInput) validate() error {
	switch {
	case strings.TrimSpace(in.CaredName) == "" || len([]rune(in.CaredName)) > 120:
		return fmt.Errorf("%w: name", ErrInvalid)
	case in.Pflegegrad < 1 || in.Pflegegrad > 5:
		return fmt.Errorf("%w: pflegegrad", ErrInvalid)
	case in.Carers < 1 || in.Carers > 10:
		return fmt.Errorf("%w: carers", ErrInvalid)
	case !in.AtHome || !in.Unpaid:
		// §33b Abs. 6: care at home (EU/EEA) without receiving pay for it.
		return fmt.Errorf("%w: confirm care at home without pay", ErrInvalid)
	}
	return nil
}

// listCare returns the caller's care entries of year (RLS: private rows, the caller's own; none
// when taxextras is not wired).
func (s *Service) listCare(ctx context.Context, tx pgx.Tx, year int) ([]CareEntry, error) {
	if s.extras == nil {
		return nil, nil
	}
	rows, err := s.extras.ListCare(ctx, tx, year)
	if rows == nil {
		return nil, err
	}
	out := make([]CareEntry, len(rows))
	for i, r := range rows {
		out[i] = CareEntry(r)
	}
	return out, err
}

func (s *Service) getCare(ctx context.Context, tx pgx.Tx, id uuid.UUID) (CareEntry, error) {
	e, err := s.extras.GetCare(ctx, tx, id)
	return CareEntry(e), err
}

// visibleDocument checks the caller may see a document (RLS on documents).
func (s *Service) visibleDocument(ctx context.Context, tx pgx.Tx, id *uuid.UUID) error {
	if id == nil {
		return nil
	}
	ok, err := s.extras.DocumentVisible(ctx, tx, *id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: document", ErrInvalid)
	}
	return nil
}

// CreateCare stores a confirmed care entry and its Pauschbetrag item.
func (s *Service) CreateCare(ctx context.Context, sc scope.Scope, year int, in CareInput) (CareEntry, error) {
	if _, err := s.system(year); err != nil {
		return CareEntry{}, err
	}
	in.CaredName = strings.TrimSpace(in.CaredName)
	if err := in.validate(); err != nil {
		return CareEntry{}, err
	}
	var out CareEntry
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := s.visibleDocument(ctx, tx, in.DocumentID); err != nil {
			return err
		}
		id, err := s.extras.InsertCare(ctx, tx, sc, year, in.row())
		if err != nil {
			return err
		}
		e, err := s.getCare(ctx, tx, id)
		if err != nil {
			return err
		}
		out = e
		return s.syncCareItem(ctx, tx, sc, e)
	})
	return out, err
}

// UpdateCare changes the caller's care entry (only its owner sees it) and keeps its item in step.
func (s *Service) UpdateCare(ctx context.Context, sc scope.Scope, id uuid.UUID, in CareInput) (CareEntry, error) {
	in.CaredName = strings.TrimSpace(in.CaredName)
	if err := in.validate(); err != nil {
		return CareEntry{}, err
	}
	var out CareEntry
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := s.getCare(ctx, tx, id); err != nil {
			return err
		}
		if err := s.visibleDocument(ctx, tx, in.DocumentID); err != nil {
			return err
		}
		if err := s.extras.UpdateCare(ctx, tx, id, in.row()); err != nil {
			return err
		}
		e, err := s.getCare(ctx, tx, id)
		if err != nil {
			return err
		}
		out = e
		return s.syncCareItem(ctx, tx, sc, e)
	})
	return out, err
}

// DeleteCare removes the caller's care entry and its item.
func (s *Service) DeleteCare(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		e, err := s.getCare(ctx, tx, id)
		if err != nil {
			return err
		}
		e.Pflegegrad, e.Helpless = 0, false // no Pauschbetrag (Merkzeichen H gives one too): drops the item
		if err := s.syncCareItem(ctx, tx, sc, e); err != nil {
			return err
		}
		return s.extras.DeleteCare(ctx, tx, id)
	})
}

// syncCareItem keeps the entry's agb.pflege item in step: the Pauschbetrag share of the year,
// confirmed (the person confirmed the care), private until the owner shares it; none for PG 1.
func (s *Service) syncCareItem(ctx context.Context, tx pgx.Tx, sc scope.Scope, e CareEntry) error {
	y, _, err := ensureYear(ctx, tx, sc, e.Year)
	if err != nil {
		return err
	}
	amount := e.PflegePauschbetrag(e.Year)
	vis := scope.Private
	if e.Shared {
		vis = scope.Household
	}
	desc := truncate("Pflege-Pauschbetrag PG "+e.pgLabel()+": "+e.CaredName, 300)
	cur, err := itemByOrigin(ctx, tx, y.ID, originMedicalCare, careKey(e.ID))
	found := err == nil && cur.OwnerID == sc.UserID
	if err != nil && !isNotFound(err) {
		return err
	}
	var id uuid.UUID
	switch {
	case !amount.IsPositive() && !found:
		return nil
	case !amount.IsPositive():
		if err := deleteOwnItem(ctx, tx, cur.ID); err != nil {
			return err
		}
		id, vis = cur.ID, cur.Visibility
	case found:
		visChanged := cur.Visibility != vis
		cur.Amount, cur.Description, cur.Visibility, cur.Status = amount, desc, vis, ItemConfirmed
		if err := rewriteItem(ctx, tx, cur); err != nil {
			return err
		}
		if visChanged {
			if err := setItemEvidenceVisibility(ctx, tx, cur.ID, vis); err != nil {
				return err
			}
		}
		id = cur.ID
	default:
		nid, _, err := insertItem(ctx, tx, newItemRow{scope: sc, visibility: vis, yearID: y.ID, person: uid(sc.UserID),
			category: CatPflege, desc: desc, amount: amount, share: decimal.NewFromInt(1), status: ItemConfirmed,
			origin: originMedicalCare, originKey: careKey(e.ID)})
		if err != nil {
			return err
		}
		if e.DocumentID != nil && nid != uuid.Nil {
			if _, _, err := insertEvidence(ctx, tx, sc, vis, nid, EvidenceKey{Kind: "document", ID: *e.DocumentID}, "certificate"); err != nil {
				return err
			}
		}
		id = nid
	}
	if err := queueEvaluation(ctx, s.jobs, tx, sc, y, 0, s.clock.Now(), true); err != nil {
		return err
	}
	return s.publish(ctx, tx, sc, KindItemChanged, SubjectItem, id, vis, "user", nil)
}
