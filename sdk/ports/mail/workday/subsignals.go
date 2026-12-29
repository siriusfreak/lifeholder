package workday

import (
	"strings"
)

// senderDomain is the registrable part of the address's domain («news.netflix.com» → «netflix.com»).
func senderDomain(addr string) string {
	_, dom, ok := strings.Cut(strings.ToLower(strings.TrimSpace(addr)), "@")
	if !ok {
		return ""
	}
	dom = strings.Trim(dom, ">. ")
	parts := strings.Split(dom, ".")
	if len(parts) > 2 {
		parts = parts[len(parts)-2:]
	}
	return strings.Join(parts, ".")
}
