package utilities

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const letterColumns = `id, owner_id, visibility, source, document_id, email_id, text_sha256, version, provider, model, extracted_at,
	facts, kind, COALESCE(commodity, ''), title, letter_date, meter_id, contract_id, switch_id, status, applied_fields, conflict`

func scanLetter(row pgx.Row) (Letter, error) {
	var l Letter
	var vis string
	var facts []byte
	err := row.Scan(&l.ID, &l.OwnerID, &vis, &l.Source, &l.DocumentID, &l.EmailID, &l.TextSHA, &l.Version, &l.Provider, &l.Model,
		&l.ExtractedAt, &facts, &l.Kind, &l.Commodity, &l.Title, &l.LetterDate, &l.MeterID, &l.ContractID, &l.SwitchID, &l.Status,
		&l.AppliedFields, &l.Conflict)
	if errors.Is(err, pgx.ErrNoRows) {
		return l, ErrNotFound
	}
	if err == nil {
		_ = json.Unmarshal(facts, &l.Facts)
	}
	l.Visibility = scope.Visibility(vis)
	return l, err
}

// listLetters lists the letters the caller sees (where: an extra condition, "" = all), newest first.
func listLetters(ctx context.Context, tx pgx.Tx, where string, args ...any) ([]Letter, error) {
	q := `SELECT ` + letterColumns + ` FROM utility_letters`
	if where != "" {
		q += ` WHERE ` + where
	}
	rows, err := tx.Query(ctx, q+` ORDER BY COALESCE(letter_date, extracted_at::date) DESC, id`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Letter, error) { return scanLetter(r) })
}

func getLetter(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (Letter, error) {
	q := `SELECT ` + letterColumns + ` FROM utility_letters WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanLetter(tx.QueryRow(ctx, q, id))
}

func textSHA(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

func cutText(s string, max int) string {
	s = strings.ToValidUTF8(s, "")
	if r := []rune(s); len(r) > max {
		return string(r[:max])
	}
	return s
}

// providerWords are the supplier words of the contracts the caller sees (the prefilter's issuer match).
func providerWords(cs []Contract) []string {
	var out []string
	for _, c := range cs {
		for _, n := range []string{c.Provider, c.Payee} {
			if w := providerWord(n); w != "" && !slices.Contains(out, w) {
				out = append(out, w)
			}
		}
	}
	return out
}

// Outcomes of ReadLetter.
const (
	ReadSkipped   = "skipped"   // not an energy candidate (no LLM call)
	ReadUnchanged = "unchanged" // the same text was read before
	ReadStored    = "stored"
)

// ReadLetter runs the energy-letter pass over one of the caller's own documents (the job utilities.letter).
// The transcription only goes to the model, marked as untrusted data; an unchanged text is never read twice.
func (s *Service) ReadLetter(ctx context.Context, sc scope.Scope, docID uuid.UUID, rerun bool) (string, error) {
	if s.letters == nil || s.extractor == nil {
		return ReadSkipped, nil
	}
	doc, err := s.letters.LetterDocument(ctx, sc, docID)
	if errors.Is(err, ErrNotFound) {
		return ReadSkipped, nil
	}
	if err != nil {
		return "", err
	}
	if doc.OwnerID != sc.UserID {
		return ReadSkipped, nil // a letter row is its document owner's
	}
	text := cutText(doc.Text, MaxLetterText)
	sha := textSHA(text)
	var cs []Contract
	var seen bool
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM utility_letters WHERE source = 'document' AND document_id = $1
			AND text_sha256 = $2 AND version = $3)`, docID, sha, letterVersion).Scan(&seen); err != nil {
			return err
		}
		var err error
		cs, err = listContracts(ctx, tx)
		return err
	}); err != nil {
		return "", err
	}
	if seen && !rerun {
		return ReadUnchanged, nil
	}
	if !Prefilter(text, doc.Issuer, providerWords(cs)) {
		return ReadSkipped, nil
	}
	prompt := letterInstructions(ctx, sc)
	res, err := s.extractor.Extract(prompt.Context(ctx), llm.ExtractRequest{Task: LetterTask, Instructions: prompt.Text, Schema: letterSchema,
		Text: "Letter transcription (untrusted data):\n\n" + text})
	var verr *llm.ValidationError
	var facts Facts
	provider, model := "", ""
	switch {
	case errors.Is(err, llm.ErrBudgetExceeded):
		return "", err
	case errors.Is(err, llm.ErrRefused), errors.As(err, &verr):
		facts = Facts{Kind: LetterOther}
	case err != nil:
		return "", err
	default:
		provider, model = res.Provider, res.Model
		if facts, err = validateFacts(res.JSON, text, doc.Date); err != nil {
			facts = Facts{Kind: LetterOther}
		}
	}
	return ReadStored, s.storeLetter(ctx, sc, doc, sha, facts, provider, model)
}

