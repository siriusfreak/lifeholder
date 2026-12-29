package permits

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
)

var (
	reIdentity = regexp.MustCompile(`(?i)(aufenthaltstitel|art des titels|type of permit|passport|reisepass|` + scriptWords(passportWords) + `date of expiry|` +
		`gesundheitskarte|ablaufdatum|führerschein|driving licen|online-ausweisfunktion|pin-brief|fiktionsbescheinigung|` +
		`erlaubten aufenthalt)`)

	d3 = `(\d{2})[ ./](\d{2})[ ./](\d{4})`

	// Name fields: the eAT («NAMEN Vornamen/SURNAMES Forenames PETROV Ivan»), the eGK («3. Name X 4. Vornamen
	// Y»), a passport («Фамилия / Surname ПЕТРОВ / PETROV Имя / Given names ИВАН»).
	reNameEAT      = regexp.MustCompile(`(?i)(?:SURNAMES\s+Forenames|Vornamen\s*/\s*Forenames):?\s*([\p{L}' \-]+?)\s*(?:\.|GESCHLECHT|Geschlecht|SEX\b|$)`)
	reNameEGK      = regexp.MustCompile(`(?i)\b3\.\s*Name:?\s*([\p{L}\-]+)\.?\s*4\.\s*Vornamen:?\s*([\p{L}\-]+(?:\s[\p{L}\-]+)?)`)
	reNamePassport = regexp.MustCompile(`(?i)Surname:?\s*` + scriptName() + `([\p{L}\-]+)\.?\s*` + scriptLabel(givenNamesLabels) +
		`Given names:?\s*(?:([A-Z\-]+)\s*/\s*)?([\p{L}\-]+)`)
	reMRZ        = regexp.MustCompile(`\b([PIA])[<A-Z]([A-Z<]{3})([A-Z]+(?:<[A-Z]+)*)<<([A-Z]+(?:<[A-Z]+)*)<`)
	reSalutation = regexp.MustCompile(`Sehr geehrte[r]?\s+(?:Herr|Frau)\s+([\p{Lu}][\p{L}\-]+(?:\s[\p{Lu}][\p{L}\-]+)?)`)

	rePermitType = regexp.MustCompile(`(?i)ART DES TITELS\s*/\s*TYPE OF PERMIT:?\s*(BLAUE KARTE EU|NIEDERLASSUNGS-?\s?ERLAUBNIS|` +
		`AUFENTHALTSERLAUBNIS|ERLAUBNIS ZUM DAUERAUFENTHALT-EU|DAUERAUFENTHALT-EU)`)
	reCardExpiry  = regexp.MustCompile(`(?i)KARTE GÜLTIG BIS\s*/\s*CARD\s*EXPIRY:?\s*` + d3)
	reTitleUntil  = regexp.MustCompile(`(?i)TITEL GÜLTIG BIS:?\s*` + d3)
	reUnlimited   = regexp.MustCompile(`(?i)TITEL UNBEFRISTET`)
	reIssueEAT    = regexp.MustCompile(`(?i)AUSSTELLUNGSDATUM[^0-9]{0,60}?` + d3)
	reRemarks     = regexp.MustCompile(`(?i)ANMERKUNGEN\s*/\s*REMARKS:?\s*(\d{1,3}\s?[A-Z]?\s+ABS\.?\s*\d+(?:\s+S\.?\s*\d+)?(?:\s+NR\.?\s*\d+\s?[A-Z]?)?(?:\s+VAR\.?\s*\d+)?)`)
	reNationality = regexp.MustCompile(`(?i)STAATSANGEHÖRIGKEIT\s*/\s*NATIONALITY:?\s*([A-Z]{3})\b`)

	rePassportExpiry = regexp.MustCompile(`(?i)(?:Date of expiry` + scriptAlt(expiryLabels) + `)[^0-9]{0,40}?` + d3)
	rePassportIssue  = regexp.MustCompile(`(?i)Date of issue:?\s*` + d3)
	rePassportWord   = regexp.MustCompile(`(?i)(passport|reisepass|` + scriptWords(passportWords) + `\bP<[A-Z]{3})`)
	reIDCardWord     = regexp.MustCompile(`(?i)(personalausweis|identity card|carte d'identité)`)

	reEGKExpiry = regexp.MustCompile(`(?i)Ablaufdatum:?\s*(\d{2})/(\d{2})/(\d{4})`)

	reLicenceWord   = regexp.MustCompile(`(?i)(führerschein|driving licen[cs]e)`)
	reLicenceExpiry = regexp.MustCompile(`\b4b\.?\s*` + d3)
	reLicenceIssue  = regexp.MustCompile(`\b4a\.?\s*` + d3)

	rePINLetter    = regexp.MustCompile(`(?i)(PIN-Brief|PIN-Rücksetzbrief|Transport-PIN|Ihre (?:persönliche )?(?:Geheimnummer|PIN))`)
	rePINContext   = regexp.MustCompile(`(?i)(Aufenthaltstitel|\beAT\b|Online-Ausweisfunktion)`)
	reFiktion      = regexp.MustCompile(`(?i)(Fiktionsbescheinigung|Bescheinigung über die Wirkung der Antragstellung|Bestätigung des erlaubten Aufenthalt)`)
	reFiktionUntil = regexp.MustCompile(`(?i)(?:ist\s+)?bis\s+(?:zum\s+)?(\d{2})\.(\d{2})\.(\d{4})\s+gültig`)
	reLegalPlain   = regexp.MustCompile(`§\s*(\d{1,3}[a-z]?\s+Abs\.\s*\d+(?:\s+S\.\s*\d+)?(?:\s+Nr\.\s*\d+[a-z]?)?)\s+AufenthG`)
	reHealthIssuer = regexp.MustCompile(`(?i)(krankenkasse|\bBKK\b|\bAOK\b|\bIKK\b|barmer|\bDAK\b|\bTK\b|knappschaft|hkk)`)
)

