package mail

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Klarna's order mails, read without a model. Klarna pays shops for its customer and collects
// from them later: several orders often leave the bank account as one SEPA debit naming no shop
// («Klarna Bank AB», «Purchase at Klarna»), while the mailbox has a mail per order — «Your payment
// information for <shop>» when it is placed, «Payment in progress for <shop>» while the bank is
// debited (2025), «We got your full <shop> payment» once paid. Those mails share one template, a
// «Summary» of label/value lines («Klarna order reference», «Order placed», «Payment method»,
// «Paid», «Left to pay», «Payment option», «Order amount», «Total»), the value on the label's line
// or the next one; the German ones of early 2025 glue the value to the label
// («Fälligkeitsdatum01.04.2025»). ParseKlarna reads them and KlarnaMails serves them to finance,
// which hands them to the klarna plugin's splitter (plugins/klarna) to match a day's payments to the
// lump debit (finance/klarna.go). The reader stays mail's until mail signals carry it (roadmap X6).

// klarnaSubjects name the shop in the subject: mail kind and pattern.
var klarnaSubjects = []struct {
	kind string
	re   *regexp.Regexp
}{
	{port.KlarnaFullPayment, regexp.MustCompile(`(?i)^we got your full (.+) payment$`)},
	{port.KlarnaFullPayment, regexp.MustCompile(`(?i)^full payment received for (.+)$`)},
	{port.KlarnaFullPayment, regexp.MustCompile(`(?i)^we received your payment for (.+)$`)},
	{port.KlarnaFullPayment, regexp.MustCompile(`(?i)^wir haben deine vollständige zahlung(?: (?:für|bei) (.+?))? erhalten$`)},
	{port.KlarnaFullPayment, regexp.MustCompile(`(?i)^wir haben deine vollständige (.+?)[- ]zahlung erhalten$`)},
	{port.KlarnaFullPayment, regexp.MustCompile(`(?i)^vollständige zahlung (?:für|von|bei) (.+) erhalten$`)},
	{port.KlarnaInProgress, regexp.MustCompile(`(?i)^payment in progress for (.+)$`)},
	{port.KlarnaInProgress, regexp.MustCompile(`(?i)^zahlung in bearbeitung für (.+)$`)},
	{port.KlarnaPaymentInfo, regexp.MustCompile(`(?i)^your payment information for (.+)$`)},
	{port.KlarnaPaymentInfo, regexp.MustCompile(`(?i)^deine zahlungsinformationen für (.+)$`)},
}

// Summary labels → field. Longer labels first: «Order amount» before «Order», «Payment option»
// before «Payment».
const (
	kfRef     = "ref"
	kfOrdered = "ordered"
	kfMethod  = "method"
	kfOption  = "option"
	kfPaid    = "paid"
	kfLeft    = "left"
	kfTotal   = "total"
	kfOrig    = "orig"
	kfZMethod = "zmethod" // «Zahlungsmethode»: Klarna's German mails use it for the option, sometimes the method
)

var klarnaLabels = []struct{ label, field string }{
	{"klarna order reference", kfRef},
	{"klarna-bestellnummer", kfRef},
	{"klarna bestellnummer", kfRef},
	{"klarna-referenz", kfRef},
	{"bestellreferenz", kfRef},
	{"order placed", kfOrdered},
	{"order date", kfOrdered},
	{"bestelldatum", kfOrdered},
	{"bestellt am", kfOrdered},
	{"payment method", kfMethod},
	{"zahlungsmittel", kfMethod},
	{"zahlungsart", kfMethod},
	{"zahlungsmethode", kfZMethod},
	{"payment option", kfOption},
	{"zahlungsoption", kfOption},
	{"left to pay", kfLeft},
	{"noch zu zahlen", kfLeft},
	{"restbetrag", kfLeft},
	{"order amount", kfOrig},
	{"bestellbetrag", kfOrig},
	{"gesamtbetrag", kfTotal},
	{"total", kfTotal},
	{"gesamt", kfTotal},
	{"bezahlt", kfPaid},
	{"paid", kfPaid},
}

