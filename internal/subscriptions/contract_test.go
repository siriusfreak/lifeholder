package subscriptions

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	subsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/subscriptions/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/subscriptions/v1/subscriptionsv1connect"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// vocabKeys are the RPC's vocabulary keys next to the category and tax kind enums (ADR 0002 §4),
// which the REST twin does not have; vocab_test.go checks them.
var vocabKeys = []string{"category_key", "tax_kind_key", "kind_key"}

// The contract between /api/subscriptions and lifeholder.subscriptions.v1 (ARCH-V2 §7.2): every
// operation through both APIs on the household of the service tests (Netflix private to Anna, the
// shared Vodafone contract with a private suggestion and terms, the shared Spotify pool with a
// participant, mail signals, a promo, Boris's own subscription), as the owner and as the spouse,
// the answers compared in the REST shape (Money as its amount) and refusals by their code.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

// afterward sends a write that cannot run twice alike through REST and then, on another record,
// through the RPC; both must succeed. With read, the RPC's answer (its field rpcKey, "" for all of
// it) must be what REST reads right after it (the read's field restKey, "" for all of it).
func afterward(t *testing.T, h http.Handler, name string, rest, rpcOp rpctest.Op, read func() string, restKey, rpcKey string,
	ignore ...string) {
	t.Helper()
	if code, body := rpctest.Do(t, h, rest.Method, rest.Target, rest.Body); code/100 != 2 {
		t.Errorf("%s: REST %d %s", name, code, body)
		return
	}
	if rc, reason := rpctest.Call(t, h, rpcOp.Procedure, rpcOp.Req, rpcOp.Resp); rc != http.StatusOK {
		t.Errorf("%s: RPC %d %q", name, rc, reason)
		return
	}
	if read == nil {
		return
	}
	target := read()
	code, body := rpctest.Do(t, h, "GET", target, "")
	if code != http.StatusOK {
		t.Fatalf("%s: read %s: %d %s", name, target, code, body)
	}
	want, got := rpctest.REST(t, body), rpctest.RESTShape(t, rpcOp.Resp)
	if restKey != "" {
		want = want.(map[string]any)[restKey]
	}
	if rpcKey != "" {
		got = got.(map[string]any)[rpcKey]
	}
	ignore = append(slices.Clone(ignore), vocabKeys...)
	rpctest.Equal(t, name, rpctest.Normalize(want, ignore), rpctest.Normalize(got, ignore))
}

// at is a read target known before the write.
func at(target string) func() string { return func() string { return target } }

