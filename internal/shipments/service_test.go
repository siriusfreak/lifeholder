package shipments

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/shipments/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestAdd(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	sh := f.add(t, f.hh.A, AddInput{TrackingNumber: "00340 4341 6109 4000 501", Label: "  Laufschuhe  ",
		Shop: "Amazon.de", OrderRef: "302-1234567-1234567"})
	if sh.Carrier != DHL || sh.TrackingNumber != "00340434161094000501" || sh.Label != "Laufschuhe" ||
		sh.Status != StatusPending || sh.Visibility != scope.Private || sh.Source != SourceManual {
		t.Fatalf("added = %+v", sh)
	}
	if sh.Order == nil || sh.Order.Shop != "amazon" || sh.Order.OrderRef != "302-1234567-1234567" {
		t.Fatalf("order = %+v", sh.Order)
	}
	if sh.NextCheckAt == nil || !sh.NextCheckAt.Equal(t0.Add(DefaultCadence()[StatusPending])) {
		t.Errorf("next check = %v", sh.NextCheckAt)
	}
	if jobs := f.jobs.trackJobs(); len(jobs) != 1 || jobs[0].ShipmentID != sh.ID || jobs[0].UserID != f.hh.A.UserID {
		t.Errorf("track jobs = %+v", jobs)
	}
	if got := kinds(f.eventsFor(t, f.hh.A, sh.ID)); !slices.Equal(got, []string{KindCreated}) {
		t.Errorf("events = %v", got)
	}

	// The same number again: the existing parcel, nothing new.
	f.jobs.reset()
	again, created, err := f.svc.Add(ctx, f.hh.A, AddInput{TrackingNumber: "00340434161094000501"})
	if err != nil || created || again.ID != sh.ID || len(f.jobs.trackJobs()) != 0 {
		t.Fatalf("re-add: %v %v %v", again.ID, created, err)
	}
	// The spouse tracks the same parcel independently.
	if _, created, err := f.svc.Add(ctx, f.hh.B, AddInput{TrackingNumber: "00340434161094000501"}); err != nil || !created {
		t.Fatalf("spouse add: %v %v", created, err)
	}

	// A mail-only carrier is never polled.
	f.jobs.reset()
	hermes := f.add(t, f.hh.A, AddInput{TrackingNumber: "H1003210812345678901"})
	if hermes.Carrier != Hermes || hermes.NextCheckAt != nil || len(f.jobs.trackJobs()) != 0 {
		t.Errorf("hermes = %+v jobs=%v", hermes, f.jobs.trackJobs())
	}
	// The user can override an ambiguous guess.
	dpd := f.add(t, f.hh.A, AddInput{TrackingNumber: "01234567890123", Carrier: DPD})
	if dpd.Carrier != DPD {
		t.Errorf("carrier = %s", dpd.Carrier)
	}

	tests := []struct {
		name string
		in   AddInput
		want error
	}{
		{"not a number", AddInput{TrackingNumber: "12"}, ErrBadNumber},
		{"no carrier fits", AddInput{TrackingNumber: "ABCDEFGHIJKLMNOPQRST"}, ErrUnknownCarrier},
		{"unknown carrier", AddInput{TrackingNumber: "1Z999AA10123456784", Carrier: "royal_mail"}, ErrInvalid},
		{"bad visibility", AddInput{TrackingNumber: "1Z999AA10123456784", Visibility: "public"}, ErrInvalid},
		{"order ref without shop", AddInput{TrackingNumber: "1Z999AA10123456784", OrderRef: "123"}, ErrInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := f.svc.Add(ctx, f.hh.A, tc.in); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestListAndGet(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	mine := f.add(t, f.hh.A, AddInput{TrackingNumber: "00340434161094000501"})
	f.clock.Advance(time.Second)
	shared := f.add(t, f.hh.A, AddInput{TrackingNumber: "1Z999AA10123456784", Visibility: scope.Household})
	f.clock.Advance(time.Second)
	spouses := f.add(t, f.hh.B, AddInput{TrackingNumber: "TBA123456789012"})

	ids := func(s scope.Scope, fl ListFilter) []uuid.UUID {
		t.Helper()
		p, err := f.svc.List(ctx, s, fl)
		if err != nil {
			t.Fatal(err)
		}
		var out []uuid.UUID
		for _, sh := range p.Items {
			out = append(out, sh.ID)
		}
		return out
	}
	tests := []struct {
		name string
		as   scope.Scope
		f    ListFilter
		want []uuid.UUID
	}{
		{"A all", f.hh.A, ListFilter{}, []uuid.UUID{shared.ID, mine.ID}},
		{"B all", f.hh.B, ListFilter{}, []uuid.UUID{spouses.ID, shared.ID}},
		{"B mine", f.hh.B, ListFilter{Scope: ListMine}, []uuid.UUID{spouses.ID}},
		{"B household", f.hh.B, ListFilter{Scope: ListHousehold}, []uuid.UUID{shared.ID}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ids(tc.as, tc.f); !slices.Equal(got, tc.want) {
				t.Fatalf("ids = %v, want %v", got, tc.want)
			}
		})
	}

	p, err := f.svc.List(ctx, f.hh.A, ListFilter{Limit: 1})
	if err != nil || len(p.Items) != 1 || p.NextCursor == "" {
		t.Fatalf("page 1: %+v %v", p, err)
	}
	p2, err := f.svc.List(ctx, f.hh.A, ListFilter{Limit: 1, Cursor: p.NextCursor})
	if err != nil || len(p2.Items) != 1 || p2.Items[0].ID != mine.ID || p2.NextCursor != "" {
		t.Fatalf("page 2: %+v %v", p2, err)
	}
	if _, err := f.svc.List(ctx, f.hh.A, ListFilter{Cursor: "%%%"}); !errors.Is(err, ErrBadCursor) {
		t.Errorf("bad cursor: %v", err)
	}
	if _, err := f.svc.List(ctx, f.hh.A, ListFilter{Scope: "everyone"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad scope: %v", err)
	}

	if _, err := f.svc.Get(ctx, f.hh.B, mine.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse reads private parcel: %v", err)
	}
	got, err := f.svc.Get(ctx, f.hh.B, shared.ID)
	if err != nil || got.Carrier != UPS {
		t.Errorf("spouse reads shared parcel: %+v %v", got, err)
	}
}

func TestUpdateDeleteRefresh(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	sh := f.add(t, f.hh.A, AddInput{TrackingNumber: "340434188193", Shop: "Zalando", OrderRef: "10203040"})
	if sh.Carrier != DHL {
		t.Fatalf("carrier = %s", sh.Carrier)
	}
	// History rows exist before sharing, so the derived-row visibility update is exercised.
	f.db.MustExec(t, f.hh.A, `INSERT INTO shipment_events (owner_id, household_id, shipment_id, occurred_at, status, source)
		VALUES ($1, $2, $3, now(), 'in_transit', 'api')`, f.hh.A.UserID, f.hh.ID, sh.ID)

	label, vis, gls := "Jacke", scope.Household, GLS
	f.jobs.reset()
	up, err := f.svc.Update(ctx, f.hh.A, sh.ID, Patch{Label: &label, Visibility: &vis, Carrier: &gls})
	if err != nil {
		t.Fatal(err)
	}
	if up.Label != "Jacke" || up.Visibility != scope.Household || up.Carrier != GLS || up.NextCheckAt != nil {
		t.Fatalf("updated = %+v", up)
	}
	// The spouse now sees the parcel, its history and its order.
	got, err := f.svc.Get(ctx, f.hh.B, sh.ID)
	if err != nil || len(got.Events) != 1 || got.Order == nil || got.Order.OrderRef != "10203040" {
		t.Fatalf("spouse view = %+v %v", got, err)
	}
	if ev := f.eventsFor(t, f.hh.B, sh.ID); len(ev) != 1 || ev[0].kind != KindUpdated || ev[0].visibility != scope.Household {
		t.Errorf("spouse events = %+v", ev)
	}

	// Only the owner changes, refreshes or deletes.
	if _, err := f.svc.Update(ctx, f.hh.B, sh.ID, Patch{Label: &label}); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse update: %v", err)
	}
	if _, err := f.svc.Refresh(ctx, f.hh.B, sh.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse refresh: %v", err)
	}
	if err := f.svc.Delete(ctx, f.hh.B, sh.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse delete: %v", err)
	}

	// Unsharing takes the history and the order back to private.
	priv, dhl := scope.Private, DHL
	if _, err := f.svc.Update(ctx, f.hh.A, sh.ID, Patch{Visibility: &priv, Carrier: &dhl}); err != nil {
		t.Fatal(err)
	}
	if jobs := f.jobs.trackJobs(); len(jobs) != 1 {
		t.Errorf("switching to an API carrier queues a check: %v", jobs)
	}
	var visibleToB int
	if err := f.db.InScope(ctx, f.hh.B, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM shipments) + (SELECT count(*) FROM shipment_events) + (SELECT count(*) FROM orders)`).Scan(&visibleToB)
	}); err != nil {
		t.Fatal(err)
	}
	if visibleToB != 0 {
		t.Errorf("spouse still sees %d rows after unsharing", visibleToB)
	}
	if _, err := f.svc.Update(ctx, f.hh.B, sh.ID, Patch{Label: &label}); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse update of private parcel: %v", err)
	}

	f.jobs.reset()
	if _, err := f.svc.Refresh(ctx, f.hh.A, sh.ID); err != nil || len(f.jobs.trackJobs()) != 1 {
		t.Errorf("refresh: %v %v", err, f.jobs.trackJobs())
	}
	if err := f.svc.Delete(ctx, f.hh.A, sh.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Get(ctx, f.hh.A, sh.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("after delete: %v", err)
	}
	if got := kinds(f.eventsFor(t, f.hh.A, sh.ID)); got[len(got)-1] != KindDeleted {
		t.Errorf("events = %v", got)
	}
}

func TestRecordFromMail(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	email := uuid.New()
	at := t0.Add(-time.Hour)
	id, err := f.svc.RecordFromMail(ctx, f.hh.A, port.MailShipment{TrackingNumber: "TBA123456789012", Status: "in_transit",
		StatusText: "Unterwegs", At: &at, EmailID: email, Shop: "amazon", OrderRef: "302-1", Items: []string{"Buch"},
		Total: "19.99", Currency: "EUR"})
	if err != nil {
		t.Fatal(err)
	}
	sh, err := f.svc.Get(ctx, f.hh.A, id)
	if err != nil {
		t.Fatal(err)
	}
	if sh.Carrier != AmazonLogistics || sh.Status != StatusInTransit || sh.Source != SourceMail || sh.Visibility != scope.Private ||
		sh.Order == nil || len(sh.Events) != 1 || sh.LastEventAt == nil || !sh.LastEventAt.Equal(at) {
		t.Fatalf("from mail = %+v", sh)
	}

	// A later mail delivers; an older one arriving afterwards does not move the status back.
	delivered := t0
	if _, err := f.svc.RecordFromMail(ctx, f.hh.A, port.MailShipment{TrackingNumber: "TBA123456789012", Status: "delivered", At: &delivered}); err != nil {
		t.Fatal(err)
	}
	old := t0.Add(-2 * time.Hour)
	if _, err := f.svc.RecordFromMail(ctx, f.hh.A, port.MailShipment{TrackingNumber: "TBA123456789012", Status: "in_transit", At: &old}); err != nil {
		t.Fatal(err)
	}
	sh, _ = f.svc.Get(ctx, f.hh.A, id)
	if sh.Status != StatusDelivered || sh.DeliveredAt == nil || len(sh.Events) != 3 {
		t.Fatalf("after mails = %+v", sh)
	}
	if got := kinds(f.eventsFor(t, f.hh.A, id)); !slices.Equal(got, []string{KindCreated, KindStatusChanged, KindStatusChanged, KindDelivered}) {
		t.Errorf("events = %v", got)
	}
	// The same mail again changes nothing.
	if _, err := f.svc.RecordFromMail(ctx, f.hh.A, port.MailShipment{TrackingNumber: "TBA123456789012", Status: "delivered", At: &delivered}); err != nil {
		t.Fatal(err)
	}
	if got := f.eventsFor(t, f.hh.A, id); len(got) != 4 {
		t.Errorf("replayed mail published again: %v", kinds(got))
	}
	if _, err := f.svc.RecordFromMail(ctx, f.hh.A, port.MailShipment{TrackingNumber: "TBA123456789012", Status: "lost"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad status: %v", err)
	}
	if _, err := f.svc.RecordFromMail(ctx, f.hh.A, port.MailShipment{TrackingNumber: "x"}); !errors.Is(err, ErrBadNumber) {
		t.Errorf("bad number: %v", err)
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	insertShipment := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO shipments (owner_id, household_id, visibility, carrier, tracking_number, source)
			VALUES ($1, $2, $3, 'dhl', $4, 'manual') RETURNING id`, s.UserID, s.HouseholdID, string(v),
			"JJD"+strings.ToUpper(strings.ReplaceAll(uuid.NewString(), "-", "")[:20])).Scan(&id)
		return id, err
	}
	read := func(table string) dbtest.ReadFunc {
		return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE id = $1", id).Scan(&n)
			return n == 1, err
		}
	}
	tests := []struct {
		table  string
		insert dbtest.InsertFunc
	}{
		{"shipments", insertShipment},
		{"orders", func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, `INSERT INTO orders (owner_id, household_id, visibility, shop, order_ref, source)
				VALUES ($1, $2, $3, 'amazon', $4, 'manual') RETURNING id`, s.UserID, s.HouseholdID, string(v), uuid.NewString()).Scan(&id)
			return id, err
		}},
		{"shipment_events", func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			sid, err := insertShipment(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `INSERT INTO shipment_events (owner_id, household_id, visibility, shipment_id, occurred_at, status, source)
				VALUES ($1, $2, $3, $4, now(), 'pending', 'api') RETURNING id`, s.UserID, s.HouseholdID, string(v), sid).Scan(&id)
			return id, err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.table, func(t *testing.T) {
			dbtest.AssertIsolation(t, d, tc.insert, read(tc.table))
		})
	}
}

