package permits

import (
	"context"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
)

// TestWithoutResidenceLaw: a household whose country has no residence law keeps its documents,
// people and trips; no document is read, no trip proposed, no settlement or naturalisation is
// assessed and the page cites nothing, while a passport still reminds of its renewal and the days
// abroad are counted without a limit (ADR 0004 §5).
func TestWithoutResidenceLaw(t *testing.T) {
	for name, law := range map[string]regimes.Resolver[residencelaw.Law]{"nil": nil, "none": regimes.None[residencelaw.Law]()} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, at(2026, 11, 21), func(d *Deps) { d.Law = law })
			ctx := context.Background()
			a := f.hh.A
			f.docs.by[a.UserID] = []SourceDocument{{ID: f.seedDocument(t, a), Title: "Ausweise", Text: bundle}}
			res, err := f.svc.Check(ctx, a)
			if err != nil {
				t.Fatal(err)
			}
			if res.Proposed != 0 {
				t.Errorf("documents read without a law: %+v", res)
			}
			o, err := f.svc.Overview(ctx, a)
			if err != nil {
				t.Fatal(err)
			}
			self := selfHolder(t, o)
			if self.Readiness.NE != nil || self.Readiness.Naturalisation != nil || self.Readiness.Abroad.LimitMonths != 0 ||
				len(o.Sources) != 0 {
				t.Errorf("legal results without a law: %+v sources %v", self.Readiness, o.Sources)
			}
			v, err := f.svc.AddDocument(ctx, a, DocumentInput{HolderID: self.ID, Kind: KindPassport, ExpiresOn: dp(2027, 3, 31)})
			if err != nil {
				t.Fatal(err)
			}
			if v.Title != "" || v.DueOn == nil || !v.DueOn.Equal(d(2026, 9, 30)) || v.State != StateExpiring {
				t.Errorf("passport without a law %+v", v)
			}
			// The renewal to-do names the document though it has no title.
			if _, err := f.svc.Check(ctx, a); err != nil {
				t.Fatal(err)
			}
			task, ok := f.tasks.open(a)["permits.renew:"+v.ID.String()+":2027-03-31"]
			if !ok || !(strings.HasPrefix(task.Title, "Passport") || strings.HasPrefix(task.Title, "Паспорт")) {
				t.Errorf("renewal to-do without a law: %+v (open %v)", task, f.tasks.open(a))
			}
			if r := f.svc.InitialReadiness(ctx, a); r.Abroad.LimitMonths != 0 {
				t.Errorf("initial readiness %+v", r)
			}
		})
	}
}
