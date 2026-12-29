package pdfops

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// A ToUnicode CMap of 4-byte bfranges, each expanding to 65536 codes, is bounded in entries and
// work however many ranges it has.
func TestParseCMapBounded(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("1 begincodespacerange <00000000> <ffffffff> endcodespacerange\n")
	sb.WriteString("400 beginbfrange\n")
	for i := range 400 {
		fmt.Fprintf(&sb, "<%04x0000> <%04xffff> <0041>\n", i, i)
	}
	sb.WriteString("endbfrange\n")
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	m, w := parseCMap([]byte(sb.String()))
	runtime.ReadMemStats(&after)
	if len(m) > maxCMapEntries {
		t.Errorf("%d entries", len(m))
	}
	if w != 4 {
		t.Errorf("width %d", w)
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 64<<20 {
		t.Errorf("allocated %d bytes", alloc)
	}

	// An ordinary CMap still reads.
	m, w = parseCMap([]byte("1 begincodespacerange <0000> <ffff> endcodespacerange\n" +
		"1 beginbfchar <0003> <00fc> endbfchar\n1 beginbfrange <0010> <0012> <0041> endbfrange\n"))
	if w != 2 || m["\x00\x03"] != "ü" || m["\x00\x12"] != "C" {
		t.Errorf("cmap %q width %d", m, w)
	}
}