type namePos struct {
	pos  int
	name string
}

// Parse reads the identity documents a source document holds. It never guesses a date: a field is
// taken only when its printed label is found.
// Parse implements residencelaw.Law: the German residence titles (eAT, Fiktionsbescheinigung, PIN letter), the
// Gesundheitskarte, the EU driving licence and passports and ID cards in a source document.
func (Law) Parse(d SourceDocument) []Candidate {
	text := d.Text
	if !reIdentity.MatchString(text) && !reIdentity.MatchString(d.Title) {
		return nil
	}
	names := nameAnchors(text)
	fallback := soleName(text, names)
	segments := segmentBounds(len(text), names)
	nameAt := func(pos int) string {
		n := ""
		for _, a := range names {
			if a.pos <= pos {
				n = a.name
			}
		}
		if n == "" {
			n = fallback
		}
		return n
	}
	segmentOf := func(pos int) string {
		for i := range len(segments) - 1 {
			if pos >= segments[i] && pos < segments[i+1] {
				return text[segments[i]:segments[i+1]]
			}
		}
		return text
	}
	var out []Candidate
	add := func(c Candidate) {
		for _, x := range out {
			if x.Key(d.ID) == c.Key(d.ID) {
				return
			}
		}
		out = append(out, c)
	}

	// Residence titles (eAT card).
	for _, m := range rePermitType.FindAllStringSubmatchIndex(text, -1) {
		seg := segmentOf(m[0])
		kind := permitKind(text[m[2]:m[3]])
		c := Candidate{Kind: kind, HolderHint: nameAt(m[0]), Country: "DEU", IssuedOn: firstDate(reIssueEAT, seg),
			ExpiresOn: firstDate(reCardExpiry, seg)}
		if kind.Settled() || reUnlimited.MatchString(seg) {
			c.Unlimited = kind.Settled()
		}
		if !c.Unlimited {
			c.TitleValidUntil = firstDate(reTitleUntil, seg)
			if c.TitleValidUntil == nil {
				c.TitleValidUntil = c.ExpiresOn
			}
		}
		if r := reRemarks.FindStringSubmatch(seg); r != nil {
			c.LegalBasis = legalBasis(r[1])
		}
		if c.ExpiresOn == nil && c.TitleValidUntil == nil && !c.Unlimited {
			continue
		}
		c.Title = kindTitle(kind)
		add(c)
	}

	// Passports and ID cards.
	for _, m := range rePassportExpiry.FindAllStringSubmatchIndex(text, -1) {
		seg := segmentOf(m[0])
		exp := dateAt(text, m)
		if exp == nil {
			continue
		}
		kind := KindPassport
		if reIDCardWord.MatchString(seg) && !rePassportWord.MatchString(seg) {
			kind = KindIDCard
		} else if !rePassportWord.MatchString(seg) && !rePassportWord.MatchString(d.Title) {
			continue
		}
		c := Candidate{Kind: kind, HolderHint: nameAt(m[0]), IssuedOn: firstDate(rePassportIssue, seg), ExpiresOn: exp,
			Country: mrzCountry(seg)}
		if c.Country == "" {
			c.Country = mrzCountry(text)
		}
		if c.Country == "" {
			if n := reNationality.FindStringSubmatch(text); n != nil {
				c.Country = strings.ToUpper(n[1])
			}
		}
		c.Title = kindTitle(kind)
		if c.Country != "" {
			c.Title += " " + c.Country
		}
		add(c)
	}

	// Gesundheitskarte (eGK / EHIC field 9).
	for _, m := range reEGKExpiry.FindAllStringSubmatchIndex(text, -1) {
		exp := dmyAt(text, m)
		if exp == nil {
			continue
		}
		title := kindTitle(KindHealthCard)
		if iss := strings.TrimSpace(d.Issuer); reHealthIssuer.MatchString(iss) {
			title += " " + firstIssuer(iss)
		}
		add(Candidate{Kind: KindHealthCard, HolderHint: nameAt(m[0]), ExpiresOn: exp, Country: "DEU", Title: residencelaw.Truncate(title, 200)})
	}

	// EU driving licence card (fields 4a / 4b).
	if reLicenceWord.MatchString(text) {
		for _, m := range reLicenceExpiry.FindAllStringSubmatchIndex(text, -1) {
			exp := dmyAt(text, m)
			if exp == nil {
				continue
			}
			seg := segmentOf(m[0])
			add(Candidate{Kind: KindDrivingLicence, HolderHint: nameAt(m[0]), ExpiresOn: exp, IssuedOn: firstDate(reLicenceIssue, seg),
				Country: "DEU", Title: kindTitle(KindDrivingLicence)})
		}
	}

	// Fiktionsbescheinigung / confirmation of the permitted stay while an application runs.
	if reFiktion.MatchString(text) {
		if m := reFiktionUntil.FindStringSubmatchIndex(text); m != nil {
			if until := dmyAt(text, m); until != nil {
				c := Candidate{Kind: KindFiktion, HolderHint: nameAt(m[0]), IssuedOn: residencelaw.CivilPtr(d.Date), ExpiresOn: until,
					TitleValidUntil: until, Country: "DEU", Title: kindTitle(KindFiktion)}
				if r := reLegalPlain.FindStringSubmatch(text); r != nil {
					c.LegalBasis = "§ " + strings.Join(strings.Fields(r[1]), " ") + " AufenthG"
				}
				add(c)
			}
		}
	}

	// eAT PIN letter (no expiry: kept so the PIN is found when the card is used online).
	if rePINLetter.MatchString(text) && rePINContext.MatchString(text) && len(out) == 0 {
		add(Candidate{Kind: KindPINLetter, HolderHint: fallback, IssuedOn: residencelaw.CivilPtr(d.Date), Country: "DEU", Title: kindTitle(KindPINLetter)})
	}
	return out
}

