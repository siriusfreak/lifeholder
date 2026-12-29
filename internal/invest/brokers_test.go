package invest

import (
	"errors"
	"net/http"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/jobstest"
)

// The broker sources are contributions: two of one broker are a wiring error, a broker without
// one is off.
func TestUseBrokerSources(t *testing.T) {
	s := &Service{}
	if !s.BrokerEnabled(BrokerIBKR) || s.EnabledBrokers() != nil {
		t.Fatal("before Bind every broker counts as enabled")
	}
	if err := s.UseBrokerSources(BrokerSource{Broker: BrokerIBKR, Unit: "a"}, BrokerSource{Broker: BrokerIBKR, Unit: "b"}); err == nil {
		t.Fatal("two sources of one broker accepted")
	}
	if err := s.UseBrokerSources(BrokerSource{Unit: "x"}); err == nil {
		t.Fatal("a source without a broker accepted")
	}
	if err := s.UseBrokerSources(BrokerSource{Broker: BrokerIBKR, Unit: "ibkr", Feed: &fakeFlex{}}); err == nil {
		t.Fatal("a feed without its reader accepted")
	}
	if err := s.UseBrokerSources(BrokerSource{Broker: BrokerEquatePlus, Unit: "equateplus", Plan: jsonPlan{}}); err == nil {
		t.Fatal("a plan reader without its vest matcher accepted")
	}
	if err := s.UseBrokerSources(BrokerSource{Broker: BrokerTradeRepublic, Unit: "traderepublic", Statement: jsonStatement}); err != nil {
		t.Fatal(err)
	}
	if s.BrokerEnabled(BrokerIBKR) || !s.BrokerEnabled(BrokerTradeRepublic) || !s.BrokerEnabled(BrokerOther) ||
		s.flexFeed() != nil {
		t.Fatal("enabled brokers")
	}
	if got := s.EnabledBrokers(); len(got) != 1 || got[0] != BrokerTradeRepublic {
		t.Fatalf("enabled = %v", got)
	}
	if pr, ok := errProblem(s.requireBroker(BrokerIBKR)); !ok || pr.status != http.StatusServiceUnavailable ||
		*pr.body.Code != "not_configured" {
		t.Fatalf("problem = %+v", pr)
	}
}

// A broker whose plugin is off (LIFEHOLDER_DISABLE, or not compiled in) refuses new links, syncs
// and imports; the daily fan-out queues nothing, and a sync queued before ends without doing
// anything and closes its run.
func TestBrokerOff(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	conn, err := f.svc.SetIBKR(ctx, a, "123456789012345678901234", "987654")
	if err != nil {
		t.Fatal(err)
	}
	queued := jobsOf[IBKRSyncArgs](f.jobs)
	if err := f.svc.UseBrokerSources(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddIBKR(ctx, a, "", "123456789012345678901234", "1"); !errors.Is(err, ErrBrokerOff) {
		t.Errorf("AddIBKR: %v", err)
	}
	if _, err := f.svc.SyncIBKR(ctx, a, conn.ID); !errors.Is(err, ErrBrokerOff) {
		t.Errorf("SyncIBKR: %v", err)
	}
	if _, err := f.svc.BackfillAllIBKR(ctx, a); !errors.Is(err, ErrBrokerOff) {
		t.Errorf("BackfillAllIBKR: %v", err)
	}
	data := readFixture(t, "tr_export.batch.json")
	if _, err := f.svc.ImportTRCSV(ctx, a, ImportFile{Data: data}); !errors.Is(err, ErrBrokerOff) {
		t.Errorf("ImportTRCSV: %v", err)
	}
	if _, err := f.svc.PreviewTRCSV(ctx, a, ImportFile{Data: data}); !errors.Is(err, ErrBrokerOff) {
		t.Errorf("PreviewTRCSV: %v", err)
	}
	if _, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Data: readFixture(t, "eqp/history.json")}); !errors.Is(err, ErrBrokerOff) {
		t.Errorf("ImportEquatePlusCSV: %v", err)
	}
	if _, err := f.svc.PreviewEquatePlusCSV(ctx, a, ImportFile{Data: []byte("x")}); !errors.Is(err, ErrBrokerOff) {
		t.Errorf("PreviewEquatePlusCSV: %v", err)
	}
	if _, err := f.svc.ImportUpcomingVests(ctx, a, ImportFile{Data: []byte("x")}); !errors.Is(err, ErrBrokerOff) {
		t.Errorf("ImportUpcomingVests: %v", err)
	}
	pdf := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n")
	if _, err := f.svc.ImportPDF(ctx, a, ImportFile{Filename: "x.pdf", Data: pdf, Broker: BrokerEquatePlus}); !errors.Is(err, ErrBrokerOff) {
		t.Errorf("ImportPDF of EquatePlus: %v", err)
	}
	// Without account and broker a PDF would open a new Trade Republic account: not while it is off.
	if _, err := f.svc.ImportPDF(ctx, a, ImportFile{Filename: "x.pdf", Data: pdf}); !errors.Is(err, ErrBrokerOff) {
		t.Errorf("ImportPDF without an account: %v", err)
	}
	// The core's own: an account added by hand.
	if _, _, err := f.svc.CreateAccount(ctx, a, CreateAccountInput{Broker: BrokerOther, Label: "Depot"}); err != nil {
		t.Errorf("CreateAccount other: %v", err)
	}

	f.jobs.args = nil
	daily := NewIBKRDailyWorker(f.db, f.jobs).WithEnabled(func() bool { return f.svc.flexFeed() != nil })
	if _, err := jobstest.Run(t, f.db, daily, IBKRDailyArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	if n := len(jobsOf[IBKRSyncArgs](f.jobs)); n != 0 {
		t.Errorf("fan-out queued %d syncs without the plugin", n)
	}
	// The module's worker reads the feed at every run (nil flex): none, so the queued run is closed.
	w := NewIBKRSyncWorker(f.db, f.svc, nil, discard)
	if _, err := jobstest.Run(t, f.db, w, queued[0], nil); err != nil {
		t.Fatal(err)
	}
	if f.flex.calls != 0 {
		t.Errorf("fetched %d times without the plugin", f.flex.calls)
	}
	ims, err := f.svc.Imports(ctx, a, ListMine)
	if err != nil || len(ims) != 1 || ims[0].Status != ImportFailed {
		t.Fatalf("imports = %+v %v", ims, err)
	}
	// Back on: the module's worker fetches through the plugin's feed.
	if err := f.svc.UseBrokerSources(testBrokerSources(f.flex)...); err != nil {
		t.Fatal(err)
	}
	f.flex.body = flexFixture(t, "activity")
	im, err := f.svc.SyncIBKR(ctx, a, conn.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range jobsOf[IBKRSyncArgs](f.jobs) {
		if j.ImportID == im.ID {
			if _, err := jobstest.Run(t, f.db, w, j, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	if f.flex.calls == 0 {
		t.Error("the plugin's feed was not used")
	}
}