func TestContractSubscriptions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	seed(t, f, 11)
	sigMail := uuid.New()
	f.mail.sigs[A.UserID] = []mailport.SubscriptionSignal{
		{EmailID: sigMail, Kind: mailport.SignalConfirmation, Sender: "Babbel", Subject: "Willkommen bei Babbel Plus", ReceivedAt: t0},
		{EmailID: uuid.New(), Kind: mailport.SignalTrialEnd, Sender: "Disney+", Subject: "Dein Probemonat endet", ReceivedAt: t0,
			EffectiveOn: ptr(d("2026-11-27"))},
		{EmailID: uuid.New(), Kind: mailport.SignalPriceChange, Sender: "Netflix", SenderDomain: "netflix.com", Subject: "Preisanpassung",
			ReceivedAt: t0.AddDate(0, 0, -3), Amount: ptr(dec("16.99")), EffectiveOn: ptr(d("2026-12-01"))},
		{EmailID: uuid.New(), Kind: mailport.SignalPriceChange, Sender: "Vodafone", Subject: "Preisanpassung Kabel",
			ReceivedAt: t0.AddDate(0, 0, -2), Amount: ptr(dec("44.99")), EffectiveOn: ptr(d("2027-01-01"))},
	}
	spotify, acc := spotifyPool(t, f, true)
	f.refresh(t, A)
	subs := f.list(t, A)
	netflix, vodafone := subs["Netflix"], subs["Vodafone GmbH"]
	// Boris's own private subscription: Anna never sees it.
	boris, err := f.svc.Create(ctx, B, NewSubscription{Name: "Muster Fitness", Amount: dec("29.90"), Cadence: Monthly, Category: "fitness"})
	if err != nil {
		t.Fatal(err)
	}
	// The shared Vodafone contract: Anna's private contract document, its terms suggestion, active.
	doc := addContractDoc(t, f.db, A, scope.Private, "contract", "Vodafone Deutschland GmbH",
		"Mindestvertragslaufzeit 24 Monate ab 01.02.2025. Vertragsnummer 4711.")
	f.refresh(t, A)
	f.ex.json = `{"contract_start":"2025-02-01","contract_end":null,"min_term_months":24,"notice_value":1,"notice_unit":"months",
		"notice_month_end":false,"renewal_months":null,"cancellable_anytime":false,"contract_number":"4711","customer_number":null,
		"provider_name":"Vodafone Deutschland GmbH","provider_address":"Vodafone GmbH\nPostfach 1\n40875 Ratingen",
		"quote":"Mindestvertragslaufzeit 24 Monate"}`
	if made, err := f.svc.SuggestTerms(ctx, A, vodafone.ID, doc); err != nil || !made {
		t.Fatalf("suggest %v %v", made, err)
	}
	// More private contracts, each with a suggestion: one to accept and two to dismiss, one for each
	// API.
	suggest := func(sub Subscription, issuer string) (uuid.UUID, string) {
		t.Helper()
		doc := addContractDoc(t, f.db, A, scope.Private, "contract", issuer, "Vertrag, monatlich kündbar.")
		if err := f.svc.LinkDocument(ctx, A, sub.ID, doc, RoleContract); err != nil {
			t.Fatal(err)
		}
		if made, err := f.svc.SuggestTerms(ctx, A, sub.ID, doc); err != nil || !made {
			t.Fatalf("suggest %s %v %v", issuer, made, err)
		}
		dt, err := f.svc.Get(ctx, A, sub.ID)
		if err != nil || len(dt.Suggestions) == 0 {
			t.Fatalf("suggestions of %s: %v", issuer, err)
		}
		return doc, dt.Suggestions[0].ID.String()
	}
	doc2, suggestion2 := suggest(spotify, "Spotify AB")
	_, dismissREST := suggest(netflix, "Netflix International B.V.")
	_, dismissRPC := suggest(subs["Apple Services"], "Apple Distribution International")
	active := StatusActive
	if _, err := f.svc.Update(ctx, A, vodafone.ID, Patch{Status: &active}); err != nil {
		t.Fatal(err)
	}
	// The Spotify pool: Anna and one participant who paid by bank once.
	if _, err := f.svc.SetPoolMembers(ctx, A, spotify.ID, []PoolMemberInput{{Name: "Boris", IBANs: []string{annaIBAN},
		ShareKind: ShareEqual}}); err != nil {
		t.Fatal(err)
	}
	f.credit(A.UserID, acc, true, "Boris Muster", annaIBAN, "Spotify", "9.00", "2026-11-06")
	if _, err := f.svc.MatchPools(ctx, A); err != nil {
		t.Fatal(err)
	}
	promo, err := f.svc.SetPromo(ctx, A, netflix.ID, PromoInput{Until: ptr(d("2027-01-31")), PromoPrice: ptr(dec("7.99")),
		RegularPrice: ptr(dec("13.99"))})
	if err != nil {
		t.Fatal(err)
	}
	promo2, err := f.svc.SetPromo(ctx, A, spotify.ID, PromoInput{BonusAmount: ptr(dec("25")), BonusExpected: ptr(d("2026-12-15"))})
	if err != nil {
		t.Fatal(err)
	}

	who := A
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	plain := rpctest.Shape{Ignore: vocabKeys}
	sub := rpctest.Shape{Wrap: "subscription", Ignore: append([]string{"updated_at"}, vocabKeys...)}
	pool := rpctest.Shape{Wrap: "pool", Ignore: vocabKeys}
	nf, vf, sp, bs := netflix.ID.String(), vodafone.ID.String(), spotify.ID.String(), boris.ID.String()
	items := func(v any) []any {
		l, _ := v.(map[string]any)["items"].([]any)
		return l
	}

	// ---- reads, as the owner and as the spouse ----
	for _, as := range []struct {
		name string
		sc   scope.Scope
	}{{"Anna", A}, {"Boris", B}} {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		list := rpctest.Same(t, h, n("ListSubscriptions"), op("GET", "/api/subscriptions", "",
			subscriptionsv1connect.SubscriptionServiceListSubscriptionsProcedure, &subsv1.ListSubscriptionsRequest{},
			&subsv1.ListSubscriptionsResponse{}), plain)
		if len(items(list)) < 4 {
			t.Errorf("%s: %d subscriptions", n("ListSubscriptions"), len(items(list)))
		}
		rpctest.Same(t, h, n("ListSubscriptions filtered"), op("GET", "/api/subscriptions?scope=household&status=suggested&lang=en", "",
			subscriptionsv1connect.SubscriptionServiceListSubscriptionsProcedure, &subsv1.ListSubscriptionsRequest{
				Scope: commonv1.ListScope_LIST_SCOPE_HOUSEHOLD, Status: subsv1.SubscriptionStatus_SUBSCRIPTION_STATUS_SUGGESTED.Enum(),
				Lang: proto.String("en")}, &subsv1.ListSubscriptionsResponse{}), plain)
		rpctest.Same(t, h, n("ListSubscriptions by account"), op("GET", "/api/subscriptions?account_id="+acc.String()+"&category=streaming", "",
			subscriptionsv1connect.SubscriptionServiceListSubscriptionsProcedure, &subsv1.ListSubscriptionsRequest{
				AccountId: proto.String(acc.String()), Category: subsv1.Category_CATEGORY_STREAMING.Enum()},
			&subsv1.ListSubscriptionsResponse{}), plain)
		sum := rpctest.Same(t, h, n("GetSubscriptionSummary"), op("GET", "/api/subscriptions/summary?scope=all&lang=ru", "",
			subscriptionsv1connect.SubscriptionServiceGetSubscriptionSummaryProcedure, &subsv1.GetSubscriptionSummaryRequest{
				Scope: commonv1.ListScope_LIST_SCOPE_ALL, Lang: proto.String("ru")}, &subsv1.GetSubscriptionSummaryResponse{}), plain)
		if l, _ := sum.(map[string]any)["upcoming"].([]any); len(l) == 0 {
			t.Errorf("%s: no upcoming charges", n("GetSubscriptionSummary"))
		}
		rpctest.Same(t, h, n("GetSubscriptionSummary mine"), op("GET", "/api/subscriptions/summary?scope=mine", "",
			subscriptionsv1connect.SubscriptionServiceGetSubscriptionSummaryProcedure, &subsv1.GetSubscriptionSummaryRequest{
				Scope: commonv1.ListScope_LIST_SCOPE_MINE}, &subsv1.GetSubscriptionSummaryResponse{}), plain)
		rpctest.Same(t, h, n("ListSubscriptionSignals"), op("GET", "/api/subscriptions/signals", "",
			subscriptionsv1connect.SubscriptionServiceListSubscriptionSignalsProcedure, &subsv1.ListSubscriptionSignalsRequest{},
			&subsv1.ListSubscriptionSignalsResponse{}), plain)
		for _, id := range []string{vf, sp, nf} {
			rpctest.Either(t, h, n("GetSubscription "+id), op("GET", "/api/subscriptions/"+id+"?lang=en", "",
				subscriptionsv1connect.SubscriptionServiceGetSubscriptionProcedure, &subsv1.GetSubscriptionRequest{Id: id, Lang: proto.String("en")},
				&subsv1.GetSubscriptionResponse{}), plain)
		}
		rpctest.Same(t, h, n("ListContracts"), op("GET", "/api/subscriptions/contracts", "",
			subscriptionsv1connect.ContractServiceListContractsProcedure, &subsv1.ListContractsRequest{}, &subsv1.ListContractsResponse{}), plain)
		rpctest.Same(t, h, n("ListContracts telecom"), op("GET", "/api/subscriptions/contracts?scope=household&category=telecom&lang=en", "",
			subscriptionsv1connect.ContractServiceListContractsProcedure, &subsv1.ListContractsRequest{Scope: commonv1.ListScope_LIST_SCOPE_HOUSEHOLD,
				Category: subsv1.Category_CATEGORY_TELECOM.Enum(), Lang: proto.String("en")}, &subsv1.ListContractsResponse{}), plain)
		rpctest.Same(t, h, n("ListSubscriptionPromos"), op("GET", "/api/subscriptions/"+vf+"/promos", "",
			subscriptionsv1connect.SubscriptionServiceListSubscriptionPromosProcedure, &subsv1.ListSubscriptionPromosRequest{Id: vf},
			&subsv1.ListSubscriptionPromosResponse{}), plain)
		rpctest.Same(t, h, n("ListPoolDebts"), op("GET", "/api/subscriptions/pools?lang=en", "",
			subscriptionsv1connect.PoolServiceListPoolDebtsProcedure, &subsv1.ListPoolDebtsRequest{Lang: proto.String("en")},
			&subsv1.ListPoolDebtsResponse{}), plain)
		got := rpctest.Same(t, h, n("GetSubscriptionPool"), op("GET", "/api/subscriptions/"+sp+"/pool", "",
			subscriptionsv1connect.PoolServiceGetSubscriptionPoolProcedure, &subsv1.GetSubscriptionPoolRequest{Id: sp},
			&subsv1.GetSubscriptionPoolResponse{}), pool)
		if m, _ := got.(map[string]any)["members"].([]any); len(m) != 2 {
			t.Errorf("%s: members %v", n("GetSubscriptionPool"), got)
		}
		rpctest.Same(t, h, n("ListSubscriptionPoolCandidates"), op("GET", "/api/subscriptions/"+sp+"/pool/candidates?all=true", "",
			subscriptionsv1connect.PoolServiceListSubscriptionPoolCandidatesProcedure, &subsv1.ListSubscriptionPoolCandidatesRequest{Id: sp, All: true},
			&subsv1.ListSubscriptionPoolCandidatesResponse{}), plain)
	}
	who = A
	// The owner's view holds what the spouse's lacks: the private document, the suggestion, the
	// mail signals, Netflix's promo and price event.
	detail := rpctest.Same(t, h, "GetSubscription Vodafone", op("GET", "/api/subscriptions/"+vf, "",
		subscriptionsv1connect.SubscriptionServiceGetSubscriptionProcedure, &subsv1.GetSubscriptionRequest{Id: vf},
		&subsv1.GetSubscriptionResponse{}), plain).(map[string]any)
	sugs, _ := detail["terms_suggestions"].([]any)
	docs, _ := detail["documents"].([]any)
	charges, _ := detail["charges"].([]any)
	if len(sugs) != 1 || len(docs) != 1 || len(charges) < 10 {
		t.Fatalf("Vodafone detail: %d suggestions, %d documents, %d charges", len(sugs), len(docs), len(charges))
	}
	suggestion := sugs[0].(map[string]any)["id"].(string)
	nd := rpctest.Same(t, h, "GetSubscription Netflix", op("GET", "/api/subscriptions/"+nf, "",
		subscriptionsv1connect.SubscriptionServiceGetSubscriptionProcedure, &subsv1.GetSubscriptionRequest{Id: nf},
		&subsv1.GetSubscriptionResponse{}), plain).(map[string]any)
	events, _ := nd["events"].([]any)
	if len(events) == 0 {
		t.Fatalf("Netflix has no event: %v", nd)
	}
	event := events[0].(map[string]any)["id"].(string)
	vd, err := f.svc.Get(ctx, A, vodafone.ID)
	if err != nil || len(vd.Events) == 0 {
		t.Fatalf("Vodafone has no event: %v", err)
	}
	event2 := vd.Events[0].ID.String()
	signals := items(rpctest.Same(t, h, "ListSubscriptionSignals", op("GET", "/api/subscriptions/signals", "",
		subscriptionsv1connect.SubscriptionServiceListSubscriptionSignalsProcedure, &subsv1.ListSubscriptionSignalsRequest{},
		&subsv1.ListSubscriptionSignalsResponse{}), plain))
	if len(signals) != 2 {
		t.Fatalf("signals %v", signals)
	}
	rpctest.Fails(t, h, "GetSubscription Boris's", "not_found", op("GET", "/api/subscriptions/"+bs, "",
		subscriptionsv1connect.SubscriptionServiceGetSubscriptionProcedure, &subsv1.GetSubscriptionRequest{Id: bs}, &subsv1.GetSubscriptionResponse{}))

	// ---- SubscriptionService writes ----
	rpctest.Same(t, h, "UpdateSubscription", op("PATCH", "/api/subscriptions/"+vf, `{"name":"Vodafone Kabel","category":"telecom",
		"reminder_days":14,"calendar_reminder":true,"tax_kind":"werbungskosten","work_share":"0.5","notes":"Router im Flur",
		"contract_number":"4711","provider_address":"Vodafone GmbH\nPostfach 1\n40875 Ratingen","next_charge":"2026-11-28"}`,
		subscriptionsv1connect.SubscriptionServiceUpdateSubscriptionProcedure, &subsv1.UpdateSubscriptionRequest{Id: vf,
			Name: proto.String("Vodafone Kabel"), Category: subsv1.Category_CATEGORY_TELECOM.Enum(), ReminderDays: proto.Int32(14),
			CalendarReminder: proto.Bool(true), TaxKind: subsv1.TaxMark_TAX_MARK_WERBUNGSKOSTEN.Enum(), WorkShare: proto.String("0.5"),
			Notes: proto.String("Router im Flur"), ContractNumber: proto.String("4711"),
			ProviderAddress: proto.String("Vodafone GmbH\nPostfach 1\n40875 Ratingen"), NextCharge: proto.String("2026-11-28")},
		&subsv1.UpdateSubscriptionResponse{}), sub)
	rpctest.Same(t, h, "UpdateSubscription tax none", op("PATCH", "/api/subscriptions/"+nf, `{"tax_kind":"none","amount":"13.99","cadence":"monthly"}`,
		subscriptionsv1connect.SubscriptionServiceUpdateSubscriptionProcedure, &subsv1.UpdateSubscriptionRequest{Id: nf,
			TaxKind: subsv1.TaxMark_TAX_MARK_NONE.Enum(), Amount: proto.String("13.99"), Cadence: subsv1.Cadence_CADENCE_MONTHLY.Enum()},
		&subsv1.UpdateSubscriptionResponse{}), sub)
	who = B
	rpctest.Same(t, h, "UpdateSubscription shared as Boris", op("PATCH", "/api/subscriptions/"+vf, `{"notes":"Router im Flur, Kabel"}`,
		subscriptionsv1connect.SubscriptionServiceUpdateSubscriptionProcedure, &subsv1.UpdateSubscriptionRequest{Id: vf,
			Notes: proto.String("Router im Flur, Kabel")}, &subsv1.UpdateSubscriptionResponse{}), sub)
	rpctest.Fails(t, h, "UpdateSubscription Anna's private as Boris", "not_found", op("PATCH", "/api/subscriptions/"+nf, `{"notes":"x"}`,
		subscriptionsv1connect.SubscriptionServiceUpdateSubscriptionProcedure, &subsv1.UpdateSubscriptionRequest{Id: nf, Notes: proto.String("x")},
		&subsv1.UpdateSubscriptionResponse{}))
	rpctest.Fails(t, h, "DismissSubscriptionPromo Anna's as Boris", "not_found", op("DELETE", "/api/subscriptions/"+nf+"/promos/"+promo.ID.String(), "",
		subscriptionsv1connect.SubscriptionServiceDismissSubscriptionPromoProcedure, &subsv1.DismissSubscriptionPromoRequest{Id: nf,
			PromoId: promo.ID.String()}, &subsv1.DismissSubscriptionPromoResponse{}))
	who = A
	rpctest.Same(t, h, "UpdateSubscriptionSignal link", op("PATCH", "/api/subscriptions/signals/"+signals[0].(map[string]any)["id"].(string),
		`{"subscription_id":"`+nf+`"}`, subscriptionsv1connect.SubscriptionServiceUpdateSubscriptionSignalProcedure,
		&subsv1.UpdateSubscriptionSignalRequest{Id: signals[0].(map[string]any)["id"].(string), SubscriptionId: proto.String(nf)},
		&subsv1.UpdateSubscriptionSignalResponse{}), plain)
	rpctest.Same(t, h, "UpdateSubscriptionSignal dismiss", op("PATCH", "/api/subscriptions/signals/"+signals[1].(map[string]any)["id"].(string),
		`{"dismissed":true}`, subscriptionsv1connect.SubscriptionServiceUpdateSubscriptionSignalProcedure,
		&subsv1.UpdateSubscriptionSignalRequest{Id: signals[1].(map[string]any)["id"].(string), Dismissed: proto.Bool(true)},
		&subsv1.UpdateSubscriptionSignalResponse{}), plain)
	afterward(t, h, "DismissSubscriptionEvent", op("POST", "/api/subscriptions/events/"+event+"/dismiss", "", "", nil, nil),
		op("", "", "", subscriptionsv1connect.SubscriptionServiceDismissSubscriptionEventProcedure,
			&subsv1.DismissSubscriptionEventRequest{Id: event2}, &subsv1.DismissSubscriptionEventResponse{}), nil, "", "")
	rpctest.Fails(t, h, "DismissSubscriptionEvent again", "not_found", op("POST", "/api/subscriptions/events/"+event2+"/dismiss", "",
		subscriptionsv1connect.SubscriptionServiceDismissSubscriptionEventProcedure, &subsv1.DismissSubscriptionEventRequest{Id: event},
		&subsv1.DismissSubscriptionEventResponse{}))
	rpctest.Same(t, h, "GetSubscription Netflix after", op("GET", "/api/subscriptions/"+nf, "",
		subscriptionsv1connect.SubscriptionServiceGetSubscriptionProcedure, &subsv1.GetSubscriptionRequest{Id: nf},
		&subsv1.GetSubscriptionResponse{}), plain)
	rpctest.Same(t, h, "SetSubscriptionPromo", op("PUT", "/api/subscriptions/"+vf+"/promo",
		`{"promo_until":"2027-03-31","promo_price":"19.99","regular_price":"39.99","bonus_amount":"100","bonus_expected_on":"2027-01-15"}`,
		subscriptionsv1connect.SubscriptionServiceSetSubscriptionPromoProcedure, &subsv1.SetSubscriptionPromoRequest{Id: vf,
			PromoUntil: proto.String("2027-03-31"), PromoPrice: proto.String("19.99"), RegularPrice: proto.String("39.99"),
			BonusAmount: proto.String("100"), BonusExpectedOn: proto.String("2027-01-15")}, &subsv1.SetSubscriptionPromoResponse{}),
		rpctest.Shape{Wrap: "promo", Ignore: vocabKeys})
	rpctest.Same(t, h, "ListSubscriptionPromos Netflix", op("GET", "/api/subscriptions/"+nf+"/promos", "",
		subscriptionsv1connect.SubscriptionServiceListSubscriptionPromosProcedure, &subsv1.ListSubscriptionPromosRequest{Id: nf},
		&subsv1.ListSubscriptionPromosResponse{}), plain)
	afterward(t, h, "DismissSubscriptionPromo", op("DELETE", "/api/subscriptions/"+nf+"/promos/"+promo.ID.String(), "", "", nil, nil),
		op("", "", "", subscriptionsv1connect.SubscriptionServiceDismissSubscriptionPromoProcedure, &subsv1.DismissSubscriptionPromoRequest{Id: sp,
			PromoId: promo2.ID.String()}, &subsv1.DismissSubscriptionPromoResponse{}), nil, "", "")
	rpctest.Fails(t, h, "DismissSubscriptionPromo again", "not_found", op("DELETE", "/api/subscriptions/"+sp+"/promos/"+promo2.ID.String(), "",
		subscriptionsv1connect.SubscriptionServiceDismissSubscriptionPromoProcedure, &subsv1.DismissSubscriptionPromoRequest{Id: nf,
			PromoId: promo.ID.String()}, &subsv1.DismissSubscriptionPromoResponse{}))
	for _, id := range []string{nf, sp} {
		rpctest.Same(t, h, "ListSubscriptionPromos after", op("GET", "/api/subscriptions/"+id+"/promos", "",
			subscriptionsv1connect.SubscriptionServiceListSubscriptionPromosProcedure, &subsv1.ListSubscriptionPromosRequest{Id: id},
			&subsv1.ListSubscriptionPromosResponse{}), plain)
	}
	rpctest.Same(t, h, "DetectSubscriptions", op("POST", "/api/subscriptions/detect", "",
		subscriptionsv1connect.SubscriptionServiceDetectSubscriptionsProcedure, &subsv1.DetectSubscriptionsRequest{},
		&subsv1.DetectSubscriptionsResponse{}), plain)
	// Two of everything that cannot run twice alike: REST takes one, the RPC the other.
	createdRPC := &subsv1.CreateSubscriptionResponse{}
	afterward(t, h, "CreateSubscription", op("POST", "/api/subscriptions", `{"name":"Muster Zeitung","amount":"9.90","cadence":"monthly",
		"category":"news","next_charge":"2026-12-01","shared":true,"notes":"Digital","contract":true}`, "", nil, nil),
		op("", "", "", subscriptionsv1connect.SubscriptionServiceCreateSubscriptionProcedure, &subsv1.CreateSubscriptionRequest{
			Name: "Muster Zeitung Plus", Amount: "9.90", Cadence: subsv1.Cadence_CADENCE_MONTHLY, Category: subsv1.Category_CATEGORY_NEWS.Enum(),
			NextCharge: proto.String("2026-12-01"), Shared: true, Notes: proto.String("Digital"), Contract: true}, createdRPC),
		func() string { return "/api/subscriptions/" + createdRPC.GetSubscription().GetId() }, "subscription", "subscription")
	twoSubs := func(name string) (string, string) {
		x, err := f.svc.Create(ctx, A, NewSubscription{Name: name, Amount: dec("4.99"), Cadence: Monthly})
		if err != nil {
			t.Fatal(err)
		}
		y, err := f.svc.Create(ctx, A, NewSubscription{Name: name + " Duo", Amount: dec("4.99"), Cadence: Monthly})
		if err != nil {
			t.Fatal(err)
		}
		return x.ID.String(), y.ID.String()
	}
	m1, m2 := twoSubs("Muster Cloud")
	m3, m4 := twoSubs("Muster Musik")
	rpctest.Same(t, h, "MergeSubscription dry run", op("POST", "/api/subscriptions/"+m1+"/merge", `{"other_id":"`+m2+`","dry_run":true}`,
		subscriptionsv1connect.SubscriptionServiceMergeSubscriptionProcedure, &subsv1.MergeSubscriptionRequest{Id: m1, OtherId: m2, DryRun: true},
		&subsv1.MergeSubscriptionResponse{}), rpctest.Shape{Ignore: append([]string{"updated_at"}, vocabKeys...)})
	mergeRPC := &subsv1.MergeSubscriptionResponse{}
	afterward(t, h, "MergeSubscription", op("POST", "/api/subscriptions/"+m1+"/merge", `{"other_id":"`+m2+`"}`, "", nil, nil),
		op("", "", "", subscriptionsv1connect.SubscriptionServiceMergeSubscriptionProcedure,
			&subsv1.MergeSubscriptionRequest{Id: m3, OtherId: m4}, mergeRPC),
		func() string { return "/api/subscriptions/" + mergeRPC.GetSurvivor().GetId() }, "subscription", "survivor", "updated_at")
	if !mergeRPC.GetApplied() {
		t.Errorf("MergeSubscription: %v", mergeRPC)
	}
	afterward(t, h, "SplitSubscription", op("POST", "/api/subscriptions/"+m2+"/split", "", "", nil, nil),
		op("", "", "", subscriptionsv1connect.SubscriptionServiceSplitSubscriptionProcedure, &subsv1.SplitSubscriptionRequest{Id: m4},
			&subsv1.SplitSubscriptionResponse{}), nil, "", "")
	for _, id := range []string{m2, m4} {
		rpctest.Same(t, h, "GetSubscription split", op("GET", "/api/subscriptions/"+id, "",
			subscriptionsv1connect.SubscriptionServiceGetSubscriptionProcedure, &subsv1.GetSubscriptionRequest{Id: id},
			&subsv1.GetSubscriptionResponse{}), plain)
	}
	afterward(t, h, "DeleteSubscription", op("DELETE", "/api/subscriptions/"+m1, "", "", nil, nil),
		op("", "", "", subscriptionsv1connect.SubscriptionServiceDeleteSubscriptionProcedure, &subsv1.DeleteSubscriptionRequest{Id: m3},
			&subsv1.DeleteSubscriptionResponse{}), nil, "", "")
	for _, id := range []string{m1, m3} {
		rpctest.Fails(t, h, "GetSubscription deleted", "not_found", op("GET", "/api/subscriptions/"+id, "",
			subscriptionsv1connect.SubscriptionServiceGetSubscriptionProcedure, &subsv1.GetSubscriptionRequest{Id: id},
			&subsv1.GetSubscriptionResponse{}))
	}

	// ---- ContractService ----
	rpctest.Fails(t, h, "AcceptTermsSuggestion without consent", "share_confirm", op("POST",
		"/api/subscriptions/terms-suggestions/"+suggestion+"/accept", "", subscriptionsv1connect.ContractServiceAcceptTermsSuggestionProcedure,
		&subsv1.AcceptTermsSuggestionRequest{Id: suggestion}, &subsv1.AcceptTermsSuggestionResponse{}))
	accepted := &subsv1.AcceptTermsSuggestionResponse{}
	afterward(t, h, "AcceptTermsSuggestion", op("POST", "/api/subscriptions/terms-suggestions/"+suggestion+"/accept?share=true", "", "", nil, nil),
		op("", "", "", subscriptionsv1connect.ContractServiceAcceptTermsSuggestionProcedure, &subsv1.AcceptTermsSuggestionRequest{Id: suggestion2,
			Share: true}, accepted), at("/api/subscriptions/"+sp), "subscription", "subscription", "updated_at", "account_name")
	rpctest.Same(t, h, "ListContracts after", op("GET", "/api/subscriptions/contracts", "",
		subscriptionsv1connect.ContractServiceListContractsProcedure, &subsv1.ListContractsRequest{}, &subsv1.ListContractsResponse{}), plain)
	rpctest.Same(t, h, "SetSubscriptionTerms", op("PUT", "/api/subscriptions/"+vf+"/terms", `{"contract_start":"2025-02-01",
		"min_term_months":24,"notice_value":1,"notice_unit":"months","notice_month_end":false,"renewal_months":1,"consumer_rules":true,
		"source":"document","document_id":"`+doc.String()+`"}`, subscriptionsv1connect.ContractServiceSetSubscriptionTermsProcedure,
		&subsv1.SetSubscriptionTermsRequest{Id: vf, ContractStart: proto.String("2025-02-01"), MinTermMonths: 24, NoticeValue: 1,
			NoticeUnit: subsv1.NoticeUnit_NOTICE_UNIT_MONTHS.Enum(), RenewalMonths: 1, ConsumerRules: true,
			Source: subsv1.TermsSource_TERMS_SOURCE_DOCUMENT.Enum(), DocumentId: proto.String(doc.String())},
		&subsv1.SetSubscriptionTermsResponse{}), sub)
	rpctest.Same(t, h, "ExtractSubscriptionTerms", op("POST", "/api/subscriptions/"+vf+"/terms/extract", `{"document_id":"`+doc.String()+`"}`,
		subscriptionsv1connect.ContractServiceExtractSubscriptionTermsProcedure, &subsv1.ExtractSubscriptionTermsRequest{Id: vf,
			DocumentId: proto.String(doc.String())}, &subsv1.ExtractSubscriptionTermsResponse{}), plain)
	rpctest.Same(t, h, "CancellationLetter", op("POST", "/api/subscriptions/"+vf+"/cancellation/letter",
		`{"sender_name":"Anna Muster","sender_address":"Musterstraße 1\n10115 Berlin","place":"Berlin","reason":"price_increase","effective":"2027-01-31"}`,
		subscriptionsv1connect.ContractServiceCancellationLetterProcedure, &subsv1.CancellationLetterRequest{Id: vf,
			SenderName: proto.String("Anna Muster"), SenderAddress: proto.String("Musterstraße 1\n10115 Berlin"), Place: proto.String("Berlin"),
			Reason: subsv1.LetterReason_LETTER_REASON_PRICE_INCREASE.Enum(), Effective: proto.String("2027-01-31")},
		&subsv1.CancellationLetterResponse{}), plain)
	who = B
	rpctest.Same(t, h, "MarkCancellationSent as Boris", op("POST", "/api/subscriptions/"+vf+"/cancellation", `{"sent_on":"2026-11-20","via":"letter"}`,
		subscriptionsv1connect.ContractServiceMarkCancellationSentProcedure, &subsv1.MarkCancellationSentRequest{Id: vf, SentOn: "2026-11-20",
			Via: subsv1.CancelVia_CANCEL_VIA_LETTER}, &subsv1.MarkCancellationSentResponse{}), sub)
	who = A
	rpctest.Fails(t, h, "MarkCancellationSent Boris's", "not_found", op("POST", "/api/subscriptions/"+bs+"/cancellation",
		`{"sent_on":"2026-11-20","via":"email"}`, subscriptionsv1connect.ContractServiceMarkCancellationSentProcedure,
		&subsv1.MarkCancellationSentRequest{Id: bs, SentOn: "2026-11-20", Via: subsv1.CancelVia_CANCEL_VIA_EMAIL},
		&subsv1.MarkCancellationSentResponse{}))
	rpctest.Same(t, h, "ConfirmCancellation", op("POST", "/api/subscriptions/"+vf+"/cancellation/confirm",
		`{"confirmed_on":"2026-11-20","effective":"2027-01-31","document_id":"`+doc.String()+`"}`,
		subscriptionsv1connect.ContractServiceConfirmCancellationProcedure, &subsv1.ConfirmCancellationRequest{Id: vf, ConfirmedOn: "2026-11-20",
			Effective: proto.String("2027-01-31"), DocumentId: proto.String(doc.String())}, &subsv1.ConfirmCancellationResponse{}), sub)
	rpctest.Same(t, h, "UndoCancellation", op("DELETE", "/api/subscriptions/"+vf+"/cancellation", "",
		subscriptionsv1connect.ContractServiceUndoCancellationProcedure, &subsv1.UndoCancellationRequest{Id: vf},
		&subsv1.UndoCancellationResponse{}), sub)
	afterward(t, h, "UnlinkSubscriptionDocument", op("DELETE", "/api/subscriptions/"+vf+"/documents/"+doc.String(), "", "", nil, nil),
		op("", "", "", subscriptionsv1connect.ContractServiceUnlinkSubscriptionDocumentProcedure, &subsv1.UnlinkSubscriptionDocumentRequest{Id: sp,
			DocumentId: doc2.String()}, &subsv1.UnlinkSubscriptionDocumentResponse{}), nil, "", "")
	rpctest.Fails(t, h, "UnlinkSubscriptionDocument again", "not_found", op("DELETE", "/api/subscriptions/"+sp+"/documents/"+doc2.String(), "",
		subscriptionsv1connect.ContractServiceUnlinkSubscriptionDocumentProcedure, &subsv1.UnlinkSubscriptionDocumentRequest{Id: vf,
			DocumentId: doc.String()}, &subsv1.UnlinkSubscriptionDocumentResponse{}))
	rpctest.Same(t, h, "LinkSubscriptionDocument", op("POST", "/api/subscriptions/"+vf+"/documents", `{"document_id":"`+doc.String()+`","role":"contract"}`,
		subscriptionsv1connect.ContractServiceLinkSubscriptionDocumentProcedure, &subsv1.LinkSubscriptionDocumentRequest{Id: vf,
			DocumentId: doc.String(), Role: subsv1.DocumentRole_DOCUMENT_ROLE_CONTRACT.Enum()}, &subsv1.LinkSubscriptionDocumentResponse{}), plain)
	rpctest.Same(t, h, "GetSubscription Vodafone after", op("GET", "/api/subscriptions/"+vf, "",
		subscriptionsv1connect.SubscriptionServiceGetSubscriptionProcedure, &subsv1.GetSubscriptionRequest{Id: vf},
		&subsv1.GetSubscriptionResponse{}), plain)
	afterward(t, h, "DismissTermsSuggestion", op("POST", "/api/subscriptions/terms-suggestions/"+dismissREST+"/dismiss", "", "", nil, nil),
		op("", "", "", subscriptionsv1connect.ContractServiceDismissTermsSuggestionProcedure,
			&subsv1.DismissTermsSuggestionRequest{Id: dismissRPC}, &subsv1.DismissTermsSuggestionResponse{}), nil, "", "")
	rpctest.Fails(t, h, "DismissTermsSuggestion accepted", "not_found", op("POST", "/api/subscriptions/terms-suggestions/"+suggestion+"/dismiss", "",
		subscriptionsv1connect.ContractServiceDismissTermsSuggestionProcedure, &subsv1.DismissTermsSuggestionRequest{Id: suggestion2},
		&subsv1.DismissTermsSuggestionResponse{}))
	for _, id := range []string{nf, subs["Apple Services"].ID.String()} {
		rpctest.Same(t, h, "GetSubscription dismissed suggestion", op("GET", "/api/subscriptions/"+id, "",
			subscriptionsv1connect.SubscriptionServiceGetSubscriptionProcedure, &subsv1.GetSubscriptionRequest{Id: id},
			&subsv1.GetSubscriptionResponse{}), plain)
	}

	// ---- PoolService ----
	cur := rpctest.Same(t, h, "GetSubscriptionPool", op("GET", "/api/subscriptions/"+sp+"/pool", "",
		subscriptionsv1connect.PoolServiceGetSubscriptionPoolProcedure, &subsv1.GetSubscriptionPoolRequest{Id: sp},
		&subsv1.GetSubscriptionPoolResponse{}), pool).(map[string]any)
	member := cur["members"].([]any)[1].(map[string]any)["id"].(string)
	rpctest.Same(t, h, "SetSubscriptionPoolMembers", op("PUT", "/api/subscriptions/"+sp+"/pool/members",
		`{"members":[{"id":"`+member+`","name":"Boris","ibans":["`+annaIBAN+`"],"match_words":"Spotify","share_kind":"fixed","share_value":"6","joined_on":"2026-01-05"}]}`,
		subscriptionsv1connect.PoolServiceSetSubscriptionPoolMembersProcedure, &subsv1.SetSubscriptionPoolMembersRequest{Id: sp,
			Members: []*subsv1.PoolMemberInput{{Id: proto.String(member), Name: "Boris", Ibans: []string{annaIBAN}, MatchWords: proto.String("Spotify"),
				ShareKind: subsv1.PoolShareKind_POOL_SHARE_KIND_FIXED.Enum(), ShareValue: proto.String("6"), JoinedOn: proto.String("2026-01-05")}}},
		&subsv1.SetSubscriptionPoolMembersResponse{}), pool)
	afterward(t, h, "AddSubscriptionPoolPayment", op("POST", "/api/subscriptions/"+sp+"/pool/payments",
		`{"member_id":"`+member+`","kind":"cash","amount":"6.00","paid_on":"2026-11-19","note":"bar"}`, "", nil, nil),
		op("", "", "", subscriptionsv1connect.PoolServiceAddSubscriptionPoolPaymentProcedure, &subsv1.AddSubscriptionPoolPaymentRequest{Id: sp,
			MemberId: member, Kind: subsv1.PoolPaymentKind_POOL_PAYMENT_KIND_CASH, Direction: subsv1.PoolDirection_POOL_DIRECTION_OUT.Enum(),
			Amount: "2.00", PaidOn: "2026-11-20"}, &subsv1.AddSubscriptionPoolPaymentResponse{}), at("/api/subscriptions/"+sp+"/pool"), "", "pool")
	cur = rpctest.Same(t, h, "GetSubscriptionPool payments", op("GET", "/api/subscriptions/"+sp+"/pool", "",
		subscriptionsv1connect.PoolServiceGetSubscriptionPoolProcedure, &subsv1.GetSubscriptionPoolRequest{Id: sp},
		&subsv1.GetSubscriptionPoolResponse{}), pool).(map[string]any)
	var cash []string
	for _, e := range cur["history"].([]any) {
		if m := e.(map[string]any); m["source"] == "cash" {
			cash = append(cash, m["payment_id"].(string))
		}
	}
	if len(cash) != 2 {
		t.Fatalf("cash payments %v", cur["history"])
	}
	afterward(t, h, "DeleteSubscriptionPoolPayment", op("DELETE", "/api/subscriptions/"+sp+"/pool/payments/"+cash[0], "", "", nil, nil),
		op("", "", "", subscriptionsv1connect.PoolServiceDeleteSubscriptionPoolPaymentProcedure, &subsv1.DeleteSubscriptionPoolPaymentRequest{Id: sp,
			PaymentId: cash[1]}, &subsv1.DeleteSubscriptionPoolPaymentResponse{}), at("/api/subscriptions/"+sp+"/pool"), "", "pool")
	tx1 := f.credit(A.UserID, acc, true, "Boris Muster", "", "Spotify Dezember", "6.00", "2026-11-18").ID.String()
	tx2 := f.credit(A.UserID, acc, true, "Muster GmbH", "", "Erstattung", "6.00", "2026-11-19").ID.String()
	afterward(t, h, "AssignSubscriptionPoolCredit", op("PUT", "/api/subscriptions/"+sp+"/pool/assign",
		`{"transaction_id":"`+tx1+`","member_id":"`+member+`"}`, "", nil, nil),
		op("", "", "", subscriptionsv1connect.PoolServiceAssignSubscriptionPoolCreditProcedure,
			&subsv1.AssignSubscriptionPoolCreditRequest{Id: sp, TransactionId: tx2}, &subsv1.AssignSubscriptionPoolCreditResponse{}),
		at("/api/subscriptions/"+sp+"/pool"), "", "pool")
	rpctest.Same(t, h, "ListSubscriptionPoolCandidates after", op("GET", "/api/subscriptions/"+sp+"/pool/candidates?all=true", "",
		subscriptionsv1connect.PoolServiceListSubscriptionPoolCandidatesProcedure, &subsv1.ListSubscriptionPoolCandidatesRequest{Id: sp, All: true},
		&subsv1.ListSubscriptionPoolCandidatesResponse{}), plain)
	who = B
	rpctest.Same(t, h, "GetSubscriptionPool as Boris after", op("GET", "/api/subscriptions/"+sp+"/pool", "",
		subscriptionsv1connect.PoolServiceGetSubscriptionPoolProcedure, &subsv1.GetSubscriptionPoolRequest{Id: sp},
		&subsv1.GetSubscriptionPoolResponse{}), pool)
	rpctest.Same(t, h, "ListPoolDebts as Boris after", op("GET", "/api/subscriptions/pools", "",
		subscriptionsv1connect.PoolServiceListPoolDebtsProcedure, &subsv1.ListPoolDebtsRequest{}, &subsv1.ListPoolDebtsResponse{}), plain)
	who = A
	rpctest.Fails(t, h, "GetSubscriptionPool missing", "not_found", op("GET", "/api/subscriptions/"+uuid.NewString()+"/pool", "",
		subscriptionsv1connect.PoolServiceGetSubscriptionPoolProcedure, &subsv1.GetSubscriptionPoolRequest{Id: uuid.NewString()},
		&subsv1.GetSubscriptionPoolResponse{}))

	// protovalidate refuses a malformed request first.
	for name, c := range map[string]struct {
		procedure string
		req       proto.Message
	}{
		"amount":  {subscriptionsv1connect.SubscriptionServiceCreateSubscriptionProcedure, &subsv1.CreateSubscriptionRequest{Name: "x", Amount: "1,5", Cadence: subsv1.Cadence_CADENCE_MONTHLY}},
		"cadence": {subscriptionsv1connect.SubscriptionServiceCreateSubscriptionProcedure, &subsv1.CreateSubscriptionRequest{Name: "x", Amount: "1"}},
		"lang":    {subscriptionsv1connect.SubscriptionServiceListSubscriptionsProcedure, &subsv1.ListSubscriptionsRequest{Lang: proto.String("de")}},
		"share":   {subscriptionsv1connect.SubscriptionServiceUpdateSubscriptionProcedure, &subsv1.UpdateSubscriptionRequest{Id: vf, WorkShare: proto.String("1.5")}},
		"members": {subscriptionsv1connect.PoolServiceSetSubscriptionPoolMembersProcedure, &subsv1.SetSubscriptionPoolMembersRequest{Id: sp, Members: make([]*subsv1.PoolMemberInput, 21)}},
		"terms":   {subscriptionsv1connect.ContractServiceSetSubscriptionTermsProcedure, &subsv1.SetSubscriptionTermsRequest{Id: vf, MinTermMonths: 121}},
	} {
		if rc, reason := rpctest.Call(t, h, c.procedure, c.req, &subsv1.ListSubscriptionsResponse{}); rc != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%s: RPC %d %q, want invalid_argument", name, rc, reason)
		}
	}
}
