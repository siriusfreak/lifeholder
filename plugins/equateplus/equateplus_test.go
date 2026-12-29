package equateplus

import (
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

// TestPlugin builds the plugin (always on, nothing to configure): it contributes the broker and
// registers its keys; it dials nothing.
func TestPlugin(t *testing.T) {
	b := plugintest.Build(t, Def(), plugintest.Options{})
	cs := host.Contributions[invest.BrokerSource](b.Graph)
	if len(cs) != 1 || cs[0].Value.Broker != invest.BrokerEquatePlus || cs[0].Value.Feed != nil || cs[0].Value.Statement != nil {
		t.Fatalf("contributions = %+v", cs)
	}
	if v := b.Module.(*Module).Vocabulary(); len(v) != 3 || v[0].Key != "equateplus" || v[1].Key != "equateplus_csv" {
		t.Fatalf("vocabulary %+v", v)
	}
	plugintest.CheckEgress(t, b)
	plugintest.CheckTools(t, b, "testdata/tools.golden")
}
