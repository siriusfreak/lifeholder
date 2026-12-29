package equateplus

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/llm"
	fx "github.com/siriusfreak/lifeholder/sdk/ports/fx"
	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

var update = flag.Bool("update", false, "rewrite invest's stand-ins (internal/invest/testdata/eqp/*.json) from what the readers read")

// coreFixtures is where invest's tests read EquatePlus's files: the core's tests import no plugin,
// so they read what Reader reads from the files below, as JSON (the stand-in in invest's
// helpers_test.go decodes the same envelope).
const coreFixtures = "../../internal/invest/testdata/eqp"

// standIn is a stand-in file: one of its parts is set.
type standIn struct {
	Plan         *invest.PlanFile           `json:"plan,omitempty"`
	Schedule     []invest.UpcomingVest      `json:"schedule,omitempty"`
	Confirmation *invest.EquatePlusTransfer `json:"confirmation,omitempty"`
	Extraction   *invest.EquatePlusFile     `json:"extraction,omitempty"`
}

// Placeholders of an extraction's stand-in: invest's stand-in puts the document's id and the
// account's security in their place.
const (
	standInDocument = "00000000-0000-0000-0000-000000000000"
	standInISIN     = "{isin}"
)

// historyTransfer is a history with one transfer out of the plan.
const historyTransfer = "Date,Transaction type,Plan,Instrument,Quantity,Price,Currency,Amount,Fees,Reference\n" +
	"15 Apr 2026,Transfer out,Share Plan Account,EXAMPLE WIDGETS INC,125,,USD,,,TR-0125\n"

// releaseExtraction is an invented answer of the extractor to a release confirmation.
const releaseExtraction = `{"document_kind":"release_confirmation","isin":null,"security":"EXAMPLE WIDGETS INC","currency":"USD",
	"vests":[{"date":"2026-03-16","shares":"100","price":"110.00","shares_sold":null,"sale_price":null,"plan":null,"reference":"REL-0001"},
	         {"date":"2026-09-01","shares":"20","price":"125.00","shares_sold":null,"sale_price":null,"plan":null,"reference":"REL-0005"}],
	"sales":[]}`

// standIns are invest's stand-ins, by file name, as Reader reads them.
func standIns(t *testing.T) map[string]standIn {
	t.Helper()
	plan := func(data []byte, opt invest.EquatePlusOptions) *invest.PlanFile {
		f, err := Reader{}.ReadPlan(data, opt)
		if err != nil {
			t.Fatal(err)
		}
		return &f
	}
	withISIN := invest.EquatePlusOptions{ISIN: eqpISIN}
	sched, err := ReadSchedule([]byte(upcomingCSV))
	if err != nil {
		t.Fatal(err)
	}
	confirmation := func(account string) *invest.EquatePlusTransfer {
		c, ok, err := ReadConfirmation(confirmationText("125", account))
		if !ok || err != nil {
			t.Fatal(ok, err)
		}
		return &c
	}
	ex, err := ReadExtraction(json.RawMessage(releaseExtraction), uuid.MustParse(standInDocument), standInISIN)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]standIn{
		"history.json":               {Plan: plan(readFixture(t, "history.csv"), withISIN)},
		"history_transfer.json":      {Plan: plan([]byte(historyTransfer), withISIN)},
		"alloc_transfer.json":        {Plan: plan([]byte(allocTransfer), invest.EquatePlusOptions{})},
		"alloc_vest_sample.json":     {Plan: plan(allocVest("66.0000", "US$ 6,600.00", "150", "1,125", "15"), invest.EquatePlusOptions{})},
		"orders.json":                {Plan: plan(completedTransactions(t), invest.EquatePlusOptions{})},
		"schedule.json":              {Schedule: sched},
		"confirmation_U1234567.json": {Confirmation: confirmation("U1234567")},
		"confirmation_U7654321.json": {Confirmation: confirmation("U7654321")},
		"release_extraction.json":    {Extraction: &ex},
	}
}

