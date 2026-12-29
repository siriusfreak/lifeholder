package server

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

// TestVerifyPrivateRowsStayWithTheirOwner: every member section of a snapshot is computed in that
// member's own scope (ADR 0011 §3), so a private row shows in its owner's sections and nowhere
// else. On a three-member demo household, every object of a member's sections that is private
// belongs to that member, and the id of none of them appears, as a key or a value, in another
// member's sections. A snapshot computed in one scope for everybody, or on the system role, fails
// here.
func TestVerifyPrivateRowsStayWithTheirOwner(t *testing.T) {
	d := dbtest.New(t)
	env := demoEnv(t, d, "LIFEHOLDER_DEMO_MEMBERS", "3")
	getenv := func(k string) string { return env[k] }
	var seedOut bytes.Buffer
	if err := seedDemo(context.Background(), nil, getenv, &seedOut); err != nil {
		t.Fatalf("seed: %v\n%s", err, seedOut.String())
	}
	code, out, stderr := runVerify(t, getenv, "--at", time.Now().Format(time.DateOnly))
	if code != 0 {
		t.Fatalf("verify: exit %d\n%s", code, stderr)
	}
	tree, ok := mustTree(t, []byte(out)).(map[string]any)
	if !ok {
		t.Fatal("the snapshot is not an object")
	}
	households, _ := tree["households"].(map[string]any)
	if len(households) == 0 {
		t.Fatal("no household in the snapshot")
	}
	for hid, h := range households {
		hobj, _ := h.(map[string]any)
		members, _ := hobj["members"].(map[string]any)
		if len(members) != 3 {
			t.Fatalf("household %s: %d members, want 3", hid, len(members))
		}
		owner := map[string]string{} // private row id -> the member whose sections hold it
		for m, sections := range members {
			walkObjects(sections, func(obj map[string]any) {
				if obj["visibility"] != "private" {
					return
				}
				if o, ok := obj["owner_id"].(string); ok && o != m {
					t.Errorf("member %s: a private row of %s in their sections: %v", m, o, obj["id"])
				}
				if id, ok := obj["id"].(string); ok && id != "" {
					if prev, seen := owner[id]; seen && prev != m {
						t.Errorf("private row %s is in the sections of %s and of %s", id, prev, m)
					}
					owner[id] = m
				}
			})
		}
		if len(owner) == 0 {
			t.Fatalf("household %s: no private row in any member's sections; the test checks nothing", hid)
		}
		for m, sections := range members {
			walkStrings(sections, func(s string) {
				for id, o := range owner {
					if o != m && strings.Contains(s, id) {
						t.Errorf("member %s: %q names %s, a private row of %s", m, s, id, o)
					}
				}
			})
		}
	}
}

// walkObjects calls f for every object in a snapshot tree.
func walkObjects(v any, f func(map[string]any)) {
	switch v := v.(type) {
	case map[string]any:
		f(v)
		for _, c := range v {
			walkObjects(c, f)
		}
	case []any:
		for _, c := range v {
			walkObjects(c, f)
		}
	}
}

// walkStrings calls f for every object key and string value in a snapshot tree.
func walkStrings(v any, f func(string)) {
	switch v := v.(type) {
	case map[string]any:
		for k, c := range v {
			f(k)
			walkStrings(c, f)
		}
	case []any:
		for _, c := range v {
			walkStrings(c, f)
		}
	case string:
		f(v)
	}
}
