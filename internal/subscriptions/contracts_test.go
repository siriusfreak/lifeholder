package subscriptions

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestMatchContractDocument(t *testing.T) {
	vf := Subscription{ID: uuid.New(), Name: "Vodafone GmbH", Merchant: "Vodafone GmbH", Category: "telecom", Status: StatusActive}
	huk := Subscription{ID: uuid.New(), Name: "HUK-COBURG Haftpflicht", Merchant: "HUK-COBURG", Category: "insurance",
		Status: StatusActive, ContractNumber: "123/456-789"}
	gym := Subscription{ID: uuid.New(), Name: "John Reed Fitness", Category: "fitness", Status: StatusActive,
		CreditorID: "DE98ZZZ09999999999"}
	apple := Subscription{ID: uuid.New(), Name: "Apple", Merchant: "Apple", Category: "software", Status: StatusActive}
	subs := []Subscription{vf, huk, gym, apple}
	cases := []struct {
		name string
		doc  contractDoc
		want uuid.UUID
	}{
		{"brand", contractDoc{DocType: "contract", Issuer: "Vodafone Deutschland GmbH", Text: "Vertragsbestätigung"}, vf.ID},
		{"number wins over the name", contractDoc{DocType: "insurance", Issuer: "Allianz",
			Text: "Versicherungsschein Nr. 123 / 456-789 Privathaftpflicht"}, huk.ID},
		{"distinctive word and the policy line", contractDoc{DocType: "insurance", Title: "Versicherungsschein Privathaftpflicht",
			Issuer: "HUK-COBURG Allgemeine Versicherung AG"}, huk.ID},
		// The insurer's other policy (Hausrat) is not the Haftpflicht subscription: tax tells them apart.
		{"same insurer, other line", contractDoc{DocType: "insurance", Title: "Versicherungsschein Hausrat",
			Issuer: "HUK-COBURG Allgemeine Versicherung AG"}, uuid.Nil},
		{"insurer without a line", contractDoc{DocType: "insurance", Issuer: "HUK-COBURG Allgemeine Versicherung AG"}, uuid.Nil},
		{"creditor id with spaces", contractDoc{DocType: "contract", Issuer: "RSG Group",
			Text: "Gläubiger-ID DE98 ZZZ0 9999 9999 99"}, gym.ID},
		{"insurance never to a telecom by name", contractDoc{DocType: "insurance", Issuer: "Vodafone Versicherungsservice"}, uuid.Nil},
		{"a platform names no contract", contractDoc{DocType: "contract", Issuer: "Apple Distribution International"}, uuid.Nil},
		{"generic insurer words", contractDoc{DocType: "insurance", Issuer: "Versicherungs AG Haftpflicht"}, uuid.Nil},
		{"title when no issuer", contractDoc{DocType: "contract", Title: "Vodafone Kabel Vertrag"}, vf.ID},
	}
	for _, c := range cases {
		got, _, ok := MatchContractDocument(c.doc, subs)
		if (c.want == uuid.Nil) == ok || (ok && got != c.want) {
			t.Errorf("%s: got %v %v, want %v", c.name, got, ok, c.want)
		}
	}
	// Numbers match as whole tokens only: a short customer number is no post code, a phone number's
	// digits are no customer number, and a number inside a longer one is another number.
	vfNo := Subscription{ID: uuid.New(), Name: "Vodafone", Category: "telecom", Status: StatusActive, CustomerNumber: "300123"}
	allianz := Subscription{ID: uuid.New(), Name: "Allianz Haftpflicht", Merchant: "Allianz", Category: "insurance", Status: StatusActive}
	stromio := Subscription{ID: uuid.New(), Name: "Stromio", Category: "utilities", Status: StatusActive}
	plz := Subscription{ID: uuid.New(), Name: "Hausverwaltung", Category: "rent", Status: StatusActive, CustomerNumber: "10115"}
	long := Subscription{ID: uuid.New(), Name: "Gym", Category: "fitness", Status: StatusActive, ContractNumber: "12345678"}
	numCases := []struct {
		name string
		doc  contractDoc
		subs []Subscription
		want uuid.UUID
	}{
		{"phone digits", contractDoc{DocType: "insurance", Title: "Privathaftpflicht", Issuer: "Allianz Versicherungs-AG",
			Text: "Kundenservice Tel. 030 0123 456"}, []Subscription{vfNo, allianz}, allianz.ID},
		{"post code", contractDoc{DocType: "contract", Issuer: "Stromio GmbH", Text: "Musterstr. 1, 10115 Berlin"},
			[]Subscription{plz, stromio}, stromio.ID},
		{"inside a longer number", contractDoc{DocType: "contract", Issuer: "Other", Text: "Nr. 123456789"},
			[]Subscription{long}, uuid.Nil},
		{"the whole number", contractDoc{DocType: "contract", Issuer: "Other", Text: "Vertrag Nr. 12345678."},
			[]Subscription{long}, long.ID},
		{"grouped as stored", contractDoc{DocType: "contract", Issuer: "Other", Text: "Kundennummer 300 123"},
			[]Subscription{{ID: vfNo.ID, Name: "Vodafone", Category: "telecom", CustomerNumber: "300 123"}}, vfNo.ID},
		// A private landlord's first name is no company's name; a contract is no streaming plan.
		{"landlord by name", contractDoc{DocType: "contract", Issuer: "Hans Müller", Title: "Mietvertrag"},
			[]Subscription{{ID: uuid.New(), Name: "Hans Fitness", Category: "fitness", Status: StatusActive}}, uuid.Nil},
		{"contract to streaming", contractDoc{DocType: "contract", Issuer: "Joyn GmbH"},
			[]Subscription{{ID: uuid.New(), Name: "Joyn", Category: "streaming", Status: StatusActive}}, uuid.Nil},
		{"company by its word", contractDoc{DocType: "contract", Issuer: "Stromio GmbH"}, []Subscription{stromio}, stromio.ID},
	}
	for _, c := range numCases {
		got, _, ok := MatchContractDocument(c.doc, c.subs)
		if (c.want == uuid.Nil) == ok || (ok && got != c.want) {
			t.Errorf("%s: got %v %v, want %v", c.name, got, ok, c.want)
		}
	}
	// Two Vodafone contracts: the name alone cannot tell which one.
	vf2 := Subscription{ID: uuid.New(), Name: "Vodafone Mobil", Merchant: "Vodafone GmbH", Category: "telecom", Status: StatusActive}
	if _, _, ok := MatchContractDocument(contractDoc{DocType: "contract", Issuer: "Vodafone"}, []Subscription{vf, vf2}); ok {
		t.Error("ambiguous name linked")
	}
	vf2.ContractNumber = "KD 4711 0815"
	if got, conf, ok := MatchContractDocument(contractDoc{DocType: "contract", Issuer: "Vodafone", Text: "Kundennummer: KD47110815"},
		[]Subscription{vf, vf2}); !ok || got != vf2.ID || conf != 0.95 {
		t.Errorf("number decides between two: %v %v %v", got, conf, ok)
	}
}

