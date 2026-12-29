package actions

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

func rowsOf(n int, shared, free bool) []DiffRow {
	out := make([]DiffRow, n)
	for i := range out {
		out[i] = DiffRow{Entity: "transaction", ID: fmt.Sprintf("00000000-0000-4000-8000-%012d", i), Field: "category",
			Shared: shared, FreeText: free}
	}
	return out
}

func TestAssess(t *testing.T) {
	clean := Provenance{}
	untrusted := Provenance{ReadUntrusted: true, Sources: []string{"statement"}}
	mail := Provenance{ReadUntrusted: true, Sources: []string{"mail"}, MailTaint: true}
	tests := []struct {
		name       string
		base       Risk
		applicable bool
		rows       []DiffRow
		prov       Provenance
		class      Risk
		approval   Approval
		reasons    []string
		second     bool
	}{
		{"own small change", RiskC1, true, rowsOf(3, false, false), clean, RiskC1, ApprovalAgent, nil, false},
		{"shared record", RiskC1, true, rowsOf(1, true, false), clean, RiskC2, ApprovalApp, []string{ReasonShared}, false},
		{"21 records", RiskC1, true, rowsOf(21, false, false), clean, RiskC2, ApprovalApp, []string{ReasonManyRecords}, false},
		{"20 records stay C1", RiskC1, true, rowsOf(20, false, false), clean, RiskC1, ApprovalAgent, nil, false},
		{"free text of an untrusted session", RiskC1, true, rowsOf(1, false, true), untrusted, RiskC1, ApprovalApp,
			[]string{ReasonFreeText}, false},
		{"free text of a clean session", RiskC1, true, rowsOf(1, false, true), clean, RiskC1, ApprovalAgent, nil, false},
		{"mail session on shared", RiskC1, true, rowsOf(1, true, false), mail, RiskC2, ApprovalApp,
			[]string{ReasonShared, ReasonMailShared}, false},
		{"mail session on own", RiskC1, true, rowsOf(1, false, false), mail, RiskC1, ApprovalAgent, nil, false},
		// The household's quorum decides whether others approve too (applyQuorum); assess marks it.
		{"structural on shared", RiskC3, false, rowsOf(1, true, false), clean, RiskC3, ApprovalApp,
			[]string{ReasonShared, ReasonNotAgentKind}, false},
		{"structural on own", RiskC3, false, rowsOf(1, false, false), clean, RiskC3, ApprovalApp, []string{ReasonNotAgentKind}, false},
		{"external", RiskX, false, nil, clean, RiskX, ApprovalApp, []string{ReasonNotAgentKind}, false},
		{"unknown base", Risk("Z"), true, nil, clean, RiskX, ApprovalApp, nil, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := assess(tc.base, tc.applicable, tc.rows, tc.prov)
			if a.Class != tc.class || a.Approval != tc.approval || a.NeedsSecond != tc.second ||
				a.Quorum != (tc.class == RiskC3 && a.Shared) || slices.Contains(a.Reasons, ReasonSecond) {
				t.Fatalf("assess = %+v", a)
			}
			for _, r := range tc.reasons {
				if !slices.Contains(a.Reasons, r) {
					t.Fatalf("reasons %v lack %s", a.Reasons, r)
				}
			}
		})
	}
}

func TestRaiseNeverLowers(t *testing.T) {
	a := assess(RiskC1, true, rowsOf(1, false, false), Provenance{})
	r := a.raise(RiskC2, ApprovalApp, []string{ReasonShared}, true)
	if r.Class != RiskC2 || r.Approval != ApprovalApp || !r.NeedsSecond || !slices.Contains(r.Reasons, ReasonShared) {
		t.Fatalf("raise = %+v", r)
	}
	if low := assess(RiskC3, false, nil, Provenance{}).raise(RiskC1, ApprovalAgent, nil, false); low.Class != RiskC3 || low.Approval != ApprovalApp {
		t.Fatalf("raise lowered: %+v", low)
	}
	if Risk("C2").atLeast(RiskC1) != RiskC2 || RiskR.atLeast(RiskC2) != RiskC2 {
		t.Fatal("atLeast")
	}
}

func TestBatchable(t *testing.T) {
	for _, tc := range []struct {
		class   Risk
		reasons []string
		want    string
	}{
		{RiskC1, nil, ""}, {RiskC2, []string{ReasonShared}, ""}, {RiskC3, nil, "class_c3"}, {RiskX, nil, "class_x"},
		{RiskC1, []string{ReasonFreeText}, ReasonFreeText}, {RiskC2, []string{ReasonMailShared}, ReasonMailShared},
	} {
		if got := batchable(tc.class, tc.reasons); got != tc.want {
			t.Errorf("batchable(%s, %v) = %q, want %q", tc.class, tc.reasons, got, tc.want)
		}
	}
}

