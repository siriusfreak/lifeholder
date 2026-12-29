// Package netguard keeps outbound fetches of user-supplied URLs off internal networks: a dialer
// that refuses loopback, private, link-local, CGNAT, unspecified and multicast addresses at
// connect time (after DNS resolution, so a public name resolving inward is refused too).
//
// Stability: experimental
package netguard

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// ErrBlocked: the address the name resolved to is not a public unicast address.
var ErrBlocked = errors.New("netguard: address not allowed")

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// Public reports whether ip is a public unicast address (IPv4-mapped IPv6 judged as IPv4).
func Public(ip netip.Addr) bool {
	ip = ip.Unmap()
	switch {
	case !ip.IsValid(), ip.IsLoopback(), ip.IsPrivate(), ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast(),
		ip.IsInterfaceLocalMulticast(), ip.IsMulticast(), ip.IsUnspecified(), cgnat.Contains(ip):
		return false
	}
	if ip.Is4() && ip.As4()[0] == 0 { // 0.0.0.0/8
		return false
	}
	return true
}

// Control is a net.Dialer.Control that refuses non-public addresses.
func Control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: unparsable", ErrBlocked)
	}
	if !Public(ap.Addr()) {
		return ErrBlocked
	}
	return nil
}

// Transport is a clone of http.DefaultTransport whose dialer refuses non-public addresses and that
// uses no proxy (a proxy would dial on our behalf, past the check).
func Transport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	d := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: Control}
	t.DialContext = d.DialContext
	t.Proxy = nil
	return t
}
