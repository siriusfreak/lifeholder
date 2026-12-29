package tax

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A policy's tax items take its status (itemStatus), the one notion the sheet, R036 and R037 read:
// confirming a policy (the page, the action) or typing it confirms its items, so Kz 502 and Kz 338
// carry the amount and the findings stop calling the line unconfirmed; un-confirming or reverting
// takes them back; a detected policy stays a suggestion; a decision on an item in the Items view
// moves the policy with it (synthetic insurers and amounts).
func TestInsuranceItemsFollowPolicy(t *testing.T) {
	f := newInsFixture(t)
	a := f.hh.A
	ctx := context.Background()
	const year = 2025
	f.ensureYear(t, a, year)
	newPolicy := func(name, typ string, amount string) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			var err error
			if id, err = insStore.Insert(ctx, tx, a, Insurance{Visibility: scope.Household, Insurer: "Beispiel " + name,
				InsurerNorm: "beispiel" + strings.ToLower(name), Name: name, Type: typ, Origin: "transaction",
				TypeSource: "rule", PolicyholderUserID: &a.UserID}); err != nil {
				return err
			}
			_, err = insStore.UpsertYear(ctx, tx, a, InsuranceYear{Visibility: scope.Household, InsuranceID: id, Year: year,
				ManualEUR: ptr(dec(amount))})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	hp := newPolicy("Haftpflicht", InsHaftpflicht, "80")
	zusatz := newPolicy("Zusatzbeitrag", InsUnknown, "120")
	other := newPolicy("Tierhalter", InsTierhalterHP, "50") // stays detected

	itemOf := func(id uuid.UUID) Item {
		t.Helper()
		for _, it := range f.items(t, a, year) {
			if it.InsuranceID != nil && *it.InsuranceID == id {
				return it
			}
		}
		t.Fatalf("no item of %s", id)
		return Item{}
	}
	sheetValue := func(field string) string {
		t.Helper()
		sh, _, err := f.svc.Sheet(ctx, a, year)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range sh.Lines {
			if l.Form == FormVorsorge && l.Field == field {
				return l.Value
			}
		}
		return ""
	}
	r036 := func(id uuid.UUID) Finding {
		t.Helper()
		fs, _, err := f.svc.Findings(ctx, a, year, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range fs {
			if x.RuleID == "R036" && x.Key == id.String() {
				return x
			}
		}
		t.Fatalf("no R036 for %s: %+v", id, fs)
		return Finding{}
	}
	r037Pending := func() string {
		t.Helper()
		fs, _, err := f.svc.Findings(ctx, a, year, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range fs {
			if x.RuleID == "R037" {
				return x.Params["pending_eur"]
			}
		}
		t.Fatal("no R037")
		return ""
	}

	// Detected: suggestions, not on the sheet, R036 says so.
	if it := itemOf(hp); it.Status != ItemSuggested || it.Kz != "502" {
		t.Fatalf("detected item %+v", it)
	}
	if v := sheetValue("weitere_vers"); v != "" && v != "0.00" {
		t.Fatalf("Kz 502 of a detected policy: %q", v)
	}
	if v := r036(hp).Variant; !strings.HasSuffix(v, "suggested") {
		t.Fatalf("R036 of a detected policy: %q", v)
	}

	// Confirmed on the page: the item is confirmed in the same call, Kz 502 has the 80 €, R036 no
	// longer says «not confirmed», R037's pending sum is the other policy alone.
	if _, err := f.svc.UpdateInsurance(ctx, a, hp, year, InsurancePatch{Status: ptr(InsuranceConfirmed)}); err != nil {
		t.Fatal(err)
	}
	if it := itemOf(hp); it.Status != ItemConfirmed {
		t.Fatalf("confirmed policy's item %+v", it)
	}
	if v := sheetValue("weitere_vers"); v != "80.00" {
		t.Fatalf("Kz 502 %q, want 80.00 (the detected Tierhalter policy stays out)", v)
	}
	if v := r036(hp).Variant; strings.HasSuffix(v, "suggested") {
		t.Fatalf("R036 of a confirmed policy: %q", v)
	}
	if p := r037Pending(); p != "50.00" {
		t.Fatalf("R037 pending %q, want the detected policy's 50.00", p)
	}
	if it := itemOf(other); it.Status != ItemSuggested {
		t.Fatalf("detected policy's item %+v", it)
	}

	// Typed by the person (the action): the policy is reviewed, its Zusatz-KV item (Kz 338) counts.
	act := InsuranceSetAction{store: insStore}
	typ := InsKVZusatz
	params, _ := json.Marshal(InsuranceSetParams{ID: zusatz, Type: &typ})
	var result json.RawMessage
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var err error
		result, err = act.Execute(ctx, actions.Run{ProposalID: uuid.New(), Scope: a, Params: params, Tx: tx})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if it := itemOf(zusatz); it.Status != ItemConfirmed || it.Kz != "338" {
		t.Fatalf("typed policy's item %+v", it)
	}
	if v := sheetValue("kv_zusatz"); v != "120.00" {
		t.Fatalf("Kz 338 %q, want 120.00", v)
	}
	// Reverting the action takes the type and the confirmation back, the item with them (the
	// R036 item of an unknown type is pruned: no part left).
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		if err := act.Revert(ctx, actions.Run{Scope: a, Tx: tx}, result); err != nil {
			return err
		}
		var st string
		if err := tx.QueryRow(ctx, `SELECT status FROM tax_items WHERE insurance_id = $1`, zusatz).Scan(&st); err != nil {
			return err
		}
		if st != string(ItemSuggested) {
			t.Errorf("item after the revert: %s", st)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if v := sheetValue("kv_zusatz"); v != "" && v != "0.00" {
		t.Fatalf("Kz 338 after the revert %q", v)
	}

	// Un-confirmed on the page: the item is a suggestion again, Kz 502 empty.
	if _, err := f.svc.UpdateInsurance(ctx, a, hp, year, InsurancePatch{Status: ptr(InsuranceDetected)}); err != nil {
		t.Fatal(err)
	}
	if it := itemOf(hp); it.Status != ItemSuggested {
		t.Fatalf("un-confirmed policy's item %+v", it)
	}
	if v := sheetValue("weitere_vers"); v != "" && v != "0.00" {
		t.Fatalf("Kz 502 after un-confirming %q", v)
	}

	// The Items view: confirming the part confirms the policy, taking it back un-confirms it.
	it := itemOf(other)
	if _, err := f.svc.UpdateItem(ctx, a, it.ID, ItemPatch{Status: ptr(ItemConfirmed)}); err != nil {
		t.Fatal(err)
	}
	if v := f.views(t, a, year); !policyStatus(v, other, InsuranceConfirmed) {
		t.Fatalf("policy after confirming its item %+v", v)
	}
	if v := sheetValue("weitere_vers"); v != "50.00" {
		t.Fatalf("Kz 502 %q, want 50.00", v)
	}
	if _, err := f.svc.UpdateItem(ctx, a, it.ID, ItemPatch{Status: ptr(ItemSuggested)}); err != nil {
		t.Fatal(err)
	}
	if v := f.views(t, a, year); !policyStatus(v, other, InsuranceDetected) {
		t.Fatalf("policy after taking its item back %+v", v)
	}
	// A rejected part stays rejected when its policy is confirmed.
	if _, err := f.svc.UpdateItem(ctx, a, it.ID, ItemPatch{Status: ptr(ItemRejected)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UpdateInsurance(ctx, a, other, year, InsurancePatch{Status: ptr(InsuranceConfirmed)}); err != nil {
		t.Fatal(err)
	}
	if it := itemOf(other); it.Status != ItemRejected {
		t.Fatalf("rejected part %+v", it)
	}
	// Restoring the rejected part (rejected -> suggested) puts it back under the confirmed policy:
	// the policy stays confirmed, the part takes its status, Kz 502 has it again.
	if _, err := f.svc.UpdateItem(ctx, a, it.ID, ItemPatch{Status: ptr(ItemSuggested)}); err != nil {
		t.Fatal(err)
	}
	if v := f.views(t, a, year); !policyStatus(v, other, InsuranceConfirmed) {
		t.Fatalf("policy after restoring its rejected part %+v", v)
	}
	if it := itemOf(other); it.Status != ItemConfirmed {
		t.Fatalf("restored part %+v", it)
	}
	if v := f.views(t, a, year); !policyStatus(v, hp, InsuranceDetected) {
		t.Fatalf("other policy moved %+v", v)
	}
	// An ended policy keeps its status when a rejected part is restored.
	if _, err := f.svc.UpdateInsurance(ctx, a, other, year, InsurancePatch{Status: ptr(InsuranceEnded)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UpdateItem(ctx, a, it.ID, ItemPatch{Status: ptr(ItemRejected)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UpdateItem(ctx, a, it.ID, ItemPatch{Status: ptr(ItemSuggested)}); err != nil {
		t.Fatal(err)
	}
	if v := f.views(t, a, year); !policyStatus(v, other, InsuranceEnded) {
		t.Fatalf("ended policy after restoring its rejected part %+v", v)
	}
	if it := itemOf(other); it.Status != ItemConfirmed {
		t.Fatalf("restored part of an ended policy %+v", it)
	}
}

// A policy confirmed before its items followed it (rows an older version left): the refresh repairs its
// suggested items; the legacy repair is idempotent.
func TestInsuranceItemsRepair(t *testing.T) {
	f := newInsFixture(t)
	a := f.hh.A
	ctx := context.Background()
	const year = 2025
	f.ensureYear(t, a, year)
	var id uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var err error
		if id, err = insStore.Insert(ctx, tx, a, Insurance{Visibility: scope.Private, Insurer: "Beispiel", InsurerNorm: "beispiel",
			Name: "Haftpflicht", Type: InsHaftpflicht, Origin: "mail", TypeSource: "user", Status: InsuranceDetected,
			PolicyholderUserID: &a.UserID}); err != nil {
			return err
		}
		_, err = insStore.UpsertYear(ctx, tx, a, InsuranceYear{Visibility: scope.Private, InsuranceID: id, Year: year,
			ManualEUR: ptr(dec("70"))})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	its := f.items(t, a, year) // the suggestion of the detected policy
	if len(its) != 1 || its[0].Status != ItemSuggested {
		t.Fatalf("items %+v", its)
	}
	// Confirmed by a write that left the item alone (as before the fix).
	f.db.MustExec(t, a, `UPDATE tax_insurances SET status = 'confirmed' WHERE id = $1`, id)
	for range 2 {
		f.refreshIns(t, a, year)
		var st string
		if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT status FROM tax_items WHERE insurance_id = $1`, id).Scan(&st)
		}); err != nil {
			t.Fatal(err)
		}
		if st != string(ItemConfirmed) {
			t.Fatalf("after the refresh the item is %s", st)
		}
	}
}

func policyStatus(vs []InsuranceView, id uuid.UUID, st InsuranceStatus) bool {
	for _, v := range vs {
		if v.ID == id {
			return v.Status == st
		}
	}
	return false
}

// A confirmed household policy made private takes its parts with it: its items are confirmed by
// the policy (itemStatus), not by a decision of their own, so the spouse no longer sees them, in
// the Items view or on her sheet (synthetic insurer and amount).
func TestInsurancePrivateTakesConfirmedItems(t *testing.T) {
	f := newInsFixture(t)
	a, b := f.hh.A, f.hh.B
	ctx := context.Background()
	const year = 2025
	f.ensureYear(t, a, year)
	f.ensureYear(t, b, year)
	var id uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var err error
		if id, err = insStore.Insert(ctx, tx, a, Insurance{Visibility: scope.Household, Insurer: "Beispiel Kasse",
			InsurerNorm: "beispielkasse", Name: "Zusatzbeitrag", Type: InsKVZusatz, Origin: "transaction",
			TypeSource: "rule", PolicyholderUserID: &a.UserID, Status: InsuranceDetected}); err != nil {
			return err
		}
		_, err = insStore.UpsertYear(ctx, tx, a, InsuranceYear{Visibility: scope.Household, InsuranceID: id, Year: year,
			ManualEUR: ptr(dec("120"))})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UpdateInsurance(ctx, a, id, year, InsurancePatch{Status: ptr(InsuranceConfirmed)}); err != nil {
		t.Fatal(err)
	}
	partsOf := func(s scope.Scope) []Item {
		t.Helper()
		var out []Item
		for _, it := range f.items(t, s, year) {
			if it.InsuranceID != nil && *it.InsuranceID == id {
				out = append(out, it)
			}
		}
		return out
	}
	if ps := partsOf(a); len(ps) == 0 || ps[0].Status != ItemConfirmed || ps[0].Visibility != scope.Household {
		t.Fatalf("confirmed household policy's parts %+v", ps)
	}
	if ps := partsOf(b); len(ps) == 0 {
		t.Fatal("the spouse does not see the household policy's part")
	}
	if _, err := f.svc.UpdateInsurance(ctx, a, id, year, InsurancePatch{Visibility: ptr(scope.Private)}); err != nil {
		t.Fatal(err)
	}
	if ps := partsOf(b); len(ps) != 0 {
		t.Fatalf("the spouse still sees the private policy's parts %+v", ps)
	}
	sh, _, err := f.svc.Sheet(ctx, b, year)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range sh.Lines {
		if l.Form == FormVorsorge && l.Field == "kv_zusatz" && l.Value != "" && l.Value != "0.00" {
			t.Fatalf("spouse's Kz 338 %q", l.Value)
		}
	}
	for _, it := range partsOf(a) {
		if it.Status != ItemConfirmed || it.Visibility != scope.Private {
			t.Fatalf("owner's part after going private %+v", it)
		}
	}
}