func TestTelecomTerms(t *testing.T) {
	start := d("2020-03-01")
	// An old telecom contract (before §309 Nr. 9 n.F.) past its 24 months: monthly, a month's notice
	// at most (§56 Abs. 3 TKG), although it says «renews by 12 months, 3 months' notice».
	tm := Terms{Start: &start, MinTermMonths: 24, NoticeValue: 3, NoticeUnit: NoticeMonths, RenewalMonths: 12, Consumer: true}
	dl, ok := ComputeDeadline(withCategory(tm, "telecom"), d("2026-11-20"), de)
	if !ok || !dl.AnyTime || dl.TermEnd.Format(time.DateOnly) != "2026-12-20" {
		t.Fatalf("telecom %+v", dl)
	}
	// The same terms for a gym renew by a year (old consumer contract: notice capped at 3 months).
	dl, ok = ComputeDeadline(withCategory(tm, "fitness"), d("2026-11-20"), de)
	if !ok || dl.AnyTime || dl.TermEnd.Format(time.DateOnly) != "2027-02-28" || dl.CancelBy.Format(time.DateOnly) != "2026-11-30" {
		t.Fatalf("gym %+v", dl)
	}
	// The initial term's notice missed: cancellable any time with a month, but never before the
	// initial term ends (§56 Abs. 3 TKG applies after it).
	e3 := d("2027-01-31")
	tm3 := Terms{End: &e3, NoticeValue: 3, NoticeUnit: NoticeMonths, Consumer: true}
	dl, ok = ComputeDeadline(withCategory(tm3, "telecom"), d("2026-11-21"), de)
	if !ok || !dl.AnyTime || dl.TermEnd.Format(time.DateOnly) != "2027-01-31" {
		t.Fatalf("missed initial notice %+v", dl)
	}
	tm3.RenewalMonths = 0
	dl, _ = ComputeDeadline(withCategory(tm3, "fitness"), d("2026-11-21"), de)
	if dl.TermEnd.Before(e3) {
		t.Fatalf("indefinite before its term %+v", dl)
	}
	// Within the initial term the term's end still binds a telecom contract.
	s2 := d("2025-06-01")
	tm2 := Terms{Start: &s2, MinTermMonths: 24, NoticeValue: 1, NoticeUnit: NoticeMonths, Consumer: true}
	dl, _ = ComputeDeadline(withCategory(tm2, "telecom"), d("2026-11-20"), de)
	if dl.AnyTime || dl.TermEnd.Format(time.DateOnly) != "2027-05-31" || dl.CancelBy.Format(time.DateOnly) != "2027-04-30" {
		t.Fatalf("initial term %+v", dl)
	}
}