func TestResolver(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	priv := f.add(t, f.hh.A, AddInput{TrackingNumber: "00340434161094000501", Label: "Schuhe"})
	shared := f.add(t, f.hh.A, AddInput{TrackingNumber: "1Z999AA10123456784", Visibility: scope.Household})
	var got []string
	if err := f.db.InScope(ctx, f.hh.B, func(tx pgx.Tx) error {
		rs, err := Resolver{}.Resolve(ctx, tx, []uuid.UUID{priv.ID, shared.ID})
		for _, r := range rs {
			got = append(got, r.Title+"|"+r.URL)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"UPS 1Z999AA10123456784|/inbox/shipments?shipment=" + shared.ID.String()}; !slices.Equal(got, want) {
		t.Fatalf("spouse resolves %v, want %v", got, want)
	}
}

// The parcels counter is a COUNT over all pages (the inbox tab showed the page length: «Посылки 100»).
func TestListTotalIsACount(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	const active, delivered, shared = DefaultLimit + 23, 9, 4
	insert := func(s scope.Scope, n, offset int, status string, vis scope.Visibility) {
		t.Helper()
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO shipments (owner_id, household_id, visibility, carrier, tracking_number, status, source)
				SELECT $1, $2, $3, 'dhl', 'JJD' || lpad((1000 + $4 + g)::text, 12, '0'), $5, 'mail' FROM generate_series(1, $6) AS g`,
				s.UserID, s.HouseholdID, string(vis), offset, status, n)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	insert(a, active, 0, "in_transit", scope.Private)
	insert(a, delivered, 1000, "delivered", scope.Private)
	insert(a, shared, 2000, "out_for_delivery", scope.Household)
	insert(b, 2, 3000, "pending", scope.Private)

	tests := []struct {
		name string
		as   scope.Scope
		f    ListFilter
		want int
	}{
		{"A active", a, ListFilter{ActiveOnly: true}, active + shared},
		{"A all", a, ListFilter{}, active + delivered + shared},
		{"A active, small page", a, ListFilter{ActiveOnly: true, Limit: 10}, active + shared},
		{"A household", a, ListFilter{Scope: ListHousehold, ActiveOnly: true}, shared},
		{"B active never counts A's private parcels", b, ListFilter{ActiveOnly: true}, shared + 2},
		{"B mine", b, ListFilter{Scope: ListMine}, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := f.svc.List(ctx, tc.as, tc.f)
			if err != nil {
				t.Fatal(err)
			}
			if p.Total != tc.want {
				t.Fatalf("total %d, want %d (page %d)", p.Total, tc.want, len(p.Items))
			}
			if tc.want > DefaultLimit && len(p.Items) >= p.Total {
				t.Fatalf("page %d is not smaller than the total %d", len(p.Items), p.Total)
			}
		})
	}
	// The cursor does not change the total.
	p, _ := f.svc.List(ctx, a, ListFilter{ActiveOnly: true, Limit: 10})
	p2, err := f.svc.List(ctx, a, ListFilter{ActiveOnly: true, Limit: 10, Cursor: p.NextCursor})
	if err != nil || p2.Total != active+shared {
		t.Fatalf("second page total %d %v", p2.Total, err)
	}
}