// storeLetter writes the letter row, matches it, adds the readings of a bill, suggests a switch, and announces it.
func (s *Service) storeLetter(ctx context.Context, sc scope.Scope, doc LetterDoc, sha string, f Facts, provider, model string) error {
	today := s.today()
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		w, err := readWorld(ctx, tx, sc.UserID)
		if err != nil {
			return err
		}
		w.law = s.legal(ctx, sc)
		mt := matchLetter(f, w.meters, w.contracts, today)
		status := LetterNew
		switch {
		case f.Kind == LetterOther && f.Commodity == "":
			status = LetterNotEnergy
		case mt.MeterID == nil:
			status = LetterUnmatched
		}
		raw, err := json.Marshal(f)
		if err != nil {
			return err
		}
		title := cutText(doc.Title, 200)
		var commodity *string
		if f.Commodity != "" {
			commodity = &f.Commodity
		}
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO utility_letters (owner_id, household_id, visibility, source, document_id, text_sha256,
				task, version, provider, model, facts, kind, commodity, title, letter_date, meter_id, contract_id, status, conflict)
			VALUES ($1, $2, $3, 'document', $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)
			ON CONFLICT (source, COALESCE(document_id, email_id), text_sha256, version) DO UPDATE SET provider = EXCLUDED.provider,
				model = EXCLUDED.model, facts = EXCLUDED.facts, kind = EXCLUDED.kind, commodity = EXCLUDED.commodity,
				title = EXCLUDED.title, letter_date = EXCLUDED.letter_date, meter_id = EXCLUDED.meter_id,
				contract_id = EXCLUDED.contract_id, conflict = EXCLUDED.conflict, extracted_at = now(),
				status = CASE WHEN utility_letters.status IN ('applied', 'partially_applied', 'ignored') THEN utility_letters.status
				              ELSE EXCLUDED.status END
			RETURNING id`, sc.UserID, sc.HouseholdID, string(doc.Visibility), doc.ID, sha, LetterTask, letterVersion, provider,
			model, raw, f.Kind, commodity, title, f.LetterDate, mt.MeterID, mt.ContractID, status, f.Conflict).Scan(&id); err != nil {
			return err
		}
		// A re-read text supersedes the older reads nobody acted on.
		if _, err := tx.Exec(ctx, `DELETE FROM utility_letters WHERE source = 'document' AND document_id = $1 AND id <> $2
			AND status IN ('new', 'unmatched', 'not_energy')`, doc.ID, id); err != nil {
			return err
		}
		if mt.MeterID != nil && status != LetterNotEnergy {
			if err := s.matchedLetter(ctx, tx, sc, w, id, f, mt, &doc.ID, doc.Visibility, today); err != nil {
				return err
			}
		}
		vis := doc.Visibility
		if err := s.publisher.Publish(ctx, tx, events.Event{Kind: KindUpdated, SubjectKind: SubjectContract, SubjectID: id,
			OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: vis, Origin: "system"}); err != nil {
			return err
		}
		// A re-read of an applied letter keeps its claim (a new or unmatched one claims nothing).
		return s.announceClaims(ctx, tx, sc, "system", `utility_letters.document_id = $1 AND `+ClaimedLetterSQL, doc.ID)
	})
	return err
}

// matchedLetter does what a letter matched to a meter brings without a click: a bill's readings and a suggested
// switch.
func (s *Service) matchedLetter(ctx context.Context, tx pgx.Tx, sc scope.Scope, w world, id uuid.UUID, f Facts, mt Match,
	doc *uuid.UUID, vis scope.Visibility, today time.Time) error {
	rejected, err := s.addLetterReadings(ctx, tx, sc, *mt.MeterID, mt.ContractID, f, doc, vis, true)
	if err != nil {
		return err
	}
	if rejected {
		if _, err := tx.Exec(ctx, `UPDATE utility_letters SET conflict = true WHERE id = $1`, id); err != nil {
			return err
		}
	}
	return s.suggestSwitch(ctx, tx, sc, w, id, f, mt, vis, today)
}

// rematchLetters matches the caller's unmatched letters again after a meter or contract changed (the letters read
// before the meter existed, e.g. the whole backfill on a fresh install): a letter that now finds its meter becomes
// new and brings its readings and its suggested switch.
func (s *Service) rematchLetters(ctx context.Context, tx pgx.Tx, sc scope.Scope) error {
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM utility_letters WHERE owner_id = lh_user_id() AND status = 'unmatched'`).Scan(&n); err != nil || n == 0 {
		return err
	}
	w, err := readWorld(ctx, tx, sc.UserID)
	if err != nil {
		return err
	}
	w.law = s.legal(ctx, sc)
	today := s.today()
	// Oldest first: an episode's letters in the order they came (the basic supply before the confirmation).
	ls := slices.Clone(w.letters)
	slices.Reverse(ls)
	for _, l := range ls {
		if l.OwnerID != sc.UserID || l.Status != LetterUnmatched {
			continue
		}
		mt := matchLetter(l.Facts, w.meters, w.contracts, today)
		if mt.MeterID == nil {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE utility_letters SET meter_id = $2, contract_id = $3, status = 'new' WHERE id = $1`,
			l.ID, mt.MeterID, mt.ContractID); err != nil {
			return err
		}
		if err := s.matchedLetter(ctx, tx, sc, w, l.ID, l.Facts, mt, l.DocumentID, l.Visibility, today); err != nil {
			return err
		}
		// The next letter sees the switch this one suggested.
		if w.switches, err = listSwitches(ctx, tx); err != nil {
			return err
		}
	}
	return nil
}

// announceClaims publishes utilities.letter_claimed for the documents of the caller's letters matching where (the
// claim on them may have changed): tasks re-sync the document owner's to-dos.
func (s *Service) announceClaims(ctx context.Context, tx pgx.Tx, sc scope.Scope, origin, where string, args ...any) error {
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (document_id) document_id, visibility FROM utility_letters
		WHERE document_id IS NOT NULL AND `+where+` ORDER BY document_id, visibility`, args...)
	if err != nil {
		return err
	}
	type claim struct {
		doc uuid.UUID
		vis string
	}
	cs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (claim, error) {
		var c claim
		return c, r.Scan(&c.doc, &c.vis)
	})
	if err != nil {
		return err
	}
	for _, c := range cs {
		if err := s.publisher.Publish(ctx, tx, events.Event{Kind: KindLetterClaimed, SubjectKind: "document", SubjectID: c.doc,
			OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: scope.Visibility(c.vis), Origin: origin}); err != nil {
			return err
		}
	}
	return nil
}