func TestBuildLetter(t *testing.T) {
	end, by := d("2027-02-28"), d("2026-11-30")
	start := d("2023-03-01")
	x := Subscription{Name: "Vattenfall Strom", Merchant: "Vattenfall Europe Sales GmbH", Category: "utilities",
		ContractNumber: "V-123", CustomerNumber: "K-9", ProviderAddress: "Vattenfall Europe Sales GmbH\nPostfach 1\n12345 Hamburg",
		MandateRef: "MREF-77", TermEnd: &end, CancelBy: &by, Terms: Terms{Start: &start, Consumer: true}}
	l := de.CancellationLetter(letterContract(x), LetterInput{SenderName: "Anna Muster", SenderAddress: "Musterstr. 1\n10115 Berlin"}, d("2026-11-20"))
	for _, want := range []string{"fristgerecht zum 28.02.2027", "hilfsweise zum nächstmöglichen Zeitpunkt",
		"Mandatsreferenz MREF-77", "Mit freundlichen Grüßen\n\n\nAnna Muster"} {
		if !strings.Contains(l.Body, want) {
			t.Errorf("body lacks %q:\n%s", want, l.Body)
		}
	}
	if l.Subject != "Kündigung Vattenfall Strom\nVertragsnummer: V-123\nKundennummer: K-9" || l.PlaceDate != "Berlin, 20.11.2026" ||
		strings.Count(l.Recipient, "Vattenfall") != 1 || !strings.HasPrefix(l.Sender, "Anna Muster\nMusterstr. 1") {
		t.Errorf("letter %+v", l)
	}
	inc := d("2027-01-01")
	l = de.CancellationLetter(letterContract(x), LetterInput{Reason: ReasonPriceIncrease, Effective: &inc}, d("2026-11-20"))
	if !strings.Contains(l.Body, "außerordentlich gemäß § 41 Abs. 5 EnWG") || !strings.Contains(l.Body, "zum 01.01.2027") ||
		len(l.Law) != 1 || !strings.HasPrefix(l.Subject, "Außerordentliche Kündigung") {
		t.Errorf("price increase %+v", l)
	}
	x.Category = "telecom"
	l = de.CancellationLetter(letterContract(x), LetterInput{Reason: ReasonMove, Effective: &inc}, d("2026-11-20"))
	if !strings.Contains(l.Body, "§ 60 Abs. 2 TKG") {
		t.Errorf("move %s", l.Body)
	}
	// Moving: the moving day is not the end — telecom ends a month after the notice at the earliest.
	soon := d("2026-12-01")
	l = de.CancellationLetter(letterContract(x), LetterInput{Reason: ReasonMove, Effective: &soon}, d("2026-11-20"))
	if l.End == nil || l.End.Format(time.DateOnly) != "2026-12-20" || !strings.Contains(l.Body, "also zum 20.12.2026") {
		t.Errorf("move end %v %s", l.End, l.Body)
	}
	x.Category = "fitness"
	l = de.CancellationLetter(letterContract(x), LetterInput{Reason: ReasonMove, Effective: &soon}, d("2026-11-20"))
	if l.End == nil || l.End.Format(time.DateOnly) != "2027-02-28" || !strings.Contains(l.Body, "zum nächstmöglichen Zeitpunkt") {
		t.Errorf("move (gym) end %v %s", l.End, l.Body)
	}
	// Water has no §41 EnWG; a rent increase has §561 BGB, and a rent Kündigung needs every tenant's signature.
	water := Subscription{Name: "Berliner Wasserbetriebe", Category: "utilities"}
	if l = de.CancellationLetter(letterContract(water), LetterInput{Reason: ReasonPriceIncrease}, d("2026-11-20")); len(l.Law) != 0 ||
		strings.Contains(l.Body, "EnWG") {
		t.Errorf("water %+v", l)
	}
	flat := Subscription{Name: "Wohnung Musterstr.", Category: "rent"}
	l = de.CancellationLetter(letterContract(flat), LetterInput{Reason: ReasonPriceIncrease, SenderName: "A"}, d("2026-11-20"))
	if !strings.Contains(l.Body, "§ 561 Abs. 1 BGB") || l.End == nil || l.End.Format(time.DateOnly) != "2027-01-31" ||
		!strings.Contains(l.Body, "Unterschriften aller Mieter") || !slices.Contains(l.Law, "§ 568 Abs. 1 BGB") ||
		!strings.Contains(l.Subject, "Mietverhältnisses") {
		t.Errorf("rent increase %+v", l)
	}
	x.Category = "telecom"
	// A deadline already missed: no stale end in the letter.
	past := d("2026-11-01")
	x.CancelBy, x.Category = &past, "fitness"
	l = de.CancellationLetter(letterContract(x), LetterInput{}, d("2026-11-20"))
	if l.End != nil || !strings.Contains(l.Body, "fristgerecht zum nächstmöglichen Zeitpunkt.") {
		t.Errorf("missed deadline %+v", l)
	}
}

