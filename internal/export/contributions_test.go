package export

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// namedSource is a Source that only has a name.
type namedSource string

func (n namedSource) Name() string                                                   { return string(n) }
func (namedSource) Export(context.Context, scope.Scope, Query, Sink) error           { return nil }
func (namedSource) Summaries(context.Context, scope.Scope, Query) ([]Summary, error) { return nil, nil }

// partsDB is a ModuleDB that is never asked.
type partsDB struct{}

func (partsDB) InScope(context.Context, scope.Scope, func(pgx.Tx) error) error { return nil }
func (partsDB) AsSystem(context.Context, string, func(pgx.Tx) error) error     { return nil }

func partsModule(t *testing.T) *Module {
	t.Helper()
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	jobs := &recordingInserter{}
	m, err := New(Deps{DB: partsDB{}, Publisher: events.NewOutbox(catalog, jobs, nil), Jobs: jobs, Blobs: blob.NewMemory(nil),
		Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func names[T interface{ Name() string }](xs []T) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = x.Name()
	}
	return out
}

// TestPartsRunByRank: the archive reads the parts by rank, ties in the order handed over, and the
// summaries of a part that has a source too in the same order.
func TestPartsRunByRank(t *testing.T) {
	m := partsModule(t)
	err := m.UseParts(
		Part{Rank: 30, Source: namedSource("tax"), Summaries: namedSource("tax-sheets")},
		Part{Rank: 10, Source: namedSource("finance")},
		Part{Rank: 120, Summaries: namedSource("binder")},
		Part{Rank: 20, Source: namedSource("subscriptions")},
		Part{Rank: 20, Source: namedSource("plugin")},
	)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := names(m.Sources()), []string{"finance", "subscriptions", "plugin", "tax"}; !slices.Equal(got, want) {
		t.Fatalf("sources %v, want %v", got, want)
	}
	var sums []string
	for _, s := range m.Summaries() {
		sums = append(sums, s.(namedSource).Name())
	}
	if want := []string{"tax-sheets", "binder"}; !slices.Equal(sums, want) {
		t.Fatalf("summaries %v, want %v", sums, want)
	}
	if got := names(m.svc.sources); !slices.Equal(got, names(m.Sources())) {
		t.Fatalf("the service reads %v", got)
	}
}

func TestPartsRefuseEmptyAndDuplicates(t *testing.T) {
	for name, tc := range map[string]struct {
		parts []Part
		want  string
	}{
		"empty":     {[]Part{{Rank: 5}}, "the part of rank 5 has neither a source nor summaries"},
		"duplicate": {[]Part{{Rank: 1, Source: namedSource("tax")}, {Rank: 2, Source: namedSource("tax")}}, `two parts name the source "tax"`},
	} {
		t.Run(name, func(t *testing.T) {
			if err := partsModule(t).UseParts(tc.parts...); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v, want %q", err, tc.want)
			}
		})
	}
}