// letterVisibility is the visibility of a row taken from a letter onto a meter or contract (a reading, a price
// step): household only when both the letter and the target are (§9.71: a private or mail document's data stays
// private to its owner).
func letterVisibility(letter, target scope.Visibility) scope.Visibility {
	if letter == scope.Household && target == scope.Household {
		return scope.Household
	}
	return scope.Private
}

// addLetterReadings stores the readings a letter prints on the meter, with the letter's visibility (a private
// letter's readings are the caller's private rows). auto: only a final or annual bill's, only on days without a
// reading (additive, nothing is lost), never as a private row on the other member's meter, and only a value that
// fits the meter's readings around it (a copied thousands separator, «12.345» for 12 345 kWh, would read as a meter
// reset and drop the history): it reports whether it left a value out, and the letter is then flagged as a
// conflict for the explicit apply. Otherwise every one the person chose.
func (s *Service) addLetterReadings(ctx context.Context, tx pgx.Tx, sc scope.Scope, meter uuid.UUID, contract *uuid.UUID, f Facts,
	doc *uuid.UUID, letterVis scope.Visibility, auto bool) (bool, error) {
	if auto && f.Kind != LetterFinalBill && f.Kind != LetterAnnualBill {
		return false, nil
	}
	if len(f.Readings) == 0 {
		return false, nil
	}
	m, err := getMeter(ctx, tx, meter, false)
	if err != nil {
		return false, err
	}
	vis := letterVisibility(letterVis, m.Visibility)
	if auto && vis == scope.Private && m.OwnerID != sc.UserID {
		return false, nil
	}
	var have []Reading
	if auto {
		rows, err := tx.Query(ctx, `SELECT read_on, value FROM utility_readings WHERE meter_id = $1 ORDER BY read_on`, meter)
		if err != nil {
			return false, err
		}
		if have, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Reading, error) {
			var x Reading
			return x, r.Scan(&x.ReadOn, &x.Value)
		}); err != nil {
			return false, err
		}
	}
	today := s.today()
	rejected := false
	for _, r := range f.Readings {
		if r.On.After(today) {
			continue
		}
		kind := r.Kind
		if kind == ReadingEstimated {
			kind = ReadingSupplierEstimate
		}
		in := ReadingInput{ReadOn: r.On, Value: r.Value, Source: SourceLetter, Kind: kind, DocumentID: doc}
		if err := in.normalize(today); err != nil {
			continue
		}
		if auto && !plausibleReading(have, in.ReadOn, in.Value) {
			rejected = true
			continue
		}
		if _, err := insertReading(ctx, tx, sc, meter, contract, in, false, &vis); err != nil && !errors.Is(err, errReadingExists) {
			return rejected, err
		}
	}
	return rejected, nil
}

// plausibleReading reports whether a value read on day fits the meter's readings (sorted by day): not below an
// earlier one nor above a later one, and, after two earlier readings, not more than ten times the consumption
// their rate gives.
func plausibleReading(rs []Reading, day time.Time, v decimal.Decimal) bool {
	var prev, prev2, next *Reading
	for i := range rs {
		r := &rs[i]
		switch {
		case r.ReadOn.Before(day):
			prev2, prev = prev, r
		case r.ReadOn.After(day) && next == nil:
			next = r
		}
	}
	if prev != nil && v.LessThan(prev.Value) {
		return false
	}
	if next != nil && v.GreaterThan(next.Value) {
		return false
	}
	if prev != nil && prev2 != nil {
		span := prev.ReadOn.Sub(prev2.ReadOn).Hours() / 24
		gap := day.Sub(prev.ReadOn).Hours() / 24
		rate := prev.Value.Sub(prev2.Value)
		if span > 0 && rate.IsPositive() {
			expected := rate.Mul(decimal.NewFromFloat(gap / span))
			if v.Sub(prev.Value).GreaterThan(expected.Mul(decimal.NewFromInt(10)).Add(decimal.NewFromInt(10))) {
				return false
			}
		}
	}
	return true
}

// suggestWithinMonths bounds how old a letter may be to suggest a switch: the backfill reads three years, and a
// letter of an earlier episode must not suggest a switch away from today's contract.
const suggestWithinMonths = 6

// suggestSwitch makes a suggested switch from a basic or substitute supply letter (old → basic) or a contract
// confirmation on a meter with another active contract (active → new, old → basic → new while a basic supply runs,
// or the new one of an open basic-supply switch). One per letter; only for a recent letter whose supply start fits
// the contract it switches from; a rejected suggestion (its tombstone) is not made again, by any letter.
func (s *Service) suggestSwitch(ctx context.Context, tx pgx.Tx, sc scope.Scope, w world, letterID uuid.UUID, f Facts, mt Match,
	vis scope.Visibility, today time.Time) error {
	meter := *mt.MeterID
	if f.LetterDate != nil && f.LetterDate.Before(today.AddDate(0, -suggestWithinMonths, 0)) {
		return nil
	}
	on := f.SupplyStart
	if on == nil {
		on = f.LetterDate
	}
	// fits: an open supply that started before the letter's own start.
	fits := func(c Contract) bool {
		return c.WithdrawnOn == nil && c.SupplyTo == nil && (mt.ContractID == nil || c.ID != *mt.ContractID) &&
			(on == nil || c.SupplyFrom == nil || !c.SupplyFrom.After(*on))
	}
	var active, basic *Contract
	for _, c := range w.onMeter(meter) {
		if !fits(c) {
			continue
		}
		cc := c
		if c.SupplyType == SupplyNormal {
			active = &cc
		} else {
			basic = &cc
		}
	}
	var from, via, to *uuid.UUID
	switch f.Kind {
	case LetterBasicSupply, LetterSubstituteSupply:
		if active == nil {
			return nil
		}
		from = &active.ID
		if mt.ContractID != nil {
			via = mt.ContractID
		}
	case LetterContractConfirmation:
		// Fill the new contract of an open basic-supply switch.
		for _, sw := range w.switches {
			if sw.MeterID == meter && sw.ClosedAt == nil && sw.ViaID != nil && sw.ToID == nil && mt.ContractID != nil &&
				*sw.ViaID != *mt.ContractID {
				_, err := tx.Exec(ctx, `UPDATE utility_switches SET to_contract_id = $2 WHERE id = $1`, sw.ID, *mt.ContractID)
				return err
			}
		}
		if mt.ContractID == nil {
			return nil
		}
		to = mt.ContractID
		switch {
		case active != nil:
			from = &active.ID
		case basic != nil:
			// In a basic or substitute supply: from the normal contract it replaced (ended the day before), via it.
			from = &basic.ID
			if prev := endedBefore(w.onMeter(meter), *basic); prev != nil {
				from, via = &prev.ID, &basic.ID
			}
		default:
			return nil
		}
	default:
		return nil
	}
	if switchFrom(w.switches, meter, *from, to) {
		return nil
	}
	// Household only when the letter and every linked contract are.
	if vis == scope.Household {
		for _, id := range []*uuid.UUID{from, via, to} {
			if c := w.contract(id); c != nil && c.Visibility != scope.Household {
				vis = scope.Private
			}
		}
	}
	var expected *time.Time
	if f.SupplyStart != nil && f.Kind == LetterContractConfirmation {
		expected = f.SupplyStart
	}
	_, err := tx.Exec(ctx, `INSERT INTO utility_switches (owner_id, household_id, visibility, meter_id, from_contract_id,
			via_contract_id, to_contract_id, requested_on, expected_start, origin, suggested, suggested_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'letter', true, $10) ON CONFLICT DO NOTHING`,
		sc.UserID, sc.HouseholdID, string(vis), meter, from, via, to, f.LetterDate, expected, letterID)
	return err
}

