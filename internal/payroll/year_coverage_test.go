package payroll

import (
	"context"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestCoverageOwnYear(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	slip := func(s scope.Scope, employer, period, gross string) {
		t.Helper()
		doc := addDocument(t, f.db, s, scope.Private, "payslip", "synthetic "+period)
		insertStale(t, f, s, doc, employer, period, gross, gross, "1000", "llm")
	}
	slip(A, "Example Works GmbH", "2026-01-01", "3000")
	slip(A, "Example Works GmbH", "2026-03-01", "3000")
	slip(A, "Example  works gmbh", "2026-03-01", "3000") // the same month again, another document
	slip(A, "Example Works GmbH", "2025-12-01", "2900")  // another year
	slip(B, "Other Employer AG", "2026-01-01", "4000")

	out, err := f.svc.Coverage(ctx, A, 2026)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Employers) != 1 {
		t.Fatalf("employers = %+v", out.Employers)
	}
	e := out.Employers[0]
	if e.Payslips != 3 || e.Months != 2 || len(e.Duplicates) != 1 || e.Duplicates[0].Month != "2026-03" ||
		len(e.Duplicates[0].DocumentIDs) != 2 || len(e.MissingMonths) != 1 || e.MissingMonths[0] != "2026-02" ||
		e.GrossFromSlips != "6000.00" || e.Certificate {
		t.Fatalf("employer = %+v", e)
	}
	// No payslip prints social insurance: every month is listed per contribution.
	if len(e.SVUnprinted["kv"]) != 2 || e.SVUnprinted["av"][1] != "2026-03" || e.SVFromSlips["rv"] != "0.00" {
		t.Fatalf("sv = %+v %+v", e.SVFromSlips, e.SVUnprinted)
	}
	if out.Stale != 3 || len(out.Fix) < 2 || out.Fix[0]["tool"] != "run_job" {
		t.Fatalf("coverage = %+v", out)
	}
	if ob, _ := f.svc.Coverage(ctx, B, 2026); len(ob.Employers) != 1 || ob.Employers[0].EmployerText != "Other Employer AG" {
		t.Fatalf("B's coverage = %+v", ob)
	}
	if _, err := f.svc.Coverage(ctx, A, 1999); err == nil {
		t.Fatal("bad year accepted")
	}
}

func TestRequestReparseCarriesYear(t *testing.T) {
	f := newFixture(t)
	if _, err := f.svc.RequestReparse(context.Background(), f.hh.A, 2026); err != nil {
		t.Fatal(err)
	}
	f.jobs.mu.Lock()
	defer f.jobs.mu.Unlock()
	last := f.jobs.args[len(f.jobs.args)-1]
	ra, ok := last.(ReparseArgs)
	if !ok || ra.Year != 2026 || ra.UserID != f.hh.A.UserID {
		t.Fatalf("queued %#v", last)
	}
}
