package cases

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Suggestions (§9.44): documents visible to the caller that name the same case reference
// (Aktenzeichen, Schadennummer, Kassenzeichen, Steuernummer, …) — at least two of them, or one and a
// booking whose remittance text carries it — make a suggested case; bookings and order mails with
// the reference join it. A suggestion whose reference or documents are in a case already offers the
// missing records for that case instead. Everything is read in the caller's scope: the spouse never
// gets a suggestion built from the owner's private documents or mail.

// SuggestedRecord is one record of a suggestion. URL is its page in the app ("" when the record
// cannot be resolved for the viewer).
type SuggestedRecord struct {
	Kind       string
	ID         uuid.UUID
	Title      string
	URL        string
	Date       *time.Time
	Visibility scope.Visibility
}

// Suggestion is a proposed case (CaseID nil) or records to add to an existing case.
//
// Title is language-neutral (issuer · reference · year, made of names and numbers only); a client
// builds its own localised title from Issuer, Reference, Year and Kind, and passes it on accept.
type Suggestion struct {
	Key       string
	Title     string
	Issuer    string
	Year      int // tax numbers: the year of the letters; 0 otherwise
	Kind      Kind
	Reference string
	RefKind   string
	CaseID    *uuid.UUID
	CaseTitle string
	Records   []SuggestedRecord
	Latest    time.Time
}

// suggestInput is what the pure clustering reads.
type suggestInput struct {
	docs      []SourceDocument
	bookings  []finport.Booking
	payables  []mailport.Payable
	cases     []caseRefs
	dismissed map[string]bool
}

// caseRefs is an existing case with its folded reference and the records it holds.
type caseRefs struct {
	c     Case
	ref   string
	items map[string]bool // kind:id
}

