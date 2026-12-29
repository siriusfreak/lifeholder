package regimes_test

import (
	"context"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/migrations"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

// The shape migrations of K9 (ADR 0002 §3, ADR 0004 §5): every legacy German value still passes,
// a namespaced value of another country's law passes, a value of the wrong shape is refused, and
// each Down restores the closed list (refused while another law's value is stored).
var shapeFiles = []string{
	"20270204130000_rent_regime_shapes.sql",
	"20270204130100_permits_kind_shape.sql",
	"20270204130200_utilities_supply_shapes.sql",
}

func section(t *testing.T, file, marker string) string {
	t.Helper()
	b, err := fs.ReadFile(migrations.FS, file)
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(b), marker)
	if !ok {
		t.Fatalf("%s has no %q", file, marker)
	}
	up, _, _ := strings.Cut(after, "-- +goose Down")
	return up
}

func TestShapeMigrations(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	super, err := url.Parse(os.Getenv(dbtest.EnvURL))
	if err != nil {
		t.Fatal(err)
	}
	super.Path = "/" + d.Name
	conn, err := pgx.Connect(ctx, super.String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	exec := func(q string, args ...any) error {
		_, err := conn.Exec(ctx, q, args...)
		return err
	}
	lease, meter, contract := uuid.New(), uuid.New(), uuid.New()
	owner, hid := h.A.UserID, h.A.HouseholdID
	must := func(q string, args ...any) {
		t.Helper()
		if err := exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// The values the previous release writes.
	must(`INSERT INTO rent_leases (id, owner_id, household_id, rent_kind) VALUES ($1, $2, $3, 'staffel')`, lease, owner, hid)
	must(`INSERT INTO rent_steps (owner_id, household_id, lease_id, effective_from, net_rent, kind) VALUES ($1, $2, $3, '2025-01-01', 800, '557a')`, owner, hid, lease)
	must(`INSERT INTO rent_requests (owner_id, household_id, lease_id, received_on, requested_rent, kind) VALUES ($1, $2, $3, '2025-01-01', 900, '557b')`,
		owner, hid, lease)
	must(`INSERT INTO permit_documents (owner_id, household_id, kind, source, status) VALUES ($1, $2, 'fiktion', 'manual', 'proposed')`, owner, hid)
	must(`INSERT INTO utility_meters (id, owner_id, household_id, kind, malo_id) VALUES ($1, $2, $3, 'electricity', '51234567890')`, meter, owner, hid)
	must(`INSERT INTO utility_contracts (id, owner_id, household_id, kind, provider, meter_id, supply_type)
		VALUES ($1, $2, $3, 'electricity', 'Stadtwerke', $4, 'basic_supply')`, contract, owner, hid, meter)
	var attrs string
	if err := conn.QueryRow(ctx, `SELECT attrs::text FROM rent_leases WHERE id = $1`, lease).Scan(&attrs); err != nil || attrs != "{}" {
		t.Fatalf("attrs %q %v", attrs, err)
	}
	// Another law's values pass; the wrong shape does not.
	for _, q := range []string{
		`UPDATE rent_leases SET rent_kind = 'nl:punten', attrs = '{"region": "NL"}' WHERE id = $1`,
		`UPDATE rent_steps SET kind = 'nl:huurverhoging' WHERE lease_id = $1`,
		`UPDATE rent_requests SET kind = 'nl:voorstel' WHERE lease_id = $1`,
	} {
		must(q, lease)
	}
	must(`UPDATE permit_documents SET kind = 'nl:verblijfsdocument' WHERE owner_id = $1`, owner)
	must(`UPDATE utility_contracts SET supply_type = 'nl:leveringsplicht' WHERE id = $1`, contract)
	must(`UPDATE utility_meters SET malo_id = '871687120000000012' WHERE id = $1`, meter)
	for _, q := range []string{
		`UPDATE rent_leases SET rent_kind = 'Staffel' WHERE id = $1`,
		`UPDATE rent_leases SET attrs = '[]' WHERE id = $1`,
		`UPDATE rent_steps SET kind = 'de:' WHERE lease_id = $1`,
		`UPDATE rent_requests SET kind = '558 BGB' WHERE lease_id = $1`,
	} {
		if err := exec(q, lease); err == nil {
			t.Errorf("accepted: %s", q)
		}
	}
	if err := exec(`UPDATE utility_meters SET malo_id = 'DE 1234' WHERE id = $1`, meter); err == nil {
		t.Error("a meter-point id with a space")
	}
	// Down refuses while another law's values are stored, then restores the closed lists.
	for _, f := range shapeFiles {
		if err := exec(section(t, f, "-- +goose Down")); err == nil {
			t.Errorf("%s: Down with another law's value stored", f)
		}
	}
	must(`UPDATE rent_leases SET rent_kind = 'staffel' WHERE id = $1`, lease)
	must(`UPDATE rent_steps SET kind = '557a' WHERE lease_id = $1`, lease)
	must(`UPDATE rent_requests SET kind = '557b' WHERE lease_id = $1`, lease)
	must(`UPDATE permit_documents SET kind = 'fiktion' WHERE owner_id = $1`, owner)
	must(`UPDATE utility_contracts SET supply_type = 'basic_supply' WHERE id = $1`, contract)
	must(`UPDATE utility_meters SET malo_id = '51234567890' WHERE id = $1`, meter)
	for i := len(shapeFiles) - 1; i >= 0; i-- {
		must(section(t, shapeFiles[i], "-- +goose Down"))
	}
	if err := exec(`UPDATE permit_documents SET kind = 'nl:verblijfsdocument' WHERE owner_id = $1`, owner); err == nil {
		t.Error("the closed list is not back")
	}
	for _, f := range shapeFiles {
		must(section(t, f, "-- +goose Up"))
	}
}
