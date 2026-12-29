package subscriptions

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
)

// Cadence is how often a subscription is charged.
type Cadence string

const (
	Weekly     Cadence = "weekly"
	Monthly    Cadence = "monthly"
	Quarterly  Cadence = "quarterly"
	HalfYearly Cadence = "halfyearly"
	Yearly     Cadence = "yearly"
)

// Cadences in detection order.
var Cadences = []Cadence{Weekly, Monthly, Quarterly, HalfYearly, Yearly}

// Valid reports whether c is known.
func (c Cadence) Valid() bool { return slices.Contains(Cadences, c) }

// days is the nominal period length.
func (c Cadence) days() float64 {
	switch c {
	case Weekly:
		return 7
	case Quarterly:
		return 365.25 / 4
	case HalfYearly:
		return 365.25 / 2
	case Yearly:
		return 365.25
	}
	return 365.25 / 12
}

// Months is the period in months (0 for weekly).
func (c Cadence) Months() int {
	switch c {
	case Weekly:
		return 0
	case Quarterly:
		return 3
	case HalfYearly:
		return 6
	case Yearly:
		return 12
	}
	return 1
}

// tolerance is how far (days) a charge may drift from the period: weekends, bank holidays and
// month lengths.
func (c Cadence) tolerance() float64 {
	switch c {
	case Weekly:
		return 2
	case Quarterly:
		return 10
	case HalfYearly:
		return 14
	case Yearly:
		return 21
	}
	return 6
}

// Grace is how long after the expected day a charge counts as missing.
func (c Cadence) Grace() int {
	switch c {
	case Weekly:
		return 3
	case Quarterly:
		return 10
	case HalfYearly:
		return 14
	case Yearly:
		return 21
	}
	return 7
}

// maxSkip is how many periods one gap may span (a skipped month is still a monthly series).
func (c Cadence) maxSkip() int {
	if c == HalfYearly || c == Yearly {
		return 1
	}
	return 2
}

// PerMonth converts one charge into a monthly amount.
func (c Cadence) PerMonth() decimal.Decimal {
	if c == Weekly {
		return decimal.NewFromInt(52).Div(decimal.NewFromInt(12))
	}
	return decimal.NewFromInt(1).Div(decimal.NewFromInt(int64(c.Months())))
}

// Next is the expected day of the charge after last. Month-based cadences keep the series'
// usual day of month (anchor), clamped to the month's length.
func (c Cadence) Next(last time.Time, anchor int) time.Time {
	if c == Weekly {
		return last.AddDate(0, 0, 7)
	}
	if anchor < 1 {
		anchor = last.Day()
	}
	return withDay(addMonths(last, c.Months()), anchor)
}

