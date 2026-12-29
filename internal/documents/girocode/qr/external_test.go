package qr

import (
	"image/png"
	"os"
	"strings"
	"testing"
)

// The fixtures in ../testdata were made by an independent encoder (node-qrcode 1.5.4), so a
// layout mistake shared by Encode and the decoder cannot pass here.
func TestDecodeExternalFixtures(t *testing.T) {
	want := map[string]string{
		"epc_v1_utf8.png":       "Zahnarztpraxis Dr. Müller",
		"epc_v2_structured.png": "RF18539007547034",
		"epc_v2_latin1.png":     "Handwerk B\xe4cker",
		"url_level_h.png":       "https://example.org/rechnung/2026/117",
		"long_v10_q.png":        "Behandlung vom 01.11.2026",
	}
	for name, sub := range want {
		f, err := os.Open("../testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		got := Decode(img)
		if len(got) != 1 || !strings.Contains(string(got[0]), sub) {
			t.Errorf("%s: got %q", name, got)
		}
	}
}
