package subscriptions

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Contracts register (roadmap #9, G7): a contract is a subscription with Kündigung terms, a linked
// contract document, a contract-like category or the mark a person set. Its documents are links in
// evidence_links (document → subscription), made by a person or by the detection run, which links
// the caller's own contract and insurance documents by a number both carry (SEPA creditor id,
// mandate reference, contract or customer number) or the issuer's name. A link is household only
// while the document and the subscription are; one with a private end is private (§9.15).

// Roles of a document → subscription link.
const (
	RoleContract     = "contract"
	RoleInvoice      = "invoice"
	RoleOther        = "other"
	RoleCancellation = "cancellation" // the company's confirmation of a Kündigung
)

const (
	linkFromKind = "document"
	linkToKind   = SubjectSubscription
)

func validDocRole(r string) bool {
	return r == RoleContract || r == RoleInvoice || r == RoleOther || r == RoleCancellation
}

// contractCategories are contracts by their nature: rent, insurance, telecom, energy and water,
// gym, loans and memberships run on terms even when nobody entered them yet.
var contractCategories = map[Category]bool{"rent": true, "insurance": true, "telecom": true, "utilities": true,
	"fitness": true, "loan": true, "membership": true}

// IsContract reports whether the subscription belongs in «Договоры».
func (x Subscription) IsContract() bool {
	return x.Contract || x.Terms.Set() || x.ContractDocs > 0 || contractCategories[x.Category] || x.CancelSentOn != nil
}

// ContractFilter narrows Contracts.
type ContractFilter struct {
	Scope    ListScope
	Category Category
}

// ContractList is the «Договоры» view: the contracts with their totals.
type ContractList struct {
	Items []Subscription
	// Monthly and Yearly add up the confirmed contracts' costs; DueSoon counts the Kündigung
	// deadlines in the next contractsDueDays days (not yet sent).
	Monthly decimal.Decimal
	Yearly  decimal.Decimal
	DueSoon int
}

const contractsDueDays = 60

// Contracts lists the visible contracts (ignored ones aside), the next Kündigung deadline first.
func (s *Service) Contracts(ctx context.Context, sc scope.Scope, f ContractFilter) (ContractList, error) {
	if f.Category != "" && !s.knownCategory(f.Category) {
		return ContractList{}, fmt.Errorf("%w: category", ErrInvalid)
	}
	subs, err := s.List(ctx, sc, ListFilter{Scope: f.Scope, Category: f.Category})
	if err != nil {
		return ContractList{}, err
	}
	today := s.today()
	out := ContractList{Items: []Subscription{}}
	for _, x := range subs {
		if x.Status == StatusIgnored || !x.IsContract() {
			continue
		}
		out.Items = append(out.Items, x)
		if x.Status.InTotals() {
			out.Monthly = out.Monthly.Add(x.Monthly())
		}
		if x.CancelBy != nil && !x.AnyTime && x.CancelSentOn == nil && x.Status.Counts() && !x.CancelBy.Before(today) &&
			!x.CancelBy.After(today.AddDate(0, 0, contractsDueDays)) {
			out.DueSoon++
		}
	}
	out.Monthly = out.Monthly.Round(2)
	out.Yearly = out.Monthly.Mul(decimal.NewFromInt(12)).Round(2)
	sort.SliceStable(out.Items, func(i, j int) bool {
		a, b := out.Items[i], out.Items[j]
		if ra, rb := contractRank(a), contractRank(b); ra != rb {
			return ra < rb
		}
		if a.CancelBy != nil && b.CancelBy != nil && !a.CancelBy.Equal(*b.CancelBy) {
			return a.CancelBy.Before(*b.CancelBy)
		}
		return a.Display < b.Display
	})
	return out, nil
}

// contractRank orders the register: running contracts with a fixed deadline first (soonest on
// top), then those cancellable any time, those without terms, and ended ones last.
func contractRank(x Subscription) int {
	switch {
	case !x.Status.Counts():
		return 4
	case x.CancelSentOn != nil:
		return 3
	case x.CancelBy != nil && !x.AnyTime:
		return 0
	case x.CancelBy != nil:
		return 1
	}
	return 2
}

var _ port.InsuranceReader = (*Service)(nil)

// InsuranceContracts implements port.InsuranceReader: the visible insurance contracts with their
// documents, for tax's insurance register to take over (no second register here).
func (s *Service) InsuranceContracts(ctx context.Context, sc scope.Scope) ([]port.InsuranceContract, error) {
	subs, err := s.List(ctx, sc, ListFilter{Category: "insurance"})
	if err != nil {
		return nil, err
	}
	out := []port.InsuranceContract{}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, x := range subs {
			if x.Status == StatusIgnored || x.MergedInto != nil {
				continue
			}
			docs, err := listDocuments(ctx, tx, x.ID)
			if err != nil {
				return err
			}
			c := port.InsuranceContract{ID: x.ID, OwnerID: x.OwnerID, Name: x.Display, Insurer: x.Merchant,
				ContractNumber: x.ContractNumber, Status: string(x.Status), Amount: x.Amount, Cadence: string(x.Cadence),
				Yearly: x.Monthly().Mul(decimal.NewFromInt(12)).Round(2), Start: x.Terms.Start, End: x.Terms.End,
				CancelBy: x.CancelBy, CancelledOn: x.CancelledOn, TaxKind: string(x.TaxKind), Visibility: x.Visibility}
			if c.Name == "" {
				c.Name = x.Name
			}
			for _, d := range docs {
				if d.Role == RoleContract {
					c.DocumentIDs = append(c.DocumentIDs, d.DocumentID)
				}
			}
			out = append(out, c)
		}
		return nil
	})
	return out, err
}

