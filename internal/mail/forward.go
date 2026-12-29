package mail

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/data/lang"
	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// Forwarded mail (ARCHITECTURE.md §9.73): a person forwards a booking or a confirmation to their own
// mailbox to record it. What counts is the forwarded message — its sender, its date and its text —
// not the forward. The plain-text body carries the forwarded header block in one of a few client
// formats:
//
//	Gmail:   ---------- Forwarded message ---------  / Weitergeleitete Nachricht / Пересылаемое сообщение
//	         From: Office <noreply@office.example>  Date: Wed, Mar 5, 2025 at 9:12 AM  Subject: …  To: …
//	Apple:   Begin forwarded message:  From: …  Subject: …  Date: 5 March 2025 at 09:12:33 CET  To: …
//	Outlook: -----Original Message----- (or none)  From: …  Sent: Wednesday, March 5, 2025 9:12 AM  To: …  Subject: …
//	         Von: …  Gesendet: Mittwoch, 5. März 2025 09:12  An: …  Betreff: …
//
// The markers, subject prefixes, header names and month names are language data
// (data/lang/<tag>/mail, ADR 0004 §3): see langCatalogs.

// forwarded is the forwarded message found in a body.
type forwarded struct {
	FromAddr string
	Subject  string
	// Date is the forwarded message's day (zero when the header block has none or it is unreadable).
	Date time.Time
	// Body is the text after the header block.
	Body string
}