// addMonths moves t by n months keeping the day, clamped to the target month's last day
// (31 January + 1 month = 28/29 February, not 3 March).
func addMonths(t time.Time, n int) time.Time {
	first := time.Date(t.Year(), t.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	return withDay(first, t.Day())
}

func withDay(t time.Time, day int) time.Time {
	return time.Date(t.Year(), t.Month(), min(day, daysIn(t.Year(), t.Month())), 0, 0, 0, 0, time.UTC)
}

func daysIn(y int, m time.Month) int { return time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day() }

// Point is one charge of a series: a booking (or receipt), its day and the positive amount.
type Point struct {
	ID     uuid.UUID
	Date   time.Time
	Amount decimal.Decimal
}

// Series is every charge to one payee (one group key).
type Series struct {
	Key string
	// Strong: the key is a SEPA creditor id (+ mandate) or an IBAN, so the charges belong to one
	// contract and amounts may vary (utilities, phone bills); weak keys are names.
	Strong bool
	Points []Point
}

// Finding is a recurring payment the detector found in a series.
type Finding struct {
	Key        string
	Points     []Point // the charges, oldest first (duplicates included)
	Duplicates []Point // second charges inside one period
	Cadence    Cadence
	Amount     decimal.Decimal // the latest regular amount
	Variable   bool            // amounts vary by more than 5 %
	Confidence float64
	First      time.Time
	Last       time.Time
	Next       time.Time
	Anchor     int
	// Lapsed: the next charge is overdue by more than the grace (cancelled, or missing).
	Lapsed bool
}

// Detect finds the recurring payments of a series as of today. A strong series is one contract;
// a weak one (or a strong one whose charges are irregular, like a shop's direct debits) is split
// into lanes first (amount bands, prices, phases: several subscriptions of one platform, see
// lanes.go), and consecutive lanes are joined again where a price changed.
func Detect(s Series, today time.Time) []Finding {
	pts := slices.Clone(s.Points)
	sortByDate(pts)
	if len(pts) < 2 {
		return nil
	}
	var runs [][]Point
	if !s.Strong {
		runs = lanes(pts)
	}
	// The whole series first: one contract (strong), or a steady payee with steady amounts that is
	// not two subscriptions charged side by side (two creators at about one price).
	if f, ok := fitCadence(pts); ok && (s.Strong || (amountSpread(pts) <= 0.25 && !anySideBySide(runs))) {
		if fd, ok := finding(s.Key, s.Strong, pts, f, today); ok {
			return []Finding{fd}
		}
	}
	if runs == nil {
		runs = lanes(pts)
	}
	var out []Finding
	used := map[string]bool{}
	for _, c := range chains(runs) {
		f, ok := fitCadence(c)
		if !ok {
			continue
		}
		// The key is the run's first price; two runs that start at one price (two creators at 5 €)
		// add the day of the month, then a number (stable: runs are in order of their first charge).
		key := s.Key + "@" + cents(c[0].Amount)
		if used[key] {
			key += "d" + strconv.Itoa(c[0].Date.Day())
		}
		for n, base := 2, key; used[key]; n++ {
			key = base + "n" + strconv.Itoa(n)
		}
		if fd, ok := finding(key, false, c, f, today); ok {
			used[key] = true
			out = append(out, fd)
		}
	}
	return out
}

func cents(d decimal.Decimal) string { return d.Shift(2).Round(0).String() }

type cadenceFit struct {
	cad    Cadence
	ratio  float64 // share of intervals that fit
	misses int     // skipped periods
	total  int     // intervals measured (second charges inside a period left out)
	dups   []int   // indexes of second charges inside a period
}

// sparse: the fit skips every other period or more. That is a bill of a longer period with no
// cadence of its own (every two months: monthly with skips) or two subscriptions in turns (two
// creators on the 1st and the 15th are no weekly one); lanes tells them apart.
func (f cadenceFit) sparse() bool { return f.misses*2 > f.total }

// minIntervals is how many regular intervals a cadence needs.
func minIntervals(c Cadence) int {
	switch c {
	case Weekly:
		return 4
	case Monthly, Quarterly:
		return 2
	}
	return 1
}

// fitCadence picks the cadence the charges follow best.
func fitCadence(pts []Point) (cadenceFit, bool) {
	var best cadenceFit
	bestScore := -1.0
	for _, c := range Cadences {
		d, tol := c.days(), c.tolerance()
		var ok, total, misses int
		var dups []int
		ref := pts[0].Date
		for i := 1; i < len(pts); i++ {
			iv := pts[i].Date.Sub(ref).Hours() / 24
			k := int(math.Round(iv / d))
			if iv < d/2 || k < 1 {
				dups = append(dups, i)
				continue
			}
			total++
			if k <= c.maxSkip() && math.Abs(iv-float64(k)*d) <= tol*(1+0.5*float64(k-1)) {
				ok++
				misses += k - 1
			}
			ref = pts[i].Date
		}
		if total < minIntervals(c) || len(dups)*2 > total {
			continue
		}
		ratio := float64(ok) / float64(total)
		if ratio < 0.75 || (total <= 2 && ok < total) {
			continue
		}
		score := ratio - 0.02*float64(misses)
		if score > bestScore {
			best, bestScore = cadenceFit{cad: c, ratio: ratio, misses: misses, total: total, dups: dups}, score
		}
	}
	return best, bestScore >= 0
}

// finding builds the result of a fitted run of charges.
func finding(key string, strong bool, pts []Point, f cadenceFit, today time.Time) (Finding, bool) {
	regular := make([]Point, 0, len(pts))
	var dups []Point
	for i, p := range pts {
		if slices.Contains(f.dups, i) {
			dups = append(dups, p)
		} else {
			regular = append(regular, p)
		}
	}
	// Two yearly charges to a mere name are a coincidence unless the amounts agree.
	if !strong && len(regular) == 2 && relDiff(regular[0].Amount, regular[1].Amount) > 0.1 {
		return Finding{}, false
	}
	last := regular[len(regular)-1]
	days := make([]int, len(regular))
	for i, p := range regular {
		days[i] = p.Date.Day()
	}
	slices.Sort(days)
	anchor := days[len(days)/2]
	fd := Finding{Key: key, Points: pts, Duplicates: dups, Cadence: f.cad, Amount: last.Amount,
		Variable: amountSpread(regular) > 0.05 && !levels(regular), First: pts[0].Date, Last: last.Date, Anchor: anchor}
	fd.Next = f.cad.Next(last.Date, anchor)
	fd.Lapsed = today.After(fd.Next.AddDate(0, 0, f.cad.Grace()))
	c := 0.35 + 0.08*float64(min(len(regular)-2, 5)) + 0.15*(f.ratio-0.75)/0.25
	if strong {
		c += 0.12
	}
	if !fd.Variable {
		c += 0.08
	}
	c -= 0.05 * float64(min(f.misses, 4))
	if fd.Lapsed {
		c -= 0.25
	}
	fd.Confidence = math.Round(math.Min(0.99, math.Max(0.05, c))*1000) / 1000
	return fd, true
}

func relDiff(a, b decimal.Decimal) float64 {
	if a.IsZero() {
		return 1
	}
	return b.Sub(a).Abs().Div(a).InexactFloat64()
}

// levels: the amounts keep a price for months and change at most twice (a price rise or two over
// a long history), which is no variable bill however far apart the prices are.
func levels(pts []Point) bool {
	if len(pts) < 4 {
		return false
	}
	changes := 0
	for i := 1; i < len(pts); i++ {
		if relDiff(pts[i-1].Amount, pts[i].Amount) > 0.01 {
			changes++
		}
	}
	return changes <= 2
}

// amountSpread is the coefficient of variation of the amounts.
func amountSpread(pts []Point) float64 {
	if len(pts) < 2 {
		return 0
	}
	var sum float64
	for _, p := range pts {
		sum += p.Amount.InexactFloat64()
	}
	mean := sum / float64(len(pts))
	if mean == 0 {
		return 0
	}
	var v float64
	for _, p := range pts {
		d := p.Amount.InexactFloat64() - mean
		v += d * d
	}
	return math.Sqrt(v/float64(len(pts))) / mean
}

// bands splits charges into amount bands: within 12 % (at least €1) of the band's smallest amount.
// Each band is returned in date order.
func bands(pts []Point) [][]Point {
	byAmount := slices.Clone(pts)
	sort.SliceStable(byAmount, func(i, j int) bool { return byAmount[i].Amount.LessThan(byAmount[j].Amount) })
	var out [][]Point
	var cur []Point
	var floor decimal.Decimal
	for _, p := range byAmount {
		limit := decimal.Max(floor.Mul(decimal.NewFromFloat(1.12)), floor.Add(decimal.NewFromInt(1)))
		if len(cur) > 0 && p.Amount.GreaterThan(limit) {
			out = append(out, cur)
			cur = nil
		}
		if len(cur) == 0 {
			floor = p.Amount
		}
		cur = append(cur, p)
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	for _, b := range out {
		sort.SliceStable(b, func(i, j int) bool { return b[i].Date.Before(b[j].Date) })
	}
	return out
}

// chains joins lanes that follow each other in time where a price changed: a lane whose charges
// all come after a fitted lane's last one, one or two periods later, at an amount within 60 %. Of
// several such lanes the one charged on the closest day of the month, then at the closest amount,
// continues it (a lane charged side by side with it never does: it starts before its end).
func chains(bs [][]Point) [][]Point {
	sort.SliceStable(bs, func(i, j int) bool { return bs[i][0].Date.Before(bs[j][0].Date) })
	used := make([]bool, len(bs))
	var out [][]Point
	for i := range bs {
		if used[i] {
			continue
		}
		cur := slices.Clone(bs[i])
		used[i] = true
		for {
			f, ok := fitCadence(cur)
			if !ok {
				break
			}
			last := cur[len(cur)-1]
			best := -1
			var bestMerged []Point
			for j := range bs {
				if used[j] {
					continue
				}
				next := bs[j]
				gap := next[0].Date.Sub(last.Date).Hours() / 24
				k := math.Round(gap / f.cad.days())
				if gap <= 0 || k < 1 || k > 2 || math.Abs(gap-k*f.cad.days()) > f.cad.tolerance()*(1+0.5*(k-1)) ||
					relDiff(last.Amount, next[0].Amount) > 0.6 {
					continue
				}
				merged := append(slices.Clone(cur), next...)
				if _, ok := fitCadence(merged); !ok {
					continue
				}
				if best < 0 || phaseDist(last, next[0]) < phaseDist(last, bs[best][0]) ||
					(phaseDist(last, next[0]) == phaseDist(last, bs[best][0]) &&
						relDiff(last.Amount, next[0].Amount) < relDiff(last.Amount, bs[best][0].Amount)) {
					best, bestMerged = j, merged
				}
			}
			if best < 0 {
				break
			}
			cur, used[best] = bestMerged, true
		}
		out = append(out, cur)
	}
	return out
}

// ---- group keys: who was paid ----

// BookingIn is what the key needs from a booking.
type BookingIn struct {
	Name         string
	CreditorID   string
	MandateRef   string
	IBAN         string
	MerchantKey  string
	MerchantName string
	Purpose      string
	// ViaMerchant is the merchant a receipt linked to the booking names (PayPal, Klarna); only
	// set when the receipt may name the booking's subscription (see Service).
	ViaMerchant string
}

// processors are payment intermediaries: their bookings name the processor, not the merchant.
var processors = []struct{ key, label string }{
	{"paypal", "PayPal"}, {"klarna", "Klarna"}, {"amazon pay", "Amazon Pay"}, {"amazon payments", "Amazon Pay"},
	{"apple com bill", "Apple"}, {"google pay", "Google Pay"}, {"stripe", "Stripe"}, {"adyen", "Adyen"},
	{"mollie", "Mollie"}, {"sumup", "SumUp"},
}

// processorOf returns the processor key and label when the booking is a processor's.
func processorOf(name, merchantKey string) (string, string) {
	n := " " + normalizeName(name) + " "
	for _, p := range processors {
		if strings.Contains(n, " "+p.key+" ") || merchantKey == p.key {
			return strings.ReplaceAll(p.key, " ", ""), p.label
		}
	}
	return "", ""
}

var (
	// «PAYPAL *NETFLIX», «KLARNA*SPOTIFY», «PAYPAL *SPOTIFY*P4A1B2C3»: the merchant after the star of
	// a card descriptor (a reference after a second star is not part of it).
	descriptorMerchant = regexp.MustCompile(`(?i)^\s*[a-z .]+\*\s*([^*]{3,}?)\s*(?:\*\w+)?$`)
	// «Ihr Einkauf bei Netflix International B.V.», «PP.1234.PP . Spotify AB, Ihr Einkauf bei Spotify AB».
	purposeMerchant = regexp.MustCompile(`(?i)(?:einkauf\s+bei|purchase\s+at|zahlung\s+an|payment\s+to)\s+([^,;/\n]{3,60})`)
	legalSuffix     = regexp.MustCompile(`(?i)\b(gmbh|ag|se|kg|kgaa|ohg|mbh|co|ug|e\s?v|ev|eg|ltd|limited|inc|llc|bv|b v|nv|sarl|s a r l|sa|plc|ab|as|oy|srl|spa|international|europe|deutschland|germany|online|services|service|payments)\b`)
	nonWord         = regexp.MustCompile(`[^\p{L}\p{N}&+]+`)
	digitRun        = regexp.MustCompile(`\b[\p{L}\d]*\d{3,}[\p{L}\d]*\b`)
	tld             = regexp.MustCompile(`\b(com|de|net|org|io|eu|co uk|tv)\b`)
)

// normalizeName folds a payee name to its stable core: lower case, no legal form, reference
// numbers, domains or punctuation, at most three words.
func normalizeName(s string) string {
	s = strings.ToLower(s)
	s = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", ".", " ", "*", " ").Replace(s)
	s = nonWord.ReplaceAllString(s, " ")
	s = digitRun.ReplaceAllString(s, " ")
	s = tld.ReplaceAllString(s, " ")
	s = legalSuffix.ReplaceAllString(s, " ")
	words := strings.Fields(s)
	if len(words) > 3 {
		words = words[:3]
	}
	return strings.Join(words, " ")
}

// viaMerchant finds the merchant of a processor booking: the receipt's, the card descriptor's or
// the purpose text's.
func viaMerchant(b BookingIn) string {
	if b.ViaMerchant != "" {
		return b.ViaMerchant
	}
	if m := descriptorMerchant.FindStringSubmatch(b.Name); m != nil {
		return strings.TrimSpace(m[1])
	}
	if m := purposeMerchant.FindStringSubmatch(b.Purpose); m != nil {
		return strings.TrimSpace(m[1])
	}
	return wrappedMerchant(b)
}

// SeriesKey says who a booking paid: the series key, a display label, and whether the key is
// strong (SEPA creditor id or IBAN). ok is false for a booking with nothing to group by.
func SeriesKey(b BookingIn) (key, label string, strong, ok bool) {
	if proc, plabel := processorOf(b.Name, b.MerchantKey); proc != "" {
		if m := viaMerchant(b); m != "" {
			if n := normalizeName(m); n != "" {
				return "via:" + proc + ":" + n, clean(m) + " · " + plabel, false, true
			}
		}
		return "via:" + proc, plabel, false, true
	}
	label = clean(b.Name)
	if label == "" {
		label = clean(b.MerchantName)
	}
	if cid := strings.ToUpper(strings.TrimSpace(b.CreditorID)); cid != "" {
		return "sepa:" + cid + ":" + strings.TrimSpace(b.MandateRef), label, true, label != ""
	}
	if b.MerchantKey != "" {
		if b.MerchantName != "" {
			label = clean(b.MerchantName)
		}
		return "m:" + b.MerchantKey, label, false, label != ""
	}
	if iban := strings.ToUpper(strings.ReplaceAll(b.IBAN, " ", "")); iban != "" {
		return "iban:" + iban, label, true, label != ""
	}
	if n := normalizeName(b.Name); n != "" {
		return "n:" + n, label, false, true
	}
	return "", "", false, false
}

// clean trims a display name to 120 runes.
func clean(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 120 {
		s = string(r[:120])
	}
	return s
}

// ---- categories ----

// categoryRule makes a payee's subscription cat when re matches its name (lower case and folded):
// the country pack's subscription rules, tried in order; none without a pack.
type categoryRule struct {
	cat Category
	re  *regexp.Regexp
}

// taxHintRule suggests kind with share for a subscription of cat, unless its lower-case name
// contains one of unless.
type taxHintRule struct {
	cat    Category
	kind   TaxKind
	share  decimal.Decimal
	unless []string
}

// payrollRule names insurers paid through payroll: re matches the name and not does not.
type payrollRule struct {
	re, not *regexp.Regexp
}

// addRules reads a subscription rules file into c, each list in file order.
func (c *brandCatalog) addRules(path string, f *subport.RulesFile) error {
	var errs []error
	fail := func(key, format string, args ...any) {
		errs = append(errs, fmt.Errorf("%s: entry %q: %s", path, key, fmt.Sprintf(format, args...)))
	}
	for _, r := range f.Categories {
		if !Category(r.Category).Valid() {
			fail(r.Key, "category %q is not a subscription category", r.Category)
			continue
		}
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			fail(r.Key, "pattern: %v", err)
			continue
		}
		c.categories = append(c.categories, categoryRule{cat: Category(r.Category), re: re})
	}
	for _, h := range f.TaxHints {
		share, err := decimal.NewFromString(h.Share)
		if !Category(h.Category).Valid() || !TaxKind(h.Kind).Valid() || err != nil {
			fail(h.Key, "category %q, kind %q or share %q is not one of subscriptions", h.Category, h.Kind, h.Share)
			continue
		}
		c.taxHints = append(c.taxHints, taxHintRule{cat: Category(h.Category), kind: TaxKind(h.Kind), share: share,
			unless: slices.Clone(h.Unless)})
	}
	for _, p := range f.Payroll {
		r := payrollRule{}
		var err error
		if r.re, err = regexp.Compile("(?i)" + p.Pattern); err != nil {
			fail(p.Key, "pattern: %v", err)
			continue
		}
		if p.Not != "" {
			if r.not, err = regexp.Compile("(?i)" + p.Not); err != nil {
				fail(p.Key, "not: %v", err)
				continue
			}
		}
		c.payroll = append(c.payroll, r)
	}
	return errors.Join(errs...)
}

// financeCategory maps finance's category keys.
var financeCategory = map[string]Category{
	"housing.rent": "rent", "housing.utilities": "utilities", "housing.energy": "utilities", "housing.internet": "telecom",
	"housing.broadcast": "broadcast", "insurance": "insurance", "insurance.health": "insurance", "insurance.liability": "insurance",
	"insurance.life": "insurance", "insurance.car": "insurance", "insurance.household": "insurance", "insurance.legal": "insurance",
	"health.fitness": "fitness", "subscriptions.streaming": "streaming", "subscriptions.software": "software",
	"subscriptions.news": "news", "mobility.public_transport": "mobility", "work.union": "membership",
}

// GuessCategory picks a category from the payee's name, else from finance's category of the
// bookings.
func GuessCategory(name, financeKey string) Category {
	n := " " + normalizeName(name) + " " + strings.ToLower(name) + " "
	for _, w := range brandsCatalog().categories {
		if w.re.MatchString(n) {
			return w.cat
		}
	}
	if c, ok := financeCategory[financeKey]; ok {
		return c
	}
	return "other"
}

// skipCategories are finance categories that are spending, not subscriptions, unless a SEPA
// mandate says otherwise (groceries every Saturday look weekly).
var skipCategories = []string{"groceries", "dining", "shopping", "mobility.fuel", "mobility.parking", "mobility.sharing",
	"cash", "travel", "transfers", "income", "savings", "taxes.income", "health.pharmacy", "health.doctor"}

// skippedCategory reports whether a weak series in this finance category is left out.
func skippedCategory(key string) bool {
	for _, p := range skipCategories {
		if key == p || strings.HasPrefix(key, p+".") {
			return true
		}
	}
	return false
}

// TaxHint suggests a tax mark for a category and name: the country pack's tax hints (DE:
// insurances that count as Vorsorgeaufwand — liability, accident, disability, term life, car
// liability; not contents or legal protection —, phone and internet as Werbungskosten with the
// usual 20 % work share); none without a pack.
//
// An insurer paid through payroll (the pack's payroll rules, DE: a statutory health insurer, GKV)
// gets no hint: its contributions are on the wage tax certificate, so a mark would count them twice
// (TaxHintReason says why).
func TaxHint(cat Category, name string) (TaxKind, decimal.Decimal) {
	if TaxHintReason(cat, name) != "" {
		return "", decimal.Zero
	}
	n := strings.ToLower(name)
	for _, h := range brandsCatalog().taxHints {
		if h.cat != cat {
			continue
		}
		if slices.ContainsFunc(h.unless, func(w string) bool { return strings.Contains(n, w) }) {
			return "", decimal.Zero
		}
		return h.kind, h.share
	}
	return "", decimal.Zero
}

// HintReasonPayroll: the insurance is paid through payroll and reported on the
// Lohnsteuerbescheinigung (statutory health and care insurance).
const HintReasonPayroll = "payroll"

// TaxHintReason says why TaxHint suggests no mark for a subscription where one might be expected:
// HintReasonPayroll for an insurer paid through payroll; "" otherwise.
func TaxHintReason(_ Category, name string) string {
	for _, r := range brandsCatalog().payroll {
		if r.re.MatchString(name) && (r.not == nil || !r.not.MatchString(name)) {
			return HintReasonPayroll
		}
	}
	return ""
}
