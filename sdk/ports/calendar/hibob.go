package calendar

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
)

// Leave is one approved absence.
type Leave struct {
	// Ref is stable across re-imports: the feed event's UID, or a hash of an export row's policy,
	// dates and part of day.
	Ref      string
	Kind     Kind
	From, To time.Time // dates, inclusive
	HalfDay  bool
	// Label is the policy or the feed event's title (private like the calendar).
	Label string
}

// ErrBadFile: an export that is neither a readable CSV nor an XLSX with the expected columns.
var ErrBadFile = errors.New("calendar: not a HiBob time-off export")

var (
	policySick  = regexp.MustCompile(`(?i)(sick|illness|krank|arbeitsunf(ä|ae)hig|\bau\b|больнич|болезн|child sick|kind krank)`)
	policyHome  = regexp.MustCompile(`(?i)(work(ing)? from home|home ?office|remote|mobiles arbeiten|mobile arbeit|\bwfh\b|удал(ё|е)нк)`)
	policyTrip  = regexp.MustCompile(`(?i)(business trip|dienstreise|gesch(ä|ae)ftsreise|work travel|командировк)`)
	policyPub   = regexp.MustCompile(`(?i)(public holiday|bank holiday|feiertag|company holiday|birthday|geburtstag)`)
	notApproved = regexp.MustCompile(`(?i)(pending|requested|awaiting|declined|rejected|cancel|withdrawn|beantragt|ausstehend|abgelehnt|storniert|zurückgezogen)`)
	halfDayRe   = regexp.MustCompile(`(?i)(half[- ]day|halber tag|halbtag|0[.,]5\s*(d|days?|tage?)\b|\(\s*(am|pm)\s*\)|\b(am|pm) only|morning|afternoon|vormittag|nachmittag|полдня)`)
	// policyOff is a leave that is neither vacation nor sick (checked before the vacation words:
	// «Sonderurlaub», «unbezahlter Urlaub» are off, not vacation).
	policyOff = regexp.MustCompile(`(?i)(parental|maternity|paternity|unpaid|special leave|sabbatical|sonderurlaub|unbezahlt|elternzeit|mutterschutz|bildungsurlaub|декрет|без сохранения)`)
	// policyVacRe is a vacation-like policy name; any other leave is off.
	policyVacRe = regexp.MustCompile(`(?i)(holiday|vacation|annual|\bpto\b|paid time off|urlaub|erholung|vacances|cong[ée]s? pay|vacaciones|ferie|отпуск)`)
	// portionHalf / portionAM / portionPM read a part of day (an export's portion column, a
	// requestPeriod's suffix): «All day» / «Full day» / empty is not half.
	portionHalf = regexp.MustCompile(`(?i)(morning|afternoon|half|hälfte|halbtag|halber tag|\bam\b|\bpm\b|vormittag|nachmittag|первая|вторая|полдня|половин)`)
	portionAM   = regexp.MustCompile(`(?i)(morning|\bam\b|vormittag|first|erste|первая)`)
	portionPM   = regexp.MustCompile(`(?i)(afternoon|\bpm\b|nachmittag|second|zweite|вторая)`)
)

// hibobPortion normalises a part of day for a ref: "" (a full day: empty, «All day», «Full day»),
// "morning", "afternoon" or "half".
func hibobPortion(s string) string {
	if !portionHalf.MatchString(s) {
		return ""
	}
	switch {
	case portionAM.MatchString(s):
		return "morning"
	case portionPM.MatchString(s):
		return "afternoon"
	}
	return "half"
}

// HiBobPolicyKey is the policy part of a ref: case-folded, spaces collapsed.
func HiBobPolicyKey(policy string) string {
	return strings.ToLower(strings.Join(strings.Fields(policy), " "))
}

// HiBobRef is the ref of one HiBob request shared by the export and a session sync (origin file,
// timeoff_session.go): the policy key, the first and last day and, for a single half day, its part
// of day ("half" when unknown). A range's ref has no portion; its half first/last days are split
// off by SplitHalfDays.
func HiBobRef(policy string, from, to time.Time, half bool, portion string) string {
	p := ""
	if half && from.Equal(to) {
		if p = hibobPortion(portion); p == "" {
			p = "half"
		}
	}
	return hashRef("", HiBobPolicyKey(policy), from.Format(time.DateOnly), to.Format(time.DateOnly), p)
}

