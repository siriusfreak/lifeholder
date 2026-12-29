package httpx

import (
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"
)

// Origins are the browser origins the app answers unsafe requests from (CSRFFor): PUBLIC_ORIGIN
// and the optional ALLOWED_ORIGINS (another name of the same installation, such as a LAN name
// next to the public one). Comparison is on the normalised form: lower-case scheme and host, the
// scheme's default port dropped, as browsers serialise the Origin header.
type Origins struct {
	list []string
}

// NewOrigins is the set of publicOrigin and extra; empty entries are skipped. An entry that is not
// a valid origin is kept as given (lower-cased) and matches only itself.
func NewOrigins(publicOrigin string, extra ...string) Origins {
	var o Origins
	for _, raw := range append([]string{publicOrigin}, extra...) {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		n, err := NormalizeOrigin(raw)
		if err != nil {
			n = strings.ToLower(strings.TrimSpace(raw))
		}
		if !slices.Contains(o.list, n) {
			o.list = append(o.list, n)
		}
	}
	return o
}

// Allows reports whether the Origin header value origin is one of o. "null" (a sandboxed frame,
// a privacy redirect) never is.
func (o Origins) Allows(origin string) bool {
	n, err := NormalizeOrigin(origin)
	if err != nil {
		return false
	}
	return slices.Contains(o.list, n)
}

// List is the normalised origins, PUBLIC_ORIGIN first.
func (o Origins) List() []string { return slices.Clone(o.list) }

// NormalizeOrigin returns scheme://host[:port] of an http(s) origin, lower-cased and without the
// scheme's default port; an origin with a path, query, fragment or user info is an error.
func NormalizeOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	switch {
	case err != nil:
		return "", errors.New("not a URL")
	case u.Scheme != "http" && u.Scheme != "https", u.Host == "":
		return "", errors.New("must be http(s)://host[:port]")
	case (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil || u.Opaque != "":
		return "", errors.New("must not have a path, query, fragment or user info")
	}
	scheme, host, port := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname()), u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host, nil
}
