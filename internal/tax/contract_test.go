package tax

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	taxv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1/taxv1connect"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxbescheid/v1/taxbescheidv1connect"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxextras/v1/taxextrasv1connect"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxinsurance/v1/taxinsurancev1connect"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxpurchases/v1/taxpurchasesv1connect"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxtrips/v1/taxtripsv1connect"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxunterhalt/v1/taxunterhaltv1connect"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxworkroom/v1/taxworkroomv1connect"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between the tax views and the nine tax services (ARCH-V2 §7.2, §7.3 Этап 7): every
// JSON operation of api/tax.yaml through its view served as JSON (views_json_test.go, the retired
// REST twin) and through its RPC on one household's data, as Anna (the owner) and as Boris (the
// spouse), with the answers compared in the REST shape (Money as its amount, enum values as their
// strings) and refusals by their code. The data: both spouses' wages (Anna's
// shared, Boris's private), purchases (Anna's private MacBook, a household monitor, Boris's private
// books), items of every visibility, insurances, a Nebenkosten statement each, care entries, the
// Unterhalt register, Anna's private Steuerbescheid, trips with costs and work claims, Anna's
// Arbeitszimmer, and the findings both evaluations write. A spouse's private row is refused to the
// other through both APIs alike. No tax operation pages (REST has no cursors), so there is no page
// 2 to compare. contract_<module>_test.go holds the module services; this file the fixture and
// lifeholder.tax.v1.TaxService.

// contractFixture is one Service with every source the tax views read, over a seeded household.
type contractFixture struct {
	t     *testing.T
	db    *dbtest.DB
	a, b  scope.Scope
	who   scope.Scope
	h     http.Handler
	svc   *Service
	wages *fakeSources
	reg   *fakeRegister
	apps  contractApps
	nk    *fakeNKSource
	docs  *fakeNoticeDocs
	jobs  *recordingInserter
}

// contractWorkdays answers every member with home-office days and a commute (the Arbeitszimmer's
// and the Entfernungspauschale's facts) and no tenancy.
type contractWorkdays struct{}

func (contractWorkdays) Workdays(_ context.Context, s scope.Scope, _ int) ([]WorkdaySummary, error) {
	w := WorkdaySummary{UserID: s.UserID, Visibility: scope.Private, CommuteKm: dec("24")}
	for m := range 12 {
		w.Months[m] = WorkMonth{Home: 10, Office: 8}
		w.HomeofficeDays += 10
		w.OfficeDays += 8
	}
	return []WorkdaySummary{w}, nil
}

func (contractWorkdays) Housing(context.Context, scope.Scope) (Housing, error) { return Housing{}, nil }

// contractApps are the application mails of each member's own mail (the Bewerbungskosten).
type contractApps map[uuid.UUID][]ApplicationSignal

func (c contractApps) ApplicationSignals(_ context.Context, s scope.Scope, _, _ time.Time) ([]ApplicationSignal, error) {
	return c[s.UserID], nil
}