// HiBobKind maps a HiBob policy name (export and sync alike): sick → sick, work from home → home
// office, business trip → trip, public holiday/birthday → nothing, parental/unpaid/special leave →
// off, vacation-like (Holiday, Vacation, PTO, Urlaub, …) → vacation, anything else → off.
func HiBobKind(policy string) (Kind, bool) {
	k, ok := policyKind(policy)
	if !ok || k != KindVacation {
		return k, ok
	}
	if policyOff.MatchString(policy) || !policyVacRe.MatchString(policy) {
		return KindOff, true
	}
	return KindVacation, true
}

// policyKind maps a HiBob policy (or a feed title) to a day kind; ok is false for what does not
// mark a working day (a public holiday the calendar already knows, a birthday).
func policyKind(policy string) (Kind, bool) {
	switch {
	case policyPub.MatchString(policy):
		return "", false
	case policySick.MatchString(policy):
		return KindSick, true
	case policyHome.MatchString(policy):
		return KindHomeOffice, true
	case policyTrip.MatchString(policy):
		return KindBusinessTrip, true
	}
	return KindVacation, true
}

func hashRef(prefix string, parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return prefix + hex.EncodeToString(h[:16])
}

// IsHalfDayPortion reports whether a part of day (an export's portion column, a request period's
// suffix such as «(afternoon)») is half a day; «All day», «Full day» and "" are not.
func IsHalfDayPortion(s string) bool { return portionHalf.MatchString(s) }

// SplitHalfDays turns a request with a half first and/or last day into its full days plus half-day
// rows (refs derived from the request's); a single half day is one half-day row under the
// request's ref.
func SplitHalfDays(l Leave, startHalf, endHalf bool) []Leave {
	if l.From.Equal(l.To) {
		l.HalfDay = startHalf || endHalf
		return []Leave{l}
	}
	var out []Leave
	full := l
	if startHalf {
		h := l
		h.Ref, h.To, h.HalfDay = hashRef("", l.Ref, "start-half"), l.From, true
		out = append(out, h)
		full.From = full.From.AddDate(0, 0, 1)
	}
	if endHalf {
		h := l
		h.Ref, h.From, h.HalfDay = hashRef("", l.Ref, "end-half"), l.To, true
		out = append(out, h)
		full.To = full.To.AddDate(0, 0, -1)
	}
	if !full.To.Before(full.From) {
		out = append([]Leave{full}, out...)
	}
	return out
}

// ParseICS reads a calendar feed: every VEVENT that is not cancelled or tentative becomes a Leave
// (all-day DTEND is exclusive; a timed event is the Berlin days it touches and half a day when it
// lasts under six hours on one day). The UID is the ref (hashed when long).
func ParseICS(data []byte) ([]Leave, error) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	if !strings.Contains(text, "BEGIN:VCALENDAR") {
		return nil, fmt.Errorf("%w: not a calendar feed", ErrBadFile)
	}
	// Unfold continuation lines (RFC 5545 §3.1).
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if (strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t")) && len(lines) > 0 {
			lines[len(lines)-1] += l[1:]
			continue
		}
		lines = append(lines, strings.TrimRight(l, "\r"))
	}
	var out []Leave
	var ev map[string]icsProp
	for _, l := range lines {
		switch {
		case l == "BEGIN:VEVENT":
			ev = map[string]icsProp{}
		case l == "END:VEVENT":
			if ev != nil {
				if lv, ok := leaveOfEvent(ev); ok {
					out = append(out, lv)
				}
			}
			ev = nil
		case ev != nil:
			name, p := parseProp(l)
			if _, dup := ev[name]; name != "" && !dup {
				ev[name] = p
			}
		}
	}
	return out, nil
}

type icsProp struct {
	params map[string]string
	value  string
}

func parseProp(l string) (string, icsProp) {
	i := strings.IndexByte(l, ':')
	if i < 0 {
		return "", icsProp{}
	}
	head, value := l[:i], l[i+1:]
	parts := strings.Split(head, ";")
	p := icsProp{params: map[string]string{}, value: value}
	for _, kv := range parts[1:] {
		if k, v, ok := strings.Cut(kv, "="); ok {
			p.params[strings.ToUpper(k)] = strings.Trim(v, `"`)
		}
	}
	return strings.ToUpper(parts[0]), p
}

