package regimes_test

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"testing"

	"go.yaml.in/yaml/v3"

	// The ports that declare the kinds of finance/ and merchants/ (K6).
	_ "github.com/siriusfreak/lifeholder/internal/finance/port"
	_ "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/packs/de/data"
	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// TestMain declares a stand-in for every catalogue kind of the German data folder that no package
// of this test binary declares (the kinds K7 declares in the consuming modules, which a pack may not
// import), so that pack.Enable loads the whole folder as the start does. A stand-in reads a file's
// envelope only; packs/de's TestCatalogues and the modules' own tests check those files.
func TestMain(m *testing.M) {
	if err := declareStandIns(data.FS); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Exit(m.Run())
}

type standInFile struct {
	catalog.Header `yaml:",inline"`
	Entries        []standInEntry `yaml:"entries"`
	Rest           map[string]any `yaml:",inline"`
}

func (f *standInFile) CatalogEntries() []*catalog.Entry { return catalog.EntriesOf(f.Entries) }

type standInEntry struct {
	catalog.Entry `yaml:",inline"`
	Rest          map[string]any `yaml:",inline"`
}

func declareStandIns(fsys fs.FS) error {
	schemas := map[string]int{}
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".yaml" {
			return err
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		var h catalog.Header
		if err := yaml.Unmarshal(b, &h); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if _, declared := catalog.Kinds.Lookup(h.Catalog); !declared {
			schemas[h.Catalog] = h.Schema
		}
		return nil
	})
	for id, schema := range schemas {
		catalog.Declare(catalog.Kind[standInFile, *standInFile]{ID: id, Schema: schema})
	}
	return err
}
