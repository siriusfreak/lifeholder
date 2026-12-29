package verify

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
)

var errTrailing = errors.New("verify: data after the JSON document")

// Kind is what happened to a value between snapshot A and snapshot B.
type Kind string

// Kinds of a difference.
const (
	Added   Kind = "added"   // only in B
	Removed Kind = "removed" // only in A
	Changed Kind = "changed" // in both, different
)

// Difference is one leaf that differs between two snapshots. Path is a JSON Pointer (RFC 6901:
// "/households/<id>/members/<id>/tax/2025/sheet/lines/3/value"). A key present on one side only
// is reported leaf by leaf, so an allowlist can name exactly the new fields; an empty object or
// array, or a value whose type changed, is one difference of its own.
type Difference struct {
	Path string `json:"path"`
	Kind Kind   `json:"kind"`
	From any    `json:"from,omitempty"` // A's value (changed, removed)
	To   any    `json:"to,omitempty"`   // B's value (changed, added)
}

// Load reads a snapshot file as a tree.
func Load(path string) (any, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	v, err := Read(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return v, nil
}

// Read decodes one snapshot (any JSON document) as a tree.
func Read(r io.Reader) (any, error) {
	v, err := decode(r)
	if err != nil {
		return nil, err
	}
	return Value(v), nil
}

// Diff lists the differences between a and b (trees as Value or Read return them), sorted by
// path. Numbers compare by value (1.50 equals 1.5).
func Diff(a, b any) []Difference {
	var out []Difference
	diff(&out, nil, a, b)
	slices.SortStableFunc(out, func(x, y Difference) int { return comparePaths(x.Path, y.Path) })
	return out
}

func diff(out *[]Difference, path []string, a, b any) {
	switch av := a.(type) {
	case map[string]any:
		if bv, ok := b.(map[string]any); ok {
			keys := make([]string, 0, len(av)+len(bv))
			for k := range av {
				keys = append(keys, k)
			}
			for k := range bv {
				if _, ok := av[k]; !ok {
					keys = append(keys, k)
				}
			}
			slices.Sort(keys)
			for _, k := range keys {
				x, inA := av[k]
				y, inB := bv[k]
				p := append(slices.Clip(path), k)
				switch {
				case !inB:
					leaves(out, p, Removed, x)
				case !inA:
					leaves(out, p, Added, y)
				default:
					diff(out, p, x, y)
				}
			}
			return
		}
	case []any:
		if bv, ok := b.([]any); ok {
			for i := range max(len(av), len(bv)) {
				p := append(slices.Clip(path), strconv.Itoa(i))
				switch {
				case i >= len(bv):
					leaves(out, p, Removed, av[i])
				case i >= len(av):
					leaves(out, p, Added, bv[i])
				default:
					diff(out, p, av[i], bv[i])
				}
			}
			return
		}
	}
	if !scalarEqual(a, b) {
		*out = append(*out, Difference{Path: Pointer(path), Kind: Changed, From: a, To: b})
	}
}

// leaves reports every leaf of v under path as kind.
func leaves(out *[]Difference, path []string, kind Kind, v any) {
	emit := func() {
		d := Difference{Path: Pointer(path), Kind: kind}
		if kind == Removed {
			d.From = v
		} else {
			d.To = v
		}
		*out = append(*out, d)
	}
	switch x := v.(type) {
	case map[string]any:
		if len(x) == 0 {
			emit()
			return
		}
		for k, y := range x {
			leaves(out, append(slices.Clip(path), k), kind, y)
		}
	case []any:
		if len(x) == 0 {
			emit()
			return
		}
		for i, y := range x {
			leaves(out, append(slices.Clip(path), strconv.Itoa(i)), kind, y)
		}
	default:
		emit()
	}
}

// scalarEqual compares two leaves: numbers by value, everything else by type and value. A
// container on either side is never equal to a leaf.
func scalarEqual(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		if x == y {
			return true
		}
		dx, errX := decimal.NewFromString(string(x))
		dy, errY := decimal.NewFromString(string(y))
		return errX == nil && errY == nil && dx.Equal(dy)
	case string:
		y, ok := b.(string)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	case nil:
		return b == nil
	}
	return false
}

// Pointer joins path segments into a JSON Pointer ("" is the whole document).
func Pointer(segs []string) string {
	var b strings.Builder
	for _, s := range segs {
		b.WriteByte('/')
		b.WriteString(escaper.Replace(s))
	}
	return b.String()
}

var (
	escaper   = strings.NewReplacer("~", "~0", "/", "~1")
	unescaper = strings.NewReplacer("~1", "/", "~0", "~")
)

// Segments splits a JSON Pointer into its unescaped segments.
func Segments(p string) ([]string, error) {
	if p == "" {
		return nil, nil
	}
	if !strings.HasPrefix(p, "/") {
		return nil, fmt.Errorf("verify: path %q does not start with /", p)
	}
	parts := strings.Split(p[1:], "/")
	for i, s := range parts {
		parts[i] = unescaper.Replace(s)
	}
	return parts, nil
}

// comparePaths orders pointers segment by segment, numbers numerically (lines/2 before lines/10).
func comparePaths(a, b string) int {
	as, _ := Segments(a)
	bs, _ := Segments(b)
	for i := range min(len(as), len(bs)) {
		if as[i] == bs[i] {
			continue
		}
		ai, errA := strconv.Atoi(as[i])
		bi, errB := strconv.Atoi(bs[i])
		if errA == nil && errB == nil && ai != bi {
			return cmp.Compare(ai, bi)
		}
		return strings.Compare(as[i], bs[i]) // also "07" and "7": a consistent order
	}
	return len(as) - len(bs)
}

// text is a value as an allowlist's regular expressions see it: a string as itself, anything else
// as compact JSON (null for nil).
func text(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	return strings.TrimSuffix(b.String(), "\n")
}