// ---- links ----

// linkVisibility is a link's visibility: household only while both ends are shared.
func linkVisibility(ctx context.Context, tx pgx.Tx, subID, docID uuid.UUID) (scope.Visibility, error) {
	var v string
	err := tx.QueryRow(ctx, `SELECT CASE WHEN s.visibility = 'household' AND d.visibility = 'household' THEN 'household'
			ELSE 'private' END
		FROM subscriptions s, documents d WHERE s.id = $1 AND d.id = $2`, subID, docID).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrDocumentNotFound
	}
	return scope.Visibility(v), err
}

// putDocLink stores the caller's link with one role (a link a person made keeps manual).
func putDocLink(ctx context.Context, tx pgx.Tx, sc scope.Scope, subID, docID uuid.UUID, role string, manual bool,
	confidence float64) (scope.Visibility, error) {
	vis, err := linkVisibility(ctx, tx, subID, docID)
	if err != nil {
		return "", err
	}
	// A role change replaces the caller's other link of the pair; a cancellation confirmation is
	// added beside it (the contract document stays the contract even when it is also picked as
	// the confirmation).
	if role != RoleCancellation {
		if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = $1 AND from_id = $2
			AND to_kind = $3 AND to_id = $4 AND role <> $5`, linkFromKind, docID, linkToKind, subID, role); err != nil {
			return "", err
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id,
			role, confidence, manual)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (owner_id, from_kind, from_id, to_kind, to_id, role)
		DO UPDATE SET manual = evidence_links.manual OR EXCLUDED.manual, visibility = EXCLUDED.visibility`,
		sc.UserID, sc.HouseholdID, string(vis), linkFromKind, docID, linkToKind, subID, role, confidence, manual)
	return vis, err
}