func newContractFixture(t *testing.T) *contractFixture {
	t.Helper()
	d := dbtest.New(t)
	hh := seedCouple(t, d)
	if err := d.AsSystem(context.Background(), "contract names", func(tx pgx.Tx) error {
		for id, name := range map[uuid.UUID]string{hh.A.UserID: "Anna", hh.B.UserID: "Boris"} {
			if _, err := tx.Exec(context.Background(), `UPDATE users SET display_name = $2 WHERE id = $1`, id, name); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f := &contractFixture{t: t, db: d, a: hh.A, b: hh.B, wages: &fakeSources{}, jobs: &recordingInserter{},
		reg: &fakeRegister{matches: map[uuid.UUID]ReceiptMatch{}}, nk: &fakeNKSource{hints: map[uuid.UUID]string{}},
		docs: &fakeNoticeDocs{docs: map[uuid.UUID][]NoticeDocument{}}, apps: contractApps{}}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(today)
	f.svc = withModules(NewService(d, events.NewOutbox(catalog, f.jobs, clk), Sources{Wages: f.wages, Capital: f.wages,
		Workdays: contractWorkdays{}, MailPurchases: f.reg, DocPurchases: f.reg, Outflows: f.reg, ReceiptMatches: f.reg,
		Nebenkosten: f.nk, Applications: f.apps}, clk, discard)).
		WithPurchases(PurchaseOptions{Jobs: f.jobs, Extractor: &fakeClassifier{}, Classify: ClassifyConfig{Enabled: true}}).
		WithHousing(contractWorkdays{})
	f.svc.WithNebenkostenTasks(&fakeNKTasks{tasks: map[string]tasksport.NewTask{}})
	f.svc.WithUnterhaltTasks(&fakeUHTasks{})
	f.svc.WithBescheid(BescheidDeps{Documents: f.docs, Bookings: &fakeBookings{},
		Tasks: &fakeTasks{tasks: map[string]tasksport.NewTask{}, owner: map[string]uuid.UUID{}}})
	f.who = f.a
	f.h = rpctest.Mount(t, &f.who, func(mux *http.ServeMux, chain httpx.Chain) { mountViewsJSON(mux, chain, f.svc, discard) },
		func(s *rpc.Servers) {
			taxv1connect.RegisterTaxServiceHandler(s.Public, NewTaxRPC(f.svc))
			taxpurchasesv1connect.RegisterPurchaseServiceHandler(s.Public, NewPurchaseRPC(f.svc))
			taxinsurancev1connect.RegisterInsuranceServiceHandler(s.Public, NewInsuranceRPC(f.svc))
			taxextrasv1connect.RegisterNebenkostenServiceHandler(s.Public, NewNebenkostenRPC(f.svc))
			taxextrasv1connect.RegisterMedicalServiceHandler(s.Public, NewMedicalRPC(f.svc))
			taxunterhaltv1connect.RegisterUnterhaltServiceHandler(s.Public, NewUnterhaltRPC(f.svc))
			taxbescheidv1connect.RegisterNoticeServiceHandler(s.Public, NewNoticeRPC(f.svc))
			taxtripsv1connect.RegisterTripServiceHandler(s.Public, NewTripRPC(f.svc))
			taxworkroomv1connect.RegisterArbeitszimmerServiceHandler(s.Public, NewArbeitszimmerRPC(f.svc))
		})
	return f
}

// as runs the next requests as s.
func (f *contractFixture) as(s scope.Scope) { f.who = s }

// spouses are Anna and Boris by name, for loops over both.
func (f *contractFixture) spouses() []struct {
	name string
	sc   scope.Scope
} {
	return []struct {
		name string
		sc   scope.Scope
	}{{"Anna", f.a}, {"Boris", f.b}}
}

// rest sends a REST request as the current caller, requires a 2xx and returns the decoded body.
func (f *contractFixture) rest(method, target, body string) any {
	f.t.Helper()
	code, out := rpctest.Do(f.t, f.h, method, target, body)
	if code/100 != 2 {
		f.t.Fatalf("%s %s: %d %s", method, target, code, out)
	}
	if len(out) == 0 {
		return nil
	}
	return rpctest.REST(f.t, out)
}

// op is one operation through both APIs. The RPC request is the REST body with the path and query
// values added (fields), in the message's terms: enum strings become values, Money fields take the
// REST decimal; a field the message lacks fails the test.
func (f *contractFixture) op(method, target, body, procedure string, req, resp proto.Message, fields map[string]any) rpctest.Op {
	f.t.Helper()
	v := map[string]any{}
	if body != "" {
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			f.t.Fatalf("%s: body: %v", procedure, err)
		}
	}
	for k, x := range fields {
		v[k] = x
	}
	if err := protoconv.FromREST(v, req, currency); err != nil {
		f.t.Fatalf("%s: request: %v", procedure, err)
	}
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

// same requires both APIs to answer op alike; wrap is the response's field holding the REST view.
// A mutation runs through the RPC first (rpctest.Shape.RPCFirst): it makes the change, and REST
// repeating it must find nothing left to change, so a request field the RPC drops shows.
func (f *contractFixture) same(name string, op rpctest.Op, wrap string, ignore ...string) any {
	f.t.Helper()
	return rpctest.Same(f.t, f.h, name+" as "+f.name(), op, rpctest.Shape{Wrap: wrap, Ignore: ignore,
		RPCFirst: op.Method != http.MethodGet})
}

// twinsAlike requires the records of ids in rows (a list of the REST view) to hold the same values
// of keys, the request's fields: the twins one API and the other created from the same request.
func (f *contractFixture) twinsAlike(name string, rows any, keys []string, ids ...string) {
	f.t.Helper()
	var got []map[string]any
	for _, x := range list(rows) {
		if m := obj(x); slices.Contains(ids, m["id"].(string)) {
			got = append(got, m)
		}
	}
	if len(got) != len(ids) {
		f.t.Fatalf("%s: %d of the twins %v", name, len(got), ids)
	}
	for _, k := range keys {
		if got[0][k] == nil {
			f.t.Errorf("%s: the twins have no %s", name, k)
		}
		for _, g := range got[1:] {
			if !reflect.DeepEqual(got[0][k], g[k]) {
				f.t.Errorf("%s: %s %v, its twin %v", name, k, got[0][k], g[k])
			}
		}
	}
}

// gone requires none of ids among the records of rows.
func (f *contractFixture) gone(name string, rows any, ids ...string) {
	f.t.Helper()
	for _, x := range list(rows) {
		if id, _ := obj(x)["id"].(string); slices.Contains(ids, id) {
			f.t.Errorf("%s: %s is still there", name, id)
		}
	}
}

// fails requires both APIs to refuse op with code.
func (f *contractFixture) fails(name, code string, op rpctest.Op) {
	f.t.Helper()
	rpctest.Fails(f.t, f.h, name+" as "+f.name(), code, op)
}

// refused requires REST to refuse op with restCode and the RPC with rpcCode: a request that
// protovalidate refuses before the use case sees it (invalid_argument) where REST's parser answers
// bad_request.
func (f *contractFixture) refused(name, restCode, rpcCode string, op rpctest.Op) {
	f.t.Helper()
	if code, body := rpctest.Do(f.t, f.h, op.Method, op.Target, op.Body); code/100 == 2 || rpctest.Problem(f.t, body) != restCode {
		f.t.Errorf("%s as %s: REST %d %s, want %s", name, f.name(), code, body, restCode)
	}
	if code, reason := rpctest.Call(f.t, f.h, op.Procedure, op.Req, op.Resp); code == http.StatusOK || reason != rpcCode {
		f.t.Errorf("%s as %s: RPC %d %q, want %s", name, f.name(), code, reason, rpcCode)
	}
}

// twin is op with the RPC sent with another body (fields as for op): a create or a bulk change that
// would not answer alike a second time runs through REST on one record and through the RPC on its
// twin.
func (f *contractFixture) twin(op rpctest.Op, body string, fields map[string]any) rpctest.Op {
	f.t.Helper()
	req := op.Req.ProtoReflect().New().Interface()
	o := f.op(op.Method, op.Target, body, op.Procedure, req, op.Resp, fields)
	op.Req = o.Req
	return op
}

// both runs op through REST (it must succeed) and then through the RPC, whose answer must be what
// REST's read (GET target) answers right after it: for a create or a delete that answers with the
// whole register.
func (f *contractFixture) both(name string, op rpctest.Op, target, wrap string, ignore ...string) any {
	f.t.Helper()
	if code, body := rpctest.Do(f.t, f.h, op.Method, op.Target, op.Body); code/100 != 2 {
		f.t.Fatalf("%s as %s: REST %d %s", name, f.name(), code, body)
	}
	return f.rpcThenREST(name, op, target, wrap, ignore...)
}

// rpcThenREST is for an operation that cannot run twice alike (a create, a delete): the RPC runs,
// and its answer must be what REST's read (GET target) answers right after it.
func (f *contractFixture) rpcThenREST(name string, op rpctest.Op, target, wrap string, ignore ...string) any {
	f.t.Helper()
	name += " as " + f.name()
	if code, reason := rpctest.Call(f.t, f.h, op.Procedure, op.Req, op.Resp); code != http.StatusOK {
		f.t.Fatalf("%s: RPC %d %s", name, code, reason)
	}
	got := rpctest.RESTShape(f.t, op.Resp)
	if target == "" {
		return got
	}
	code, body := rpctest.Do(f.t, f.h, "GET", target, "")
	if code != http.StatusOK {
		f.t.Fatalf("%s: GET %s: %d %s", name, target, code, body)
	}
	want := any(map[string]any{wrap: rpctest.REST(f.t, body)})
	rpctest.Equal(f.t, name, rpctest.Normalize(want, ignore), rpctest.Normalize(got, ignore))
	return got
}

func (f *contractFixture) name() string {
	if f.who == f.b {
		return "Boris"
	}
	return "Anna"
}

// seed fills the household: wages, purchases, items, insurances, trips, the Unterhalt register,
// care entries, Nebenkosten statements, a notice and an Arbeitszimmer, then both evaluations.
func (f *contractFixture) seed() {
	t := f.t
	ctx := context.Background()
	a, b := f.a, f.b
	f.wages.wages = []WageSummary{employee(a.UserID, "62000", scope.Household), employee(b.UserID, "41500", scope.Private)}
	// Purchases: Anna's private MacBook, a household monitor, Boris's private books.
	seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Amazon", paid: day(2025, 3, 10),
		members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment}},
		lines: []lineSpec{{desc: "Apple MacBook Air 13 M4", amount: "1299.00", cat: LineArbeitsmittel, sub: "computer", conf: "0.9"},
			{desc: "USB-C Kabel", amount: "19.99", cat: LineArbeitsmittel, sub: "peripheral", conf: "0.6"}}})
	seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Household, merchant: "Muster Elektronik GmbH", paid: day(2025, 5, 4),
		members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment}},
		lines:   []lineSpec{{desc: "Monitor 27 Zoll", amount: "279.00", cat: LineArbeitsmittel, sub: "peripheral", conf: "0.8"}}})
	seedPurchase(t, f.db, b, purchaseSpec{vis: scope.Private, merchant: "Buchhandlung Muster", paid: day(2025, 9, 1),
		members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment}},
		lines: []lineSpec{{desc: "Fachbuch Steuerrecht", amount: "59.00", cat: LineFortbildung, sub: "books", conf: "0.9"},
			{desc: "Roman", amount: "14.00", cat: LineNone, sub: "none", conf: "0.9"}}})
	// Items by hand: Anna's private Gewerkschaft, a household Handwerker bill, Boris's private
	// Krankheitskosten and a household Spende.
	f.as(a)
	f.rest("POST", "/api/tax/years/2025/items", `{"category":"wk.gewerkschaft","description":"IG Muster Beitrag","amount":"240.00",
		"person_user_id":"`+a.UserID.String()+`","visibility":"private"}`)
	f.rest("POST", "/api/tax/years/2025/items", `{"category":"35a.handwerker","description":"Heizungswartung","amount":"380.00",
		"labour_amount":"220.00","paid_on":"2025-10-02","visibility":"household"}`)
	f.as(b)
	f.rest("POST", "/api/tax/years/2025/items", `{"category":"agb.krankheit","description":"Zahnarzt","amount":"1450.00",
		"person_user_id":"`+b.UserID.String()+`","visibility":"private"}`)
	f.rest("POST", "/api/tax/years/2025/items", `{"category":"sa.spende","description":"Muster Stiftung","amount":"150.00",
		"visibility":"household"}`)
	f.rest("PATCH", "/api/tax/years/2025/persons/"+b.UserID.String(), `{"tax_class":"IV","church":"none","state":"BE",
		"commute_km":18,"commute_mode":"pauschale","employed":true}`)
	// Insurances: Anna's private Haftpflicht, Boris's household Hausrat-free Unfall.
	f.as(a)
	f.rest("POST", "/api/tax/insurances", `{"name":"Privathaftpflicht","insurer":"Muster Versicherung AG","ins_type":"haftpflicht",
		"year":2025,"manual_eur":"64.80","visibility":"private"}`)
	f.as(b)
	f.rest("POST", "/api/tax/insurances", `{"name":"Unfallversicherung","insurer":"Muster Versicherung AG","ins_type":"unfall",
		"year":2025,"manual_eur":"120.00","splits":{"unfall_work_share":"0.5"},"visibility":"household"}`)
	// Trips: each spouse's own business trip with a cost, and Anna's interview trip.
	f.as(a)
	f.rest("POST", "/api/tax/years/2025/trips", `{"kind":"business","start_on":"2025-04-07","end_on":"2025-04-09","title":"Messe",
		"destination":"Hamburg","car_km":"580","breakfasts":2}`)
	f.rest("POST", "/api/tax/years/2025/trips", `{"kind":"interview","start_on":"2025-06-12","end_on":"2025-06-12",
		"title":"Vorstellungsgespräch","destination":"Leipzig","car_km":"380"}`)
	f.as(b)
	f.rest("POST", "/api/tax/years/2025/trips", `{"kind":"business","start_on":"2025-11-03","end_on":"2025-11-05",
		"title":"Schulung","destination":"Wien","rate_key":"Österreich"}`)
	// Anna's application mails of 2025, read by the trips refresh.
	f.apps[a.UserID] = []ApplicationSignal{
		{EmailID: uuid.New(), ReceivedOn: day(2025, 5, 2), Kind: ApplicationSent, Portal: "stepstone.de"},
		{EmailID: uuid.New(), ReceivedOn: day(2025, 5, 20), Kind: ApplicationSent, Portal: "muster-gmbh.de"},
		{EmailID: uuid.New(), ReceivedOn: day(2025, 6, 2), Kind: ApplicationInterview, Portal: "muster-gmbh.de"},
	}
	for _, s := range []scope.Scope{a, b} {
		if _, err := f.svc.RefreshTrips(ctx, s, 2025); err != nil {
			t.Fatal(err)
		}
	}
	// Unterhalt: Anna supports her mother abroad.
	f.as(a)
	f.rest("PUT", "/api/tax/years/2025/unterhalt/settings", `{"net_income":"38000","children":0}`)
	f.rest("POST", "/api/tax/years/2025/unterhalt/recipients", `{"label":"Mutter","relation":"parent","country":"PL"}`)
	// Care: Boris cares for his father.
	f.as(b)
	f.rest("POST", "/api/tax/years/2025/care", `{"cared_name":"Vater","pflegegrad":3,"helpless":false,"carers":1,"at_home":true,
		"unpaid":true,"shared":false}`)
	// Nebenkosten: a household statement from Anna, a private one from Boris.
	f.nkDoc(a, scope.Household, "2026-03-15")
	f.nkDoc(b, scope.Private, "2026-04-02")
	for _, s := range []scope.Scope{a, b} {
		if _, err := f.svc.RefreshNebenkosten(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	// Anna's private Steuerbescheid 2025.
	f.notice(a, scope.Private)
	// Anna's Arbeitszimmer.
	f.as(a)
	f.rest("PUT", "/api/tax/years/2025/arbeitszimmer", `{"periods":[{"from_month":1,"to_month":12,"room_m2":"12","flat_m2":"70",
		"label":"Wohnung"}],"exclusive_use":true,"not_passage":true,"same_work":true,"mittelpunkt":"yes","shared_pct":100,
		"costs":[{"id":"strom","kind":"other","description":"Strom","amount":"960.00","room":false}],"overrides":[]}`)
	for _, s := range []scope.Scope{a, b} {
		for _, y := range []int{2025, 2026} {
			if _, err := f.svc.Evaluate(ctx, s, y, "user"); err != nil {
				t.Fatal(err)
			}
		}
	}
	f.as(a)
}

func (f *contractFixture) nkDoc(s scope.Scope, v scope.Visibility, issued string) uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		var err error
		id, err = newDocumentRow(context.Background(), tx, s, v)
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	on, _ := time.Parse(time.DateOnly, issued)
	f.nk.mu.Lock()
	f.nk.docs = append(f.nk.docs, NKDocument{ID: id, OwnerID: s.UserID, Visibility: v, Title: "Betriebskostenabrechnung 2025",
		Issuer: "Hausverwaltung Muster GmbH", IssuedOn: &on, CreatedAt: on.Add(72 * time.Hour), Text: nkCertified})
	f.nk.mu.Unlock()
	return id
}

