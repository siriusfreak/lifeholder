package jobctl

import (
	"strings"
	"testing"
)

func TestRunNote(t *testing.T) {
	for _, c := range []struct {
		res  Result
		want string
	}{
		{Result{Queued: true, JobIDs: []int64{1}}, "Queued; it runs"},
		{Result{Queued: true}, "no job ids"},
		{Result{Detail: map[string]any{"findings": 2}}, "Ran now"},
		{Result{}, "Nothing to run"},
		{Result{Queued: true, Deduplicated: true}, "already queued"},
	} {
		if got := runNote(c.res); !strings.Contains(got, c.want) {
			t.Errorf("runNote(%+v) = %q, want %q", c.res, got, c.want)
		}
	}
}