// addContractDoc adds an extracted contract or insurance document.
func addContractDoc(t *testing.T, db *dbtest.DB, s scope.Scope, v scope.Visibility, docType, issuer, text string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256,
				mime_type, size_bytes, title, source, status, doc_type, extracted)
			VALUES ($1, $2, $3, gen_random_uuid(), sha256(gen_random_uuid()::text::bytea), 'application/pdf', 1, $4,
				'upload', 'extracted', $5, jsonb_build_object('full_text', $6::text, 'issuer', jsonb_build_object('name', $4::text)))
			RETURNING id`, s.UserID, s.HouseholdID, string(v), issuer, docType, text).Scan(&id)
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *fixture) termsJobs() []ContractTermsArgs {
	f.jobs.mu.Lock()
	defer f.jobs.mu.Unlock()
	var out []ContractTermsArgs
	for _, a := range f.jobs.args {
		if c, ok := a.(ContractTermsArgs); ok {
			out = append(out, c)
		}
	}
	return out
}

func TestContractsRegister(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	vf, err := f.svc.Create(ctx, A, NewSubscription{Name: "Vodafone Kabel", Amount: dec("39.99"), Cadence: Monthly,
		Category: "telecom", Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	netflix, _ := f.svc.Create(ctx, A, NewSubscription{Name: "Netflix", Amount: dec("13.99"), Cadence: Monthly, Category: "streaming"})
	huk, _ := f.svc.Create(ctx, B, NewSubscription{Name: "HUK-COBURG Haftpflicht", Amount: dec("60.00"), Cadence: Yearly,
		Category: "insurance", Shared: true})
	// A's private contract for the shared Vodafone subscription; B's shared Versicherungsschein.
	vfDoc := addContractDoc(t, f.db, A, scope.Private, "contract", "Vodafone Deutschland GmbH",
		"Mindestvertragslaufzeit 24 Monate ab 01.02.2025. Vertragsnummer 4711.")
	hukDoc := addContractDoc(t, f.db, B, scope.Household, "insurance", "HUK-COBURG", "Versicherungsschein Privathaftpflicht")
	res := f.refresh(t, A)
	if res.Linked != 1 {
		t.Fatalf("A linked %d", res.Linked)
	}
	if jobs := f.termsJobs(); len(jobs) != 1 || jobs[0].SubscriptionID != vf.ID || jobs[0].DocumentID != vfDoc ||
		jobs[0].UserID != A.UserID {
		t.Fatalf("terms jobs %+v", jobs)
	}
	// The link has the private document's visibility: the spouse does not see it.
	da, _ := f.svc.Get(ctx, A, vf.ID)
	db, _ := f.svc.Get(ctx, B, vf.ID)
	if len(da.Documents) != 1 || da.Documents[0].Manual || da.Documents[0].Visibility != scope.Private || len(db.Documents) != 0 ||
		da.ContractDocs != 1 || db.ContractDocs != 0 {
		t.Fatalf("links A %+v B %+v", da.Documents, db.Documents)
	}
	if f.refresh(t, A).Linked != 0 {
		t.Error("linked twice")
	}
	// B's run links B's own shared document to B's shared insurance: household.
	if f.refresh(t, B).Linked != 1 {
		t.Fatal("B's insurance not linked")
	}
	if got, _ := f.svc.Get(ctx, A, huk.ID); len(got.Documents) != 1 || got.Documents[0].DocumentID != hukDoc ||
		got.Documents[0].Visibility != scope.Household {
		t.Fatalf("A sees B's shared link %+v", got.Documents)
	}

	// The job reads the terms into a private suggestion (the document is private).
	f.ex.json = `{"contract_start":"2025-02-01","contract_end":null,"min_term_months":24,"notice_value":1,"notice_unit":"months",
		"notice_month_end":false,"renewal_months":null,"cancellable_anytime":false,"contract_number":"4711","customer_number":null,
		"provider_name":"Vodafone Deutschland GmbH","provider_address":"Vodafone GmbH\nPostfach 1\n40875 Ratingen",
		"quote":"Mindestvertragslaufzeit 24 Monate"}`
	if made, err := f.svc.SuggestTerms(ctx, A, vf.ID, vfDoc); err != nil || !made {
		t.Fatalf("suggest %v %v", made, err)
	}
	if made, _ := f.svc.SuggestTerms(ctx, A, vf.ID, vfDoc); made {
		t.Error("suggested twice")
	}
	da, _ = f.svc.Get(ctx, A, vf.ID)
	db, _ = f.svc.Get(ctx, B, vf.ID)
	if len(da.Suggestions) != 1 || da.PendingTerms != 1 || len(db.Suggestions) != 0 || db.PendingTerms != 0 {
		t.Fatalf("suggestions A %d/%d B %d/%d", len(da.Suggestions), da.PendingTerms, len(db.Suggestions), db.PendingTerms)
	}
	g := da.Suggestions[0]
	if g.Terms.MinTermMonths != 24 || g.ContractNumber != "4711" || !strings.Contains(g.ProviderAddress, "Ratingen") {
		t.Fatalf("suggestion %+v", g)
	}
	if _, err := f.svc.AcceptTermsSuggestion(ctx, B, g.ID, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse accepts a private suggestion: %v", err)
	}
	// A private suggestion on a shared subscription: accepting shows it to the spouse, so the
	// person must agree to that; nothing changes until then.
	if _, err := f.svc.AcceptTermsSuggestion(ctx, A, g.ID, false); !errors.Is(err, ErrShareConfirm) {
		t.Fatalf("private suggestion accepted onto a shared subscription without consent: %v", err)
	}
	if got, _ := f.svc.Get(ctx, B, vf.ID); got.Terms.Source != "" || got.ContractNumber != "" {
		t.Fatalf("refused accept changed the subscription %+v", got.Terms)
	}
	x, err := f.svc.AcceptTermsSuggestion(ctx, A, g.ID, true)
	if err != nil || x.Terms.MinTermMonths != 24 || x.Terms.Source != "document" || x.TermsDocID == nil || x.ContractNumber != "4711" ||
		x.ProviderAddress == "" || x.CancelBy == nil || x.CancelBy.Format(time.DateOnly) != "2026-12-31" {
		t.Fatalf("accepted %+v %v", x, err)
	}
	if _, err := f.svc.AcceptTermsSuggestion(ctx, A, g.ID, true); !errors.Is(err, ErrConflict) {
		t.Errorf("accepted twice: %v", err)
	}

	// The register: telecom and insurance are contracts, Netflix is not until it has terms.
	cl, err := f.svc.Contracts(ctx, A, ContractFilter{})
	if err != nil {
		t.Fatal(err)
	}
	names := map[uuid.UUID]bool{}
	for _, c := range cl.Items {
		names[c.ID] = true
	}
	// Vodafone's initial term ends 31.01.2027: cancel by 31.12.2026, within 60 days.
	if !names[vf.ID] || !names[huk.ID] || names[netflix.ID] || cl.DueSoon != 1 || cl.Monthly.StringFixed(2) != "44.99" {
		t.Fatalf("register %+v due %d monthly %s", names, cl.DueSoon, cl.Monthly)
	}
	mark := true
	if _, err := f.svc.Update(ctx, A, netflix.ID, Patch{Contract: &mark}); err != nil {
		t.Fatal(err)
	}
	if cl, _ = f.svc.Contracts(ctx, A, ContractFilter{Category: "streaming"}); len(cl.Items) != 1 {
		t.Fatalf("marked contract %+v", cl.Items)
	}
	// Insurance contracts for tax: both members see the shared one with its Versicherungsschein.
	ins, err := f.svc.InsuranceContracts(ctx, A)
	if err != nil || len(ins) != 1 || ins[0].ID != huk.ID || len(ins[0].DocumentIDs) != 1 || ins[0].Yearly.StringFixed(2) != "60.00" {
		t.Fatalf("insurance %+v %v", ins, err)
	}

	// A person's unlink sticks: the run never links the two again.
	if err := f.svc.UnlinkDocument(ctx, A, vf.ID, vfDoc); err != nil {
		t.Fatal(err)
	}
	if f.refresh(t, A).Linked != 0 {
		t.Error("unlinked document linked again")
	}
	// Linking by hand undoes the rejection; unsharing the subscription takes the link private.
	if err := f.svc.LinkDocument(ctx, B, huk.ID, hukDoc, RoleContract); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.LinkDocument(ctx, A, vf.ID, vfDoc, RoleContract); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.svc.Get(ctx, A, vf.ID); len(got.Documents) != 1 || !got.Documents[0].Manual {
		t.Fatalf("manual link %+v", got.Documents)
	}
	// The other member's link goes with its document's visibility on their next run.
	err = f.db.InScope(ctx, B, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE documents SET visibility = 'private' WHERE id = $1`, hukDoc)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.InScope(ctx, B, func(tx pgx.Tx) error {
		return DocumentDerived{}.SetSubjectVisibility(ctx, tx, "document", hukDoc, scope.Private)
	}); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.svc.Get(ctx, A, huk.ID); len(got.Documents) != 0 || got.ContractDocs != 0 {
		t.Fatalf("A still sees B's private document %+v", got.Documents)
	}
}