var (
	headerLine = regexp.MustCompile(`^\s*>?\s*\*?([\p{L} -]{2,20}?)\*?\s*:\s*(.*)$`)
	emailAddr  = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+`)
)

// The forward markers, subject prefixes and header names of every language in data/lang (the
// readers take no household, so every language counts, as they did before the catalogues).
var (
	forwardMarker  = langMail.forwardMarker(nil)
	forwardSubject = langMail.forwardSubject(nil)
	// forwardKeys maps header names of the clients' blocks to the field they carry.
	forwardKeys = langMail.forwardKeys(nil)
)

// unwrapForward finds the forwarded message in a mail's body: after a client's forward marker, or
// (Outlook without a marker) at the first «From:/Von:» line followed by a date line when the
// subject says it is a forward. ok is false for an ordinary mail.
func unwrapForward(subject, body string) (forwarded, bool) {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	start := -1
	if loc := forwardMarker.FindStringIndex(body); loc != nil {
		start = strings.Count(body[:loc[1]], "\n") + 1
	} else if forwardSubject.MatchString(subject) {
		for i, l := range lines {
			if m := headerLine.FindStringSubmatch(l); m != nil && forwardKeys[strings.ToLower(strings.TrimSpace(m[1]))] == "from" {
				start = i
				break
			}
		}
	}
	if start < 0 || start > len(lines) {
		return forwarded{}, false
	}
	var f forwarded
	i, seen := start, 0
	for ; i < len(lines) && i < start+20; i++ {
		l := strings.TrimSpace(lines[i])
		if l == "" || l == ">" {
			if seen > 0 {
				break
			}
			continue
		}
		m := headerLine.FindStringSubmatch(lines[i])
		if m == nil {
			if seen > 0 {
				break
			}
			continue
		}
		field := forwardKeys[strings.ToLower(strings.TrimSpace(m[1]))]
		if field == "" {
			if seen > 0 {
				break
			}
			continue
		}
		seen++
		v := strings.TrimSpace(m[2])
		switch field {
		case "from":
			if f.FromAddr == "" {
				f.FromAddr = strings.ToLower(emailAddr.FindString(v))
			}
		case "date":
			if f.Date.IsZero() {
				if ds := findDates(v, time.Time{}); len(ds) > 0 {
					f.Date = ds[0].day
				}
			}
		case "subject":
			if f.Subject == "" {
				f.Subject = v
			}
		}
	}
	if seen < 2 || (f.FromAddr == "" && f.Date.IsZero()) {
		return forwarded{}, false
	}
	var b strings.Builder
	for _, l := range lines[i:] {
		b.WriteString(strings.TrimPrefix(strings.TrimPrefix(l, ">"), " "))
		b.WriteByte('\n')
	}
	f.Body = strings.TrimSpace(b.String())
	return f, true
}

// datedText is a date found in a text and where.
type datedText struct {
	day time.Time
	pos int
	end int
}

// monthNames maps the month names and abbreviations of every language in data/lang (lower case)
// to months.
var monthNames = langMail.monthNames(nil)

// The kit's date reader reads the month names of every language in data/lang: the module hands
// them in when it loads (the SDK reads no file of the core, roadmap F10b).
func init() { UseMonthNames(monthNames) }

// findDates returns the dates written in text, in order of appearance (FindDates, with the month
// names of every language in data/lang).
func findDates(text string, ref time.Time) []datedText {
	ds := FindDates(text, ref)
	out := make([]datedText, len(ds))
	for i, d := range ds {
		out[i] = datedText{day: d.Day, pos: d.Pos, end: d.End}
	}
	return out
}

// The language catalogues of mail (data/lang/<tag>/mail; ADR 0004 §3, ADR 0009 §1): what belongs
// to a language, not to a country.
//
//   - mail.forward: how a language's mail clients write a forward. An entry is one of a separator
//     marker (style dashed: «---------- Forwarded message ---------», the words between the dashes;
//     style line: a line of its own, «Begin forwarded message:»), a subject_prefix of a forward
//     («Fwd:», «WG:»), or a header name of the forwarded block with the field it carries (from,
//     date, subject, to). Markers and prefixes are RE2 fragments matched case-insensitively, without
//     capturing groups.
//   - mail.months: month names and abbreviations (lower case) with the month they name.
//   - mail.freemail: free mail providers a language's speakers use (also a pack kind, rules.go).
//
// They are embedded in the core (data/lang) and loaded with the package: a broken file stops the
// binary, naming the file and the entry, and the package's tests validate them.
var (
	forwardKind = catalog.Kind[forwardFile, *forwardFile]{ID: "mail.forward", Schema: 1, UniqueKeys: true,
		Check: checkForward}
	monthsKind = catalog.Kind[monthsFile, *monthsFile]{ID: "mail.months", Schema: 1, UniqueKeys: true,
		Check: checkMonths}
)

// forwardEntry is one entry of mail.forward: a marker, a subject prefix or a header name.
type forwardEntry struct {
	catalog.Entry `yaml:",inline"`
	Marker        string `yaml:"marker,omitempty"`
	Style         string `yaml:"style,omitempty"`
	SubjectPrefix string `yaml:"subject_prefix,omitempty"`
	Header        string `yaml:"header,omitempty"`
	Field         string `yaml:"field,omitempty"`
}

type forwardFile = catalog.File[forwardEntry, *forwardEntry]

// monthEntry is one month of mail.months.
type monthEntry struct {
	catalog.Entry `yaml:",inline"`
	Month         int      `yaml:"month"`
	Names         []string `yaml:"names"`
}

type monthsFile = catalog.File[monthEntry, *monthEntry]

// Marker styles and header fields of mail.forward.
const (
	markerDashed = "dashed"
	markerLine   = "line"
)

var headerFields = []string{"from", "date", "subject", "to"}

func checkForward(f *forwardFile) error {
	var errs []error
	for _, e := range f.Entries {
		n := 0
		for _, v := range []string{e.Marker, e.SubjectPrefix, e.Header} {
			if v != "" {
				n++
			}
		}
		fail := func(format string, args ...any) {
			errs = append(errs, fmt.Errorf("entry %q: "+format, append([]any{e.Key}, args...)...))
		}
		switch {
		case n != 1:
			fail("give exactly one of marker, subject_prefix and header")
		case e.Marker != "":
			if e.Style != markerDashed && e.Style != markerLine {
				fail("style %q is not dashed or line", e.Style)
			}
			if err := checkFragment(e.Marker); err != nil {
				fail("marker: %v", err)
			}
		case e.SubjectPrefix != "":
			if err := checkFragment(e.SubjectPrefix); err != nil {
				fail("subject_prefix: %v", err)
			}
		case e.Header != "":
			if e.Header != strings.ToLower(strings.TrimSpace(e.Header)) {
				fail("header %q is not trimmed lower case", e.Header)
			}
			if !slices.Contains(headerFields, e.Field) {
				fail("field %q is not one of %v", e.Field, headerFields)
			}
		}
		if e.Header == "" && (e.Field != "" || (e.Marker == "" && e.Style != "")) {
			fail("field belongs to a header, style to a marker")
		}
	}
	return errors.Join(errs...)
}

// checkFragment checks an RE2 fragment of an alternation: it compiles and captures nothing (the
// readers number their groups themselves).
func checkFragment(frag string) error {
	re, err := regexp.Compile(`(?i)(?:` + frag + `)`)
	if err != nil {
		return err
	}
	if re.NumSubexp() != 0 {
		return errors.New("a capturing group: use (?:...)")
	}
	return nil
}

func checkMonths(f *monthsFile) error {
	var errs []error
	for _, e := range f.Entries {
		if e.Month < 1 || e.Month > 12 {
			errs = append(errs, fmt.Errorf("entry %q: month %d", e.Key, e.Month))
		}
		if len(e.Names) == 0 {
			errs = append(errs, fmt.Errorf("entry %q: no names", e.Key))
		}
		for _, n := range e.Names {
			if n == "" || n != strings.ToLower(n) || strings.ContainsAny(n, " .\t") {
				errs = append(errs, fmt.Errorf("entry %q: name %q is not one lower-case word", e.Key, n))
			}
		}
	}
	return errors.Join(errs...)
}

// langCatalogs is mail's language data by language tag (the first folder of a file's path).
type langCatalogs struct {
	forward  map[string][]forwardEntry
	months   map[string][]monthEntry
	freemail []string
}

// langMail is the core's language data of mail, loaded with the package.
var langMail = mustLoadLang(lang.Mail)

func mustLoadLang(fsys fs.FS) langCatalogs {
	l, err := loadLang(fsys)
	if err != nil {
		panic("internal/mail: " + err.Error())
	}
	return l
}

// loadLang decodes and validates every <tag>/mail/*.yaml of fsys. A header name or a month name
// that two languages give with a different meaning is an error.
func loadLang(fsys fs.FS) (langCatalogs, error) {
	r := catalog.NewRegistry()
	r.Declare(forwardKind)
	r.Declare(monthsKind)
	r.Declare(freemailKind)
	s, err := r.Load(fsys, "data/lang/")
	if err != nil {
		return langCatalogs{}, err
	}
	l := langCatalogs{forward: map[string][]forwardEntry{}, months: map[string][]monthEntry{}}
	tag := func(p string) string { t, _, _ := strings.Cut(path.Clean(p), "/"); return t }
	for _, f := range s.Files(forwardKind.ID) {
		l.forward[tag(f.Path)] = append(l.forward[tag(f.Path)], f.Doc.(*forwardFile).Entries...)
	}
	for _, f := range s.Files(monthsKind.ID) {
		l.months[tag(f.Path)] = append(l.months[tag(f.Path)], f.Doc.(*monthsFile).Entries...)
	}
	for _, f := range s.Files(freemailKind.ID) {
		for _, e := range f.Doc.(*freemailFile).Entries {
			l.freemail = append(l.freemail, e.Key)
		}
	}
	fields := map[string]string{}
	for _, t := range l.tags(nil) {
		for _, e := range l.forward[t] {
			if prev, ok := fields[e.Header]; e.Header != "" && ok && prev != e.Field {
				return langCatalogs{}, fmt.Errorf("data/lang/%s: header %q is %s in another language, %s here", t, e.Header, prev, e.Field)
			}
			fields[e.Header] = e.Field
		}
	}
	months := map[string]int{}
	for _, t := range l.tags(nil) {
		for _, e := range l.months[t] {
			for _, n := range e.Names {
				if prev, ok := months[n]; ok && prev != e.Month {
					return langCatalogs{}, fmt.Errorf("data/lang/%s: month name %q is month %d in another language, %d here", t, n, prev, e.Month)
				}
				months[n] = e.Month
			}
		}
	}
	return l, nil
}

// tags lists the languages of langs that have mail data (nil: every language), sorted.
func (l langCatalogs) tags(langs []string) []string {
	all := slices.Sorted(maps.Keys(l.forward))
	for t := range l.months {
		if !slices.Contains(all, t) {
			all = append(all, t)
		}
	}
	slices.Sort(all)
	if langs == nil {
		return all
	}
	return slices.DeleteFunc(all, func(t string) bool { return !slices.Contains(langs, t) })
}

// forwardMarker is the regular expression of a forward's separator line in langs (nil: all).
func (l langCatalogs) forwardMarker(langs []string) *regexp.Regexp {
	var dashed, line []string
	for _, t := range l.tags(langs) {
		for _, e := range l.forward[t] {
			switch {
			case e.Marker != "" && e.Style == markerDashed:
				dashed = append(dashed, e.Marker)
			case e.Marker != "":
				line = append(line, e.Marker)
			}
		}
	}
	var alts []string
	if len(dashed) > 0 {
		alts = append(alts, `-{2,}\s*(?:`+strings.Join(dashed, "|")+`)\s*-{2,}`)
	}
	alts = append(alts, line...)
	if len(alts) == 0 {
		return neverRe
	}
	return regexp.MustCompile(`(?im)^[>\s]*(?:` + strings.Join(alts, "|") + `)\s*$`)
}

// forwardSubject is the regular expression of a forward's subject in langs (nil: all).
func (l langCatalogs) forwardSubject(langs []string) *regexp.Regexp {
	var alts []string
	for _, t := range l.tags(langs) {
		for _, e := range l.forward[t] {
			if e.SubjectPrefix != "" {
				alts = append(alts, e.SubjectPrefix)
			}
		}
	}
	if len(alts) == 0 {
		return neverRe
	}
	return regexp.MustCompile(`(?i)^\s*(?:\[[^\]]*\]\s*)?(?:` + strings.Join(alts, "|") + `)\s*:`)
}

// forwardKeys maps the header names of langs (nil: all) to the field they carry.
func (l langCatalogs) forwardKeys(langs []string) map[string]string {
	out := map[string]string{}
	for _, t := range l.tags(langs) {
		for _, e := range l.forward[t] {
			if e.Header != "" {
				out[e.Header] = e.Field
			}
		}
	}
	return out
}

// monthNames maps the month names of langs (nil: all) to their months.
func (l langCatalogs) monthNames(langs []string) map[string]time.Month {
	out := map[string]time.Month{}
	for _, t := range l.tags(langs) {
		for _, e := range l.months[t] {
			for _, n := range e.Names {
				out[n] = time.Month(e.Month)
			}
		}
	}
	return out
}

// monthAlternation is a capturing group of the month names of langs, longest first (an
// alternation takes the first that fits), for the date patterns of the payables reader.
func (l langCatalogs) monthAlternation(langs []string) string {
	names := slices.Collect(maps.Keys(l.monthNames(langs)))
	slices.SortFunc(names, func(a, b string) int {
		if d := len([]rune(b)) - len([]rune(a)); d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	for i, n := range names {
		names[i] = regexp.QuoteMeta(n)
	}
	return "(" + strings.Join(names, "|") + ")"
}