// syncLinkVisibility gives the caller's document links and terms suggestions their ends'
// visibility, by subscription or by document (nil: all), and drops links and suggestions whose
// subscription or document the caller no longer sees (§9.15: a link goes with a vanished end).
func syncLinkVisibility(ctx context.Context, tx pgx.Tx, subID, docID *uuid.UUID) error {
	if _, err := tx.Exec(ctx, `UPDATE evidence_links l SET visibility = CASE WHEN s.visibility = 'household'
			AND d.visibility = 'household' THEN 'household' ELSE 'private' END
		FROM subscriptions s, documents d
		WHERE l.owner_id = lh_user_id() AND l.from_kind = $1 AND l.to_kind = $2 AND s.id = l.to_id AND d.id = l.from_id
		  AND ($3::uuid IS NULL OR l.to_id = $3) AND ($4::uuid IS NULL OR l.from_id = $4)
		  AND l.visibility IS DISTINCT FROM (CASE WHEN s.visibility = 'household' AND d.visibility = 'household'
			THEN 'household' ELSE 'private' END)`, linkFromKind, linkToKind, subID, docID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE subscription_terms_suggestions g SET visibility = CASE WHEN s.visibility = 'household'
			AND d.visibility = 'household' THEN 'household' ELSE 'private' END
		FROM subscriptions s, documents d
		WHERE g.owner_id = lh_user_id() AND s.id = g.subscription_id AND d.id = g.document_id
		  AND ($1::uuid IS NULL OR g.subscription_id = $1) AND ($2::uuid IS NULL OR g.document_id = $2)`, subID, docID); err != nil {
		return err
	}
	if subID != nil || docID != nil {
		return nil
	}
	_, err := tx.Exec(ctx, `DELETE FROM evidence_links l WHERE l.owner_id = lh_user_id() AND l.from_kind = $1 AND l.to_kind = $2
		AND (NOT EXISTS (SELECT 1 FROM subscriptions s WHERE s.id = l.to_id)
			OR NOT EXISTS (SELECT 1 FROM documents d WHERE d.id = l.from_id))`, linkFromKind, linkToKind)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM subscription_terms_suggestions g WHERE g.owner_id = lh_user_id()
		AND NOT EXISTS (SELECT 1 FROM subscriptions s WHERE s.id = g.subscription_id)`)
	return err
}

// moveLegacyLinks moves the caller's rows of the old subscription_documents table into
// evidence_links (the migration cannot see them under RLS).
func moveLegacyLinks(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind,
			to_id, role, manual, created_at)
		SELECT owner_id, household_id, visibility, $1, document_id, $2, subscription_id, role, true, created_at
		FROM subscription_documents WHERE owner_id = lh_user_id()
		ON CONFLICT (owner_id, from_kind, from_id, to_kind, to_id, role) DO NOTHING`, linkFromKind, linkToKind); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM subscription_documents WHERE owner_id = lh_user_id()`)
	return err
}

// contractDoc is one of the caller's extracted contract or insurance documents.
type contractDoc struct {
	ID      uuid.UUID
	DocType string
	Title   string
	Issuer  string
	Text    string
}

// maxMatchText bounds the transcription searched for numbers.
const maxMatchText = 60_000

// ownContractDocs reads the caller's own extracted contract and insurance documents (the
// documents table is a foundation table; its extraction names the type, issuer and full text).
func ownContractDocs(ctx context.Context, tx pgx.Tx) ([]contractDoc, error) {
	rows, err := tx.Query(ctx, `SELECT id, doc_type, title, COALESCE(extracted->'issuer'->>'name', ''),
			left(COALESCE(extracted->>'full_text', ''), $1)
		FROM documents WHERE owner_id = lh_user_id() AND status = 'extracted' AND doc_type IN ('contract', 'insurance')
		ORDER BY created_at, id`, maxMatchText)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (contractDoc, error) {
		var d contractDoc
		err := r.Scan(&d.ID, &d.DocType, &d.Title, &d.Issuer, &d.Text)
		return d, err
	})
}

// newLink is an automatic link the run made.
type newLink struct {
	SubID, DocID uuid.UUID
	Confidence   float64
}

