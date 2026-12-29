package rent

import (
	"context"
	"errors"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestWithoutRentLaw: a household whose country has no rent law keeps its tenancies, their history,
// requests and statements, and gets no issue, no deadline, no to-do and no letter (ADR 0004 §5).
func TestWithoutRentLaw(t *testing.T) {
	for name, law := range map[string]regimes.Resolver[rentlaw.Law]{"nil": nil, "none": regimes.None[rentlaw.Law]()} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f := newFixture(t, at("2025-11-25"), func(d *Deps) { d.Law = law })
			a := f.hh.A
			// The figures of TestMPBTask and TestLeaseSharedEditingAndRequest: over every German cap.
			l := mustLease(t, f, a, LeaseInput{Title: "Wohnung", AreaM2: dp("60"), StartOn: dayPtr(day("2023-04-01")), StartRef: dp("10"),
				StartRent: dp("750"), MS: Mietspiegel{Mid: dp("10")}})
			// No reason either: every reason the APIs know is the German law's, and the web shows one as
			// "checked for Berlin only".
			if l.City != CityOther || l.MPB.Applies || l.MPB.Over || l.MPB.Reason != "" || len(l.MPB.Issues) != 0 || l.Outlook.Current == nil {
				t.Fatalf("lease %+v mpb %+v outlook %+v", l.Lease, l.MPB, l.Outlook)
			}
			rv, err := f.svc.AddRequest(ctx, a, l.ID, RequestInput{ReceivedOn: day("2025-11-20"), RequestedRent: decimal.NewFromInt(960)})
			if err != nil {
				t.Fatal(err)
			}
			if len(rv.Check.Issues) != 0 || rv.Check.Void || rv.Check.ReplyBy != nil || !rv.Check.Allowed.Equal(decimal.NewFromInt(960)) ||
				rv.Check.Current == nil || !rv.Check.Current.Equal(decimal.NewFromInt(750)) {
				t.Errorf("request check %+v", rv.Check)
			}
			doc := f.document(t, a, scope.Private)
			f.statements.by[a.UserID] = []SourceStatement{{DocumentID: doc, Title: "Betriebskostenabrechnung 2024", Text: sampleStatement,
				PeriodFrom: dayPtr(day("2024-01-01")), PeriodTo: dayPtr(day("2024-12-31")), ReceivedOn: dayPtr(day("2025-09-15"))}}
			if res := f.check(t, a); res.Statements != 1 {
				t.Fatalf("run %+v", res)
			}
			if open := f.tasks.open(a); len(open) != 0 {
				t.Errorf("to-dos without a law: %+v", open)
			}
			o := f.overview(t, a)
			if len(o.Statements) != 1 || len(o.Statements[0].Lines) != 0 || o.Statements[0].Check.HeatCut.IsPositive() ||
				len(o.Statements[0].Check.Flags) != 0 {
				t.Errorf("statement without a law %+v", o.Statements)
			}
			if _, err := f.svc.RequestLetter(ctx, a, rv.ID, LetterReject); !errors.Is(err, ErrInvalid) {
				t.Errorf("request letter: %v", err)
			}
			if _, err := f.svc.RuegeLetter(ctx, a, l.ID); !errors.Is(err, ErrInvalid) {
				t.Errorf("Rüge: %v", err)
			}
			if _, err := f.svc.StatementLetter(ctx, a, o.Statements[0].ID); !errors.Is(err, ErrInvalid) {
				t.Errorf("objection: %v", err)
			}
		})
	}
}

// TestCityFollowsTheRegion: under the German law a new tenancy, and a statement without one, are
// judged for the household's region: Berlin's Verordnungen and Betriebskostenspiegel only for a
// household in Berlin (ADR 0004 §5), the statement's view and its objection letter alike.
func TestCityFollowsTheRegion(t *testing.T) {
	for code, want := range map[string]string{"DE-BE": CityBerlin, "DE-BY": CityOther} {
		t.Run(code, func(t *testing.T) {
			r, ok := region.Lookup(code)
			if !ok {
				t.Fatalf("no region %s", code)
			}
			f := newFixture(t, at("2025-11-25"), func(d *Deps) { d.Regions = region.Fixed(r) })
			ctx, a := context.Background(), f.hh.A
			if l := mustLease(t, f, a, LeaseInput{Title: "Wohnung"}); l.City != want {
				t.Errorf("tenancy city %s, want %s", l.City, want)
			}
			st, err := f.svc.CreateStatement(ctx, a, StatementInput{Title: "BK 2024", PeriodFrom: dayPtr(day("2024-01-01")),
				PeriodTo: dayPtr(day("2024-12-31")), ReceivedOn: dayPtr(day("2025-09-15")), AreaM2: dp("60"),
				Lines: []CostLine{{Label: "Grundsteuer", Cat: CatGrundsteuer, Amount: decimal.NewFromInt(300)}}})
			if err != nil {
				t.Fatal(err)
			}
			law := f.svc.law(ctx, a)
			if bench := law.CheckStatement(st.Statement, want, st.AreaM2).Benchmark; st.Check.Benchmark != bench {
				t.Errorf("statement without a tenancy judged by %q, want %q", st.Check.Benchmark, bench)
			}
			o := f.overview(t, a)
			if len(o.Statements) != 1 || o.Statements[0].Check.Benchmark != st.Check.Benchmark {
				t.Errorf("overview %+v", o.Statements)
			}
		})
	}
}
