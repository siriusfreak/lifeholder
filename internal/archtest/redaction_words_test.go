package archtest

import (
	"bytes"
	"encoding/json"
	"io"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The core's redaction words (roadmap F10b): sdk/llm reads no file of the core, the core hands its
// language data in when lifeholder/data/lang loads. So every package of the core module (outside
// sdk/ and plugins/, which may not import it) that imports sdk/llm itself, its tests included,
// links data/lang too: its tests and every binary that links it redact the Russian labels as before
// the SDK became a module. (Nearly every package links sdk/llm through the host; the ones that
// import it are the ones that call it.)
func TestRedactionWordsLinked(t *testing.T) {
	llmPkg, langPkg := modulePrefix+"sdk/llm", modulePrefix+"data/lang"
	cmd := exec.Command("go", "list", "-e", "-json=ImportPath,Deps,Imports,TestImports,XTestImports", "github.com/siriusfreak/lifeholder/...")
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("go list: %v: %s", err, stderr.String())
	}
	dec := json.NewDecoder(&out)
	checked := 0
	for {
		var p struct {
			ImportPath                               string
			Deps, Imports, TestImports, XTestImports []string
		}
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if under(p.ImportPath, sdkPrefix) || strings.HasPrefix(p.ImportPath, pluginsPrefix) || p.ImportPath == langPkg ||
			!slices.Contains(slices.Concat(p.Imports, p.TestImports, p.XTestImports), llmPkg) {
			continue
		}
		checked++
		if !slices.Contains(slices.Concat(p.Deps, p.TestImports, p.XTestImports), langPkg) {
			t.Errorf("%s imports %s but does not link %s: import it (blank) so the core's redaction words are registered", p.ImportPath,
				llmPkg, langPkg)
		}
	}
	if checked == 0 {
		t.Fatal("no core package imports sdk/llm: the rule checks nothing")
	}
}