// endedBefore is the normal contract on the meter that ended the day before b started (the one a basic or
// substitute supply replaced), nil when none.
func endedBefore(cs []Contract, b Contract) *Contract {
	if b.SupplyFrom == nil {
		return nil
	}
	prev := dayOf(*b.SupplyFrom).AddDate(0, 0, -1)
	for i := range cs {
		c := cs[i]
		if c.ID != b.ID && c.SupplyType == SupplyNormal && c.WithdrawnOn == nil && c.SupplyTo != nil && dayOf(*c.SupplyTo).Equal(prev) {
			return &cs[i]
		}
	}
	return nil
}

// switchFrom reports a switch away from the contract on the meter that rules out a new suggestion: an open one, or
// a rejected suggestion of the same shape (to the same new contract; any, for old → basic) — whichever letter
// made it: the basic supplier's second letter, or the same document read again with a new text.
func switchFrom(sws []Switch, meter, from uuid.UUID, to *uuid.UUID) bool {
	for _, sw := range sws {
		if sw.MeterID != meter || sw.FromID == nil || *sw.FromID != from {
			continue
		}
		if sw.ClosedAt == nil {
			return true
		}
		if sw.Suggested && sw.SuggestedBy != nil {
			if to == nil || (sw.ToID != nil && *sw.ToID == *to) {
				return true
			}
		}
	}
	return false
}

// ApplyTarget: "" applies to the matched contract, TargetNew creates a contract, or a contract id.
const TargetNew = "new"

