package rent

import "strings"

// fold lower-cases and spells umlauts out, so names match either spelling.
func fold(s string) string {
	s = strings.ToLower(s)
	return strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "−", "-").Replace(s)
}