// TestCoreStandIns: each JSON file invest's tests read must stay what Reader reads from the file it
// stands in for (go test ./plugins/equateplus -run TestCoreStandIns -update rewrites them), or
// invest's tests drift away from the readers.
func TestCoreStandIns(t *testing.T) {
	for name, s := range standIns(t) {
		t.Run(name, func(t *testing.T) {
			got, err := json.MarshalIndent(s, "", " ")
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, '\n')
			path := filepath.Join(coreFixtures, name)
			if *update {
				if err := os.MkdirAll(coreFixtures, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, got, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (go test ./plugins/equateplus -run TestCoreStandIns -update writes it)", err)
			}
			var stand standIn
			if err := json.Unmarshal(raw, &stand); err != nil {
				t.Fatal(err)
			}
			want, _ := json.Marshal(stand)
			mine, _ := json.Marshal(s)
			if !bytes.Equal(want, mine) {
				t.Fatalf("%s is not what the readers read (rerun with -update)", path)
			}
		})
	}
}

// The schema of the plan's PDFs must pass Anthropic structured output (llm.CheckStructuredSchema).
func TestSchemaFitsStructuredOutput(t *testing.T) {
	if err := llm.CheckStructuredSchema(PDFSchema); err != nil {
		t.Fatal(err)
	}
	if x := (Reader{}).Extraction(); x.Task != "equateplus_pdf.v1" || x.Instructions == "" || !bytes.Equal(x.Schema, PDFSchema) {
		t.Fatalf("extraction %+v", x)
	}
	if Source().Plan == nil {
		t.Fatal("the source brings no reader")
	}
}

// vestCase is one matching with its answer, as invest's stand-in matcher must give it.
type vestCase struct {
	Name      string                       `json:"name"`
	Alloc     invest.EquatePlusAllocations `json:"alloc"`
	Vests     []invest.PayslipVest         `json:"vests"`
	Day       *time.Time                   `json:"day,omitempty"`
	Ranked    []invest.VestFit             `json:"ranked"`
	Best      int                          `json:"best"`
	Ambiguous bool                         `json:"ambiguous"`
}

// vestCases are the scenarios of TestMatchVest, with the rates of vestRates.
func vestCases(t *testing.T) []vestCase {
	t.Helper()
	cases := []vestCase{}
	add := func(name string, a invest.EquatePlusAllocations, vests []invest.PayslipVest, day *time.Time) {
		ranked, best, amb := MatchVest(a, vests, vestRates(), day)
		cases = append(cases, vestCase{Name: name, Alloc: a, Vests: vests, Day: day, Ranked: ranked, Best: best, Ambiguous: amb})
	}
	february, may, august, far := vestAllocs(t)
	sep15 := eqpDay("2026-09-15")
	add("february", february, payslipVests(), nil)
	add("may", may, payslipVests(), nil)
	add("august", august, payslipVests(), nil)
	add("tax decides", may, closeVests(), nil)
	add("twin", august, twinVests(), nil)
	add("twin with the day", august, twinVests(), &sep15)
	add("far", far, payslipVests(), nil)
	add("espp", may, esppVests(), nil)
	return cases
}

// TestVestStandIn writes (with -update) or checks invest's testdata/eqp/vest_matches.json: the
// answers invest's stand-in matcher must give (its TestVestMatchStandIn).
func TestVestStandIn(t *testing.T) {
	type file struct {
		Rates map[string][]fx.Quote `json:"rates"`
		Cases []vestCase            `json:"cases"`
	}
	got, err := json.MarshalIndent(file{Rates: vestQuotes(), Cases: vestCases(t)}, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join(coreFixtures, "vest_matches.json")
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (go test ./plugins/equateplus -run TestVestStandIn -update writes it)", err)
	}
	var stand file
	if err := json.Unmarshal(raw, &stand); err != nil {
		t.Fatal(err)
	}
	want, _ := json.MarshalIndent(stand, "", " ")
	if !bytes.Equal(append(want, '\n'), got) {
		t.Fatalf("%s is not what MatchVest answers (rerun with -update)", path)
	}
}
