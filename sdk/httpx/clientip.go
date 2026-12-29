package httpx

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
)

// DefaultTrustedProxies is TRUSTED_PROXIES when unset: loopback and the private ranges, where a
// reverse proxy in the same host, cluster or LAN sits. A public install behind a proxy outside
// them (a cluster whose pods have global IPv6 addresses, a CDN) names its proxies itself.
const DefaultTrustedProxies = "127.0.0.0/8,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7"

// TrustedProxies are the peers whose X-Forwarded-For is believed (TRUSTED_PROXIES). The zero value
// trusts nobody: the client is always the TCP peer.
type TrustedProxies struct {
	prefixes []netip.Prefix
}

// ParseTrustedProxies reads a comma-separated list of CIDRs or single addresses; "none" trusts
// nobody (the app faces clients directly).
func ParseTrustedProxies(spec string) (TrustedProxies, error) {
	spec = strings.TrimSpace(spec)
	if strings.EqualFold(spec, "none") {
		return TrustedProxies{}, nil
	}
	var t TrustedProxies
	for raw := range strings.SplitSeq(spec, ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		var p netip.Prefix
		if strings.Contains(raw, "/") {
			var err error
			if p, err = netip.ParsePrefix(raw); err != nil {
				return TrustedProxies{}, fmt.Errorf("not a CIDR: %q", raw)
			}
		} else {
			a, err := netip.ParseAddr(raw)
			if err != nil {
				return TrustedProxies{}, fmt.Errorf("not an address or CIDR: %q", raw)
			}
			a = a.Unmap()
			p = netip.PrefixFrom(a, a.BitLen())
		}
		t.prefixes = append(t.prefixes, p.Masked())
	}
	if len(t.prefixes) == 0 {
		return TrustedProxies{}, fmt.Errorf("no CIDRs in %q (use none to trust no proxy)", spec)
	}
	return t, nil
}

// MustTrustedProxies is ParseTrustedProxies for constants (tests, DefaultTrustedProxies).
func MustTrustedProxies(spec string) TrustedProxies {
	t, err := ParseTrustedProxies(spec)
	if err != nil {
		panic(err)
	}
	return t
}

// Trusts reports whether a is one of the trusted proxies.
func (t TrustedProxies) Trusts(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	for _, p := range t.prefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// String is the list as TRUSTED_PROXIES spells it ("none" when empty).
func (t TrustedProxies) String() string {
	if len(t.prefixes) == 0 {
		return "none"
	}
	out := make([]string, len(t.prefixes))
	for i, p := range t.prefixes {
		out[i] = p.String()
	}
	return strings.Join(out, ",")
}

// Resolve is the client address of a request that came from peer (its RemoteAddr, host:port or a
// bare address) with the X-Forwarded-For values xff: walking from the peer leftwards through the
// header, the first address that is not a trusted proxy. A peer outside the list is the client
// whatever the header says, so nobody can choose their address by sending the header. When every
// hop is trusted (a client inside the private network), the leftmost one is the client; a hop that
// does not parse ends the walk at the trusted proxy that appended it. "" when peer is no address.
func (t TrustedProxies) Resolve(peer string, xff []string) string {
	cur, ok := parseHop(peer)
	if !ok {
		return ""
	}
	if !t.Trusts(cur) {
		return cur.String()
	}
	var hops []string
	for _, v := range xff {
		hops = append(hops, strings.Split(v, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		a, ok := parseHop(hops[i])
		if !ok {
			break
		}
		cur = a
		if !t.Trusts(a) {
			break
		}
	}
	return cur.String()
}

// parseHop reads an address as RemoteAddr or an X-Forwarded-For entry carries it: a bare address,
// host:port, or a bracketed IPv6 address with or without a port.
func parseHop(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return netip.Addr{}, false
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	a, err := netip.ParseAddr(strings.Trim(s, "[]"))
	if err != nil {
		return netip.Addr{}, false
	}
	return a.Unmap().WithZone(""), true
}

type clientIPKey struct{}

// ClientAddr resolves the client address of every request once (Resolve over the trusted
// proxies) and keeps it in the request context for ClientIP. It wraps the whole handler, so every
// module reads the same address. An X-Forwarded-For from an untrusted peer is ignored and logged
// once per process, as the hint that TRUSTED_PROXIES misses the proxy in front of the app.
func ClientAddr(t TrustedProxies, logger *slog.Logger) Middleware {
	var once sync.Once
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			xff := r.Header.Values("X-Forwarded-For")
			ip := t.Resolve(r.RemoteAddr, xff)
			if len(xff) > 0 && logger != nil {
				if peer, ok := parseHop(r.RemoteAddr); ok && !t.Trusts(peer) {
					once.Do(func() {
						logger.WarnContext(r.Context(), "X-Forwarded-For from a peer outside TRUSTED_PROXIES ignored: "+
							"the client address is the peer's", "peer", peer.String(), "trusted_proxies", t.String())
					})
				}
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), clientIPKey{}, ip)))
		})
	}
}

// ClientIP is the address of the person behind r: what ClientAddr resolved, else (a handler
// mounted without it, a test) the TCP peer. It never reads X-Forwarded-For itself. "" when unknown.
func ClientIP(r *http.Request) string { return ClientIPContext(r.Context(), r.RemoteAddr) }

// ClientIPContext is ClientIP for code that has the request's context and its peer address but no
// *http.Request (a Connect handler: connect.CallInfo's PeerAddr).
func ClientIPContext(ctx context.Context, peer string) string {
	if ip, ok := ClientIPFrom(ctx); ok {
		return ip
	}
	return TrustedProxies{}.Resolve(peer, nil)
}

// ClientIPFrom is the address ClientAddr resolved for the request ctx belongs to (a Connect
// handler's context is its HTTP request's); false outside a request it handled.
func ClientIPFrom(ctx context.Context) (string, bool) {
	ip, ok := ctx.Value(clientIPKey{}).(string)
	return ip, ok
}