// linkContracts links the caller's contract documents to the subscriptions they belong to and
// returns the links it made. A document the caller already linked (to anything) is left alone, a
// pair a person unlinked is never made again, and a document that fits two subscriptions equally
// stays unlinked.
func (r *run) linkContracts(ctx context.Context) ([]newLink, error) {
	if err := moveLegacyLinks(ctx, r.tx); err != nil {
		return nil, err
	}
	if err := syncLinkVisibility(ctx, r.tx, nil, nil); err != nil {
		return nil, err
	}
	docs, err := ownContractDocs(ctx, r.tx)
	if err != nil || len(docs) == 0 {
		return nil, err
	}
	rows, err := r.tx.Query(ctx, `SELECT from_id FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = $1
		AND to_kind = $2`, linkFromKind, linkToKind)
	if err != nil {
		return nil, err
	}
	linkedIDs, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	linked := map[uuid.UUID]bool{}
	for _, id := range linkedIDs {
		linked[id] = true
	}
	rows, err = r.tx.Query(ctx, `SELECT subscription_id, document_id FROM subscription_link_rejections WHERE owner_id = lh_user_id()`)
	if err != nil {
		return nil, err
	}
	rejected := map[[2]uuid.UUID]bool{}
	pairs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) ([2]uuid.UUID, error) {
		var p [2]uuid.UUID
		err := r.Scan(&p[0], &p[1])
		return p, err
	})
	if err != nil {
		return nil, err
	}
	for _, p := range pairs {
		rejected[p] = true
	}
	subs, err := listSubs(ctx, r.tx, false)
	if err != nil {
		return nil, err
	}
	subs = slices.DeleteFunc(subs, func(x Subscription) bool { return x.Status == StatusIgnored })
	var out []newLink
	for _, d := range docs {
		if linked[d.ID] {
			continue
		}
		cands := make([]Subscription, 0, len(subs))
		for _, x := range subs {
			if !rejected[[2]uuid.UUID{x.ID, d.ID}] {
				cands = append(cands, x)
			}
		}
		id, conf, ok := MatchContractDocument(d, cands)
		if !ok {
			continue
		}
		if _, err := putDocLink(ctx, r.tx, r.sc, id, d.ID, RoleContract, false, conf); err != nil {
			return nil, err
		}
		out = append(out, newLink{SubID: id, DocID: d.ID, Confidence: conf})
	}
	return out, nil
}

// numberSep are the separators a printed reference carries inside it («DE98 ZZZ 0999…»,
// «123/456-789», «KD 4711.0815»).
const numberSep = `[\s./-]`

var numberSepRun = regexp.MustCompile(numberSep + `+`)