func foldRef(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// minBookingRef: a reference shorter than this is too likely to occur by chance in remittance text.
const minBookingRef = 6

// maxSuggestions bounds the list.
const maxSuggestions = 30

var (
	accidentWords  = regexp.MustCompile(`(?i)kfz|unfall|fahrzeug|auto|haftpflicht.*schaden|accident`)
	residenceWords = regexp.MustCompile(`(?i)ausländerbehörde|auslaenderbehoerde|landesamt\s+für\s+einwanderung|einwanderung|aufenthalt|immigration|\blea\b`)
	naturalWords   = regexp.MustCompile(`(?i)einbürgerung|einbuergerung|staatsangehörigkeit|naturali`)
)

func guessKind(refKind string, texts []string) Kind {
	all := strings.Join(texts, " ")
	switch {
	case naturalWords.MatchString(all):
		return KindNaturalisation
	case residenceWords.MatchString(all):
		return KindResidence
	case refKind == "tax_number":
		return KindTax
	case refKind == "pension_number":
		return KindPension
	case refKind == "claim" && accidentWords.MatchString(all):
		return KindAccident
	case refKind == "claim":
		return KindInsuranceClaim
	}
	return KindGeneral
}

// taxAuthorityWords: issuers whose Steuernummer is about the household's own taxes — the tax
// office, a tax adviser or Lohnsteuerhilfeverein.
var taxAuthorityWords = regexp.MustCompile(`(?i)finanzamt|finanzbeh(?:ö|oe)rde|steuerverwaltung|bundeszentralamt\s+f(?:ü|ue)r\s+steuern|\bbzst\b|steuerberat|lohnsteuerhilfe|tax\s+office`)

// householdTaxNumber reports whether a Steuernummer on d is the household's own. Every seller,
// utility and employer prints its own Steuernummer on its letterhead (§14 UStG): grouping by that
// would make one «tax case» of all invoices of one shop. So only a tax notice or a letter from a
// tax authority or adviser counts.
func householdTaxNumber(d SourceDocument) bool {
	return d.DocType == "tax_notice" || taxAuthorityWords.MatchString(d.Issuer)
}

type group struct {
	ref     DocRef
	year    int // tax numbers: one group per year of the letters
	docs    []SourceDocument
	records []SuggestedRecord
}

// suggest clusters the inputs. Pure: tested without a database.
func suggest(in suggestInput) []Suggestion {
	groups := map[string]*group{}
	var order []string
	for _, d := range in.docs {
		for _, r := range d.Refs {
			if r.Kind == "tax_number" && !householdTaxNumber(d) {
				continue
			}
			key := "ref:" + r.Value
			year := 0
			if r.Kind == "tax_number" {
				day := d.CreatedAt
				if d.Date != nil {
					day = *d.Date
				}
				year = day.Year()
				key += fmt.Sprintf(":%d", year)
			}
			g := groups[key]
			if g == nil {
				g = &group{ref: r, year: year}
				groups[key] = g
				order = append(order, key)
			}
			if !slices.ContainsFunc(g.docs, func(x SourceDocument) bool { return x.ID == d.ID }) {
				g.docs = append(g.docs, d)
			}
		}
	}
	var out []Suggestion
	for _, key := range order {
		g := groups[key]
		recs := make([]SuggestedRecord, 0, len(g.docs))
		var latest time.Time
		texts := []string{}
		for _, d := range g.docs {
			day := d.CreatedAt
			if d.Date != nil {
				day = *d.Date
			}
			if day.After(latest) {
				latest = day
			}
			dd := day
			recs = append(recs, SuggestedRecord{Kind: ItemDocument, ID: d.ID, Title: d.Title, Date: &dd, Visibility: d.Visibility})
			texts = append(texts, d.Title, d.Issuer)
		}
		if len(g.ref.Value) >= minBookingRef {
			for _, b := range in.bookings {
				if g.year != 0 && b.BookingDate.Year() != g.year && b.BookingDate.Year() != g.year+1 {
					continue
				}
				if strings.Contains(foldRef(b.Purpose), g.ref.Value) || foldRef(b.MandateRef) == g.ref.Value {
					day := b.BookingDate
					vis := scope.Private
					if b.Shared {
						vis = scope.Household
					}
					recs = append(recs, SuggestedRecord{Kind: ItemTransaction, ID: b.ID, Date: &day, Visibility: vis,
						Title: fmt.Sprintf("%s · %s · %s %s", day.Format(time.DateOnly), b.Name, b.Amount.StringFixed(2), b.Currency)})
				}
			}
		}
		for _, p := range in.payables {
			if p.OrderRef != "" && foldRef(p.OrderRef) == g.ref.Value {
				recs = append(recs, SuggestedRecord{Kind: ItemExtraction, ID: p.ID, Date: p.Date(), Visibility: p.Visibility,
					Title: strings.TrimSpace(p.Merchant + " · " + p.Total.StringFixed(2) + " " + p.Currency)})
			}
		}
		docsN := len(g.docs)
		if docsN < 2 && len(recs) < 2 {
			continue
		}
		// A case holding the reference or any of these documents gets the missing records instead.
		var target *caseRefs
		for i := range in.cases {
			c := &in.cases[i]
			hit := c.ref != "" && c.ref == g.ref.Value
			for _, r := range recs {
				if c.items[r.Kind+":"+r.ID.String()] {
					hit = true
				}
			}
			if hit && (target == nil || (target.c.Status == StatusClosed && c.c.Status != StatusClosed)) {
				target = c
			}
		}
		sg := Suggestion{Key: key, Reference: g.ref.Display, RefKind: g.ref.Kind, Latest: latest,
			Kind: guessKind(g.ref.Kind, texts)}
		if target != nil {
			var missing []SuggestedRecord
			for _, r := range recs {
				if !target.items[r.Kind+":"+r.ID.String()] {
					missing = append(missing, r)
				}
			}
			if len(missing) == 0 {
				continue
			}
			id := target.c.ID
			sg.CaseID, sg.CaseTitle, sg.Records = &id, target.c.Title, missing
			sg.Key = key + ":" + id.String()
			if in.dismissed[sg.Key] {
				continue
			}
		} else {
			if in.dismissed[key] {
				continue
			}
			sg.Records = recs
		}
		sg.Issuer = groupIssuer(g)
		sg.Year = g.year
		sg.Title = suggestTitle(sg.Issuer, g)
		sort.SliceStable(sg.Records, func(i, j int) bool {
			a, b := sg.Records[i].Date, sg.Records[j].Date
			return a != nil && (b == nil || a.Before(*b))
		})
		out = append(out, sg)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Latest.After(out[j].Latest) })
	if len(out) > maxSuggestions {
		out = out[:maxSuggestions]
	}
	return out
}

