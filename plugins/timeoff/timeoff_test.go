package timeoff

import (
	"slices"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
	"github.com/siriusfreak/lifeholder/sdk/ports/calendar"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

// TestPlugin builds the plugin alone: one time-off source named timeoff that reads exports, and
// feeds only on TIMEOFF_FEED_HOSTS; its key in the two source vocabularies; no egress, no tools.
func TestPlugin(t *testing.T) {
	b := plugintest.Build(t, Def(), plugintest.Options{})
	srcs := host.All[calendar.TimeOffSource](b.Graph)
	if len(srcs) != 1 || srcs[0].Name != ID || srcs[0].Source != calendar.Source(ID) || srcs[0].ParseFile == nil ||
		srcs[0].ParseFeed != nil || srcs[0].ReadAPI != nil {
		t.Fatalf("sources %+v", srcs)
	}
	v := b.Module.(*Module).Vocabulary()
	if len(v) != 2 || v[0].Set != calendar.SetEvidenceSource || v[1].Set != calendar.SetDaySource || v[0].Key != ID || v[1].Key != ID {
		t.Fatalf("vocabulary %+v", v)
	}
	plugintest.CheckEgress(t, b)
	plugintest.CheckTools(t, b, "testdata/tools.golden")

	b = plugintest.Build(t, Def(), plugintest.Options{Env: map[string]string{"TIMEOFF_FEED_HOSTS": "hr.example.org, ics.example.net"}})
	src := host.All[calendar.TimeOffSource](b.Graph)[0]
	if src.ParseFeed == nil || !slices.Equal(src.FeedHosts, []string{"hr.example.org", "ics.example.net"}) {
		t.Fatalf("with feed hosts: %+v", src)
	}
}

// The generic export reads an HR system's CSV: policy, dates, status.
func TestExport(t *testing.T) {
	src := Source(nil)
	fi, err := src.ParseFile("leave.csv", []byte("Type,Start date,End date,Status\nVacation,2026-03-02,2026-03-04,Approved\nSick,2026-04-01,2026-04-01,Approved\n"))
	if err != nil || len(fi.Leaves) != 2 || fi.Leaves[0].Kind != calendar.KindVacation || fi.Leaves[1].Kind != calendar.KindSick {
		t.Fatalf("export %+v %v", fi, err)
	}
}
