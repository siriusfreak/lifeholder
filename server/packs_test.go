package server

import (
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/pack"
)

// TestMain enables the German pack as the server's start does (pack.Startup), so region.Default()
// is DE-BE for the tests that build parts of the composition without newApp, whatever ran before
// them: the composition root links packs/de, whose regions are registered only when it is enabled.
// It also installs the pack's data catalogues (installCatalogs, bindCatalogs), as the start does.
func TestMain(m *testing.M) {
	set, err := pack.Enable([]string{"de"}, pack.Options{})
	if err == nil {
		err = errors.Join(installCatalogs(set), bindCatalogs(set))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "enable the German pack:", err)
		os.Exit(2)
	}
	os.Exit(m.Run())
}