// groupIssuer is the first named issuer of a group's documents.
func groupIssuer(g *group) string {
	for _, d := range g.docs {
		if i := strings.TrimSpace(d.Issuer); i != "" {
			return i
		}
	}
	return ""
}

// suggestTitle names a suggested case without words of any language: the issuer of its documents,
// the reference and, for a Steuernummer, the year. Clients localise it from the parts.
func suggestTitle(issuer string, g *group) string {
	parts := []string{}
	if issuer != "" {
		parts = append(parts, issuer)
	}
	parts = append(parts, g.ref.Display)
	if g.year != 0 {
		parts = append(parts, fmt.Sprint(g.year))
	}
	t := strings.Join(parts, " · ")
	if r := []rune(t); len(r) > MaxTitle {
		t = string(r[:MaxTitle])
	}
	return t
}

// Suggestions lists the caller's suggestions.
func (s *Service) Suggestions(ctx context.Context, sc scope.Scope) ([]Suggestion, error) {
	if s.src.Documents == nil {
		return nil, nil
	}
	docs, err := s.src.Documents.CaseDocuments(ctx, sc)
	if err != nil {
		return nil, err
	}
	if len(docs) == 0 {
		return nil, nil
	}
	in := suggestInput{docs: docs, dismissed: map[string]bool{}}
	earliest := time.Now()
	for _, d := range docs {
		day := d.CreatedAt
		if d.Date != nil {
			day = *d.Date
		}
		if day.Before(earliest) {
			earliest = day
		}
	}
	if s.src.Bookings != nil {
		if in.bookings, err = s.src.Bookings.Bookings(ctx, sc, finport.BookingFilter{Since: earliest.AddDate(0, -1, 0)}); err != nil {
			return nil, err
		}
	}
	if s.src.Payables != nil {
		if in.payables, err = s.src.Payables.Payables(ctx, sc, mailport.PayableFilter{IncludeNoTotal: true,
			From: earliest.AddDate(0, -1, 0)}); err != nil {
			return nil, err
		}
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT key FROM case_dismissals WHERE owner_id = lh_user_id()`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				rows.Close()
				return err
			}
			in.dismissed[k] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT `+caseColumns+`, COALESCE(c.suggestion, ''),
				COALESCE((SELECT array_agg(i.subject_kind || ':' || i.subject_id) FROM case_items i
				          WHERE i.case_id = c.id AND i.subject_id IS NOT NULL), '{}')
			FROM cases c`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var sugg string
			var items []string
			c, err := scanCase(rows, &sugg, &items)
			if err != nil {
				return err
			}
			if sugg != "" {
				in.dismissed[sugg] = true // the case made from it stands for it
			}
			cr := caseRefs{c: c, ref: foldRef(c.Reference), items: map[string]bool{}}
			for _, k := range items {
				cr.items[k] = true
			}
			in.cases = append(in.cases, cr)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	out := suggest(in)
	if err := s.linkSuggested(ctx, sc, out); err != nil {
		return nil, err
	}
	return out, nil
}

// linkSuggested gives each suggested record its page and its title as the rest of the app names it
// (a document's label, not its file name: the documents resolver returns Document.Label), resolved
// in the caller's scope.
func (s *Service) linkSuggested(ctx context.Context, sc scope.Scope, sgs []Suggestion) error {
	if s.refs == nil || len(sgs) == 0 {
		return nil
	}
	kinds := s.refs.Kinds()
	var keys []refs.Key
	for _, sg := range sgs {
		for _, r := range sg.Records {
			if slices.Contains(kinds, r.Kind) {
				keys = append(keys, refs.Key{Kind: r.Kind, ID: r.ID})
			}
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rs, err := s.refs.Resolve(ctx, tx, keys)
		if err != nil {
			return err
		}
		resolved := make(map[refs.Key]refs.Ref, len(rs))
		for _, r := range rs {
			resolved[r.Key()] = r
		}
		for i := range sgs {
			for j := range sgs[i].Records {
				rec := &sgs[i].Records[j]
				if r, ok := resolved[refs.Key{Kind: rec.Kind, ID: rec.ID}]; ok {
					rec.URL = r.URL
					if r.Title != "" {
						rec.Title = r.Title
					}
				}
			}
		}
		return nil
	})
}

// AcceptInput turns a suggestion into a case (or adds its records to the case it names).
type AcceptInput struct {
	Key        string
	Title      string
	Kind       *Kind
	Visibility scope.Visibility
}

// AcceptSuggestion creates the case (or extends the existing one) with the suggestion's records.
func (s *Service) AcceptSuggestion(ctx context.Context, sc scope.Scope, in AcceptInput) (Detail, error) {
	if in.Visibility == "" {
		in.Visibility = scope.Private
	}
	if !in.Visibility.Valid() || (in.Kind != nil && s.checkKind(in.Kind) != nil) {
		return Detail{}, fmt.Errorf("%w: visibility or kind", ErrInvalid)
	}
	list, err := s.Suggestions(ctx, sc)
	if err != nil {
		return Detail{}, err
	}
	var sg *Suggestion
	for i := range list {
		if list[i].Key == in.Key {
			sg = &list[i]
		}
	}
	if sg == nil {
		return Detail{}, ErrNotFound
	}
	var caseID uuid.UUID
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var c Case
		var err error
		if sg.CaseID != nil {
			if c, err = getCase(ctx, tx, *sg.CaseID); err != nil {
				return err
			}
		} else {
			title := clean(in.Title)
			if title == "" {
				title = sg.Title
			}
			kind := sg.Kind
			if in.Kind != nil {
				kind = *in.Kind
			}
			ref := sg.Reference
			if len([]rune(ref)) > MaxReference {
				ref = string([]rune(ref)[:MaxReference])
			}
			opened := s.today()
			for _, r := range sg.Records {
				if r.Date != nil && r.Date.Before(opened) {
					opened = *r.Date
				}
			}
			inp, err := Input{Title: &title, Kind: &kind, Reference: &ref, Visibility: &in.Visibility, OpenedOn: &opened}.normalize(true)
			if err != nil {
				return err
			}
			if c, err = createCase(ctx, tx, sc, inp, sg.Key, s.today()); err != nil {
				return err
			}
		}
		caseID = c.ID
		for _, r := range sg.Records {
			id := r.ID
			if err := s.addItem(ctx, tx, sc, c, ItemInput{Kind: r.Kind, SubjectID: &id, OccurredOn: r.Date}, "suggestion"); err != nil {
				return err
			}
		}
		return s.publish(ctx, tx, sc, KindChanged, c)
	})
	if err != nil {
		return Detail{}, err
	}
	return s.Get(ctx, sc, caseID)
}

// DismissSuggestion hides a suggestion for the caller.
func (s *Service) DismissSuggestion(ctx context.Context, sc scope.Scope, key string) error {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 200 {
		return fmt.Errorf("%w: key", ErrInvalid)
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO case_dismissals (owner_id, household_id, key) VALUES ($1, $2, $3)
			ON CONFLICT (owner_id, key) DO NOTHING`, sc.UserID, sc.HouseholdID, key)
		return err
	})
}
