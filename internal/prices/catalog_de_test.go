package prices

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

// germanData is the German pack's data folder in the repository.
const germanData = "../../packs/de/data"

// germanMerchants loads the German pack's merchants/ catalogues from the repository with the binary's kinds,
// under the paths the pack registry gives them ("merchants/merchants.yaml"). The core does not
// import packs (archtest); its tests read the pack's YAML as the registry would.
func germanMerchants() (*catalog.Set, error) {
	fsys := fstest.MapFS{}
	err := fs.WalkDir(os.DirFS(germanData), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !slices.ContainsFunc([]string{"merchants"}, func(dir string) bool {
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

// TestMain installs the German chains, as the start does for a German installation: the module's
// tests run on the German data loaded from YAML (roadmap K6).
func TestMain(m *testing.M) {
	set, err := germanMerchants()
	if err == nil {
		err = UseCatalogs(set)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "install the German chains:", err)
		os.Exit(2)
	}
	os.Exit(m.Run())
}
