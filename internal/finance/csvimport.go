package finance

import (
	"strings"
)

// cardDigits keeps the digits of a masked card account («-21004», «XXXX-XXXXXX-21004»): the last
// five at most.
func cardDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	d := b.String()
	if len(d) > 5 {
		d = d[len(d)-5:]
	}
	return d
}