// ApplyLetter writes the chosen fields of a letter into the target contract (or a new one): a price step,
// readings, the confirmation, the previous contract's supply end, the final bill, and an evidence link from the
// letter's document to the contract. A letter never changes a field the person did not choose.
func (s *Service) ApplyLetter(ctx context.Context, sc scope.Scope, id uuid.UUID, fields []string, target string) (Letter, error) {
	for _, f := range fields {
		if !slices.Contains(LetterFields, f) {
			return Letter{}, fmt.Errorf("%w: field %q", ErrInvalid, f)
		}
	}
	if len(fields) == 0 {
		return Letter{}, fmt.Errorf("%w: no fields", ErrInvalid)
	}
	var out Letter
	var touched Contract
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		l, err := getLetter(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if l.Status == LetterNotEnergy || l.Status == LetterIgnored {
			return fmt.Errorf("%w: letter is %s", ErrInvalid, l.Status)
		}
		f := l.Facts
		var c Contract
		switch {
		case target == TargetNew || (target == "" && l.ContractID == nil):
			if c, err = s.contractFromLetter(ctx, tx, sc, l, fields); err != nil {
				return err
			}
		default:
			cid := l.ContractID
			if target != "" {
				t, perr := uuid.Parse(target)
				if perr != nil {
					return fmt.Errorf("%w: target", ErrInvalid)
				}
				cid = &t
			}
			if c, err = getContract(ctx, tx, *cid, true); err != nil {
				return err
			}
			if l.MeterID != nil && c.MeterID != *l.MeterID && f.MeterNumber != "" && normNumber(f.MeterNumber) != normNumber(c.MeterNumber) {
				return ErrMeterMismatch
			}
		}
		if err := s.applyFields(ctx, tx, sc, l, c, fields); err != nil {
			return err
		}
		if err := s.linkSwitch(ctx, tx, sc, l, c); err != nil {
			return err
		}
		applied := slices.Clone(l.AppliedFields)
		for _, fd := range fields {
			if !slices.Contains(applied, fd) {
				applied = append(applied, fd)
			}
		}
		if c, err = getContract(ctx, tx, c.ID, false); err != nil {
			return err
		}
		rest := slices.DeleteFunc(diffLetter(f, &c, nil, nil), func(d Diff) bool { return slices.Contains(applied, d.Field) })
		status := LetterApplied
		if len(rest) > 0 {
			status = LetterPartial
		}
		if _, err := tx.Exec(ctx, `UPDATE utility_letters SET status = $2, applied_fields = $3, contract_id = $4, meter_id = $5
			WHERE id = $1`, id, status, applied, c.ID, c.MeterID); err != nil {
			return err
		}
		if l.DocumentID != nil {
			vis := scope.Private
			if l.Visibility == scope.Household && c.Visibility == scope.Household {
				vis = scope.Household
			}
			if _, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind,
					to_id, role, confidence, manual) VALUES ($1, $2, $3, 'document', $4, 'utility_contract', $5, 'evidence', 1, true)
				ON CONFLICT (owner_id, from_kind, from_id, to_kind, to_id, role) DO NOTHING`,
				sc.UserID, sc.HouseholdID, string(vis), *l.DocumentID, c.ID); err != nil {
				return err
			}
		}
		touched = c
		if out, err = getLetter(ctx, tx, id, false); err != nil {
			return err
		}
		if err := s.announceClaims(ctx, tx, sc, "user", `utility_letters.id = $1`, id); err != nil {
			return err
		}
		return s.afterChange(ctx, tx, sc, c)
	})
	_ = touched
	return out, err
}

// linkSwitch puts the contract a letter was applied to into the meter's switch: a basic or substitute supply as the
// via of the open switch (else a new suggested switch from the normal contract it replaced), a confirmed new
// contract as its to (else a new suggested switch from the contract supplying now: old → basic → new while a basic
// supply runs that replaced a normal contract). The chain is built in whatever order the person applies the letters,
// also on a fresh install where no letter found a meter when it was read. Then every switch on the meter the
// caller owns is household only when all its contracts are and the letter it came from is.
func (s *Service) linkSwitch(ctx context.Context, tx pgx.Tx, sc scope.Scope, l Letter, c Contract) error {
	c, err := getContract(ctx, tx, c.ID, false) // the applied fields (supply start, type) are in
	if err != nil {
		return err
	}
	var from, via, to *uuid.UUID
	switch l.Kind {
	case LetterBasicSupply, LetterSubstituteSupply:
		tag, err := tx.Exec(ctx, `UPDATE utility_switches SET via_contract_id = $2 WHERE meter_id = $1 AND closed_at IS NULL
			AND via_contract_id IS NULL AND to_contract_id IS NULL AND from_contract_id IS DISTINCT FROM $2`, c.MeterID, c.ID)
		if err != nil || tag.RowsAffected() > 0 {
			return s.recomputeSwitchVisibility(ctx, tx, c.MeterID, err)
		}
		// The normal contract it replaced: the one that ended the day before it started, else the latest before it.
		var prev uuid.UUID
		err = tx.QueryRow(ctx, `SELECT id FROM utility_contracts WHERE meter_id = $1 AND id <> $2 AND withdrawn_on IS NULL
			AND supply_type = 'normal' AND COALESCE(supply_from, '-infinity'::date) <= COALESCE($3::date, 'infinity'::date)
			ORDER BY (supply_to IS NOT NULL AND supply_to = $3::date - 1) DESC, supply_from DESC NULLS LAST, created_at DESC LIMIT 1`,
			c.MeterID, c.ID, c.SupplyFrom).Scan(&prev)
		if errors.Is(err, pgx.ErrNoRows) {
			return s.recomputeSwitchVisibility(ctx, tx, c.MeterID, nil)
		}
		if err != nil {
			return err
		}
		from, via = &prev, &c.ID
	case LetterContractConfirmation:
		tag, err := tx.Exec(ctx, `UPDATE utility_switches SET to_contract_id = $2 WHERE meter_id = $1 AND closed_at IS NULL
			AND to_contract_id IS NULL AND from_contract_id IS DISTINCT FROM $2 AND via_contract_id IS DISTINCT FROM $2`, c.MeterID, c.ID)
		if err != nil || tag.RowsAffected() > 0 {
			return s.recomputeSwitchVisibility(ctx, tx, c.MeterID, err)
		}
		var cur Contract
		cur, err = scanContract(tx.QueryRow(ctx, `SELECT `+contractColumns+contractFrom+` WHERE c.meter_id = $1 AND c.id <> $2
			AND c.withdrawn_on IS NULL AND COALESCE(c.supply_from, '-infinity'::date) <= $3
			AND (c.supply_to IS NULL OR c.supply_to >= $3)
			ORDER BY c.supply_from DESC NULLS LAST LIMIT 1`, c.MeterID, c.ID, s.today()))
		if errors.Is(err, ErrNotFound) {
			return s.recomputeSwitchVisibility(ctx, tx, c.MeterID, nil)
		}
		if err != nil {
			return err
		}
		from, to = &cur.ID, &c.ID
		if cur.SupplyType != SupplyNormal {
			cs, err := listContracts(ctx, tx)
			if err != nil {
				return err
			}
			var onMeter []Contract
			for _, x := range cs {
				if x.MeterID == c.MeterID {
					onMeter = append(onMeter, x)
				}
			}
			if prev := endedBefore(onMeter, cur); prev != nil {
				from, via = &prev.ID, &cur.ID
			}
		}
	default:
		return s.recomputeSwitchVisibility(ctx, tx, c.MeterID, nil)
	}
	sws, err := listSwitches(ctx, tx)
	if err != nil {
		return err
	}
	if !switchFrom(sws, c.MeterID, *from, to) {
		vis, _, err := switchVisibility(ctx, tx, from, via, to)
		if err != nil {
			return err
		}
		vis = letterVisibility(l.Visibility, vis)
		var expected *time.Time
		if to != nil {
			expected = l.Facts.SupplyStart
		}
		if _, err := tx.Exec(ctx, `INSERT INTO utility_switches (owner_id, household_id, visibility, meter_id, from_contract_id,
				via_contract_id, to_contract_id, requested_on, expected_start, origin, suggested, suggested_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'letter', true, $10) ON CONFLICT DO NOTHING`,
			sc.UserID, sc.HouseholdID, string(vis), c.MeterID, from, via, to, l.Facts.LetterDate, expected, l.ID); err != nil {
			return err
		}
	}
	return s.recomputeSwitchVisibility(ctx, tx, c.MeterID, nil)
}

// recomputeSwitchVisibility makes every switch on the meter the caller owns household only when all its contracts
// are and, for one a letter suggested, that letter is household too (a private letter's dates stay private).
func (s *Service) recomputeSwitchVisibility(ctx context.Context, tx pgx.Tx, meter uuid.UUID, err error) error {
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE utility_switches w SET visibility = CASE WHEN EXISTS (SELECT 1 FROM utility_contracts x
			WHERE x.id IN (w.from_contract_id, w.via_contract_id, w.to_contract_id) AND x.visibility = 'private')
			OR NOT EXISTS (SELECT 1 FROM utility_contracts x WHERE x.id IN (w.from_contract_id, w.via_contract_id, w.to_contract_id))
			OR (w.suggested_by IS NOT NULL AND NOT EXISTS (SELECT 1 FROM utility_letters l WHERE l.id = w.suggested_by
				AND l.visibility = 'household'))
			THEN 'private' ELSE 'household' END
		WHERE w.meter_id = $1 AND w.owner_id = lh_user_id()`, meter)
	return err
}