func TestGenericDiff(t *testing.T) {
	id1, id2 := "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	tests := []struct {
		name    string
		spec    DiffSpec
		preview string
		want    []DiffRow
	}{
		{"before_/after_ pairs, unchanged skipped", DiffSpec{Entity: "task"},
			`{"changes":[{"id":"` + id1 + `","op":"snooze","outcome":"changed","before_status":"open","after_status":"open",` +
				`"before_snooze":"","after_snooze":"2026-12-01"},{"id":"` + id2 + `","outcome":"unchanged","before_status":"done","after_status":"done"}]}`,
			[]DiffRow{{Entity: "task", ID: id1, Field: "snooze", Before: "", After: "2026-12-01", Reason: "snooze"}}},
		{"from/to scalars named by the spec", DiffSpec{Entity: "transaction", Field: "category"},
			`{"changes":[{"id":"` + id1 + `","outcome":"changed","from":"food","to":"groceries"}]}`,
			[]DiffRow{{Entity: "transaction", ID: id1, Field: "category", Before: "food", After: "groceries"}}},
		{"before/after objects, visibility makes it shared", DiffSpec{Entity: "receipt"},
			`{"changes":[{"receipt_id":"` + id1 + `","before":{"status":"open","visibility":"private","n":1},` +
				`"after":{"status":"matched","visibility":"household","n":1}}]}`,
			[]DiffRow{{Entity: "receipt", ID: id1, Field: "status", Before: "open", After: "matched"},
				{Entity: "receipt", ID: id1, Field: "visibility", Before: "private", After: "household", Shared: true}}},
		{"a day without an id is labelled", DiffSpec{Entity: "workday", Field: "kind"},
			`{"changes":[{"day":"2026-11-25","before":"","after":"homeoffice","outcome":"changed"}]}`,
			[]DiffRow{{Entity: "workday", Label: "2026-11-25", Field: "kind", Before: "", After: "homeoffice"}}},
		{"free text and household change", DiffSpec{Entity: "subscription"},
			`{"changes":[{"id":"` + id1 + `","visibility":"household","before_name":"Netflix","after_name":"Netflix Standard"}]}`,
			[]DiffRow{{Entity: "subscription", ID: id1, Field: "name", Before: "Netflix", After: "Netflix Standard", Shared: true, FreeText: true}}},
		{"changes as an object of named parts", DiffSpec{Entity: "tax_application"},
			`{"changes":{"claim":{"before":{"status":"suggested"},"after":{"status":"accepted"},"outcome":"changed"},` +
				`"mails":[{"id":"` + id1 + `","from":false,"to":true,"outcome":"changed"},{"id":"` + id2 + `","outcome":"unchanged"}],` +
				`"status_after":"accepted"}}`,
			[]DiffRow{{Entity: "tax_application", Label: "claim", Field: "status", Before: "suggested", After: "accepted"},
				{Entity: "tax_application", ID: id1, Before: "false", After: "true"}}},
		{"changes neither a list nor an object", DiffSpec{Entity: "x"}, `{"changes":"all"}`, nil},
		{"not JSON", DiffSpec{Entity: "x"}, `nope`, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := GenericDiff(tc.spec, json.RawMessage(tc.preview))
			if len(got) == 0 && len(tc.want) == 0 {
				return
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("diff =\n%+v\nwant\n%+v", got, tc.want)
			}
		})
	}
}

func TestParamsDiff(t *testing.T) {
	got := ParamsDiff(DiffSpec{Entity: "task"}, json.RawMessage(`{"title":"Pay rent","due":"2026-12-01","visibility":"household",
		"source_id":"11111111-1111-4111-8111-111111111111","meta":{"x":1}}`))
	want := []DiffRow{
		{Entity: "task", ID: "11111111-1111-4111-8111-111111111111", Field: "due", After: "2026-12-01", Shared: true},
		{Entity: "task", ID: "11111111-1111-4111-8111-111111111111", Field: "title", After: "Pay rent", Shared: true, FreeText: true},
		{Entity: "task", ID: "11111111-1111-4111-8111-111111111111", Field: "visibility", After: "household", Shared: true},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("params diff = %+v", got)
	}
}

func TestReportSink(t *testing.T) {
	rows := []DiffRow{{Entity: "task", ID: "a", Field: "status"}, {Entity: "task", ID: "a", Field: "snooze"},
		{Entity: "task", ID: "b", Field: "status"}, {Entity: "workday", Label: "2026-11-25", Field: "kind"}}
	sink := &reportSink{}
	run := Run{report: sink}
	run.Skip("task:b", SkipChangedSince)
	run.Skip("workday:2026-11-25", SkipDeleted)
	rep := sink.report(rows, []string{"calendar_notifications"})
	if rep.Reverted != 1 || len(rep.Skipped) != 2 || rep.NotUndone[0] != "calendar_notifications" {
		t.Fatalf("report = %+v", rep)
	}
	counted := &reportSink{}
	Run{report: counted}.Reverted(7)
	if r := counted.report(rows, nil); r.Reverted != 7 || r.Skipped == nil || r.NotUndone == nil {
		t.Fatalf("counted report = %+v", r)
	}
	Run{}.Skip("x:y", SkipDeleted) // outside a revert: nothing happens
}

func TestCleanNote(t *testing.T) {
	if n, err := cleanNote("  nicht jetzt "); err != nil || n != "nicht jetzt" {
		t.Fatalf("note = %q %v", n, err)
	}
	for _, bad := range []string{"see https://evil.example/?q=1", "www.example.de", string(make([]rune, 501))} {
		if _, err := cleanNote(bad); err == nil {
			t.Errorf("note %q accepted", bad[:min(len(bad), 20)])
		}
	}
}
