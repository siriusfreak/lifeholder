package emergency

import (
	"regexp"
	"strings"
	"unicode"
)

// The binder never holds a password, PIN or other credential (§9.39): register fields are an
// allowlist that has none, and text a person types (title, note, location, manual fields) is refused
// when it looks like one. A guard, not a proof: the UI says the same next to every text field.
//
// Saying where a credential is kept is what the binder is for ("Пароль — в 1Password", "Zugangsdaten:
// im Tresor", "TAN - per pushTAN-App"), so a labelled value is refused only when it does not start
// with such a pointer; a credential word followed by a number is refused either way.

// labelled matches "<credential word> : <value>" / "<credential word> – <value>"; group 3 is the value.
var labelled = regexp.MustCompile(`(?i)(^|[^\p{L}])(passw(?:or)?(?:t|d)s?|kennwort|pass ?phrase|пароль|парол[яеи]|pin(?:-?code|-?nummer)?|пин(?:-?код)?|puk|tan|otp|2fa|passcode|secret|секрет|token|токен|api[ _-]?key|seed ?phrase|mnemonic|recovery ?code|backup ?code|zugangsdaten|anmeldedaten|login|логин|credentials?|cvv|cvc)(?:\s*[:=]\s*|\s+[–—-]\s+)(\S+)`)

var secretPatterns = []*regexp.Regexp{
	// "PIN 1234", "пароль от сейфа 1234", "Tresor-Code 4711", "CVV: 123": a credential word and, a few
	// words on, a number of three or more digits.
	regexp.MustCompile(`(?i)(^|[^\p{L}])(passw(or)?(t|d)s?|kennwort|пароль|парол[яеи]|pin|пин|puk|cvv|cvc|tan|code|код|kombination|комбинаци[яи])([^\p{L}\d,.;\n][^\d,.;\n]{0,20}?|\s*)\d{3,}`),
	// A seed phrase: 12 or 24 lowercase words and nothing else.
	regexp.MustCompile(`^([a-z]{3,8} ){11}[a-z]{3,8}$|^([a-z]{3,8} ){23}[a-z]{3,8}$`),
	// A private key or token block.
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----|\b(sk|pk|ghp|xox[bp]|lhmcp)_[A-Za-z0-9]{16,}`),
}

// pointerWords start a value that says where or how the credential is found, not the credential.
var pointerWords = map[string]bool{
	// ru
	"в": true, "во": true, "на": true, "у": true, "лежит": true, "лежат": true, "хранится": true, "хранятся": true,
	"знает": true, "знают": true, "записан": true, "записана": true, "записаны": true, "см": true, "смотри": true,
	"через": true, "по": true, "под": true, "внутри": true, "там": true, "спросить": true, "спросите": true,
	// de
	"im": true, "in": true, "auf": true, "bei": true, "beim": true, "über": true, "per": true, "via": true,
	"liegt": true, "liegen": true, "siehe": true, "steht": true, "stehen": true, "kennt": true, "kennen": true,
	"unter": true, "mit": true, "hinter": true, "fragen": true,
	// en
	"at": true, "on": true, "with": true, "see": true, "kept": true, "stored": true, "by": true, "inside": true,
	"under": true, "ask": true, "known": true,
}

// pointsToLocation reports whether v (a labelled value) begins with a pointer word.
func pointsToLocation(v string) bool {
	w := strings.FieldsFunc(v, func(r rune) bool { return !unicode.IsLetter(r) })
	if len(w) == 0 || !unicode.IsLetter([]rune(v)[0]) {
		return false
	}
	return pointerWords[strings.ToLower(w[0])]
}

// LooksSecret reports whether s looks like it holds a credential.
func LooksSecret(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for _, m := range labelled.FindAllStringSubmatch(s, -1) {
		if !pointsToLocation(m[3]) {
			return true
		}
	}
	for _, p := range secretPatterns {
		if p.MatchString(s) {
			return true
		}
	}
	return false
}
