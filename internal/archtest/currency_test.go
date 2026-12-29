package archtest

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// eurFilter is a comparison of a currency with the literal "EUR": the money views converted
// non-EUR amounts through fx/port instead (§9.53), so none of them may drop a booking or an
// account by its currency again.
var eurFilter = regexp.MustCompile(`Currency\s*[!=]=\s*"EUR"|"EUR"\s*[!=]=\s*\w+\.Currency`)

// TestMoneyViewsConvertCurrencies (§9.53 acceptance): no compute path of budget, net worth, the
// review or the forecast filters on Currency == "EUR" any more.
func TestMoneyViewsConvertCurrencies(t *testing.T) {
	for _, mod := range []string{"budget", "networth", "reports", "forecast"} {
		root := filepath.Join("..", mod)
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == "api" {
				return filepath.SkipDir
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for i, line := range strings.Split(string(b), "\n") {
				if eurFilter.MatchString(line) {
					t.Errorf("%s:%d filters on the currency instead of converting (fx/port): %s", path, i+1, strings.TrimSpace(line))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
