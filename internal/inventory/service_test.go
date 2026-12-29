package inventory

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contents"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestItemsVisibilityAndCoEdit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	shared, err := f.svc.Create(ctx, a, ItemInput{Name: "Sofa", Room: "Wohnzimmer", Category: "furniture",
		PurchasePrice: decp("1200"), ReplacementValue: decp("1500")})
	if err != nil {
		t.Fatal(err)
	}
	private, err := f.svc.Create(ctx, a, ItemInput{Name: "Ring", Category: "jewellery", PurchasePrice: decp("900"),
		Visibility: scope.Private})
	if err != nil {
		t.Fatal(err)
	}
	if !private.Valuable || shared.Visibility != scope.Household {
		t.Fatalf("defaults %+v %+v", shared, private)
	}
	la, err := f.svc.List(ctx, a, false)
	if err != nil {
		t.Fatal(err)
	}
	if la.Count != 2 || !la.Total.Equal(dec("2400")) || !la.Valuables.Equal(dec("900")) || len(la.Rooms) != 1 {
		t.Fatalf("A list %+v", la)
	}
	lb, err := f.svc.List(ctx, b, false)
	if err != nil {
		t.Fatal(err)
	}
	if lb.Count != 1 || lb.Items[0].ID != shared.ID {
		t.Fatalf("B must see only the shared item: %+v", lb.Items)
	}
	// B co-edits the household item, but cannot see, share or delete A's private one.
	in := ItemInput{Name: "Sofa KIVIK", Room: "Wohnzimmer", Category: "furniture", PurchasePrice: decp("1200"),
		ReplacementValue: decp("1600"), SerialNo: "SN-1"}
	upd, err := f.svc.Update(ctx, b, shared.ID, in)
	if err != nil || upd.Name != "Sofa KIVIK" || upd.SerialNo != "SN-1" {
		t.Fatalf("co-edit %+v %v", upd, err)
	}
	if _, err := f.svc.Update(ctx, b, private.ID, in); !errors.Is(err, ErrNotFound) {
		t.Errorf("B edits A's private item: %v", err)
	}
	if err := f.svc.Delete(ctx, b, shared.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("B deletes A's item: %v", err)
	}
	if _, err := f.svc.SetVisibility(ctx, b, shared.ID, scope.Private); !errors.Is(err, ErrForbidden) {
		t.Errorf("B unshares A's item: %v", err)
	}
	// A makes it private: B loses it.
	if _, err := f.svc.SetVisibility(ctx, a, shared.ID, scope.Private); err != nil {
		t.Fatal(err)
	}
	if lb, _ = f.svc.List(ctx, b, false); lb.Count != 0 {
		t.Errorf("B still sees %+v", lb.Items)
	}
	// Gone items leave the sums.
	in.DisposedOn = dayp("2026-11-01")
	if _, err := f.svc.Update(ctx, a, shared.ID, in); err != nil {
		t.Fatal(err)
	}
	if la, _ = f.svc.List(ctx, a, false); la.Count != 1 || len(la.Items) != 1 {
		t.Errorf("gone item listed %+v", la)
	}
	if la, _ = f.svc.List(ctx, a, true); len(la.Items) != 2 || la.Count != 1 {
		t.Errorf("with gone %+v", la)
	}
	if err := f.svc.Delete(ctx, a, private.ID); err != nil {
		t.Fatal(err)
	}
}