func (f *contractFixture) notice(s scope.Scope, v scope.Visibility) {
	f.t.Helper()
	ctx := context.Background()
	var doc uuid.UUID
	if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		doc, err = newDocumentRow(ctx, tx, s, v)
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	f.docs.docs[s.UserID] = append(f.docs.docs[s.UserID], NoticeDocument{ID: doc, Visibility: v, Title: "Bescheid 2025",
		DocType: "tax_notice", Date: ptr(day(2026, 11, 2)), Text: strings.Replace(sampleBescheid, "14.320,00", "34.320,00", 1)})
	if _, err := f.svc.RefreshNotices(ctx, s); err != nil {
		f.t.Fatal(err)
	}
}

// rpcOnlyOverview are the overview's fields only the RPC has (rpc_catalogue.go): the variants'
// keys, lines and choices, the string keys of deadlines and sources, the choices of the year and
// its persons by key. rpc_catalogue_test.go checks them.
var rpcOnlyOverview = []string{"key", "lines", "allocation", "choice", "explanation_key", "kind_key", "source_key", "choices"}

// rpcOp is one operation through both APIs.
type rpcOp = rpctest.Op

// list reads a JSON array.
func list(v any) []any {
	l, _ := v.([]any)
	return l
}

// obj reads a JSON object.
func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func TestContractTaxService(t *testing.T) {
	f := newContractFixture(t)
	f.seed()
	a, b := f.a, f.b
	years := func() rpctest.Op {
		return f.op("GET", "/api/tax/years", "", taxv1connect.TaxServiceListTaxYearsProcedure, &taxv1.ListTaxYearsRequest{},
			&taxv1.ListTaxYearsResponse{}, nil)
	}
	var annasPrivateFinding, annasItem, borisItem, householdItem string
	for _, as := range f.spouses() {
		f.as(as.sc)
		if ys := list(f.same("ListTaxYears", years(), "years", "choices")); len(ys) < 2 {
			t.Fatalf("%s: years %v", as.name, ys)
		}
		for _, y := range []string{"2025", "2026"} {
			yr := map[string]any{"year": y}
			ov := obj(f.same("GetTaxOverview "+y, f.op("GET", "/api/tax/years/"+y+"/overview", "", taxv1connect.TaxServiceGetTaxOverviewProcedure,
				&taxv1.GetTaxOverviewRequest{}, &taxv1.GetTaxOverviewResponse{}, yr), "overview", rpcOnlyOverview...))
			if y == "2025" && len(list(ov["persons"])) != 2 {
				t.Errorf("%s: overview persons %v", as.name, ov["persons"])
			}
			fs := list(f.same("ListTaxFindings "+y, f.op("GET", "/api/tax/years/"+y+"/findings", "", taxv1connect.TaxServiceListTaxFindingsProcedure,
				&taxv1.ListTaxFindingsRequest{}, &taxv1.ListTaxFindingsResponse{}, yr), "findings"))
			all := list(f.same("ListTaxFindings all "+y, f.op("GET", "/api/tax/years/"+y+"/findings?all=true", "",
				taxv1connect.TaxServiceListTaxFindingsProcedure, &taxv1.ListTaxFindingsRequest{}, &taxv1.ListTaxFindingsResponse{},
				map[string]any{"year": y, "all": true}), "findings"))
			if y == "2025" && (len(fs) == 0 || len(all) < len(fs)) {
				t.Errorf("%s %s: %d open findings, %d in all", as.name, y, len(fs), len(all))
			}
			for _, x := range fs {
				if m := obj(x); y == "2025" && as.sc == a && m["visibility"] == "private" {
					annasPrivateFinding = m["id"].(string)
				}
			}
			items := list(f.same("ListTaxItems "+y, f.op("GET", "/api/tax/years/"+y+"/items", "", taxv1connect.TaxServiceListTaxItemsProcedure,
				&taxv1.ListTaxItemsRequest{}, &taxv1.ListTaxItemsResponse{}, yr), "items"))
			for _, x := range items {
				m := obj(x)
				switch {
				case m["description"] == "IG Muster Beitrag":
					annasItem = m["id"].(string)
				case m["description"] == "Zahnarzt":
					borisItem = m["id"].(string)
				case m["description"] == "Heizungswartung":
					householdItem = m["id"].(string)
				}
			}
			sheet := obj(f.same("GetTaxSheet "+y, f.op("GET", "/api/tax/years/"+y+"/sheet", "", taxv1connect.TaxServiceGetTaxSheetProcedure,
				&taxv1.GetTaxSheetRequest{}, &taxv1.GetTaxSheetResponse{}, yr), "sheet"))
			if y == "2025" && len(list(sheet["lines"])) == 0 {
				t.Errorf("%s: an empty sheet", as.name)
			}
			f.same("ListTaxParams "+y, f.op("GET", "/api/tax/years/"+y+"/params", "", taxv1connect.TaxServiceListTaxParamsProcedure,
				&taxv1.ListTaxParamsRequest{}, &taxv1.ListTaxParamsResponse{}, yr), "params", "kind_key")
			f.same("SimulateTaxYear "+y, f.op("POST", "/api/tax/years/"+y+"/simulate", "", taxv1connect.TaxServiceSimulateTaxYearProcedure,
				&taxv1.SimulateTaxYearRequest{}, &taxv1.SimulateTaxYearResponse{}, yr), "simulation")
			f.same("GetTaxChecks "+y, f.op("GET", "/api/tax/years/"+y+"/checks", "", taxv1connect.TaxServiceGetTaxChecksProcedure,
				&taxv1.GetTaxChecksRequest{}, &taxv1.GetTaxChecksResponse{}, yr), "checks")
		}
		// The simulator with gross wages the caller types in.
		f.same("SimulateTaxYear gross", f.op("POST", "/api/tax/years/2025/simulate", `{"gross":[{"user_id":"`+a.UserID.String()+
			`","gross":"70000"},{"user_id":"`+b.UserID.String()+`","gross":"45000"}]}`, taxv1connect.TaxServiceSimulateTaxYearProcedure,
			&taxv1.SimulateTaxYearRequest{}, &taxv1.SimulateTaxYearResponse{}, map[string]any{"year": 2025}), "simulation")
	}
	if annasPrivateFinding == "" || annasItem == "" || borisItem == "" || householdItem == "" {
		t.Fatalf("seed: finding %q, items %q %q %q", annasPrivateFinding, annasItem, borisItem, householdItem)
	}
	// Boris sees Anna's household items but not her private ones; Anna none of Boris's private.
	f.as(b)
	for _, x := range list(f.rest("GET", "/api/tax/years/2025/items", "")) {
		if obj(x)["id"] == annasItem {
			t.Error("Boris lists Anna's private item")
		}
	}

	// Evaluate: the counts of a second run, alike through both APIs.
	for _, as := range f.spouses() {
		f.as(as.sc)
		f.same("EvaluateTaxYear", f.op("POST", "/api/tax/years/2025/evaluate", "", taxv1connect.TaxServiceEvaluateTaxYearProcedure,
			&taxv1.EvaluateTaxYearRequest{}, &taxv1.EvaluateTaxYearResponse{}, map[string]any{"year": 2025}), "evaluation")
	}

	// The year's settings and a person's, twice alike.
	f.as(a)
	// An optional enum set to UNSPECIFIED is not "unchanged": the RPC refuses it.
	unspecified := taxv1.YearStatus_YEAR_STATUS_UNSPECIFIED
	if code, reason := rpctest.Call(t, f.h, taxv1connect.TaxServiceUpdateTaxYearProcedure,
		&taxv1.UpdateTaxYearRequest{Year: 2025, Status: &unspecified}, &taxv1.UpdateTaxYearResponse{}); code == http.StatusOK ||
		reason != "invalid_argument" {
		t.Errorf("UpdateTaxYear with an unspecified status: %d %q", code, reason)
	}
	f.same("UpdateTaxYear", f.op("PATCH", "/api/tax/years/2025", `{"assessment":"joint","with_advisor":false}`,
		taxv1connect.TaxServiceUpdateTaxYearProcedure, &taxv1.UpdateTaxYearRequest{}, &taxv1.UpdateTaxYearResponse{},
		map[string]any{"year": 2025}), "tax_year", "choices")
	f.as(b)
	f.same("UpdateTaxYear", f.op("PATCH", "/api/tax/years/2025", `{"status":"open","with_advisor":true}`, taxv1connect.TaxServiceUpdateTaxYearProcedure,
		&taxv1.UpdateTaxYearRequest{}, &taxv1.UpdateTaxYearResponse{}, map[string]any{"year": 2025}), "tax_year", "choices")
	f.same("UpdateTaxPerson", f.op("PATCH", "/api/tax/years/2025/persons/"+a.UserID.String(), `{"tax_class":"IV","state":"BE",
		"commute_km":12,"commute_mode":"pauschale"}`, taxv1connect.TaxServiceUpdateTaxPersonProcedure, &taxv1.UpdateTaxPersonRequest{},
		&taxv1.UpdateTaxPersonResponse{}, map[string]any{"year": 2025, "user_id": a.UserID.String()}), "person", "choices")
	f.fails("UpdateTaxPerson of a stranger", "not_a_member", f.op("PATCH", "/api/tax/years/2025/persons/"+uuid.NewString(),
		`{"employed":true}`, taxv1connect.TaxServiceUpdateTaxPersonProcedure, &taxv1.UpdateTaxPersonRequest{},
		&taxv1.UpdateTaxPersonResponse{}, map[string]any{"year": 2025, "user_id": uuid.NewString()}))
	f.fails("GetTaxOverview of a year without parameters", "tax_year_unsupported", f.op("GET", "/api/tax/years/2020/overview", "",
		taxv1connect.TaxServiceGetTaxOverviewProcedure, &taxv1.GetTaxOverviewRequest{}, &taxv1.GetTaxOverviewResponse{},
		map[string]any{"year": 2020}))

	// Findings: Anna dismisses and reopens her private one; Boris cannot reach it.
	f.as(a)
	for _, st := range []string{"dismissed", "open"} {
		f.same("UpdateTaxFinding "+st, f.op("PATCH", "/api/tax/findings/"+annasPrivateFinding, `{"status":"`+st+`"}`,
			taxv1connect.TaxServiceUpdateTaxFindingProcedure, &taxv1.UpdateTaxFindingRequest{}, &taxv1.UpdateTaxFindingResponse{},
			map[string]any{"id": annasPrivateFinding}), "finding")
	}
	f.as(b)
	f.fails("UpdateTaxFinding of Anna's private", "not_found", f.op("PATCH", "/api/tax/findings/"+annasPrivateFinding,
		`{"status":"dismissed"}`, taxv1connect.TaxServiceUpdateTaxFindingProcedure, &taxv1.UpdateTaxFindingRequest{},
		&taxv1.UpdateTaxFindingResponse{}, map[string]any{"id": annasPrivateFinding}))

	// Items: a create through each API (twins but for their ids), an update twice alike, the
	// spouse refused on a private item, the owner only on visibility.
	for _, as := range f.spouses() {
		f.as(as.sc)
		f.same("CreateTaxItem", f.op("POST", "/api/tax/years/2025/items", `{"category":"wk.arbeitsmittel","description":"Schreibtischlampe",
			"amount":"49.90","person_user_id":"`+as.sc.UserID.String()+`","paid_on":"2025-02-11","visibility":"private"}`,
			taxv1connect.TaxServiceCreateTaxItemProcedure, &taxv1.CreateTaxItemRequest{}, &taxv1.CreateTaxItemResponse{},
			map[string]any{"year": 2025}), "item", "id", "created_at")
	}
	f.as(a)
	f.same("UpdateTaxItem", f.op("PATCH", "/api/tax/items/"+annasItem, `{"amount":"252.00","deductible_share":"1","status":"confirmed"}`,
		taxv1connect.TaxServiceUpdateTaxItemProcedure, &taxv1.UpdateTaxItemRequest{}, &taxv1.UpdateTaxItemResponse{},
		map[string]any{"id": annasItem}), "item")
	f.as(b)
	f.same("UpdateTaxItem household", f.op("PATCH", "/api/tax/items/"+householdItem, `{"description":"Heizungswartung 2025"}`,
		taxv1connect.TaxServiceUpdateTaxItemProcedure, &taxv1.UpdateTaxItemRequest{}, &taxv1.UpdateTaxItemResponse{},
		map[string]any{"id": householdItem}), "item")
	f.fails("UpdateTaxItem of Anna's private", "not_found", f.op("PATCH", "/api/tax/items/"+annasItem, `{"description":"x"}`,
		taxv1connect.TaxServiceUpdateTaxItemProcedure, &taxv1.UpdateTaxItemRequest{}, &taxv1.UpdateTaxItemResponse{},
		map[string]any{"id": annasItem}))
	f.fails("UpdateTaxItem visibility of Anna's household", "not_owner", f.op("PATCH", "/api/tax/items/"+householdItem,
		`{"visibility":"private"}`, taxv1connect.TaxServiceUpdateTaxItemProcedure, &taxv1.UpdateTaxItemRequest{},
		&taxv1.UpdateTaxItemResponse{}, map[string]any{"id": householdItem}))
	f.as(a)
	f.fails("UpdateTaxItem of Boris's private", "not_found", f.op("PATCH", "/api/tax/items/"+borisItem, `{"description":"x"}`,
		taxv1connect.TaxServiceUpdateTaxItemProcedure, &taxv1.UpdateTaxItemRequest{}, &taxv1.UpdateTaxItemResponse{},
		map[string]any{"id": borisItem}))
	// A value the German system does not know: refused by the system alike (the proto has no list).
	f.fails("CreateTaxItem unknown category", "bad_request", f.op("POST", "/api/tax/years/2025/items", `{"category":"wk.yacht",
		"description":"x","amount":"12"}`, taxv1connect.TaxServiceCreateTaxItemProcedure,
		&taxv1.CreateTaxItemRequest{}, &taxv1.CreateTaxItemResponse{}, map[string]any{"year": 2025}))
	f.fails("UpdateTaxPerson unknown tax class", "bad_request", f.op("PATCH", "/api/tax/years/2025/persons/"+a.UserID.String(),
		`{"tax_class":"VII"}`, taxv1connect.TaxServiceUpdateTaxPersonProcedure, &taxv1.UpdateTaxPersonRequest{},
		&taxv1.UpdateTaxPersonResponse{}, map[string]any{"year": 2025, "user_id": a.UserID.String()}))
	f.fails("UpdateTaxPerson unknown Land", "bad_request", f.op("PATCH", "/api/tax/years/2025/persons/"+a.UserID.String(),
		`{"state":"XX"}`, taxv1connect.TaxServiceUpdateTaxPersonProcedure, &taxv1.UpdateTaxPersonRequest{},
		&taxv1.UpdateTaxPersonResponse{}, map[string]any{"year": 2025, "user_id": a.UserID.String()}))
	f.fails("CreateTaxItem bad amount", "bad_request", f.op("POST", "/api/tax/years/2025/items", `{"category":"wk.other",
		"description":"x","amount":"12","deductible_share":"7"}`, taxv1connect.TaxServiceCreateTaxItemProcedure,
		&taxv1.CreateTaxItemRequest{}, &taxv1.CreateTaxItemResponse{}, map[string]any{"year": 2025}))

	// The overview and sheet after the changes, once more.
	for _, as := range f.spouses() {
		f.as(as.sc)
		f.same("GetTaxOverview after", f.op("GET", "/api/tax/years/2025/overview", "", taxv1connect.TaxServiceGetTaxOverviewProcedure,
			&taxv1.GetTaxOverviewRequest{}, &taxv1.GetTaxOverviewResponse{}, map[string]any{"year": 2025}), "overview", rpcOnlyOverview...)
		f.same("GetTaxSheet after", f.op("GET", "/api/tax/years/2025/sheet", "", taxv1connect.TaxServiceGetTaxSheetProcedure,
			&taxv1.GetTaxSheetRequest{}, &taxv1.GetTaxSheetResponse{}, map[string]any{"year": 2025}), "sheet")
	}
}
