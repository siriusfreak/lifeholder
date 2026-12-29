package finance

import (
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
	// The subscription rules share the merchants/ folder; their kind must be declared to load it.
	_ "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
)

// germanData is the German pack's data folder in the repository. The core does not import packs
// (archtest); its tests read the pack's YAML as the pack registry would load it.
const germanData = "../../packs/de/data"

// germanCatalogs loads the German pack's finance/ and merchants/ catalogues from the repository with the binary's kinds,
// under the paths the pack registry gives them ("merchants/merchants.yaml"). The core does not
// import packs (archtest); its tests read the pack's YAML as the registry would.
func germanCatalogs() (*catalog.Set, error) {
	fsys := fstest.MapFS{}
	err := fs.WalkDir(os.DirFS(germanData), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !slices.ContainsFunc([]string{"finance", "merchants"}, func(dir string) bool {
			return strings.HasPrefix(p, dir+"/")
		}) {
			return err
		}
		b, err := fs.ReadFile(os.DirFS(germanData), p)
		fsys[p] = &fstest.MapFile{Data: b}
		return err
	})
	if err != nil {
		return nil, err
	}
	return catalog.Kinds.Load(fsys, "data/")
}

// TestMain installs the German catalogues, as the start does for a German installation: the
// module's tests run on the German data loaded from YAML (roadmap K6), and the statement formats of
// the official build's plugins (statement_formats_test.go, roadmap X7). Tests of the
// country-neutral catalogue install it themselves and put the German one back (useCatalogsFor).
func TestMain(m *testing.M) {
	set, err := germanCatalogs()
	if err == nil {
		err = UseCatalogs(set)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "install the German catalogues:", err)
		os.Exit(2)
	}
	formats, err := pluginFormats()
	if err == nil {
		err = UseStatementFormats(formats...)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "install the plugins' statement formats:", err)
		os.Exit(2)
	}
	os.Exit(m.Run())
}

// useCatalogsFor installs set for the rest of the test and the German catalogues after it.
func useCatalogsFor(t *testing.T, set *catalog.Set) {
	t.Helper()
	if err := UseCatalogs(set); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		de, err := germanCatalogs()
		if err == nil {
			err = UseCatalogs(de)
		}
		if err != nil {
			t.Fatal(err)
		}
	})
}