// numberPattern matches a stored reference as a whole token of a text: never inside a longer
// number or word («12345» is not in «123456789», «30012» not in «Tel. 030 0123 456»). A
// reference with letters (a creditor id, «KD 4711 0815») may be printed with separators anywhere;
// a digits-only one only as stored or without its separators, since digits-only runs are what
// phone numbers, post codes and amounts are made of. Too short a reference matches nothing.
func numberPattern(raw string, minLen int) *regexp.Regexp {
	raw = strings.TrimSpace(raw)
	folded := strings.ToUpper(numberSepRun.ReplaceAllString(raw, ""))
	if len(folded) < minLen {
		return nil
	}
	var body string
	if isNumber(folded) {
		alts := []string{regexp.QuoteMeta(folded)}
		if groups := numberSepRun.Split(raw, -1); len(groups) > 1 {
			q := make([]string, len(groups))
			for i, g := range groups {
				q[i] = regexp.QuoteMeta(g)
			}
			alts = append(alts, strings.Join(q, numberSep+`{1,3}`))
		}
		body = "(?:" + strings.Join(alts, "|") + ")"
	} else {
		q := make([]string, 0, len(folded))
		for _, r := range folded {
			q = append(q, regexp.QuoteMeta(string(r)))
		}
		body = strings.Join(q, numberSep+`?`)
	}
	return regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])` + body + `(?:$|[^\p{L}\p{N}])`)
}

// Match scores.
const (
	scoreNumber = 100
	scoreName   = 10
	scoreKind   = 2
)

// MatchContractDocument picks the subscription a contract document belongs to: a number both
// carry (SEPA creditor id, mandate reference, contract or customer number, as a whole token) wins;
// else the issuer's name must name the company (its brand, or its distinctive words; a private
// person's name, such as a landlord's, only as a whole), never a platform (Apple, Google, Amazon
// sell many contracts under one name). By name, an insurance document only goes to an insurance
// (or uncategorised) subscription of the same line (Haftpflicht, Hausrat, …: one insurer sells
// many, and tax treats them differently), and a contract document only to a contract-like one
// (not to a streaming or software subscription). The best match must be the only one with its
// score. confidence is 0.95 for a number, 0.7 for a name.
func MatchContractDocument(d contractDoc, subs []Subscription) (uuid.UUID, float64, bool) {
	issuer := strings.TrimSpace(d.Issuer)
	if issuer == "" {
		issuer = d.Title
	}
	issuerBrand := brandOf(issuer)
	issuerTokens := longTokens(issuer)
	company := hasLegalForm(issuer)
	docLine := ""
	if d.DocType == "insurance" {
		docLine = documentInsuranceLine(d)
	}
	best, bestScore, tie := uuid.Nil, 0, false
	for _, x := range subs {
		score := 0
		if d.Text != "" {
			for _, n := range []struct {
				v   string
				min int
			}{{x.CreditorID, 8}, {x.MandateRef, 6}, {x.ContractNumber, 6}, {x.CustomerNumber, 6}} {
				if re := numberPattern(n.v, n.min); re != nil && re.MatchString(d.Text) {
					score = scoreNumber
					break
				}
			}
		}
		if score == 0 {
			switch d.DocType {
			case "insurance":
				if x.Category != "insurance" && x.Category != "other" && x.Category != "" {
					continue
				}
				if docLine == "" || insuranceLine(x.Name+" "+x.Merchant) != docLine {
					continue
				}
			case "contract":
				if !contractCategories[x.Category] && x.Category != "other" && x.Category != "" && !x.Contract &&
					!x.Terms.Set() {
					continue
				}
			}
			if nameMatches(issuerBrand, issuerTokens, company, x) {
				score = scoreName
			}
		}
		if score == 0 {
			continue
		}
		if (d.DocType == "insurance" && x.Category == "insurance") || (d.DocType == "contract" && contractCategories[x.Category]) {
			score += scoreKind
		}
		if x.Status.Counts() {
			score++ // a running contract before an ended one of the same company
		}
		switch {
		case score > bestScore:
			best, bestScore, tie = x.ID, score, false
		case score == bestScore:
			tie = true
		}
	}
	if best == uuid.Nil || tie {
		return uuid.Nil, 0, false
	}
	if bestScore >= scoreNumber {
		return best, 0.95, true
	}
	return best, 0.7, true
}

// nameMatches reports whether an issuer names the subscription's company: the same brand; or,
// by words, all of the issuer's distinctive words in one of the subscription's names, or — for a
// company (a legal form in the issuer's name) — all of a name's distinctive words in the issuer's.
// A person («Hans Müller», a private landlord) thus never matches «Hans Fitness».
func nameMatches(issuerBrand string, issuerTokens []string, company bool, x Subscription) bool {
	names := []string{x.Name, x.Merchant, x.ViaMerchant}
	if issuerBrand != "" {
		if platformBrands[issuerBrand] {
			return false
		}
		for _, n := range names {
			if n != "" && brandOf(n) == issuerBrand {
				return true
			}
		}
		return false
	}
	if len(issuerTokens) == 0 {
		return false
	}
	want := setOf(issuerTokens...)
	for _, n := range names {
		if n == "" || platformOf(n) != "" {
			continue
		}
		toks := longTokens(n)
		if len(toks) == 0 {
			continue
		}
		have := setOf(toks...)
		if allIn(issuerTokens, have) || (company && allIn(toks, want)) {
			return true
		}
	}
	return false
}

func allIn(words []string, set map[string]bool) bool {
	for _, w := range words {
		if !set[w] {
			return false
		}
	}
	return len(words) > 0
}

// legalForms mark a company's name.
var legalForms = setOf("gmbh", "mbh", "ag", "se", "kg", "kgaa", "ohg", "ug", "ev", "eg", "vvag", "gbr", "ltd", "limited",
	"inc", "llc", "plc", "bv", "nv", "sarl", "sa", "sas", "srl", "spa", "ab", "as")

func hasLegalForm(s string) bool {
	f := foldName(s)
	for _, w := range strings.Fields(f) {
		if legalForms[w] {
			return true
		}
	}
	// «e.V.», «Versicherungs-AG», «Stadtwerke … AöR» fold into these.
	return strings.Contains(f, " e v ") || strings.Contains(f, " aoer ")
}

// insuranceLines are the lines of insurance by the words that name them (folded), most specific
// first: «Tierhalterhaftpflicht» is pet liability, not private liability.
var insuranceLines = []struct{ line, word string }{
	{"pet", "tierhalter"}, {"pet", "hundehalter"}, {"pet", "tierkranken"},
	{"liability", "haftpflicht"},
	{"contents", "hausrat"},
	{"building", "wohngebaeude"},
	{"legal", "rechtsschutz"},
	{"car", "kfz"}, {"car", "kraftfahrt"}, {"car", "autoversicherung"},
	{"dental", "zahn"},
	{"disability", "berufsunfaehig"},
	{"care", "pflege"},
	{"health", "kranken"},
	{"life", "lebensversicherung"}, {"life", "risikoleben"},
	{"accident", "unfall"},
	{"travel", "reiseversicherung"}, {"travel", "reiseruecktritt"},
	{"device", "handyversicherung"}, {"device", "elektronikversicherung"},
}

// insuranceLine is the one line of insurance a text names, or "" for none or several.
func insuranceLine(s string) string {
	f := strings.ReplaceAll(foldName(s), " ", "")
	found := ""
	for _, l := range insuranceLines {
		if !strings.Contains(f, l.word) {
			continue
		}
		// A more specific word already claimed this mention («tierhalterhaftpflicht»).
		if l.line == "liability" && (found == "pet") {
			continue
		}
		if found != "" && found != l.line {
			return ""
		}
		found = l.line
	}
	return found
}

// documentInsuranceLine is the line of an insurance document: its title (and issuer), else the
// head of its text when that names exactly one line.
func documentInsuranceLine(d contractDoc) string {
	if l := insuranceLine(d.Title + " " + d.Issuer); l != "" {
		return l
	}
	head := d.Text
	if len(head) > 3000 {
		head = head[:3000]
	}
	return insuranceLine(head)
}

// longTokens are a name's identity tokens of four letters or more («HUK», «AOK» are too short to
// trust against a free text; their brand or a number links them).
func longTokens(s string) []string {
	return slices.DeleteFunc(identityTokens(s), func(w string) bool { return len(w) < 4 || contractNoise[w] })
}

// contractNoise are words every company of a kind carries in its name or a contract's title
// («Allianz Versicherungs-AG», «Stadtwerke …», «Mietvertrag»), never telling two apart.
var contractNoise = setOf("versicherungs", "versicherungen", "versicherer", "krankenkasse", "krankenversicherung",
	"lebensversicherung", "haftpflicht", "haftpflichtversicherung", "hausrat", "hausratversicherung", "rechtsschutz",
	"kfz", "kasse", "bank", "sparkasse", "stadtwerke", "energieversorgung", "energiedienstleistungen", "vertrieb",
	"vertrag", "vertraege", "mietvertrag", "vertragsbestaetigung", "versicherungsschein", "police", "kundenservice",
	"kundenbetreuung", "telekommunikation", "kommunikation", "wohnungsbaugesellschaft", "wohnungsgenossenschaft",
	"hausverwaltung", "verwaltung", "immobilien", "fitnessstudio", "allgemeine", "deutsche", "berliner")
