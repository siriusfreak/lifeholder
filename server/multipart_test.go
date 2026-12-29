package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/internal/calendar"
	"github.com/siriusfreak/lifeholder/internal/finance"
	"github.com/siriusfreak/lifeholder/internal/invest"
)

// Every operation the API specs declare as a multipart upload must pass the CSRF middleware's
// body check (the composed app's multipartPrefixes, module.MultipartRoutes): an upload route
// missing there answers 415 to the browser, as the upcoming-vests import and the HiBob file did.
func TestMultipartRoutesPassCSRF(t *testing.T) {
	multipartPrefixes := newE2E(t).app.multipartPrefixes
	files, err := filepath.Glob("../api/*.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("specs: %v %v", files, err)
	}
	pathRe := regexp.MustCompile(`^  (/[^:\s]*):\s*$`)
	found := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		path := ""
		for _, line := range strings.Split(string(b), "\n") {
			if m := pathRe.FindStringSubmatch(line); m != nil {
				path = m[1]
			}
			if !strings.Contains(line, "multipart/form-data") || path == "" {
				continue
			}
			found++
			full := "/api" + path
			ok := false
			for _, p := range multipartPrefixes {
				if strings.HasPrefix(full, p) {
					ok = true
				}
			}
			if !ok {
				t.Errorf("%s: %s takes multipart/form-data but is not in multipartPrefixes", filepath.Base(f), full)
			}
		}
	}
	if found == 0 {
		t.Fatal("no multipart operations found in the specs")
	}
	// Uploads outside the specs (ARCH-V2 §2.5: the file of an RPC goes up as multipart).
	for _, full := range []string{finance.UploadPath, invest.UploadPath, calendar.UploadPath} {
		ok := false
		for _, p := range multipartPrefixes {
			ok = ok || strings.HasPrefix(full, p)
		}
		if !ok {
			t.Errorf("%s takes multipart/form-data but is not in multipartPrefixes", full)
		}
	}
}
