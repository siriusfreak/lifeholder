package tax

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func utcDay(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// T2 (ADR 0006 §6, ADR 0002 §3): the opened columns take any value of their shape, namespaced pack
// values included, and refuse what is off the shape; every write path of the core refuses, in Go,
// the values the closed CHECKs refused before, and writes nothing.
func TestOpenedValueSets(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	var yearID uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, a, 2025)
		yearID = y.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	line := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Household, merchant: "Beispiel Markt", paid: utcDay(2025, 3, 3),
		lines: []lineSpec{{desc: "Monitor", amount: "199.00", cat: LineArbeitsmittel}}}).Lines[0]
	var policy uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var err error
		policy, err = newInsuranceRow(ctx, tx, a, scope.Household)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	t.Run("the database takes the shapes", func(t *testing.T) {
		f.db.MustExec(t, a, `INSERT INTO tax_items (owner_id, household_id, tax_year_id, category, description, amount,
			status, origin, origin_key, form_ref) VALUES ($1, $2, $3, 'nl:zorgkosten.specifiek', 'pack item', 10, 'suggested',
			'rule:nl:ZK01', 'k', 'nl:box1.zorg')`, a.UserID, a.HouseholdID, yearID)
		f.db.MustExec(t, a, `INSERT INTO tax_findings (owner_id, household_id, tax_year_id, rule_id, rule_version, key,
			severity, form) VALUES ($1, $2, $3, 'nl:ALLOC01', 'x', 'k', 'info', 'nl:IB'), ($1, $2, $3, 'de:R010', 'x', 'k', 'info', 'N')`,
			a.UserID, a.HouseholdID, yearID)
		f.db.MustExec(t, a, `INSERT INTO tax_persons (owner_id, household_id, tax_year_id, user_id, tax_class, church, state, attrs)
			VALUES ($1, $2, $3, $1, 'nl:x', 'nl:none', 'NH', '{"ruling": true}')`, a.UserID, a.HouseholdID, yearID)
		f.db.MustExec(t, a, `UPDATE tax_purchase_lines SET category = 'nl:zorgkosten', depreciation = 'nl:afschrijving' WHERE id = $1`, line.ID)
		f.db.MustExec(t, a, `UPDATE tax_insurances SET ins_type = 'nl:zorgverzekering' WHERE id = $1`, policy)
		// Back to German values for the subtests below.
		f.db.MustExec(t, a, `DELETE FROM tax_persons WHERE tax_year_id = $1`, yearID)
		f.db.MustExec(t, a, `UPDATE tax_purchase_lines SET category = 'wk.arbeitsmittel', depreciation = NULL WHERE id = $1`, line.ID)
		f.db.MustExec(t, a, `UPDATE tax_insurances SET ins_type = 'haftpflicht' WHERE id = $1`, policy)
	})

	t.Run("the database refuses what is off the shape", func(t *testing.T) {
		for _, c := range []struct{ name, sql string }{
			{"tax_items_category_check", `UPDATE tax_items SET category = 'WK' WHERE tax_year_id = $1`},
			{"tax_items_category_check", `UPDATE tax_items SET category = 'nl:zorgkosten' WHERE tax_year_id = $1`},
			{"tax_items_origin_check", `UPDATE tax_items SET origin = 'rule:R13' WHERE tax_year_id = $1`},
			{"tax_items_origin_check", `UPDATE tax_items SET origin = 'rule:DE:R013' WHERE tax_year_id = $1`},
			{"tax_items_form_ref_check", `UPDATE tax_items SET form_ref = ' 380' WHERE tax_year_id = $1`},
			{"tax_items_kz_check", `UPDATE tax_items SET kz = 'N.wk' WHERE tax_year_id = $1`},
			{"tax_findings_rule_id_check", `UPDATE tax_findings SET rule_id = 'R10' WHERE tax_year_id = $1`},
			{"tax_findings_rule_id_check", `UPDATE tax_findings SET rule_id = 'de:' WHERE tax_year_id = $1`},
			{"tax_findings_form_check", `UPDATE tax_findings SET form = 'N O' WHERE tax_year_id = $1`},
			{"tax_persons_attrs_check", `INSERT INTO tax_persons (owner_id, household_id, tax_year_id, user_id, attrs)
				SELECT owner_id, household_id, id, owner_id, '[]' FROM tax_years WHERE id = $1`},
			{"tax_persons_state_check", `INSERT INTO tax_persons (owner_id, household_id, tax_year_id, user_id, state)
				SELECT owner_id, household_id, id, owner_id, 'DE-BE' FROM tax_years WHERE id = $1`},
		} {
			err := f.db.InScope(ctx, a, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, c.sql, yearID); return err })
			if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.ConstraintName != c.name {
				t.Errorf("%s: err = %v, want a violation of %s", strings.Fields(c.sql)[1], err, c.name)
			}
		}
	})

	t.Run("the core refuses the values the CHECKs refused", func(t *testing.T) {
		now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
		item := newItemRow{scope: a, visibility: scope.Household, yearID: yearID, category: CatArbeitsmittel, desc: "Monitor",
			amount: decimal.NewFromInt(199), share: decimal.NewFromInt(1), status: ItemConfirmed, origin: "manual"}
		for _, c := range []struct {
			name  string
			write func(tx pgx.Tx) error
		}{
			{"item category", func(tx pgx.Tx) error {
				n := item
				n.category = "wk.bogus"
				_, _, err := insertItem(ctx, tx, n)
				return err
			}},
			{"item Kennzahl", func(tx pgx.Tx) error {
				n := item
				n.kz = "38"
				_, _, err := insertItem(ctx, tx, n)
				return err
			}},
			{"rewritten item category", func(tx pgx.Tx) error {
				return rewriteItem(ctx, tx, Item{ID: uuid.New(), Category: "vors.riester", Status: ItemConfirmed,
					Visibility: scope.Household, Amount: decimal.NewFromInt(1), DeductibleShare: decimal.NewFromInt(1)})
			}},
			{"trip item Kennzahl", func(tx pgx.Tx) error {
				return setTripItem(ctx, tx, uuid.New(), wantItem{Kz: "3800", Desc: "x", Visibility: scope.Private})
			}},
			{"finding form", func(tx pgx.Tx) error {
				_, _, err := upsertFinding(ctx, tx, a, yearID, Draft{RuleID: "R020", Key: "k", Severity: SevInfo, Form: "Anlage-N"}, now)
				return err
			}},
			{"tax class", func(tx pgx.Tx) error {
				return upsertPerson(ctx, tx, a, yearID, Person{UserID: a.UserID, TaxClass: "VII", Church: ChurchNone})
			}},
			{"state", func(tx pgx.Tx) error {
				return upsertPerson(ctx, tx, a, yearID, Person{UserID: a.UserID, State: "XX", Church: ChurchNone})
			}},
			{"church", func(tx pgx.Tx) error {
				return upsertPerson(ctx, tx, a, yearID, Person{UserID: a.UserID, Church: "jedi"})
			}},
			{"purchase line category", func(tx pgx.Tx) error {
				_, err := f.svc.purchases.SetLineClass(ctx, tx, line.ID, LineClass{Category: "vors.ruerup", Classifier: "user"})
				return err
			}},
			{"depreciation", func(tx pgx.Tx) error {
				return f.svc.purchases.SetLineVerdict(ctx, tx, line.ID, a.UserID, now, LineVerdict{Decision: DecisionAccepted,
					Depreciation: "degressive"})
			}},
			{"new policy type", func(tx pgx.Tx) error {
				in := testInsurance(scope.Household)
				in.Type = "kfz_kasko"
				_, err := f.svc.insurance.Insert(ctx, tx, a, in)
				return err
			}},
			{"policy type", func(tx pgx.Tx) error {
				in := testInsurance(scope.Household)
				in.ID, in.Type, in.Status = policy, "bogus", InsuranceDetected
				return f.svc.insurance.Update(ctx, tx, in)
			}},
		} {
			err := f.db.InScope(ctx, a, c.write)
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("%s: err = %v, want ErrInvalid", c.name, err)
			}
			if _, isPG := errors.AsType[*pgconn.PgError](err); isPG {
				t.Errorf("%s reached the database: %v", c.name, err)
			}
		}
		// Through the use cases too.
		if _, err := f.svc.CreateItem(ctx, a, 2025, NewItem{Category: "wk.bogus", PersonUserID: &a.UserID,
			Amount: decimal.NewFromInt(5), Description: "x"}); !errors.Is(err, ErrInvalid) {
			t.Errorf("CreateItem: %v", err)
		}
		vii := "VII"
		if _, err := f.svc.UpdatePerson(ctx, a, 2025, a.UserID, PersonPatch{TaxClass: &vii}); !errors.Is(err, ErrInvalid) {
			t.Errorf("UpdatePerson: %v", err)
		}
		// Nothing was written: the line, the policy and the year are as they were.
		var cat, typ string
		var persons, findings int
		if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT (SELECT category FROM tax_purchase_lines WHERE id = $1),
				(SELECT ins_type FROM tax_insurances WHERE id = $2),
				(SELECT count(*) FROM tax_persons WHERE tax_year_id = $3),
				(SELECT count(*) FROM tax_findings WHERE tax_year_id = $3 AND rule_id = 'R020')`, line.ID, policy, yearID).
				Scan(&cat, &typ, &persons, &findings)
		}); err != nil {
			t.Fatal(err)
		}
		if cat != string(LineArbeitsmittel) || typ != "haftpflicht" || persons != 0 || findings != 0 {
			t.Errorf("after the refused writes: line %s, policy %s, %d persons, %d R020 findings", cat, typ, persons, findings)
		}
	})
}

// tax_items.form_ref is dual-written with the Kennzahl and read as COALESCE(form_ref, kz): a row the
// previous release inserted (kz only) reads its kz, and when the previous release changes kz alone
// the trigger moves a mirrored form_ref along (ADR 0006 §6).
func TestFormRefMirrorsTheKennzahl(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	var yearID, item uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, a, 2025)
		if err != nil {
			return err
		}
		yearID = y.ID
		item, _, err = insertItem(ctx, tx, newItemRow{scope: a, visibility: scope.Household, yearID: y.ID, person: &a.UserID,
			category: CatVersicherung, desc: "Haftpflicht", amount: decimal.NewFromInt(80), share: decimal.NewFromInt(1),
			status: ItemSuggested, origin: "rule:R036", originKey: "insurance:x:main", kz: "502"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	stored := func(id uuid.UUID) (kz, ref *string, read string) {
		t.Helper()
		if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `SELECT kz, form_ref FROM tax_items WHERE id = $1`, id).Scan(&kz, &ref); err != nil {
				return err
			}
			it, err := getItem(ctx, tx, id, false)
			read = it.Kz
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return kz, ref, read
	}
	str := func(p *string) string {
		if p == nil {
			return "NULL"
		}
		return *p
	}
	if kz, ref, read := stored(item); str(kz) != "502" || str(ref) != "502" || read != "502" {
		t.Errorf("written: kz %s, form_ref %s, read %s", str(kz), str(ref), read)
	}
	// The previous release's updates name kz only.
	f.db.MustExec(t, a, `UPDATE tax_items SET kz = '503' WHERE id = $1`, item)
	if kz, ref, read := stored(item); str(kz) != "503" || str(ref) != "503" || read != "503" {
		t.Errorf("kz changed alone: kz %s, form_ref %s, read %s", str(kz), str(ref), read)
	}
	f.db.MustExec(t, a, `UPDATE tax_items SET kz = NULL WHERE id = $1`, item)
	if kz, ref, read := stored(item); kz != nil || ref != nil || read != "" {
		t.Errorf("kz cleared alone: kz %s, form_ref %s, read %q", str(kz), str(ref), read)
	}
	// A row the previous release inserted has no form_ref: it reads its kz.
	var old uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO tax_items (owner_id, household_id, tax_year_id, person_user_id, category, description,
			amount, status, origin, kz) VALUES ($1, $2, $3, $1, 'vors.versicherung', 'Unfall', 40, 'suggested', 'manual', '502')
			RETURNING id`, a.UserID, a.HouseholdID, yearID).Scan(&old)
	}); err != nil {
		t.Fatal(err)
	}
	if kz, ref, read := stored(old); str(kz) != "502" || ref != nil || read != "502" {
		t.Errorf("previous release's row: kz %s, form_ref %s, read %s", str(kz), str(ref), read)
	}
	// A form_ref of its own (another system's, no Kennzahl) is not touched by a kz write, and wins
	// the read.
	f.db.MustExec(t, a, `UPDATE tax_items SET form_ref = 'nl:box1.zorg', kz = NULL WHERE id = $1`, old)
	f.db.MustExec(t, a, `UPDATE tax_items SET kz = '380' WHERE id = $1`, old)
	if kz, ref, read := stored(old); str(kz) != "380" || str(ref) != "nl:box1.zorg" || read != "nl:box1.zorg" {
		t.Errorf("own form_ref: kz %s, form_ref %s, read %s", str(kz), str(ref), read)
	}
}