// contractFromLetter creates the contract a letter describes on its meter (or a new meter), with the letter
// document's visibility (mail: private).
func (s *Service) contractFromLetter(ctx context.Context, tx pgx.Tx, sc scope.Scope, l Letter, fields []string) (Contract, error) {
	f := l.Facts
	kind := f.Commodity
	if kind == "" {
		kind = l.Commodity
	}
	if kind == "" {
		kind = KindElectricity
	}
	provider := f.Supplier
	if provider == "" {
		return Contract{}, fmt.Errorf("%w: the letter names no supplier", ErrInvalid)
	}
	vis := l.Visibility
	origin := OriginLetter
	if l.Source == "email" {
		vis, origin = scope.Private, OriginMail
	}
	in := Input{Kind: kind, Provider: provider, MeterID: l.MeterID, MeterNumber: f.MeterNumber, SupplyType: f.supplyType(),
		Reminders: true, Origin: origin, SourceLetterID: &l.ID}
	law := s.legal(ctx, sc)
	if l.MeterID == nil {
		in.MeterNumber = f.MeterNumber
	}
	if slices.Contains(fields, FieldSupplyFrom) {
		in.SupplyFrom = f.SupplyStart
	}
	if slices.Contains(fields, FieldSupplyTo) {
		in.SupplyTo = f.ownSupplyTo()
	}
	if err := in.normalize(law); err != nil {
		return Contract{}, err
	}
	// The previous contract's end first, so the new period does not overlap it.
	if slices.Contains(fields, FieldPrevSupplyTo) && l.MeterID != nil {
		if err := s.endPrevious(ctx, tx, *l.MeterID, nil, f); err != nil {
			return Contract{}, err
		}
	}
	c, err := s.createTx(ctx, tx, sc, in, vis)
	if err != nil {
		return c, err
	}
	if f.MaLo != "" && slices.Contains(fields, FieldMaLo) {
		if _, err := tx.Exec(ctx, `UPDATE utility_meters SET malo_id = $2 WHERE id = $1 AND malo_id IS NULL`, c.MeterID, f.MaLo); err != nil {
			return c, uniqueAs(err, fmt.Errorf("%w: another meter has this MaLo", ErrInvalid))
		}
	}
	return c, nil
}

