package share

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

func TestIPPrefix(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.77":          "203.0.113.0/24",
		"::ffff:198.51.100.9":   "198.51.100.0/24",
		"2001:db8:abcd:12::1":   "2001:db8:abcd::/48",
		"[2001:db8:abcd:12::1]": "2001:db8:abcd::/48",
		"garbage":               "",
		"":                      "",
	} {
		if got := ipPrefix(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "192.0.2.10:1234"
	if got := ClientPrefix(r); got != "192.0.2.0/24" {
		t.Errorf("peer: %q", got)
	}
	r.Header.Set("X-Forwarded-For", "1.2.3.4, 198.51.100.200")
	if got := ClientPrefix(r); got != "192.0.2.0/24" {
		t.Errorf("xff without a trusted proxy: %q", got)
	}
	var got string
	httpx.ClientAddr(httpx.MustTrustedProxies("192.0.2.0/24"), nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = ClientPrefix(r)
	})).ServeHTTP(httptest.NewRecorder(), r)
	if got != "198.51.100.0/24" {
		t.Errorf("xff behind a trusted proxy: %q", got)
	}
}

func TestTokenAndUnlock(t *testing.T) {
	tok, err := newToken()
	if err != nil || !tokenPattern.MatchString(tok) || len(hashToken(tok)) != 32 || tokenHint(tok) != tok[39:] {
		t.Fatalf("token %q %v", tok, err)
	}
	salt, hash, err := newPIN("4711")
	if err != nil || !checkPIN("4711", salt, hash) || checkPIN("4712", salt, hash) {
		t.Fatal("pin check")
	}
	id, now := uuid.New(), time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)
	v := unlockValue(id, hash, now)
	if !validUnlock(v, id, hash, now.Add(time.Hour)) {
		t.Fatal("fresh cookie refused")
	}
	if validUnlock(v, id, hash, now.Add(unlockTTL+time.Second)) || validUnlock(v, uuid.New(), hash, now) ||
		validUnlock(v, id, []byte("other pin hash"), now) || validUnlock("x", id, hash, now) {
		t.Fatal("bad cookie accepted")
	}
}

func TestRedactPath(t *testing.T) {
	var seenPath, seenToken string
	h := RedactPath(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seenPath, seenToken = r.URL.Path+"|"+r.RequestURI, r.Context().Value(tokenKey{}).(string)
	}))
	tok := strings.Repeat("a", 43)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/share/"+tok+"/files/x?y=1", nil))
	if seenPath != "/share/{token}/files/x|/share/{token}/files/x" || seenToken != tok {
		t.Fatalf("%q %q", seenPath, seenToken)
	}
}

func TestNormalizeAndNames(t *testing.T) {
	in := Input{Recipient: "  Kanzlei\tSchmidt ", Purpose: PurposeTax, Lang: "en", Documents: []uuid.UUID{uuid.Nil, uuid.Nil}}
	if err := in.normalize(); err != nil || in.Recipient != "Kanzlei Schmidt" || in.Days != DefaultDays ||
		in.Title != "Documents for the tax return" || len(in.Documents) != 1 {
		t.Fatalf("%+v %v", in, err)
	}
	for _, bad := range []Input{
		{Recipient: "x", Purpose: "spam", Documents: []uuid.UUID{uuid.Nil}},
		{Recipient: "x", Purpose: PurposeOther, Lang: "fr", Documents: []uuid.UUID{uuid.Nil}},
		{Recipient: "x", Purpose: PurposeOther, PIN: " 1234", Documents: []uuid.UUID{uuid.Nil}},
		{Recipient: "x", Purpose: PurposeOther, Summaries: []SummaryRef{{Kind: "mail", Key: "1"}}},
	} {
		if err := bad.normalize(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if got := fileName("Gehalt: Okt/2026.pdf", ".pdf"); got != "Gehalt Okt 2026.pdf" {
		t.Errorf("filename %q", got)
	}
	if got := fileName("///", ".jpg"); got != "dokument.jpg" {
		t.Errorf("filename %q", got)
	}
	if got := extension("scan", "image/jpeg"); got != ".jpg" {
		t.Errorf("ext %q", got)
	}
	b := Bundle{ExpiresAt: time.Unix(100, 0)}
	if b.Status(time.Unix(99, 0)) != StatusActive || b.Status(time.Unix(100, 0)) != StatusExpired {
		t.Error("status")
	}
}