var (
	klarnaSeparator = regexp.MustCompile(`^[-–—_=*\s]*$`)
	klarnaURL       = regexp.MustCompile(`^[\[<(]?(?:https?://\S+|<url>)[\]>)]?$`)
	// The payment this mail confirms, collects or asks for.
	klarnaPaidNow = []*regexp.Regexp{
		regexp.MustCompile(`(?i)your payment of (\S+(?: ?€)?) was successful`),
		regexp.MustCompile(`(?i)deine zahlung (?:von|über) (.+?) (?:war erfolgreich|ist eingegangen|wurde erfolgreich)`),
	}
	klarnaCharged = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(\S+(?: ?€)?) will be charged to your`),
		regexp.MustCompile(`(?i)your (\S+(?: ?€)?) payment for .{1,120}? will be charged`),
		regexp.MustCompile(`(?i)([\d.,]+ ?€|€ ?[\d.,]+) werden von deinem`),
	}
	klarnaDue = []*regexp.Regexp{
		regexp.MustCompile(`(?i)your payment of (\S+(?: ?€)?) is due`),
		regexp.MustCompile(`(?i)deine zahlung von (.+?) ist am`),
		regexp.MustCompile(`(?i)(?:amount to pay|zu bezahlen|zu zahlen) ?([\d.,]+ ?€|€ ?[\d.,]+)`),
	}
	// «•••• 1234 bank account», «Bankkonto •••• 234», «**** 1234».
	klarnaDigits = regexp.MustCompile(`[•*·]{2,}\s*(\d{3,4})\b`)
	klarnaBank   = regexp.MustCompile(`(?i)(?:[•*·]{2,}\s*(\d{3,4})\s+bank account|bankkonto\s+[•*·]{2,}\s*(\d{3,4}))`)
	klarnaDMY    = regexp.MustCompile(`^(\d{1,2})\.(\d{1,2})\.(\d{4})\b`)
	klarnaNDMY   = regexp.MustCompile(`(?i)^` + nameDMY)
	klarnaNMDY   = regexp.MustCompile(`(?i)^` + nameMDY)
	// What a currency is written as, longest first.
	klarnaCurrencies = []struct{ sym, code string }{
		{"US$", "USD"}, {"HK$", "HKD"}, {"CA$", "CAD"}, {"AU$", "AUD"}, {"A$", "AUD"}, {"NZ$", "NZD"}, {"S$", "SGD"},
		{"CHF", "CHF"}, {"Kč", "CZK"}, {"CZK", "CZK"}, {"zł", "PLN"}, {"PLN", "PLN"}, {"SEK", "SEK"}, {"kr", "SEK"},
		{"EUR", "EUR"}, {"USD", "USD"}, {"GBP", "GBP"}, {"£", "GBP"}, {"€", "EUR"}, {"$", "USD"},
	}
)

// IsKlarnaSender reports whether an address is Klarna's (noreply-de@klarna.de, …@klarna.com).
func IsKlarnaSender(addr string) bool {
	a := strings.ToLower(strings.TrimSpace(addr))
	at := strings.LastIndexByte(a, '@')
	if at < 0 {
		return false
	}
	host := a[at+1:]
	return host == "klarna.de" || host == "klarna.com" || strings.HasSuffix(host, ".klarna.de") ||
		strings.HasSuffix(host, ".klarna.com") || strings.HasPrefix(host, "klarna.")
}

// ParseKlarna reads one of Klarna's order mails (subject and plain-text body): ok is false for any
// other mail (card news, codes, terms, refunds) and for one whose amount cannot be read.
// mailDay is the day it arrived.
func ParseKlarna(subject, body string, mailDay time.Time) (port.KlarnaMail, bool) {
	subject = strings.Join(strings.Fields(subject), " ")
	var out port.KlarnaMail
	for _, s := range klarnaSubjects {
		if m := s.re.FindStringSubmatch(subject); m != nil {
			out.Kind = s.kind
			if len(m) > 1 {
				out.Shop = strings.TrimSpace(m[1])
			}
			break
		}
	}
	if out.Kind == "" {
		return port.KlarnaMail{}, false
	}
	out.MailDay = mailDay
	lines := klarnaLines(body)
	fields := klarnaFields(lines)
	text := strings.Join(lines, "\n")
	if v := fields[kfRef]; v != "" && len(v) <= 64 && !strings.ContainsAny(v, " \t") {
		out.OrderRef = v
	}
	if d, ok := klarnaDate(fields[kfOrdered]); ok {
		out.OrderedOn = &d
	}
	out.PaymentMethod, out.PaymentOption = fields[kfMethod], fields[kfOption]
	if z := fields[kfZMethod]; z != "" {
		if klarnaDigits.MatchString(z) || klarnaIsBalance(z) {
			if out.PaymentMethod == "" {
				out.PaymentMethod = z
			}
		} else if out.PaymentOption == "" {
			out.PaymentOption = z
		}
	}
	if a, _, ok := parseKlarnaMoney(fields[kfPaid]); ok {
		out.Paid = &a
	}
	if a, _, ok := parseKlarnaMoney(fields[kfLeft]); ok {
		out.Left = &a
	}
	if a, cur, ok := parseKlarnaMoney(fields[kfTotal]); ok && cur == "EUR" {
		out.Total = &a
	}
	if a, cur, ok := parseKlarnaMoney(fields[kfOrig]); ok && cur != "EUR" {
		out.OrigAmount, out.OrigCurrency = &a, cur
	}
	first := func(res []*regexp.Regexp) (decimal.Decimal, bool) {
		for _, re := range res {
			if m := re.FindStringSubmatch(text); m != nil {
				if a, cur, ok := parseKlarnaMoney(m[1]); ok && cur == "EUR" {
					return a, true
				}
			}
		}
		return decimal.Decimal{}, false
	}
	var ok bool
	switch out.Kind {
	case port.KlarnaFullPayment:
		if out.Amount, ok = first(klarnaPaidNow); !ok && out.Paid != nil {
			out.Amount, ok = *out.Paid, true
		}
	case port.KlarnaInProgress:
		out.Amount, ok = first(klarnaCharged)
		if !ok && out.Total != nil {
			out.Amount, ok = *out.Total, true
		}
	case port.KlarnaPaymentInfo:
		if out.Amount, ok = first(klarnaDue); !ok && out.Total != nil {
			out.Amount, ok = *out.Total, true
		}
	}
	if !ok || !out.Amount.IsPositive() {
		return port.KlarnaMail{}, false
	}
	if out.Shop == "" || strings.EqualFold(out.Shop, "klarna") {
		out.Shop = klarnaSummaryShop(lines, out.Shop)
	}
	out.Balance = klarnaIsBalance(out.PaymentMethod)
	if m := klarnaDigits.FindStringSubmatch(out.PaymentMethod); m != nil {
		out.BankDigits = m[1]
	} else if m := klarnaBank.FindStringSubmatch(text); m != nil {
		out.BankDigits = m[1] + m[2]
	}
	return out, true
}

// klarnaIsBalance reports whether a payment method is the Klarna balance (renamed «Klarna bank
// account» in August 2026), not a bank debit.
func klarnaIsBalance(method string) bool {
	m := strings.ToLower(method)
	return strings.Contains(m, "klarna balance") || strings.Contains(m, "guthaben") ||
		strings.Contains(m, "klarna bank account") || strings.Contains(m, "klarna-konto") || strings.Contains(m, "klarna konto")
}

// klarnaLines are the body's trimmed lines without links, separators and blanks.
func klarnaLines(body string) []string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		l = strings.TrimSpace(strings.ReplaceAll(l, " ", " "))
		if l == "" || klarnaSeparator.MatchString(l) || klarnaURL.MatchString(l) {
			continue
		}
		out = append(out, l)
	}
	return out
}

// klarnaLabelOf finds the summary label line l starts with: the field and what follows it ("" when
// the value is on the next line). A label must end at a blank, the end of the line or, glued as
// in the German mails, a digit or currency sign.
func klarnaLabelOf(l string) (field, rest string, ok bool) {
	low := strings.ToLower(l)
	for _, lb := range klarnaLabels {
		if !strings.HasPrefix(low, lb.label) {
			continue
		}
		rest := l[len(lb.label):]
		if rest == "" {
			return lb.field, "", true
		}
		switch c := rest[0]; {
		case c == ' ' || c == '\t' || c == ':':
			return lb.field, strings.TrimSpace(strings.TrimLeft(rest, ": \t")), true
		case c >= '0' && c <= '9', strings.HasPrefix(rest, "€"), c == '$', strings.HasPrefix(rest, "US$"):
			return lb.field, strings.TrimSpace(rest), true
		}
	}
	return "", "", false
}

// klarnaFields reads the first value of every summary label.
func klarnaFields(lines []string) map[string]string {
	out := map[string]string{}
	for i, l := range lines {
		field, rest, ok := klarnaLabelOf(l)
		if !ok || out[field] != "" {
			continue
		}
		if rest == "" && i+1 < len(lines) {
			if _, _, isLabel := klarnaLabelOf(lines[i+1]); !isLabel {
				rest = lines[i+1]
			}
		}
		if rest != "" && len(rest) <= 120 {
			out[field] = rest
		}
	}
	return out
}

// klarnaSummaryShop is the first line after «Summary» (the shop's name), else fallback.
func klarnaSummaryShop(lines []string, fallback string) string {
	for i, l := range lines {
		if (strings.EqualFold(l, "summary") || strings.EqualFold(l, "zusammenfassung")) && i+1 < len(lines) {
			if _, _, isLabel := klarnaLabelOf(lines[i+1]); !isLabel && len(lines[i+1]) <= 120 {
				return lines[i+1]
			}
		}
	}
	return fallback
}

// klarnaDate reads «January 2, 2026», «10 May 2026», «2. Januar 2025» or «27.01.2025».
func klarnaDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, false
	}
	if m := klarnaDMY.FindStringSubmatch(s); m != nil {
		d, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		y, _ := strconv.Atoi(m[3])
		return makeDate(y, mo, d)
	}
	named := func(re *regexp.Regexp, dayG, monG, yearG int) (time.Time, bool) {
		m := re.FindStringSubmatch(s)
		if m == nil || m[yearG] == "" {
			return time.Time{}, false
		}
		mon, ok := monthNames[strings.ToLower(m[monG])]
		if !ok {
			return time.Time{}, false
		}
		d, _ := strconv.Atoi(m[dayG])
		y, _ := strconv.Atoi(m[yearG])
		return makeDate(y, int(mon), d)
	}
	if d, ok := named(klarnaNMDY, 2, 1, 3); ok {
		return d, true
	}
	return named(klarnaNDMY, 1, 2, 3)
}

// parseKlarnaMoney reads «€1,234.56», «12,99 €», «1 234,56 €», «US$120.00», «HK$1,250.00»: the
// amount and the ISO currency (EUR without a sign).
func parseKlarnaMoney(s string) (decimal.Decimal, string, bool) {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, " ", " "), " ", " "))
	if s == "" {
		return decimal.Decimal{}, "", false
	}
	cur := ""
	for _, c := range klarnaCurrencies {
		if i := strings.Index(s, c.sym); i >= 0 {
			cur = c.code
			s = s[:i] + " " + s[i+len(c.sym):]
			break
		}
	}
	if cur == "" {
		cur = "EUR"
	}
	// The number: digits with . , and blanks between them.
	start := strings.IndexAny(s, "0123456789")
	if start < 0 {
		return decimal.Decimal{}, "", false
	}
	if strings.IndexFunc(s[:start], unicode.IsLetter) >= 0 {
		return decimal.Decimal{}, "", false // «Pay in 30 days»: words before the number
	}
	neg := strings.Contains(s[:start], "-") || strings.Contains(s[:start], "−")
	end := start
	for end < len(s) && strings.ContainsRune("0123456789., ", rune(s[end])) {
		end++
	}
	num := strings.TrimRight(s[start:end], " .,")
	num = strings.ReplaceAll(num, " ", "")
	lastDot, lastComma := strings.LastIndexByte(num, '.'), strings.LastIndexByte(num, ',')
	dec := -1
	switch {
	case lastDot >= 0 && lastComma >= 0:
		dec = max(lastDot, lastComma)
	case lastDot >= 0 && len(num)-lastDot-1 != 3:
		dec = lastDot
	case lastComma >= 0 && len(num)-lastComma-1 != 3:
		dec = lastComma
	}
	var b strings.Builder
	for i, r := range num {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case i == dec:
			b.WriteByte('.')
		}
	}
	a, err := decimal.NewFromString(b.String())
	if err != nil {
		return decimal.Decimal{}, "", false
	}
	if neg {
		a = a.Neg()
	}
	return a, cur, true
}

// klarnaScanBody bounds how much of a Klarna mail is read (the summary sits in the first 6 KB; the
// tracking links make the text long).
const klarnaScanBody = 30_000

// KlarnaMails implements port.KlarnaMails: the caller's own Klarna order mails that arrived from..to,
// each with the receipt, invoice or order extracted from it.
func (r *PayableReader) KlarnaMails(ctx context.Context, s scope.Scope, from, to time.Time) ([]port.KlarnaMail, error) {
	var out []port.KlarnaMail
	err := r.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT e.id, e.from_addr, e.subject, left(e.body_text, $3), e.internal_at,
				(SELECT x.id FROM mail_extractions x WHERE x.email_id = e.id AND x.kind IN ('receipt', 'invoice', 'order')
					ORDER BY CASE x.kind WHEN 'receipt' THEN 0 WHEN 'invoice' THEN 1 ELSE 2 END LIMIT 1),
				(SELECT x.kind FROM mail_extractions x WHERE x.email_id = e.id AND x.kind IN ('receipt', 'invoice', 'order')
					ORDER BY CASE x.kind WHEN 'receipt' THEN 0 WHEN 'invoice' THEN 1 ELSE 2 END LIMIT 1)
			FROM emails e
			WHERE e.owner_id = lh_user_id() AND e.from_addr ILIKE '%klarna%'
			  AND e.internal_at >= $1 AND e.internal_at < $2
			ORDER BY e.internal_at, e.id`, from.AddDate(0, 0, -1), to.AddDate(0, 0, 2), klarnaScanBody)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var addr, subject, body string
			var at time.Time
			var xid *uuid.UUID
			var xkind *string
			if err := rows.Scan(&id, &addr, &subject, &body, &at, &xid, &xkind); err != nil {
				return err
			}
			if !IsKlarnaSender(addr) {
				continue
			}
			local := at.In(r.loc)
			day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
			if day.Before(from) || day.After(to) {
				continue
			}
			k, ok := ParseKlarna(subject, body, day)
			if !ok {
				continue
			}
			k.EmailID, k.ExtractionID, k.ExtractionKind = id, xid, deref(xkind)
			out = append(out, k)
		}
		return rows.Err()
	})
	return out, err
}

var _ port.KlarnaMails = (*PayableReader)(nil)