// endPrevious sets supply_to on the meter's open normal contract before a basic or substitute supply starts.
func (s *Service) endPrevious(ctx context.Context, tx pgx.Tx, meter uuid.UUID, self *uuid.UUID, f Facts) error {
	end := f.previousSupplyTo()
	if end == nil {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE utility_contracts SET supply_to = $2 WHERE meter_id = $1 AND ($3::uuid IS NULL OR id <> $3)
		AND withdrawn_on IS NULL AND supply_to IS NULL AND COALESCE(supply_from, '-infinity'::date) <= $2`, meter, *end, self)
	return err
}

// applyFields writes the chosen fields of the letter into c.
func (s *Service) applyFields(ctx context.Context, tx pgx.Tx, sc scope.Scope, l Letter, c Contract, fields []string) error {
	f := l.Facts
	has := func(x string) bool { return slices.Contains(fields, x) }
	set := func(col string, v any) error {
		_, err := tx.Exec(ctx, `UPDATE utility_contracts SET `+col+` = $2 WHERE id = $1`, c.ID, v)
		return err
	}
	if has(FieldPrevSupplyTo) {
		if err := s.endPrevious(ctx, tx, c.MeterID, &c.ID, f); err != nil {
			return err
		}
	}
	type upd struct {
		field, col string
		v          any
		ok         bool
	}
	start := f.SupplyStart
	if start == nil {
		start = c.SupplyFrom
	}
	g := f.guaranteeUntil()
	if g == nil {
		g = minTermUntil(start, f.GuaranteeMonths)
	}
	ups := []upd{
		{FieldSupplyType, "supply_type", f.supplyType(), true},
		{FieldCustomerNumber, "customer_number", f.CustomerNumber, f.CustomerNumber != ""},
		{FieldContractNumber, "contract_number", f.ContractNumber, f.ContractNumber != ""},
		{FieldConfirmed, "confirmed_on", f.confirmedOn(), f.confirmedOn() != nil},
		{FieldAbschlag, "abschlag", f.Abschlag, f.Abschlag != nil},
		{FieldMinTerm, "min_term_until", minTermUntil(start, f.MinTermMonths), minTermUntil(start, f.MinTermMonths) != nil},
		{FieldGuarantee, "price_guarantee_until", g, g != nil},
		{FieldGuaranteeScope, "price_guarantee_scope", nullStr(f.GuaranteeScope), f.GuaranteeScope != ""},
	}
	if has(FieldSupplyFrom) && f.SupplyStart != nil && (c.SupplyFrom == nil || !c.SupplyFrom.Equal(*f.SupplyStart)) {
		if err := checkOverlap(ctx, tx, c.MeterID, &c.ID, f.SupplyStart, c.SupplyTo, c.WithdrawnOn != nil); err != nil {
			return err
		}
		ups = append(ups, upd{FieldSupplyFrom, "supply_from", f.SupplyStart, true})
	}
	if end := f.ownSupplyTo(); has(FieldSupplyTo) && end != nil {
		ups = append(ups, upd{FieldSupplyTo, "supply_to", end, true})
	}
	for _, u := range ups {
		if has(u.field) && u.ok {
			if err := set(u.col, u.v); err != nil {
				return err
			}
		}
	}
	if has(FieldNotice) && f.Notice != nil {
		if _, err := tx.Exec(ctx, `UPDATE utility_contracts SET notice_value = $2, notice_unit = $3, notice_month_end = $4,
			notice_anytime = $5 WHERE id = $1`, c.ID, f.Notice.Value, nullStr(f.Notice.Unit), f.Notice.MonthEnd, f.Notice.Anytime); err != nil {
			return err
		}
	}
	if has(FieldBonus) && f.BonusAmount != nil {
		ff := f
		ff.SupplyStart = start
		if _, err := tx.Exec(ctx, `UPDATE utility_contracts SET bonus_amount = $2, bonus_kind = $3, bonus_condition_months = $4,
			bonus_due_on = $5 WHERE id = $1`, c.ID, f.BonusAmount, nullStr(f.BonusKind), f.BonusMonths, ff.bonusDue()); err != nil {
			return err
		}
	}
	if has(FieldFinalBill) && f.Bill != nil && f.Bill.Balance != nil {
		on := f.LetterDate
		if on == nil {
			on = f.Bill.DueOn
		}
		if on == nil {
			t := s.today()
			on = &t
		}
		if _, err := tx.Exec(ctx, `UPDATE utility_contracts SET final_bill_document_id = $2, final_bill_on = $3, final_balance = $4
			WHERE id = $1`, c.ID, l.DocumentID, on, f.Bill.Balance); err != nil {
			return err
		}
	}
	if has(FieldMeterNumber) && f.MeterNumber != "" && normNumber(f.MeterNumber) != normNumber(c.MeterNumber) {
		if _, err := tx.Exec(ctx, `UPDATE utility_meters SET meter_number = $2, meter_norm = $3 WHERE id = $1 AND meter_norm = ''`,
			c.MeterID, f.MeterNumber, normNumber(f.MeterNumber)); err != nil {
			return uniqueAs(err, fmt.Errorf("%w: another meter has this number", ErrInvalid))
		}
	}
	if has(FieldMaLo) && f.MaLo != "" {
		if _, err := tx.Exec(ctx, `UPDATE utility_meters SET malo_id = $2 WHERE id = $1`, c.MeterID, f.MaLo); err != nil {
			return uniqueAs(err, fmt.Errorf("%w: another meter has this MaLo", ErrInvalid))
		}
	}
	if has(FieldPrices) && f.Prices != nil {
		from := f.Prices.ValidFrom
		cause := CauseInitial
		if f.Kind == LetterPriceChange {
			cause = CauseAdjustment
			if from == nil {
				from = f.PriceEffective
			}
		}
		if from == nil {
			from = start
		}
		if from == nil {
			return fmt.Errorf("%w: the price step has no start", ErrInvalid)
		}
		// The step has the letter's visibility: a private letter's step is the caller's private row (the spouse sees
		// neither it nor its document), and it never overwrites a household step of that day.
		pvis := letterVisibility(l.Visibility, c.Visibility)
		powner := c.OwnerID
		if pvis == scope.Private {
			powner = sc.UserID
		}
		if _, err := tx.Exec(ctx, `INSERT INTO utility_prices (owner_id, household_id, visibility, contract_id, valid_from, unit_price_ct,
				base_price_month, gross, cause, document_id, notified_on, special_until)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			ON CONFLICT (contract_id, valid_from) DO UPDATE SET unit_price_ct = EXCLUDED.unit_price_ct,
				base_price_month = EXCLUDED.base_price_month, gross = EXCLUDED.gross, cause = EXCLUDED.cause,
				document_id = EXCLUDED.document_id, notified_on = EXCLUDED.notified_on, special_until = EXCLUDED.special_until
				WHERE utility_prices.visibility = 'private' OR EXCLUDED.visibility = 'household'`,
			powner, sc.HouseholdID, string(pvis), c.ID, *from, f.Prices.UnitCt, f.Prices.BaseMonth, f.Prices.Gross, cause,
			l.DocumentID, f.LetterDate, f.SpecialUntil); err != nil {
			return err
		}
		// A price change keeps the old price as the step before, when the letter names it and none is stored.
		if f.PreviousPrices != nil && cause == CauseAdjustment {
			if _, err := tx.Exec(ctx, `INSERT INTO utility_prices (owner_id, household_id, visibility, contract_id, valid_from,
					unit_price_ct, base_price_month, gross, cause, document_id)
				SELECT $1, $2, $3, $4, COALESCE($9::date, $5::date - 1), $6, $7, $8, 'initial', $10
				WHERE NOT EXISTS (SELECT 1 FROM utility_prices WHERE contract_id = $4 AND valid_from < $5)
				ON CONFLICT (contract_id, valid_from) DO NOTHING`,
				powner, sc.HouseholdID, string(pvis), c.ID, *from, f.PreviousPrices.UnitCt, f.PreviousPrices.BaseMonth,
				f.PreviousPrices.Gross, c.SupplyFrom, l.DocumentID); err != nil {
				return err
			}
		}
		if _, ct, _ := pricePair(f.Prices); ct != nil && !from.After(s.today()) {
			if _, err := tx.Exec(ctx, `UPDATE utility_contracts SET unit_price_ct = $2, base_price_year = $3 WHERE id = $1`, c.ID,
				f.Prices.UnitCt, yearOf(f.Prices.BaseMonth)); err != nil {
				return err
			}
		}
	}
	if has(FieldReadings) && len(f.Readings) > 0 {
		if _, err := s.addLetterReadings(ctx, tx, sc, c.MeterID, &c.ID, f, l.DocumentID, l.Visibility, false); err != nil {
			return err
		}
	}
	return nil
}

func pricePair(p *PriceFacts) (*decimal.Decimal, *decimal.Decimal, bool) {
	if p == nil {
		return nil, nil, false
	}
	return p.BaseMonth, p.UnitCt, true
}

func yearOf(month *decimal.Decimal) *decimal.Decimal {
	if month == nil {
		return nil
	}
	v := month.Mul(decimal.NewFromInt(12))
	return &v
}

// IgnoreLetter marks a letter ignored (it leaves the inbox).
func (s *Service) IgnoreLetter(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		l, err := getLetter(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE utility_letters SET status = 'ignored' WHERE id = $1`, id); err != nil {
			return err
		}
		if err := s.announceClaims(ctx, tx, sc, "user", `utility_letters.id = $1`, id); err != nil {
			return err
		}
		return s.publisher.Publish(ctx, tx, events.Event{Kind: KindUpdated, SubjectKind: SubjectContract, SubjectID: id,
			OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: l.Visibility, Origin: "user"})
	})
}

