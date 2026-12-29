package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRewriteImports(t *testing.T) {
	dir := t.TempDir()
	src := `package x

import (
	"fmt"

	commonv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/agent/v1/agentv1connect" // the service
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/commonplace/v1"
	"github.com/siriusfreak/lifeholder/sdk/zz"
)

var _ = fmt.Sprint
`
	want := `package x

import (
	"fmt"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/commonplace/v1"
	"github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1/agentv1connect" // the service
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/zz"
)

var _ = fmt.Sprint
`
	p := filepath.Join(dir, "a.go")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	moves := []ImportMap{
		{"github.com/siriusfreak/lifeholder/gen/go/lifeholder/common/v1", "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"},
		{"github.com/siriusfreak/lifeholder/gen/go/lifeholder/agent/v1", "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"},
	}
	res, err := RewriteImports([]string{dir}, moves)
	if err != nil {
		t.Fatal(err)
	}
	if res.Counts[p] != 2 {
		t.Fatalf("counts %v, want 2 in %s", res.Counts, p)
	}
	if err := res.Write(); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	if string(got) != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	again, err := RewriteImports([]string{dir}, moves)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Changed) != 0 {
		t.Errorf("a second run changes %v", again.Counts)
	}
}