func permitKind(s string) Kind {
	u := strings.ToUpper(strings.Join(strings.Fields(s), " "))
	switch {
	case strings.HasPrefix(u, "BLAUE"):
		return KindBlueCard
	case strings.HasPrefix(u, "NIEDERLASSUNG"):
		return KindSettlementPermit
	case strings.Contains(u, "DAUERAUFENTHALT"):
		return KindEUPermanent
	}
	return KindResidencePermit
}

// kindTitle is the German name of the kind (the UI shows its own label; this is the stored title).
// KindTitle implements residencelaw.Law: the German title of a kind.
func (Law) KindTitle(k Kind) string { return kindTitle(k) }

func kindTitle(k Kind) string {
	switch k {
	case KindPassport:
		return "Reisepass"
	case KindIDCard:
		return "Personalausweis"
	case KindResidencePermit:
		return "Aufenthaltserlaubnis"
	case KindBlueCard:
		return "Blaue Karte EU"
	case KindSettlementPermit:
		return "Niederlassungserlaubnis"
	case KindEUPermanent:
		return "Erlaubnis zum Daueraufenthalt-EU"
	case KindFiktion:
		return "Fiktionsbescheinigung"
	case KindDrivingLicence:
		return "Führerschein"
	case KindPINLetter:
		return "PIN-Brief eAT"
	case KindHealthCard:
		return "Gesundheitskarte"
	}
	return ""
}

// legalBasis writes a remark like «18C ABS. 2 S. 1» or «30 ABS. 1 S. 1 NR. 3D VAR. 2» as a citation.
func legalBasis(s string) string {
	f := strings.Fields(strings.ToLower(s))
	var b strings.Builder
	b.WriteString("§ ")
	for i, w := range f {
		if i > 0 {
			b.WriteByte(' ')
		}
		switch strings.TrimSuffix(w, ".") {
		case "abs":
			b.WriteString("Abs.")
		case "s":
			b.WriteString("S.")
		case "nr":
			b.WriteString("Nr.")
		case "var":
			b.WriteString("Var.")
		default:
			b.WriteString(w)
		}
	}
	b.WriteString(" AufenthG")
	return residencelaw.Truncate(b.String(), 80)
}

