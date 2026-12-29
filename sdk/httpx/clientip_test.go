package httpx

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestParseTrustedProxies(t *testing.T) {
	d := MustTrustedProxies(DefaultTrustedProxies)
	for addr, want := range map[string]bool{
		"127.0.0.1": true, "::1": true, "10.1.2.3": true, "172.16.0.9": true, "172.31.255.255": true,
		"192.168.7.7": true, "fd12:3456::1": true, "::ffff:10.0.0.1": true, "fe80::1%eth0": false,
		"172.32.0.1": false, "8.8.8.8": false, "2001:db8::1": false, "203.0.113.9": false,
	} {
		a, ok := parseHop(addr)
		if !ok {
			t.Fatalf("parseHop(%q) failed", addr)
		}
		if got := d.Trusts(a); got != want {
			t.Errorf("default Trusts(%s) = %v, want %v", addr, got, want)
		}
	}
	single, err := ParseTrustedProxies(" 2001:db8::7 , 198.51.100.0/24 ")
	if err != nil {
		t.Fatal(err)
	}
	if !single.Trusts(netip.MustParseAddr("2001:db8::7")) || single.Trusts(netip.MustParseAddr("2001:db8::8")) ||
		!single.Trusts(netip.MustParseAddr("198.51.100.200")) || single.String() != "2001:db8::7/128,198.51.100.0/24" {
		t.Errorf("single = %s", single)
	}
	none, err := ParseTrustedProxies("none")
	if err != nil || none.Trusts(netip.MustParseAddr("127.0.0.1")) || none.String() != "none" {
		t.Errorf("none = %v, %v", none, err)
	}
	for _, bad := range []string{"", " , ", "10.0.0.0/33", "example.com", "10.0.0.1-10.0.0.9"} {
		if _, err := ParseTrustedProxies(bad); err == nil {
			t.Errorf("ParseTrustedProxies(%q) accepted", bad)
		}
	}
}

func TestResolveClientIP(t *testing.T) {
	trusted := MustTrustedProxies(DefaultTrustedProxies)
	tests := []struct {
		name string
		peer string
		xff  []string
		want string
	}{
		{"direct, no header", "203.0.113.9:4711", nil, "203.0.113.9"},
		{"untrusted peer forges the header", "203.0.113.9:4711", []string{"198.51.100.1"}, "203.0.113.9"},
		{"one trusted proxy", "10.0.0.5:80", []string{"203.0.113.9"}, "203.0.113.9"},
		{"client-sent hops left of the proxy's are not believed", "10.0.0.5:80", []string{"198.51.100.1, 203.0.113.9"}, "203.0.113.9"},
		{"two trusted proxies", "127.0.0.1:80", []string{"203.0.113.9, 10.0.0.5"}, "203.0.113.9"},
		{"headers repeated", "10.0.0.5:80", []string{"198.51.100.1", "203.0.113.9"}, "203.0.113.9"},
		{"client inside the network", "10.0.0.5:80", []string{"192.168.1.20"}, "192.168.1.20"},
		{"ipv6 client with port", "[::1]:80", []string{"[2001:db8::1]:443"}, "2001:db8::1"},
		{"garbage hop stops at the proxy", "10.0.0.5:80", []string{"203.0.113.9, unknown"}, "10.0.0.5"},
		{"trusted peer without header", "[fd00::5]:80", nil, "fd00::5"},
		{"mapped peer", "[::ffff:203.0.113.9]:1", []string{"198.51.100.1"}, "203.0.113.9"},
		{"no peer", "pipe", []string{"203.0.113.9"}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := trusted.Resolve(tc.peer, tc.xff); got != tc.want {
				t.Fatalf("Resolve(%q, %q) = %q, want %q", tc.peer, tc.xff, got, tc.want)
			}
		})
	}
	if got := (TrustedProxies{}).Resolve("10.0.0.5:80", []string{"203.0.113.9"}); got != "10.0.0.5" {
		t.Errorf("trusting nobody: %q", got)
	}
}

func TestClientAddrMiddleware(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	var seen []string
	h := ClientAddr(MustTrustedProxies("10.0.0.0/8"), logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, ClientIP(r))
	}))
	for _, c := range []struct{ peer, xff string }{
		{"10.0.0.5:80", "203.0.113.9"}, {"198.51.100.7:1", "203.0.113.9"}, {"198.51.100.8:1", "203.0.113.10"}, {"198.51.100.9:1", ""},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = c.peer
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	if strings.Join(seen, " ") != "203.0.113.9 198.51.100.7 198.51.100.8 198.51.100.9" {
		t.Fatalf("seen = %v", seen)
	}
	if n := strings.Count(logs.String(), "outside TRUSTED_PROXIES"); n != 1 {
		t.Errorf("warned %d times, want once:\n%s", n, logs.String())
	}

	// Without the middleware only the peer counts.
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.5:80"
	r.Header.Set("X-Forwarded-For", "203.0.113.9")
	if got := ClientIP(r); got != "10.0.0.5" {
		t.Errorf("ClientIP without ClientAddr = %q", got)
	}
	if _, ok := ClientIPFrom(r.Context()); ok {
		t.Error("ClientIPFrom outside ClientAddr")
	}
}