func TestCancellationFlow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	joint := uuid.New()
	f.bk.accs = []finport.AccountRef{{ID: joint, OwnerID: A.UserID, Name: "Gemeinschaftskonto", Shared: true}}
	f.bk.add(monthlyBookings(A.UserID, joint, true, "2026-01-03", 11, "29.90",
		finport.Booking{Name: "John Reed Fitness", CreditorID: "DE11ZZZ00000000001", MandateRef: "JR-1"})...)
	f.refresh(t, A)
	gym := f.list(t, A)["John Reed Fitness"]
	active := StatusActive
	if _, err := f.svc.Update(ctx, A, gym.ID, Patch{Status: &active}); err != nil {
		t.Fatal(err)
	}
	start, end := d("2026-01-01"), d("2026-12-31")
	if _, err := f.svc.SetTerms(ctx, A, gym.ID, Terms{Start: &start, End: &end, NoticeValue: 1, NoticeUnit: NoticeMonths,
		RenewalMonths: 12}, nil); err != nil {
		t.Fatal(err)
	}
	f.refresh(t, A)
	key := "subscriptions.cancel:" + gym.ID.String() + ":2026-11-30"
	if _, ok := f.tasks.tasks[key]; !ok {
		t.Fatalf("no deadline to-do: %v", f.tasks.tasks)
	}
	// The spouse writes the letter and sends it.
	l, err := f.svc.CancellationLetter(ctx, B, gym.ID, LetterInput{SenderName: "B"})
	if err != nil || !strings.Contains(l.Body, "zum 31.12.2026") || !strings.Contains(l.Body, "Mandatsreferenz JR-1") {
		t.Fatalf("letter %+v %v", l, err)
	}
	x, err := f.svc.MarkCancellationSent(ctx, B, gym.ID, CancellationInput{SentOn: t0, Via: "letter"})
	if err != nil || x.CancelEffective == nil || x.CancelEffective.Format(time.DateOnly) != "2026-12-31" {
		t.Fatalf("sent %+v %v", x.CancelEffective, err)
	}
	// The owner's run stops the reminders: the event resolves, the to-do closes.
	f.refresh(t, A)
	if !contains(f.tasks.closed, key) {
		t.Errorf("deadline to-do not closed: %v", f.tasks.closed)
	}
	if sum, _ := f.svc.Summary(ctx, A, ListAll); len(sum.Deadlines) != 0 {
		t.Errorf("a sent Kündigung still a deadline %+v", sum.Deadlines)
	}
	// Two weeks without a confirmation: a to-do to chase it.
	f.clock.Set(t0.AddDate(0, 0, 15))
	f.refresh(t, A)
	ck := confirmKey(gym.ID, day(t0))
	if task, ok := f.tasks.tasks[ck]; !ok || !strings.Contains(task.Title, "John Reed") {
		t.Fatalf("no confirmation to-do: %v", f.tasks.tasks)
	}
	// The spouse corrects the sent day: the owner's run closes the old chase (only it can) and,
	// two weeks after the new day, opens a new one.
	if _, err := f.svc.MarkCancellationSent(ctx, B, gym.ID, CancellationInput{SentOn: t0.AddDate(0, 0, 1), Via: "letter"}); err != nil {
		t.Fatal(err)
	}
	f.refresh(t, A)
	if !contains(f.tasks.closed, ck) {
		t.Fatalf("old confirmation to-do left open: %v", f.tasks.closed)
	}
	ck = confirmKey(gym.ID, day(t0.AddDate(0, 0, 1)))
	if _, ok := f.tasks.tasks[ck]; !ok {
		t.Fatalf("no confirmation to-do for the new day: %v", f.tasks.tasks)
	}
	if _, err := f.svc.ConfirmCancellation(ctx, A, uuid.New(), ConfirmationInput{ConfirmedOn: t0}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown subscription: %v", err)
	}
	if x, err = f.svc.ConfirmCancellation(ctx, A, gym.ID, ConfirmationInput{ConfirmedOn: t0.AddDate(0, 0, 15)}); err != nil ||
		x.Status != StatusActive || x.CancelConfirmedOn == nil {
		t.Fatalf("confirmed %+v %v", x.Status, err)
	}
	if !contains(f.tasks.closed, ck) {
		t.Error("confirmation to-do not closed")
	}
	// After the end: cancelled; a charge after it is money to claim back.
	f.clock.Set(time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC))
	f.bk.add(monthlyBookings(A.UserID, joint, true, "2027-01-08", 1, "29.90",
		finport.Booking{Name: "John Reed Fitness", CreditorID: "DE11ZZZ00000000001", MandateRef: "JR-1"})...)
	f.refresh(t, A)
	got, _ := f.svc.Get(ctx, A, gym.ID)
	if got.Status != StatusCancelled || got.CancelledOn == nil || got.CancelledOn.Format(time.DateOnly) != "2026-12-31" {
		t.Fatalf("not cancelled %+v %v", got.Status, got.CancelledOn)
	}
	var after *Event
	for i, e := range got.Events {
		if e.Kind == EvChargedAfterCancel {
			after = &got.Events[i]
		}
	}
	if after == nil || after.Status != "open" || f.eventKinds(t, A)[KindChargedAfterCancel] != 1 {
		t.Fatalf("charge after the end %+v", got.Events)
	}
	// It stays open across runs (a cancelled subscription's other alerts resolve).
	f.refresh(t, A)
	if got, _ = f.svc.Get(ctx, A, gym.ID); got.OpenEvents != 1 {
		t.Errorf("open events %d", got.OpenEvents)
	}
	// Undo forgets it all.
	if x, err = f.svc.UndoCancellation(ctx, A, gym.ID); err != nil || x.CancelSentOn != nil {
		t.Fatalf("undo %+v %v", x.CancelSentOn, err)
	}
	if _, err := f.svc.MarkCancellationSent(ctx, A, gym.ID, CancellationInput{SentOn: t0, Via: "pigeon"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad via: %v", err)
	}
}