func icsUnescape(s string) string {
	r := strings.NewReplacer(`\n`, " ", `\N`, " ", `\,`, ",", `\;`, ";", `\\`, `\`)
	return strings.TrimSpace(r.Replace(s))
}

// icsTime reads a DTSTART/DTEND: a date (all day) or a date-time (UTC, with TZID, or floating =
// Berlin).
func icsTime(p icsProp) (t time.Time, allDay, ok bool) {
	v := strings.TrimSpace(p.value)
	if p.params["VALUE"] == "DATE" || len(v) == 8 {
		d, err := time.Parse("20060102", v)
		return d, true, err == nil
	}
	loc := Berlin
	if tz := p.params["TZID"]; tz != "" {
		if l, err := time.LoadLocation(tz); err == nil {
			loc = l
		}
	}
	if strings.HasSuffix(v, "Z") {
		d, err := time.Parse("20060102T150405Z", v)
		return d, false, err == nil
	}
	d, err := time.ParseInLocation("20060102T150405", v, loc)
	return d, false, err == nil
}

func leaveOfEvent(ev map[string]icsProp) (Leave, bool) {
	switch strings.ToUpper(strings.TrimSpace(ev["STATUS"].value)) {
	case "CANCELLED", "TENTATIVE":
		return Leave{}, false
	}
	summary := icsUnescape(ev["SUMMARY"].value)
	desc := icsUnescape(ev["DESCRIPTION"].value)
	if notApproved.MatchString(summary) {
		return Leave{}, false
	}
	// Feed titles need not name the policy («Out of office»), so an unknown title stays vacation;
	// a title naming an off policy (parental, unpaid, special leave) maps like the export and sync.
	kind, ok := policyKind(summary + " " + desc)
	if !ok {
		return Leave{}, false
	}
	if kind == KindVacation && policyOff.MatchString(summary+" "+desc) {
		kind = KindOff
	}
	start, allDay, ok := icsTime(ev["DTSTART"])
	if !ok {
		return Leave{}, false
	}
	lv := Leave{Kind: kind, Label: truncate(summary, 120)}
	if allDay {
		lv.From, lv.To = start, start
		if end, _, ok := icsTime(ev["DTEND"]); ok && end.After(start) {
			lv.To = end.AddDate(0, 0, -1)
		}
		lv.HalfDay = lv.From.Equal(lv.To) && halfDayRe.MatchString(summary)
	} else {
		end, _, ok := icsTime(ev["DTEND"])
		if !ok || !end.After(start) {
			end = start.Add(time.Hour)
		}
		lv.From, lv.To = DayOf(start), DayOf(end.Add(-time.Second))
		lv.HalfDay = lv.From.Equal(lv.To) && (end.Sub(start) < 6*time.Hour || halfDayRe.MatchString(summary))
	}
	if lv.To.Before(lv.From) || lv.To.Sub(lv.From) > 400*24*time.Hour {
		return Leave{}, false
	}
	uid := strings.TrimSpace(ev["UID"].value)
	if uid == "" {
		uid = hashRef("", summary, lv.From.Format(time.DateOnly), lv.To.Format(time.DateOnly))
	}
	if len(uid) > 200 || !utf8.ValidString(uid) {
		uid = hashRef("", uid)
	}
	lv.Ref = uid
	return lv, true
}

// FileImport is what an export held.
type FileImport struct {
	Leaves []Leave
	// Rows is the number of data rows; Skipped were not approved, not a working-day policy or
	// unreadable; Gone are refs of rows now cancelled or declined (an earlier import's row goes),
	// never one an approved row of the same export also has.
	Rows, Skipped int
	Gone          []string
}

// Column synonyms of the «My time off» export (English and German UI).
var exportColumns = map[string][]string{
	"policy":   {"policy type", "policy", "type", "time off type", "time off policy", "leave type", "abwesenheitsart", "art", "richtlinie", "abwesenheitstyp"},
	"start":    {"start date", "start", "from", "first day", "startdatum", "beginn", "von", "erster tag"},
	"end":      {"end date", "end", "to", "last day", "enddatum", "ende", "bis", "letzter tag"},
	"duration": {"duration", "amount", "total", "days", "total days", "dauer", "anzahl", "tage", "menge"},
	"status":   {"status", "request status", "state", "approval status", "genehmigungsstatus"},
	"portion":  {"start portion", "start date portion", "day portion", "portion", "part of day", "start part", "tagesanteil", "tageshälfte"},
	"endpart":  {"end portion", "end date portion", "end part", "end part of day"},
	"unit":     {"unit", "units", "einheit"},
}

// ParseExport reads a HiBob time-off export: XLSX (first sheet) or CSV (comma, semicolon or tab).
// The header row is the first row naming a policy, a start and an end column.
func ParseExport(filename string, data []byte) (FileImport, error) {
	var rows [][]string
	var err error
	if bytes.HasPrefix(data, []byte("PK")) || strings.HasSuffix(strings.ToLower(filename), ".xlsx") {
		rows, err = xlsxRows(data)
	} else {
		rows, err = csvRows(data)
	}
	if err != nil {
		return FileImport{}, err
	}
	hdr, cols := -1, map[string]int{}
	for i, r := range rows {
		if i > 10 {
			break
		}
		c := matchColumns(r)
		if _, ok := c["start"]; ok {
			if _, ok := c["policy"]; ok {
				hdr, cols = i, c
				break
			}
		}
	}
	if hdr < 0 {
		return FileImport{}, fmt.Errorf("%w: no policy / start date / end date columns", ErrBadFile)
	}
	cell := func(r []string, name string) string {
		if i, ok := cols[name]; ok && i < len(r) {
			return strings.TrimSpace(r[i])
		}
		return ""
	}
	var out FileImport
	for _, r := range rows[hdr+1:] {
		if strings.TrimSpace(strings.Join(r, "")) == "" {
			continue
		}
		out.Rows++
		policy := cell(r, "policy")
		from, ok1 := parseExportDate(cell(r, "start"))
		to, ok2 := parseExportDate(cell(r, "end"))
		if !ok1 {
			out.Skipped++
			continue
		}
		if !ok2 || to.Before(from) {
			to = from
		}
		portion, endPortion := cell(r, "portion"), cell(r, "endpart")
		half, startHalf, endHalf := false, false, false
		if from.Equal(to) {
			dur := strings.ToLower(cell(r, "duration") + " " + cell(r, "unit"))
			if n, err := strconv.ParseFloat(strings.Replace(strings.Fields(dur + " x")[0], ",", ".", 1), 64); err == nil {
				half = n > 0 && (n <= 0.5 || strings.Contains(dur, "hour") || strings.Contains(dur, "stunde")) && n <= 4
			}
			half = half || hibobPortion(portion) != "" || hibobPortion(endPortion) != ""
			if hibobPortion(portion) == "" {
				portion = endPortion
			}
		} else {
			// A half first / last day is split off like the sync does (one set of rows per request).
			startHalf, endHalf = hibobPortion(portion) != "", hibobPortion(endPortion) != ""
		}
		ref := HiBobRef(policy, from, to, half, portion)
		kind, kindOK := HiBobKind(policy)
		rows := SplitHalfDays(Leave{Ref: ref, Kind: kind, From: from, To: to, Label: truncate(policy, 120)}, half || startHalf, endHalf)
		status := cell(r, "status")
		if status != "" && notApproved.MatchString(status) {
			out.Skipped++
			for _, l := range rows {
				out.Gone = append(out.Gone, l.Ref)
			}
			continue
		}
		if !kindOK || to.Sub(from) > 400*24*time.Hour {
			out.Skipped++
			continue
		}
		out.Leaves = append(out.Leaves, rows...)
	}
	// A request cancelled and filed again unchanged lists both rows under one ref: the approved row
	// wins, whatever the order.
	approved := make(map[string]bool, len(out.Leaves))
	for _, l := range out.Leaves {
		approved[l.Ref] = true
	}
	gone := out.Gone[:0]
	for _, r := range out.Gone {
		if !approved[r] {
			gone = append(gone, r)
			approved[r] = true // once
		}
	}
	out.Gone = gone
	return out, nil
}

func matchColumns(r []string) map[string]int {
	out := map[string]int{}
	for i, h := range r {
		h = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\uFEFF")))
		for name, syn := range exportColumns {
			if _, done := out[name]; done {
				continue
			}
			for _, s := range syn {
				if h == s {
					out[name] = i
					break
				}
			}
		}
	}
	return out
}

// maxExportRows bounds an export.
const maxExportRows = 5000

func csvRows(data []byte) ([][]string, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("%w: not UTF-8 text", ErrBadFile)
	}
	first, _, _ := bytes.Cut(data, []byte("\n"))
	sep := ','
	for _, c := range []rune{';', '\t'} {
		if bytes.Count(first, []byte(string(c))) > bytes.Count(first, []byte(string(sep))) {
			sep = c
		}
	}
	r := csv.NewReader(bytes.NewReader(data))
	r.Comma, r.FieldsPerRecord, r.LazyQuotes = sep, -1, true
	var out [][]string
	for len(out) <= maxExportRows {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: CSV", ErrBadFile)
		}
		out = append(out, rec)
	}
	return nil, fmt.Errorf("%w: more than %d rows", ErrBadFile, maxExportRows)
}

// xlsxLimits bound what an upload may inflate to (the defaults allow 16 GB and spill large sheets to
// temporary files): a 2 MiB zip bomb fails here, before the row check.
var xlsxLimits = excelize.Options{UnzipSizeLimit: 32 << 20, UnzipXMLSizeLimit: 16 << 20}

func xlsxRows(data []byte) ([][]string, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data), xlsxLimits)
	if err != nil {
		return nil, fmt.Errorf("%w: XLSX", ErrBadFile)
	}
	defer func() { _ = f.Close() }()
	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, fmt.Errorf("%w: XLSX without sheets", ErrBadFile)
	}
	rows, err := f.GetRows(sheets[0], excelize.Options{RawCellValue: true})
	if err != nil {
		return nil, fmt.Errorf("%w: XLSX", ErrBadFile)
	}
	if len(rows) > maxExportRows+1 {
		return nil, fmt.Errorf("%w: more than %d rows", ErrBadFile, maxExportRows)
	}
	return rows, nil
}

var (
	exportISO   = regexp.MustCompile(`^(\d{4})-(\d{1,2})-(\d{1,2})`)
	exportDMY   = regexp.MustCompile(`^(\d{1,2})[./-](\d{1,2})[./-](\d{4}|\d{2})\b`)
	exportNamed = regexp.MustCompile(`(?i)^(?:\p{L}+,?\s+)?(\d{1,2})\.?\s+(\p{L}{3,9})\.?,?\s+(\d{4})`)
	exportUSNam = regexp.MustCompile(`(?i)^(?:\p{L}+,?\s+)?(\p{L}{3,9})\.?\s+(\d{1,2}),?\s+(\d{4})`)
	exportMon   = map[string]time.Month{"jan": 1, "feb": 2, "mar": 3, "mär": 3, "apr": 4, "may": 5, "mai": 5, "jun": 6, "jul": 7,
		"aug": 8, "sep": 9, "oct": 10, "okt": 10, "nov": 11, "dec": 12, "dez": 12}
)

// parseExportDate reads an export cell: ISO, day-first numeric (dd/mm/yyyy, dd.mm.yyyy), «03 Mar
// 2025», «Mar 3, 2025», or an Excel serial day number (raw XLSX cells).
func parseExportDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	mk := func(y, m, d int) (time.Time, bool) {
		if y < 100 {
			y += 2000
		}
		t := Date(y, time.Month(m), d)
		return t, m >= 1 && m <= 12 && t.Day() == d && y >= 2000 && y <= 2100
	}
	atoi := func(v string) int { n, _ := strconv.Atoi(v); return n }
	if m := exportISO.FindStringSubmatch(s); m != nil {
		return mk(atoi(m[1]), atoi(m[2]), atoi(m[3]))
	}
	if m := exportDMY.FindStringSubmatch(s); m != nil {
		return mk(atoi(m[3]), atoi(m[2]), atoi(m[1]))
	}
	month := func(name string) int {
		r := []rune(strings.ToLower(name))
		if len(r) < 3 {
			return 0
		}
		return int(exportMon[string(r[:3])])
	}
	if m := exportNamed.FindStringSubmatch(s); m != nil && month(m[2]) > 0 {
		return mk(atoi(m[3]), month(m[2]), atoi(m[1]))
	}
	if m := exportUSNam.FindStringSubmatch(s); m != nil && month(m[1]) > 0 {
		return mk(atoi(m[3]), month(m[1]), atoi(m[2]))
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && f > 36000 && f < 80000 {
		t := time.Date(1899, time.December, 30, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(f))
		return t, true
	}
	return time.Time{}, false
}