func firstIssuer(s string) string {
	if i := strings.IndexAny(s, ";,"); i > 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

func firstDate(re *regexp.Regexp, s string) *time.Time {
	m := re.FindStringSubmatchIndex(s)
	if m == nil {
		return nil
	}
	return dmyAt(s, m)
}

// dateAt reads the day, month and year groups (the last three) of a match.
func dateAt(s string, m []int) *time.Time { return dmyAt(s, m) }

func dmyAt(s string, m []int) *time.Time {
	n := len(m)
	if n < 8 {
		return nil
	}
	d, _ := strconv.Atoi(s[m[n-6]:m[n-5]])
	mo, _ := strconv.Atoi(s[m[n-4]:m[n-3]])
	y, _ := strconv.Atoi(s[m[n-2]:m[n-1]])
	return mkDate(y, mo, d)
}

func mkDate(y, m, d int) *time.Time {
	if y < 1950 || y > 2100 || m < 1 || m > 12 || d < 1 || d > 31 {
		return nil
	}
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	if t.Day() != d {
		return nil
	}
	return &t
}

func mrzCountry(s string) string {
	m := reMRZ.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	c := strings.TrimRight(m[2], "<")
	switch {
	case c == "D":
		return "DEU"
	case len(c) == 3:
		return c
	}
	return ""
}

// nameAnchors are the name fields in text order.
func nameAnchors(text string) []namePos {
	var out []namePos
	for _, m := range reNameEAT.FindAllStringSubmatchIndex(text, -1) {
		f := strings.Fields(text[m[2]:m[3]])
		if len(f) >= 2 {
			// SURNAME Forenames: the surname is the upper-case part.
			out = append(out, namePos{m[0], personName(strings.Join(f[1:], " "), f[0])})
		}
	}
	for _, m := range reNameEGK.FindAllStringSubmatchIndex(text, -1) {
		out = append(out, namePos{m[0], personName(text[m[4]:m[5]], text[m[2]:m[3]])})
	}
	for _, m := range reNamePassport.FindAllStringSubmatchIndex(text, -1) {
		given := text[m[6]:m[7]]
		if m[4] >= 0 {
			given = text[m[4]:m[5]]
		}
		out = append(out, namePos{m[0], personName(given, text[m[2]:m[3]])})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].pos < out[j].pos })
	return out
}

// soleName is the one person a document names (anchors, MRZ, salutation), or "" when it names several
// or none.
func soleName(text string, anchors []namePos) string {
	seen := map[string]string{}
	add := func(n string) {
		if k := strings.Join(residencelaw.NameTokens(n), " "); k != "" {
			if _, ok := seen[k]; !ok {
				seen[k] = n
			}
		}
	}
	for _, a := range anchors {
		add(a.name)
	}
	for _, m := range reMRZ.FindAllStringSubmatch(text, -1) {
		add(personName(strings.ReplaceAll(m[4], "<", " "), strings.ReplaceAll(m[3], "<", " ")))
	}
	if len(seen) == 0 {
		for _, m := range reSalutation.FindAllStringSubmatch(text, -1) {
			add(personName(m[1], ""))
		}
	}
	// Several spellings of one person (Ivan Petrov / Ivan Sergeevich Petrov) are one.
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var groups [][]string
	for _, k := range keys {
		joined := false
		for i, g := range groups {
			if residencelaw.SameName(g[0], k) {
				groups[i] = append(g, k)
				joined = true
				break
			}
		}
		if !joined {
			groups = append(groups, []string{k})
		}
	}
	if len(groups) != 1 {
		return ""
	}
	return seen[groups[0][0]]
}

func segmentBounds(n int, anchors []namePos) []int {
	b := []int{0}
	for _, a := range anchors {
		if a.pos > b[len(b)-1] {
			b = append(b, a.pos)
		}
	}
	return append(b, n)
}

// personName writes «Given Surname» in title case (Latin; Cyrillic is transliterated).
func personName(given, surname string) string {
	var parts []string
	for _, w := range strings.Fields(residencelaw.Transliterate(given) + " " + residencelaw.Transliterate(surname)) {
		w = strings.Trim(w, ".,-")
		if w == "" {
			continue
		}
		r := []rune(strings.ToLower(w))
		r[0] = unicode.ToUpper(r[0])
		parts = append(parts, string(r))
	}
	return residencelaw.Truncate(strings.Join(parts, " "), 120)
}