func TestChargedAfterGrace(t *testing.T) {
	// Telecom bills the last month in arrears and energy sends a Schlussrechnung weeks after the
	// end: their last bank charge is no charge after the cancellation.
	if chargedAfterGrace("telecom") < 45 || chargedAfterGrace("utilities") < 45 || chargedAfterGrace("fitness") != afterCancelGrace {
		t.Fatal("grace")
	}
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

func TestContractTablesIsolation(t *testing.T) {
	d := dbtest.New(t)
	read := func(table string) dbtest.ReadFunc {
		return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE id = $1`, id).Scan(&n)
			return n == 1, err
		}
	}
	parents := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, uuid.UUID, error) {
		var sub, doc uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO subscriptions (owner_id, household_id, visibility, origin, name, amount, cadence)
			VALUES ($1, $2, $3, 'manual', 'x', 1, 'monthly') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&sub); err != nil {
			return sub, doc, err
		}
		err := tx.QueryRow(ctx, `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256, mime_type,
				size_bytes, title, source) VALUES ($1, $2, $3, gen_random_uuid(), sha256(gen_random_uuid()::text::bytea),
				'application/pdf', 1, 't', 'upload') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&doc)
		return sub, doc, err
	}
	t.Run("subscription_terms_suggestions", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			sub, doc, err := parents(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `INSERT INTO subscription_terms_suggestions (owner_id, household_id, visibility, subscription_id,
				document_id, terms) VALUES ($1, $2, $3, $4, $5, '{}') RETURNING id`, s.UserID, s.HouseholdID, string(v), sub, doc).Scan(&id)
			return id, err
		}, read("subscription_terms_suggestions"))
	})
	t.Run("subscription_link_rejections", func(t *testing.T) {
		// Always private: a household row is refused.
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			sub, doc, err := parents(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `INSERT INTO subscription_link_rejections (owner_id, household_id, visibility, subscription_id,
				document_id) VALUES ($1, $2, $3, $4, $5) RETURNING id`, s.UserID, s.HouseholdID, string(v), sub, doc).Scan(&id)
			return id, err
		}, read("subscription_link_rejections"), dbtest.PrivateOnly())
	})
}

// TestLetterWithoutContractLaw: without a consumer-contract law there is no cancellation letter.
func TestLetterWithoutContractLaw(t *testing.T) {
	for name, law := range map[string]regimes.Resolver[contractlaw.Law]{"nil": nil, "none": regimes.None[contractlaw.Law]()} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, func(d *Deps) { d.Law = law })
			A := f.hh.A
			x, err := f.svc.Create(context.Background(), A, NewSubscription{Name: "Muster Fitness", Amount: dec("29.90"),
				Cadence: Monthly, Category: "fitness"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.svc.CancellationLetter(context.Background(), A, x.ID, LetterInput{SenderName: "A"}); !errors.Is(err, ErrInvalid) {
				t.Errorf("a letter without a law: %v", err)
			}
		})
	}
}