func TestAttachments(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	it, err := f.svc.Create(ctx, a, ItemInput{Name: "Laptop", Category: "computer", PurchasePrice: decp("1500")})
	if err != nil {
		t.Fatal(err)
	}
	privDoc := f.document(t, a, scope.Private, "Rechnung Laptop")
	sharedDoc := f.document(t, b, scope.Household, "Foto Laptop")
	if _, err := f.svc.AddAttachment(ctx, a, it.ID, privDoc, "receipt"); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.AddAttachment(ctx, b, it.ID, sharedDoc, "photo")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Attachments) != 1 || got.Attachments[0].DocumentID != sharedDoc {
		t.Fatalf("B sees %+v", got.Attachments)
	}
	ga, _ := f.svc.Get(ctx, a, it.ID)
	if len(ga.Attachments) != 2 {
		t.Fatalf("A sees %+v", ga.Attachments)
	}
	// The private document's link is private even on a household item.
	if n := f.count(t, a, `SELECT count(*) FROM inventory_attachments WHERE document_id = $1 AND visibility = 'private'`, privDoc); n != 1 {
		t.Errorf("private link %d", n)
	}
	// A link to a document B cannot see fails as not found.
	if _, err := f.svc.AddAttachment(ctx, b, it.ID, privDoc, "receipt"); !errors.Is(err, ErrNotFound) {
		t.Errorf("B links A's private document: %v", err)
	}
	if _, err := f.svc.AddAttachment(ctx, a, it.ID, sharedDoc, "car"); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad role: %v", err)
	}
	// A cannot unlink B's link; B can.
	var bLink uuid.UUID
	for _, x := range ga.Attachments {
		if x.DocumentID == sharedDoc {
			bLink = x.ID
		}
	}
	if err := f.svc.DeleteAttachment(ctx, a, it.ID, bLink); !errors.Is(err, ErrForbidden) {
		t.Errorf("A unlinks B's link: %v", err)
	}
	// Sharing the document makes A's link household (documents' Derived hook).
	err = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE documents SET visibility = 'household' WHERE id = $1`, privDoc); err != nil {
			return err
		}
		return DocumentDerived{}.SetSubjectVisibility(ctx, tx, "document", privDoc, scope.Household)
	})
	if err != nil {
		t.Fatal(err)
	}
	if gb, _ := f.svc.Get(ctx, b, it.ID); len(gb.Attachments) != 2 {
		t.Errorf("after sharing B sees %+v", gb.Attachments)
	}
	err = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return DocumentDerived{}.SetSubjectVisibility(ctx, tx, "document", privDoc, scope.Private)
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, a, `SELECT count(*) FROM inventory_attachments WHERE document_id = $1 AND visibility = 'private'`, privDoc); n != 1 {
		t.Errorf("link not private again: %d", n)
	}
	if err := f.svc.DeleteAttachment(ctx, b, it.ID, bLink); err != nil {
		t.Fatal(err)
	}
}

func TestImportWithoutDuplicates(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	line, orderID, ext := uuid.New(), uuid.New(), uuid.New()
	receipt := f.document(t, a, scope.Household, "Rechnung MediaMarkt")
	w := day("2028-03-02")
	purchase := SourcePurchase{PurchaseID: uuid.New(), OwnerID: a.UserID, Visibility: scope.Household, Merchant: "MediaMarkt",
		Day: day("2026-03-02"), Status: "paid", SharedPayment: true, DocumentIDs: []uuid.UUID{receipt},
		OrderExtractionIDs: []uuid.UUID{ext},
		Lines:              []SourceLine{{LineID: line, Description: "Samsung OLED TV", AmountEUR: decp("1299"), Category: "none"}}}
	order := SourceOrder{OrderID: orderID, OwnerID: a.UserID, Visibility: scope.Private, Merchant: "MediaMarkt",
		Items: []string{"Samsung OLED TV"}, Total: decp("1299"), Day: day("2026-03-02"), WarrantyUntil: &w, ExtractionID: &ext}
	f.src.purchases[a.UserID] = []SourcePurchase{purchase}
	f.src.orders[a.UserID] = []SourceOrder{order}
	// B sees the household purchase too (not the private order).
	f.src.purchases[b.UserID] = []SourcePurchase{purchase}

	cands, err := f.svc.Candidates(ctx, a, dec("50"))
	if err != nil || len(cands) != 1 {
		t.Fatalf("candidates %+v %v", cands, err)
	}
	k := cands[0].Key
	created, skipped, err := f.svc.Import(ctx, a, []ImportChoice{{Key: k, Room: "Wohnzimmer"}, {Key: k}, {Key: "order:" + uuid.NewString()}})
	if err != nil || created != 1 || skipped != 2 {
		t.Fatalf("import %d %d %v", created, skipped, err)
	}
	// Again (A, then B with the same household purchase): nothing new.
	if created, _, err = f.svc.Import(ctx, a, []ImportChoice{{Key: k}}); err != nil || created != 0 {
		t.Fatalf("again %d %v", created, err)
	}
	if cands, _ = f.svc.Candidates(ctx, b, dec("50")); len(cands) != 0 {
		t.Fatalf("B still offered %+v", cands)
	}
	if created, _, err = f.svc.Import(ctx, b, []ImportChoice{{Key: k}}); err != nil || created != 0 {
		t.Fatalf("B import %d %v", created, err)
	}
	l, _ := f.svc.List(ctx, b, false)
	if len(l.Items) != 1 {
		t.Fatalf("B sees %+v", l.Items)
	}
	it := l.Items[0]
	if it.Room != "Wohnzimmer" || it.SourceKind != SourceTaxLine || it.Visibility != scope.Household ||
		it.WarrantyUntil == nil || it.WarrantySource != WarrantyFromOrder || len(it.Attachments) != 1 || !it.Attachments[0].Auto {
		t.Fatalf("imported %+v", it)
	}
	// The order's warranty moves (delivery day set by hand): the check follows it.
	w2 := day("2028-04-10")
	f.src.orders[a.UserID][0].WarrantyUntil = &w2
	res, err := f.svc.Check(ctx, a)
	if err != nil || res.Warranties != 1 {
		t.Fatalf("check %+v %v", res, err)
	}
	got, _ := f.svc.Get(ctx, a, it.ID)
	if !got.WarrantyUntil.Equal(w2) {
		t.Errorf("warranty %v", got.WarrantyUntil)
	}
	// A manual date is never overwritten.
	in := ItemInput{Name: got.Name, Room: got.Room, Category: got.Category, PurchasePrice: got.PurchasePrice,
		WarrantyUntil: dayp("2029-01-01")}
	if _, err := f.svc.Update(ctx, a, it.ID, in); err != nil {
		t.Fatal(err)
	}
	if res, _ = f.svc.Check(ctx, a); res.Warranties != 0 {
		t.Errorf("manual date overwritten")
	}
	if _, _, err := f.svc.Import(ctx, a, nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty import: %v", err)
	}
}

func TestPrivateItemFromPrivatePurchase(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	line := uuid.New()
	f.src.purchases[a.UserID] = []SourcePurchase{{PurchaseID: uuid.New(), OwnerID: a.UserID, Visibility: scope.Private,
		Merchant: "Juwelier", Day: day("2026-02-14"), Status: "paid",
		Lines: []SourceLine{{LineID: line, Description: "Goldkette", AmountEUR: decp("800"), Category: "none"}}}}
	if created, _, err := f.svc.Import(ctx, a, []ImportChoice{{Key: "tax_line:" + line.String()}}); err != nil || created != 1 {
		t.Fatalf("import %d %v", created, err)
	}
	if l, _ := f.svc.List(ctx, b, false); len(l.Items) != 0 {
		t.Fatalf("B sees A's private purchase as an item: %+v", l.Items)
	}
	la, _ := f.svc.List(ctx, a, false)
	if len(la.Items) != 1 || la.Items[0].Visibility != scope.Private || !la.Items[0].Valuable {
		t.Fatalf("A's item %+v", la.Items)
	}
}

func TestHausratCheckAndTask(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	if _, err := f.svc.Create(ctx, a, ItemInput{Name: "Küche", PurchasePrice: decp("25000")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(ctx, b, ItemInput{Name: "Uhr", Category: "watch", PurchasePrice: decp("8000"),
		Visibility: scope.Private}); err != nil {
		t.Fatal(err)
	}
	// A saves the policy: 20 000 € insured, 60 m², no Verzicht.
	v, err := f.svc.SaveHausrat(ctx, a, HausratInput{InsuredSum: decp("20000"), LivingArea: decp("60")})
	if err != nil {
		t.Fatal(err)
	}
	if !v.Settings.Configured || !v.Totals.Total().Equal(dec("25000")) || !v.Totals.OwnPrivateTotal.IsZero() {
		t.Fatalf("view %+v", v.Totals)
	}
	tasks := f.tasks.open(a)
	if len(tasks) != 1 {
		t.Fatalf("A's to-dos %+v", tasks)
	}
	var key string
	for k, tk := range tasks {
		key = k
		if tk.Visibility != scope.Household || tk.Due == nil || !strings.Contains(tk.Title, "Hausrat") {
			t.Errorf("to-do %+v", tk)
		}
	}
	if !strings.Contains(key, "below_items") {
		t.Errorf("key %q", key)
	}
	// B sees the same household check and their private watch as their own amount only.
	vb, err := f.svc.Hausrat(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	if !vb.Totals.Total().Equal(dec("25000")) || !vb.Totals.OwnPrivateTotal.Equal(dec("8000")) || vb.Totals.OwnSharePrivate {
		t.Fatalf("B totals %+v", vb.Totals)
	}
	// B opts in: A's check counts B's 8 000 € as an amount, never the item.
	if _, err := f.svc.SetPrivateShare(ctx, b, true); err != nil {
		t.Fatal(err)
	}
	va, _ := f.svc.Hausrat(ctx, a)
	if !va.Totals.Total().Equal(dec("33000")) || va.Totals.SharedPrivateMembers != 1 || !va.Totals.OwnPrivateTotal.IsZero() {
		t.Fatalf("A after opt-in %+v", va.Totals)
	}
	if l, _ := f.svc.List(ctx, a, false); len(l.Items) != 1 {
		t.Fatalf("A sees B's private item %+v", l.Items)
	}
	// B's change queued the check of the settings' owner (A), who holds the to-do.
	found := false
	for _, c := range f.jobs.checks() {
		if c.UserID == a.UserID {
			found = true
		}
	}
	if !found {
		t.Error("no check queued for the settings' owner")
	}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	// B's watch is a Wertsache above 20 % of the sum: the to-do is replaced (old closed, new open).
	if open := f.tasks.open(a); len(open) != 1 {
		t.Errorf("to-dos after the opt-in: %+v", open)
	} else if _, ok := open[key]; ok {
		t.Errorf("to-do not replaced: %+v", open)
	} else {
		for k := range open {
			key = k
		}
		if !strings.Contains(key, "valuables_cap") {
			t.Errorf("key %q", key)
		}
	}
	// A larger sum that still misses the 650 €/m² rule replaces the to-do (new key, old closed).
	if _, err := f.svc.SaveHausrat(ctx, a, HausratInput{InsuredSum: decp("35000"), LivingArea: decp("60")}); err != nil {
		t.Fatal(err)
	}
	open := f.tasks.open(a)
	if _, ok := open[key]; ok || len(open) != 1 {
		t.Errorf("to-do not replaced: %+v", open)
	}
	// B saves a sufficient sum and the Verzicht: B is not the holder, so A's check closes the to-do.
	if _, err := f.svc.SaveHausrat(ctx, b, HausratInput{InsuredSum: decp("45000"), LivingArea: decp("60"), Verzicht: true}); err != nil {
		t.Fatal(err)
	}
	if len(f.tasks.open(b)) != 0 {
		t.Error("B got a to-do")
	}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	if open := f.tasks.open(a); len(open) != 0 {
		t.Errorf("to-do not closed: %+v", open)
	}
	va, _ = f.svc.Hausrat(ctx, a)
	if va.Assessment.Findings[0].Code != FindOK || va.Settings.OwnerID != a.UserID {
		t.Errorf("findings %+v", va.Assessment.Findings)
	}
	// Opt out: the amount is gone.
	if _, err := f.svc.SetPrivateShare(ctx, b, false); err != nil {
		t.Fatal(err)
	}
	if va, _ = f.svc.Hausrat(ctx, a); !va.Totals.Total().Equal(dec("25000")) {
		t.Errorf("after opt-out %s", va.Totals.Total())
	}
	if _, err := f.svc.SaveHausrat(ctx, a, HausratInput{InsuredSum: decp("0")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("zero sum: %v", err)
	}
}

func TestHausratSuggestions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	policyDoc, rentDoc := uuid.New(), uuid.New()
	contract := uuid.New()
	f.src.policies[a.UserID] = []Policy{
		{ID: contract, Kind: "contract", Name: "Hausrat Komfort", Insurer: "Muster Versicherung", Yearly: decp("96"),
			DocumentIDs: []uuid.UUID{policyDoc}},
		{ID: uuid.New(), Kind: "insurance", Name: "Hausrat", SubscriptionID: &contract},
	}
	f.src.rents[a.UserID] = []RentContract{{ID: uuid.New(), Name: "Miete", DocumentIDs: []uuid.UUID{rentDoc}}}
	f.src.texts[policyDoc] = "Versicherungsschein\nVersicherungssumme: 58.500,00 EUR\nWohnfläche 75 m²"
	f.src.texts[rentDoc] = "Mietvertrag … Wohnfläche ca. 74,5 m²"
	v, err := f.svc.Hausrat(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Policies) != 1 || v.Policies[0].ID != contract {
		t.Fatalf("policies %+v", v.Policies)
	}
	got := map[string]string{}
	for _, s := range v.Suggestions {
		got[s.Field+"|"+s.Source] = s.Value.String()
	}
	if got["insured_sum|Hausrat Komfort"] != "58500" || got["living_area_m2|Hausrat Komfort"] != "75" || got["living_area_m2|Miete"] != "74.5" {
		t.Fatalf("suggestions %v", got)
	}
	v, err = f.svc.SaveHausrat(ctx, a, HausratInput{InsuredSum: decp("58500"), LivingArea: decp("75"), ContractID: &contract})
	if err != nil {
		t.Fatal(err)
	}
	if !v.Policies[0].Linked || len(v.Suggestions) != 1 {
		t.Fatalf("after save %+v %+v", v.Policies, v.Suggestions)
	}
}

func TestClaimPack(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	tv, _ := f.svc.Create(ctx, a, ItemInput{Name: "OLED TV", Room: "Wohnzimmer", Category: "electronics", Brand: "Samsung",
		SerialNo: "SN123", PurchasedOn: dayp("2026-03-02"), PurchasePrice: decp("1299")})
	ring, _ := f.svc.Create(ctx, a, ItemInput{Name: "Ring", Room: "Schlafzimmer", Category: "jewellery",
		PurchasePrice: decp("900"), Visibility: scope.Private})
	bike, _ := f.svc.Create(ctx, b, ItemInput{Name: "<script>Rad</script>", Room: "Keller", Category: "bike", PurchasePrice: decp("2400")})
	rcpt := f.document(t, a, scope.Household, "Rechnung TV")
	photo := f.document(t, a, scope.Private, "Ring")
	if _, err := f.svc.AddAttachment(ctx, a, tv.ID, rcpt, "receipt"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddAttachment(ctx, a, ring.ID, photo, "receipt"); err != nil {
		t.Fatal(err)
	}
	f.src.files[rcpt] = "%PDF tv"
	f.src.files[photo] = "%PDF ring"
	if _, err := f.svc.SaveHausrat(ctx, a, HausratInput{InsuredSum: decp("50000")}); err != nil {
		t.Fatal(err)
	}

	p, err := f.svc.ClaimPack(ctx, a, []uuid.UUID{tv.ID, ring.ID}, "")
	if err != nil || len(p.Items) != 2 || !p.Total.Equal(dec("2199")) {
		t.Fatalf("pack %+v %v", p, err)
	}
	var buf bytes.Buffer
	if err := f.svc.WriteClaimZip(ctx, a, &buf, p); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, zf := range zr.File {
		rc, _ := zf.Open()
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		files[zf.Name] = string(b)
	}
	var receipts int
	for name, body := range files {
		if strings.HasPrefix(name, "belege/") {
			receipts++
			if !strings.HasPrefix(body, "%PDF") {
				t.Errorf("%s: %q", name, body)
			}
		}
	}
	if receipts != 2 {
		t.Fatalf("every selected receipt in the pack: %v", keys(files))
	}
	idx := files["index.html"]
	if !strings.Contains(idx, "Schadenaufstellung") || !strings.Contains(idx, "SN123") || !strings.Contains(idx, "2.199,00 €") ||
		!strings.Contains(idx, `href="belege/001-beleg-1-`) || !strings.Contains(idx, "50.000,00 €") {
		t.Errorf("index.html: %s", idx)
	}
	if !strings.Contains(files["inventar.csv"], "OLED TV") {
		t.Errorf("csv: %s", files["inventar.csv"])
	}
	// B's pack never holds A's private item or its receipt, and the HTML escapes names.
	pb, err := f.svc.ClaimPack(ctx, b, []uuid.UUID{tv.ID, ring.ID, bike.ID}, "")
	if err != nil || len(pb.Items) != 2 {
		t.Fatalf("B pack %+v %v", pb.Items, err)
	}
	var page bytes.Buffer
	if err := WriteClaimHTML(&page, pb); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(page.String(), "Ring") || strings.Contains(page.String(), "<script>Rad") ||
		!strings.Contains(page.String(), "/api/documents/"+rcpt.String()+"/content") {
		t.Errorf("B page: %s", page.String())
	}
	// Room filter.
	if pr, _ := f.svc.ClaimPack(ctx, a, nil, "keller"); len(pr.Items) != 1 || pr.Items[0].ID != bike.ID {
		t.Errorf("room %+v", pr.Items)
	}
	if _, err := f.svc.ClaimPack(ctx, a, make([]uuid.UUID, 501), ""); !errors.Is(err, ErrInvalid) {
		t.Errorf("too many: %v", err)
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	insert := func(q string) dbtest.InsertFunc {
		return func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, q, s.UserID, s.HouseholdID, string(v)).Scan(&id)
			return id, err
		}
	}
	read := func(table string) dbtest.ReadFunc {
		return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE id = $1`, id).Scan(&n)
			return n > 0, err
		}
	}
	t.Run("inventory_items", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, insert(`INSERT INTO inventory_items (owner_id, household_id, visibility, name)
			VALUES ($1, $2, $3, 'x') RETURNING id`), read("inventory_items"))
	})
	t.Run("inventory_attachments", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var item, doc, id uuid.UUID
			if err := tx.QueryRow(ctx, `INSERT INTO inventory_items (owner_id, household_id, visibility, name)
				VALUES ($1, $2, $3, 'x') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&item); err != nil {
				return id, err
			}
			if err := tx.QueryRow(ctx, `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256, mime_type,
				size_bytes, title, source) VALUES ($1, $2, $3, gen_random_uuid(), sha256(gen_random_uuid()::text::bytea),
				'image/png', 1, 'p', 'upload') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&doc); err != nil {
				return id, err
			}
			err := tx.QueryRow(ctx, `INSERT INTO inventory_attachments (owner_id, household_id, visibility, item_id, document_id, role)
				VALUES ($1, $2, $3, $4, $5, 'photo') RETURNING id`, s.UserID, s.HouseholdID, string(v), item, doc).Scan(&id)
			return id, err
		}, read("inventory_attachments"))
	})
	t.Run("inventory_private_totals", func(t *testing.T) {
		// Household only (an opt-in's amounts): the private variant is refused by the CHECK.
		h := d.SeedHousehold(t)
		err := d.InScope(context.Background(), h.A, func(tx pgx.Tx) error {
			_, err := tx.Exec(context.Background(), `INSERT INTO inventory_private_totals (owner_id, household_id, visibility)
				VALUES ($1, $2, 'private')`, h.A.UserID, h.A.HouseholdID)
			return err
		})
		if err == nil {
			t.Error("a private totals row was accepted")
		}
		stranger := d.SeedHousehold(t).A
		var id uuid.UUID
		if err := d.InScope(context.Background(), h.A, func(tx pgx.Tx) error {
			return tx.QueryRow(context.Background(), `INSERT INTO inventory_private_totals (owner_id, household_id)
				VALUES ($1, $2) RETURNING id`, h.A.UserID, h.A.HouseholdID).Scan(&id)
		}); err != nil {
			t.Fatal(err)
		}
		for _, s := range []scope.Scope{stranger} {
			var n int
			_ = d.InScope(context.Background(), s, func(tx pgx.Tx) error {
				return tx.QueryRow(context.Background(), `SELECT count(*) FROM inventory_private_totals WHERE id = $1`, id).Scan(&n)
			})
			if n != 0 {
				t.Error("another household sees the totals")
			}
		}
	})
	t.Run("inventory_hausrat", func(t *testing.T) {
		h := d.SeedHousehold(t)
		stranger := d.SeedHousehold(t).A
		var id uuid.UUID
		if err := d.InScope(context.Background(), h.A, func(tx pgx.Tx) error {
			return tx.QueryRow(context.Background(), `INSERT INTO inventory_hausrat (owner_id, household_id, insured_sum)
				VALUES ($1, $2, 1000) RETURNING id`, h.A.UserID, h.A.HouseholdID).Scan(&id)
		}); err != nil {
			t.Fatal(err)
		}
		// B co-edits; a stranger neither sees nor edits.
		var n int64
		if err := d.InScope(context.Background(), h.B, func(tx pgx.Tx) error {
			tag, err := tx.Exec(context.Background(), `UPDATE inventory_hausrat SET insured_sum = 2000 WHERE id = $1`, id)
			n = tag.RowsAffected()
			return err
		}); err != nil || n != 1 {
			t.Fatalf("B update %d %v", n, err)
		}
		if err := d.InScope(context.Background(), stranger, func(tx pgx.Tx) error {
			tag, err := tx.Exec(context.Background(), `UPDATE inventory_hausrat SET insured_sum = 3000 WHERE id = $1`, id)
			n = tag.RowsAffected()
			return err
		}); err != nil || n != 0 {
			t.Fatalf("stranger update %d %v", n, err)
		}
	})
}

func TestHouseholdItemValueSums(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Create(ctx, f.hh.A, ItemInput{Name: "Stühle", Quantity: 4, PurchasePrice: decp("80"), ReplacementValue: decp("100")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(ctx, f.hh.A, ItemInput{Name: "Bild", Category: "art"}); err != nil {
		t.Fatal(err)
	}
	l, _ := f.svc.List(ctx, f.hh.B, false)
	if !l.Total.Equal(decimal.NewFromInt(400)) || l.Unvalued != 1 {
		t.Fatalf("sums %+v", l)
	}
}

// Review #1: the order mail arrives first and is imported; the payment later builds the register
// purchase around it. The purchase's line must not be offered (nor importable) a second time.
func TestOrderImportedBeforeRegisterPurchase(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	orderID, ext, line := uuid.New(), uuid.New(), uuid.New()
	order := SourceOrder{OrderID: orderID, OwnerID: a.UserID, Visibility: scope.Household, Merchant: "Otto",
		Items: []string{"Kühlschrank"}, Total: decp("899"), Day: day("2026-05-02"), ExtractionID: &ext}
	f.src.orders[a.UserID] = []SourceOrder{order}
	if created, _, err := f.svc.Import(ctx, a, []ImportChoice{{Key: "order:" + orderID.String()}}); err != nil || created != 1 {
		t.Fatalf("order import %d %v", created, err)
	}
	purchase := SourcePurchase{PurchaseID: uuid.New(), OwnerID: a.UserID, Visibility: scope.Household, Merchant: "Otto",
		Day: day("2026-05-02"), Status: "paid", OrderExtractionIDs: []uuid.UUID{ext},
		Lines: []SourceLine{{LineID: line, Description: "Kühlschrank", AmountEUR: decp("899"), Category: "none"}}}
	f.src.purchases[a.UserID] = []SourcePurchase{purchase}
	f.src.purchases[b.UserID] = []SourcePurchase{purchase}
	for _, s := range []scope.Scope{a, b} {
		if cands, err := f.svc.Candidates(ctx, s, dec("0")); err != nil || len(cands) != 0 {
			t.Fatalf("offered again: %+v %v", cands, err)
		}
		if created, _, err := f.svc.Import(ctx, s, []ImportChoice{{Key: "tax_line:" + line.String()}}); err != nil || created != 0 {
			t.Fatalf("imported again %d %v", created, err)
		}
	}
	if l, _ := f.svc.List(ctx, a, false); l.Count != 1 || !l.Total.Equal(dec("899")) {
		t.Fatalf("items %d total %s", l.Count, l.Total)
	}
}

// Review #3: an order that goes back after the import flags its item (for both spouses).
func TestReturnedOrderFlagsItem(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	orderID := uuid.New()
	f.src.orders[a.UserID] = []SourceOrder{{OrderID: orderID, OwnerID: a.UserID, Visibility: scope.Household,
		Merchant: "Zalando", Items: []string{"Mantel"}, Total: decp("300"), Day: day("2026-04-01")}}
	f.src.orders[b.UserID] = []SourceOrder{{OrderID: orderID, OwnerID: a.UserID, Visibility: scope.Household,
		Merchant: "Zalando", Items: []string{"Mantel"}, Total: decp("300"), Day: day("2026-04-01")}}
	// B takes A's shared order over.
	if created, _, err := f.svc.Import(ctx, b, []ImportChoice{{Key: "order:" + orderID.String()}}); err != nil || created != 1 {
		t.Fatalf("import %d %v", created, err)
	}
	ext := uuid.New()
	f.src.orders[a.UserID][0].ExtractionID = &ext
	f.src.orders[a.UserID][0].Returned = true
	// B's run does not see A's returns; A's does and flags the item.
	if _, err := f.svc.Check(ctx, b); err != nil {
		t.Fatal(err)
	}
	if l, _ := f.svc.List(ctx, b, false); len(l.Items) != 1 || l.Items[0].OrderReturned {
		t.Fatalf("flagged early %+v", l.Items)
	}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	if l, _ := f.svc.List(ctx, b, false); len(l.Items) != 1 || !l.Items[0].OrderReturned {
		t.Fatalf("not flagged %+v", l.Items)
	}
	// A's run also recorded the order's mail: a register purchase built around it later is not
	// offered to B (whose order list has no mail ids).
	line := uuid.New()
	f.src.purchases[b.UserID] = []SourcePurchase{{PurchaseID: uuid.New(), OwnerID: a.UserID, Visibility: scope.Household,
		Merchant: "Zalando", Day: day("2026-04-01"), Status: "paid", OrderExtractionIDs: []uuid.UUID{ext},
		Lines: []SourceLine{{LineID: line, Description: "Mantel", AmountEUR: decp("300"), Category: "none"}}}}
	if cands, err := f.svc.Candidates(ctx, b, dec("0")); err != nil || len(cands) != 0 {
		t.Fatalf("B offered the purchase again: %+v %v", cands, err)
	}
	// Dismissed / reopened order: the flag follows.
	f.src.orders[a.UserID][0].Returned = false
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	if l, _ := f.svc.List(ctx, a, false); l.Items[0].OrderReturned {
		t.Fatal("flag stuck")
	}
}

// Review #5: warranty dates the person cleared stay cleared (the order's dates do not come back).
func TestClearedWarrantyStaysCleared(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	orderID := uuid.New()
	w := day("2028-03-02")
	f.src.orders[a.UserID] = []SourceOrder{{OrderID: orderID, OwnerID: a.UserID, Visibility: scope.Private,
		Merchant: "Otto", Items: []string{"Staubsauger"}, Total: decp("400"), Day: day("2026-03-02"), WarrantyUntil: &w}}
	if created, _, err := f.svc.Import(ctx, a, []ImportChoice{{Key: "order:" + orderID.String()}}); err != nil || created != 1 {
		t.Fatalf("import %d %v", created, err)
	}
	l, _ := f.svc.List(ctx, a, false)
	it := l.Items[0]
	in := ItemInput{Name: it.Name, Category: it.Category, PurchasePrice: it.PurchasePrice}
	got, err := f.svc.Update(ctx, a, it.ID, in)
	if err != nil || got.WarrantyUntil != nil || got.WarrantySource != WarrantyManual {
		t.Fatalf("cleared %+v %v", got, err)
	}
	if res, err := f.svc.Check(ctx, a); err != nil || res.Warranties != 0 {
		t.Fatalf("check %+v %v", res, err)
	}
	if got, _ = f.svc.Get(ctx, a, it.ID); got.WarrantyUntil != nil {
		t.Fatalf("order's date came back: %v", got.WarrantyUntil)
	}
	// A manual item that never had dates keeps no source.
	m, err := f.svc.Create(ctx, a, ItemInput{Name: "Lampe"})
	if err != nil || m.WarrantySource != "" {
		t.Fatalf("manual %+v %v", m, err)
	}
}

// Review #6: the spouse cannot take the owner's shared purchase over as a private item.
func TestSpouseImportKeepsSharedPurchaseShared(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	line := uuid.New()
	purchase := SourcePurchase{PurchaseID: uuid.New(), OwnerID: a.UserID, Visibility: scope.Household, Merchant: "IKEA",
		Day: day("2026-02-01"), Status: "paid", SharedPayment: true,
		Lines: []SourceLine{{LineID: line, Description: "Sofa", AmountEUR: decp("999"), Category: "none"}}}
	f.src.purchases[a.UserID] = []SourcePurchase{purchase}
	f.src.purchases[b.UserID] = []SourcePurchase{purchase}
	k := "tax_line:" + line.String()
	if created, _, err := f.svc.Import(ctx, b, []ImportChoice{{Key: k, Visibility: scope.Private}}); err != nil || created != 1 {
		t.Fatalf("import %d %v", created, err)
	}
	l, _ := f.svc.List(ctx, a, false)
	if len(l.Items) != 1 || l.Items[0].Visibility != scope.Household || !l.Total.Equal(dec("999")) {
		t.Fatalf("A sees %+v total %s", l.Items, l.Total)
	}
	// The owner may still choose for their own purchase.
	line2 := uuid.New()
	own := SourcePurchase{PurchaseID: uuid.New(), OwnerID: a.UserID, Visibility: scope.Household, Merchant: "Otto",
		Day: day("2026-02-02"), Status: "paid", SharedPayment: true,
		Lines: []SourceLine{{LineID: line2, Description: "Uhr", AmountEUR: decp("500"), Category: "none"}}}
	f.src.purchases[a.UserID] = append(f.src.purchases[a.UserID], own)
	if created, _, err := f.svc.Import(ctx, a, []ImportChoice{{Key: "tax_line:" + line2.String(), Visibility: scope.Private}}); err != nil || created != 1 {
		t.Fatalf("own import %d %v", created, err)
	}
	if l, _ := f.svc.List(ctx, b, false); len(l.Items) != 1 {
		t.Fatalf("B sees A's private choice: %+v", l.Items)
	}
}

// TestHausratWithoutContentsLaw: a household whose country has no contents-insurance law keeps its
// inventory and its policy data, and gets no finding, no suggestion and no to-do (ADR 0004 §5).
func TestHausratWithoutContentsLaw(t *testing.T) {
	for name, law := range map[string]regimes.Resolver[contents.Check]{"nil": nil, "none": regimes.None[contents.Check]()} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, func(d *Deps) { d.Contents = law })
			ctx := context.Background()
			a := f.hh.A
			if _, err := f.svc.Create(ctx, a, ItemInput{Name: "Küche", PurchasePrice: decp("25000")}); err != nil {
				t.Fatal(err)
			}
			policyDoc := uuid.New()
			f.src.policies[a.UserID] = []Policy{{ID: uuid.New(), Kind: "contract", Name: "Hausrat Komfort", DocumentIDs: []uuid.UUID{policyDoc}}}
			f.src.texts[policyDoc] = "Versicherungssumme: 58.500,00 EUR\nWohnfläche 75 m²"
			v, err := f.svc.SaveHausrat(ctx, a, HausratInput{InsuredSum: decp("20000"), LivingArea: decp("60")})
			if err != nil {
				t.Fatal(err)
			}
			if !v.Settings.Configured || !v.Settings.InsuredSum.Equal(dec("20000")) || !v.Totals.Total().Equal(dec("25000")) {
				t.Fatalf("register %+v %+v", v.Settings, v.Totals)
			}
			if len(v.Assessment.Findings) != 0 || v.Assessment.Suggested != nil || len(v.Suggestions) != 0 {
				t.Errorf("legal results without a law: %+v %+v", v.Assessment, v.Suggestions)
			}
			if len(v.Policies) != 1 {
				t.Errorf("policies %+v", v.Policies)
			}
			if open := f.tasks.open(a); len(open) != 0 {
				t.Errorf("to-dos without a law: %+v", open)
			}
			if f.svc.IsContentsPolicy(ctx, a, "Hausratversicherung") {
				t.Error("a contents policy without a law")
			}
		})
	}
}

func TestTaskKey(t *testing.T) {
	s := HausratSettings{InsuredSum: decp("30000")}
	a := Assessment{Suggested: decp("52000"), Findings: []Finding{{Code: FindBelowItems}, {Code: FindBelowRule}, {Code: FindNoArea}}}
	if k := taskKey(s, a); k != "inventory.hausrat:below_items+below_rule:30000:52000" {
		t.Errorf("key %q", k)
	}
	if k := taskKey(s, Assessment{Findings: []Finding{{Code: FindOK}}}); k != "" {
		t.Errorf("no to-do: %q", k)
	}
}