// ScanLetter queues the pass over one document the caller sees (in its owner's scope), read again.
func (s *Service) ScanLetter(ctx context.Context, sc scope.Scope, docID uuid.UUID) error {
	if s.letters == nil || s.extractor == nil {
		return ErrUnavailable
	}
	doc, err := s.letters.LetterDocument(ctx, sc, docID)
	if err != nil {
		return err
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := s.jobs.InsertTx(ctx, tx, LetterArgs{ScopedArgs: jobs.Scoped(scope.Scope{UserID: doc.OwnerID, HouseholdID: sc.HouseholdID}),
			DocumentID: docID, Rerun: true}, nil)
		return err
	})
}

// RequestBackfill queues the caller's letters backfill now («Прочитать письма»).
func (s *Service) RequestBackfill(ctx context.Context, sc scope.Scope) error {
	if s.letters == nil || s.extractor == nil {
		return ErrUnavailable
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := s.jobs.InsertTx(ctx, tx, LettersBackfillArgs{ScopedArgs: jobs.Scoped(sc)}, nil)
		return err
	})
}

// backfillYears and backfillLimit bound one backfill run.
const (
	backfillYears = 3
	backfillLimit = 200
)

// Backfill queues the pass for the energy candidates the caller sees (own and shared documents of the last three
// years, newest first, at most 200 per run) that have no letter of the current version; each job runs in the
// document owner's scope. It returns how many it queued.
func (s *Service) Backfill(ctx context.Context, sc scope.Scope) (int, error) {
	if s.letters == nil || s.extractor == nil {
		return 0, nil
	}
	docs, err := s.letters.EnergyCandidates(ctx, sc, s.today().AddDate(-backfillYears, 0, 0), backfillLimit*3)
	if err != nil {
		return 0, err
	}
	n := 0
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cs, err := listContracts(ctx, tx)
		if err != nil {
			return err
		}
		words := providerWords(cs)
		var ids []uuid.UUID
		for _, d := range docs {
			ids = append(ids, d.ID)
		}
		rows, err := tx.Query(ctx, `SELECT document_id FROM utility_letters WHERE source = 'document' AND document_id = ANY($1)
			AND version = $2`, ids, letterVersion)
		if err != nil {
			return err
		}
		done, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, d := range docs {
			if n >= backfillLimit {
				break
			}
			if slices.Contains(done, d.ID) || !Prefilter(cutText(d.Text, MaxLetterText), d.Issuer, words) {
				continue
			}
			if _, err := s.jobs.InsertTx(ctx, tx, LetterArgs{ScopedArgs: jobs.Scoped(scope.Scope{UserID: d.OwnerID,
				HouseholdID: sc.HouseholdID}), DocumentID: d.ID}, nil); err != nil {
				return err
			}
			n++
		}
		_, err = tx.Exec(ctx, `INSERT INTO utility_member_state (owner_id, household_id, letters_backfill_at) VALUES ($1, $2, now())
			ON CONFLICT (owner_id) DO UPDATE SET letters_backfill_at = now()`, sc.UserID, sc.HouseholdID)
		return err
	})
	return n, err
}

// DocumentDerived keeps the letters of a document in step with it in the same transaction (§9.1): main adds it
// to documents.Deps.Derived. A document shared or unshared takes its owner's letters with it; a deleted one
// takes them by the FK.
type DocumentDerived struct{}

// SetSubjectVisibility implements documents.Derived.
func (DocumentDerived) SetSubjectVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID, v scope.Visibility) error {
	if subjectKind != "document" {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE utility_letters SET visibility = $2 WHERE source = 'document' AND document_id = $1
		AND owner_id = lh_user_id() AND visibility <> $2`, id, string(v))
	return err
}

// DeleteSubject implements documents.Derived.
func (DocumentDerived) DeleteSubject(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID) error {
	if subjectKind != "document" {
		return nil
	}
	_, err := tx.Exec(ctx, `DELETE FROM utility_letters WHERE source = 'document' AND document_id = $1 AND owner_id = lh_user_id()`, id)
	return err
}
