package payroll

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/internal/platform/payrollsys"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Plausibility (sanity) checks. A payslip or certificate whose values fail them is kept and shown
// with its review codes, but feeds no tax until the owner fixes or confirms it.

// Review codes.
const (
	ReviewGrossNotPositive  = "gross_not_positive"
	ReviewNetExceedsGross   = "net_exceeds_gross"
	ReviewNetZero           = "net_zero"
	ReviewTaxGrossTooHigh   = "tax_gross_exceeds_gross"
	ReviewLohnsteuerTooHigh = "lohnsteuer_too_high"
	ReviewYTDBelowMonth     = "ytd_below_month"
	ReviewYTDNotMonotonic   = "ytd_not_monotonic"
	ReviewPeriodOutsideYear = "period_outside_year"
	// ReviewCorrectionDelta: a correction that looks like the difference to the month, not its values.
	ReviewCorrectionDelta = "correction_delta"
	// ReviewPeriodMissing: a certificate without a period next to a dated one of the same employer.
	ReviewPeriodMissing = "period_missing"
	// ReviewReparsePending: an older parser's reading the current one could not confirm; it waits
	// for the full parse (LLM) or the owner's fix.
	ReviewReparsePending = "reparse_pending"
	// ReviewEmployerUnknown: a certificate without an employer while its person had several employers.
	ReviewEmployerUnknown = "employer_unknown"
)

var (
	cent1    = decimal.NewFromInt(1)
	maxLStRt = decimal.RequireFromString("0.45") // top rate; Lohnsteuer above 45 % of its base is a misread
)

// checkPayslip returns the review codes of a payslip's values ("" = plausible): Steuer-Brutto
// within the gross plus non-cash benefits, Lohnsteuer at most 45 % of its base, the month within
// its year-to-date column, net below gross.
func checkPayslip(p PayslipData) string {
	var codes []string
	if p.Kind == PayslipCorrection && !p.Gross.IsPositive() {
		// A correction carrying only a (negative) difference: it cannot replace the month as it is.
		codes = append(codes, ReviewCorrectionDelta)
	} else {
		if !p.Gross.IsPositive() {
			codes = append(codes, ReviewGrossNotPositive)
		}
		if p.Net.GreaterThan(p.Gross.Add(cent1)) {
			codes = append(codes, ReviewNetExceedsGross)
		}
		if p.Net.IsZero() && p.Gross.IsPositive() {
			codes = append(codes, ReviewNetZero)
		}
	}
	benefits := decimal.Zero
	for _, b := range p.Benefits {
		if b.Amount.IsPositive() {
			benefits = benefits.Add(b.Amount)
		}
	}
	if p.TaxGross != nil && p.TaxGross.GreaterThan(p.Gross.Abs().Add(benefits).Add(cent1)) {
		codes = append(codes, ReviewTaxGrossTooHigh)
	}
	base := p.Gross.Abs()
	if p.TaxGross != nil {
		base = p.TaxGross.Abs()
	}
	if p.Lohnsteuer != nil && p.Lohnsteuer.GreaterThan(base.Mul(maxLStRt).Add(cent1)) {
		codes = append(codes, ReviewLohnsteuerTooHigh)
	}
	if (p.YTDTaxGross != nil && p.TaxGross != nil && p.YTDTaxGross.Add(cent1).LessThan(*p.TaxGross)) ||
		(p.YTDLohnsteuer != nil && p.Lohnsteuer != nil && p.YTDLohnsteuer.Add(cent1).LessThan(*p.Lohnsteuer)) {
		codes = append(codes, ReviewYTDBelowMonth)
	}
	return strings.Join(codes, ",")
}

// checkCertificate returns the review codes of a certificate ("" = plausible).
func checkCertificate(c CertificateData) string {
	var codes []string
	if !c.Gross.IsPositive() {
		codes = append(codes, ReviewGrossNotPositive)
	}
	if c.Lohnsteuer.GreaterThan(c.Gross.Mul(maxLStRt).Add(cent1)) {
		codes = append(codes, ReviewLohnsteuerTooHigh)
	}
	if (c.PeriodFrom != nil && c.PeriodFrom.Year() != c.Year) || (c.PeriodTo != nil && c.PeriodTo.Year() != c.Year) {
		codes = append(codes, ReviewPeriodOutsideYear)
	}
	return strings.Join(codes, ",")
}

// employerKey compares employer names loosely: letters and digits of the first two words that are
// not a legal form or a generic word (legalForms), so "Muster Software GmbH", "MUSTER SOFTWARE GMBH,
// Berlin" and "Muster Software" match.
func employerKey(name string) string {
	ws := slices.DeleteFunc(words(name), func(w string) bool { return legalForms[w] })
	if len(ws) == 0 {
		ws = words(name) // a name made of generic words only keeps them
	}
	return strings.Join(ws[:min(2, len(ws))], " ")
}

// sameEmployerKey reports whether two employer keys name one employer: equal, or one is the other's
// first word ("ACME" and "ACME Services", "ACME Ltd."). Empty keys match nothing here; see
// identifyEmployers for unnamed sources.
func sameEmployerKey(ka, kb string) bool {
	if ka == "" || kb == "" {
		return false
	}
	return ka == kb || strings.HasPrefix(kb, ka+" ") || strings.HasPrefix(ka, kb+" ")
}

func sameEmployer(a, b string) bool { return sameEmployerKey(employerKey(a), employerKey(b)) }

// unionFind joins node names; the root of a set is its smallest name, so the result does not
// depend on the order of the unions.
type unionFind map[string]string

func (u unionFind) find(x string) string {
	for {
		p, ok := u[x]
		if !ok || p == x {
			return x
		}
		if gp, ok := u[p]; ok && gp != p {
			u[x] = gp
		}
		x = p
	}
}

func (u unionFind) union(a, b string) {
	ra, rb := u.find(a), u.find(b)
	switch {
	case ra < rb:
		u[rb] = ra
	case rb < ra:
		u[ra] = rb
	}
}

// identifyEmployers gives every payslip and certificate the identity of its employer (an opaque
// string, per person), so that copies and certificates find their payslips whatever the employer's
// spelling: names with the same key or one key the other's first word ("ACME GmbH", "ACME AI
// GmbH"); certificates with the same Steuernummer; payslips of one person and month with the same
// gross and net (copies, whatever employer each reading found — a misread title included). A
// source without an employer name joins the person's only employer of that year; with several it
// stays on its own (it never takes in every employer's payslips; see unnamedCertificates).
func identifyEmployers(slips []Payslip, certs []Certificate) (slipIDs, certIDs []string) {
	slipIDs, certIDs, _ = identify(slips, certs)
	return slipIDs, certIDs
}

// identify is identifyEmployers, plus the identities that carry an employer name.
func identify(slips []Payslip, certs []Certificate) (slipIDs, certIDs []string, named map[string]bool) {
	u := unionFind{}
	slipIDs, certIDs = make([]string, len(slips)), make([]string, len(certs))
	type ownerYear struct {
		owner uuid.UUID
		year  int
	}
	unnamed := map[ownerYear][]string{}
	namedByYear := map[ownerYear][]string{}
	keys := map[uuid.UUID]map[string]bool{}
	node := func(owner uuid.UUID, year int, employer, self string) string {
		k := employerKey(employer)
		oy := ownerYear{owner, year}
		if k == "" {
			n := owner.String() + "|e|" + self
			unnamed[oy] = append(unnamed[oy], n)
			return n
		}
		if keys[owner] == nil {
			keys[owner] = map[string]bool{}
		}
		keys[owner][k] = true
		n := owner.String() + "|n|" + k
		namedByYear[oy] = append(namedByYear[oy], n)
		return n
	}
	for i, p := range slips {
		slipIDs[i] = node(p.OwnerID, p.Period.Year(), p.Employer, "s"+p.ID.String()+strconv.Itoa(i))
	}
	for i, c := range certs {
		certIDs[i] = node(c.OwnerID, c.Year, c.Employer, "c"+c.ID.String()+strconv.Itoa(i))
		if no := taxNoKey(c.EmployerTaxNo); no != "" {
			u.union(certIDs[i], c.OwnerID.String()+"|t|"+no)
		}
	}
	for owner, ks := range keys {
		list := slices.Sorted(maps.Keys(ks))
		for i, a := range list {
			for _, b := range list[i+1:] {
				if sameEmployerKey(a, b) {
					u.union(owner.String()+"|n|"+a, owner.String()+"|n|"+b)
				}
			}
		}
	}
	copies := map[string]string{}
	for i, p := range slips {
		if !p.Gross.IsPositive() {
			continue
		}
		k := p.OwnerID.String() + "|" + p.Period.Format("2006-01") + "|" + contentKey(p)
		if first, ok := copies[k]; ok {
			u.union(first, slipIDs[i])
		} else {
			copies[k] = slipIDs[i]
		}
	}
	for oy, ns := range unnamed {
		roots := map[string]bool{}
		for _, n := range namedByYear[oy] {
			roots[u.find(n)] = true
		}
		if len(roots) != 1 {
			continue
		}
		for r := range roots {
			for _, n := range ns {
				u.union(n, r)
			}
		}
	}
	named = map[string]bool{}
	for _, ns := range namedByYear {
		for _, n := range ns {
			named[u.find(n)] = true
		}
	}
	for i := range slipIDs {
		slipIDs[i] = u.find(slipIDs[i])
	}
	for i := range certIDs {
		certIDs[i] = u.find(certIDs[i])
	}
	return slipIDs, certIDs, named
}

// taxNoKey is a Steuernummer's digits ("" when too short to identify an employer).
func taxNoKey(no string) string {
	var b strings.Builder
	for _, r := range no {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	if b.Len() < 8 {
		return ""
	}
	return b.String()
}

func parserRank(p Parser) int {
	switch p {
	case ParserManual:
		return 0
	case ParserDATEV:
		return 1
	}
	return 2
}

func dateOr(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// completeness counts the optional values a reading found: of two readings of one payslip (German
// print and English twin, layout parser and LLM) the fuller one is usually the right one.
func completeness(p Payslip) int {
	n := 0
	// KV, PV and AV count too: of a German print and its English twin the one whose Firmenzahler
	// rows were read feeds the Basis (§10 Abs. 1 Nr. 3 EStG) and R131.
	for _, v := range []*decimal.Decimal{p.TaxGross, p.Lohnsteuer, p.Payout, p.YTDTaxGross, p.RV, p.KV, p.PV, p.AV} {
		if v != nil {
			n++
		}
	}
	if p.IssuedOn != nil {
		n++
	}
	if p.Employer != "" {
		n++
	}
	return n
}

// betterCopy orders equal payslips for the one that represents them: plausible first, then the
// owner's own values, the fuller reading, the deterministic parser, a shared one (so both spouses see
// the same row) and the latest upload (the latest reading).
func betterCopy(x, y Payslip) int {
	return cmp.Or(
		cmp.Compare(boolInt(x.Review != ""), boolInt(y.Review != "")),
		cmp.Compare(boolInt(y.Parser == ParserManual), boolInt(x.Parser == ParserManual)),
		cmp.Compare(completeness(y), completeness(x)),
		cmp.Compare(parserRank(x.Parser), parserRank(y.Parser)),
		cmp.Compare(boolInt(x.Visibility != scope.Household), boolInt(y.Visibility != scope.Household)),
		y.CreatedAt.Compare(x.CreatedAt),
		strings.Compare(x.ID.String(), y.ID.String()))
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// resolvePayslips decides, among the payslips the caller sees, which one counts for each person,
// employer and month (Status, CanonicalID, Copies). Payslips with equal gross and net are copies of
// one payslip (a re-upload, DATEV's English "Pay Advice" twin, a mail import, the other parser's
// reading — whatever employer or Abrechnungsart each reading found); different payslips of one month
// are a correction: a manual fix wins, then a plausible one, then one marked as Korrektur, then the
// latest print date, then the latest upload. A supplement (Sonderabrechnung) stands next to the
// month's regular payslip. The input order is kept.
func resolvePayslips(slips []Payslip) []Payslip {
	ids, _ := identifyEmployers(slips, nil)
	return resolvePayslipsWith(slips, ids)
}

func resolvePayslipsWith(slips []Payslip, ids []string) []Payslip {
	out := slices.Clone(slips)
	groups := map[string][]int{}
	var order []string
	for i, p := range out {
		key := ids[i] + "|" + p.Period.Format("2006-01")
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], i)
	}
	for _, key := range order {
		idx := groups[key]
		// Clusters of equal values, each represented by its best copy. A cluster is a supplement when
		// any of its readings says so (the other parser may have read the twin as a regular one).
		clusters := map[string][]int{}
		var ckeys []string
		for _, i := range idx {
			k := contentKey(out[i])
			if _, ok := clusters[k]; !ok {
				ckeys = append(ckeys, k)
			}
			clusters[k] = append(clusters[k], i)
		}
		supplement := func(k string) bool {
			return slices.ContainsFunc(clusters[k], func(i int) bool { return out[i].Kind == PayslipSupplement })
		}
		var reps []int
		for _, k := range ckeys {
			members := clusters[k]
			slices.SortFunc(members, func(a, b int) int { return betterCopy(out[a], out[b]) })
			if supplement(k) {
				settle(out, members, members[0]) // adds to the month on its own
				continue
			}
			reps = append(reps, members[0])
		}
		if len(reps) == 0 {
			continue
		}
		flagCorrectionDeltas(out, reps, clusters)
		latest := func(i int) (issued, created time.Time) {
			for _, m := range clusters[contentKey(out[i])] {
				if t := dateOr(out[m].IssuedOn); t.After(issued) {
					issued = t
				}
				if out[m].CreatedAt.After(created) {
					created = out[m].CreatedAt
				}
			}
			return issued, created
		}
		slices.SortFunc(reps, func(a, b int) int {
			x, y := out[a], out[b]
			ia, ca := latest(a)
			ib, cb := latest(b)
			return cmp.Or(
				cmp.Compare(boolInt(y.Parser == ParserManual), boolInt(x.Parser == ParserManual)),
				cmp.Compare(boolInt(x.Review != ""), boolInt(y.Review != "")),
				cmp.Compare(boolInt(y.Kind == PayslipCorrection), boolInt(x.Kind == PayslipCorrection)),
				ib.Compare(ia), cb.Compare(ca), strings.Compare(x.ID.String(), y.ID.String()))
		})
		var rest []int
		for _, i := range idx {
			if !supplement(contentKey(out[i])) {
				rest = append(rest, i)
			}
		}
		settle(out, rest, reps[0])
	}
	markYTDBreaks(out, ids)
	return out
}

// settle makes winner the canonical payslip of members; the others are its copies (same values) or
// replaced by it.
func settle(out []Payslip, members []int, winner int) {
	for _, i := range members {
		out[i].CanonicalID = out[winner].ID
		switch {
		case i == winner:
			out[i].Status = SlipCanonical
		case contentKey(out[i]) == contentKey(out[winner]):
			out[i].Status = SlipDuplicate
			out[winner].Copies++
		default:
			out[i].Status = SlipReplaced
			out[winner].Copies++
		}
	}
}

// flagCorrectionDeltas marks a correction that is far below the month's plausible payslip: it most
// likely carries only the difference (a Nachberechnung read as a delta), and replacing the month
// with it would lose the month's wages. It stays out until the owner fixes it (a manual fix of the
// month's values wins over everything).
func flagCorrectionDeltas(out []Payslip, reps []int, clusters map[string][]int) {
	top := decimal.Zero
	for _, r := range reps {
		if p := out[r]; p.Kind != PayslipCorrection && p.Review == "" && p.Gross.GreaterThan(top) {
			top = p.Gross
		}
	}
	if !top.IsPositive() {
		return
	}
	half := top.Div(decimal.NewFromInt(2))
	for _, r := range reps {
		p := out[r]
		if p.Kind != PayslipCorrection || p.Parser == ParserManual || p.Review != "" || !p.Gross.LessThan(half) {
			continue
		}
		for _, m := range clusters[contentKey(p)] {
			out[m].Review = strings.Trim(out[m].Review+","+ReviewCorrectionDelta, ",")
		}
	}
}

func contentKey(p Payslip) string { return p.Gross.StringFixed(2) + "|" + p.Net.StringFixed(2) }

// markYTDBreaks flags the canonical payslips whose year-to-date Steuer-Brutto breaks the rise over
// the year (same person and employer): the months off the longest non-decreasing run are the
// misread ones, so one misread month does not take a correct neighbour down with it. A payslip the
// owner fixed is never flagged and does not count as evidence.
func markYTDBreaks(out []Payslip, ids []string) {
	type key struct {
		employer string
		year     int
	}
	byKey := map[key][]int{}
	for i, p := range out {
		if p.Status == SlipCanonical && p.YTDTaxGross != nil && p.Kind == PayslipRegular && p.Parser != ParserManual {
			k := key{ids[i], p.Period.Year()}
			byKey[k] = append(byKey[k], i)
		}
	}
	for _, idx := range byKey {
		slices.SortFunc(idx, func(a, b int) int { return out[a].Period.Compare(out[b].Period) })
		// Longest non-decreasing subsequence (n ≤ 12); ties keep the earlier months.
		n := len(idx)
		length, prev := make([]int, n), make([]int, n)
		best := 0
		for j := range n {
			length[j], prev[j] = 1, -1
			for k := range j {
				if !out[idx[j]].YTDTaxGross.Add(cent1).LessThan(*out[idx[k]].YTDTaxGross) && length[k]+1 > length[j] {
					length[j], prev[j] = length[k]+1, k
				}
			}
			if length[j] > length[best] {
				best = j
			}
		}
		keep := make([]bool, n)
		for j := best; j >= 0; j = prev[j] {
			keep[j] = true
		}
		for j, i := range idx {
			if !keep[j] {
				out[i].Review = strings.Trim(out[i].Review+","+ReviewYTDNotMonotonic, ",")
			}
		}
	}
}

// certSpan is a certificate's period (line 1) within its year; dated says both ends were read (no
// period read = the whole year).
func certSpan(c Certificate) (from, to time.Time, dated bool) {
	from = time.Date(c.Year, 1, 1, 0, 0, 0, 0, time.UTC)
	to = time.Date(c.Year, 12, 31, 0, 0, 0, 0, time.UTC)
	if c.PeriodFrom != nil && c.PeriodFrom.Year() == c.Year {
		from = time.Date(c.Year, c.PeriodFrom.Month(), c.PeriodFrom.Day(), 0, 0, 0, 0, time.UTC)
	}
	if c.PeriodTo != nil && c.PeriodTo.Year() == c.Year {
		to = time.Date(c.Year, c.PeriodTo.Month(), c.PeriodTo.Day(), 0, 0, 0, 0, time.UTC)
	}
	return from, to, c.PeriodFrom != nil && c.PeriodTo != nil
}

// monthSpan is a certificate's period as months of its year (1..12), every month it touches.
func monthSpan(c Certificate) (from, to int) {
	f, t, _ := certSpan(c)
	return int(f.Month()), int(t.Month())
}

func certContentKey(c Certificate) string {
	f, t, _ := certSpan(c)
	return c.Gross.StringFixed(2) + "|" + c.Lohnsteuer.StringFixed(2) + "|" + f.Format(time.DateOnly) + "|" + t.Format(time.DateOnly)
}

// resolveCertificates decides which Lohnsteuerbescheinigungen count, per person, year and employer:
// certificates for distinct periods (an employer change, a second employment period, also within
// one month: 01.01.–15.06. and 16.06.–31.12.) all count; a certificate with the same values as
// another is a copy (the English print, a re-upload); one whose period overlaps another's by date
// with different values is replaced by the corrected one (marked korrigiert, else the later print
// date, else the later upload). Plausible certificates win over implausible ones, dated ones over
// one whose period was not read; such an undated one that differs from a dated one is left for
// review instead of replacing or hiding it. The input order is kept.
func resolveCertificates(certs []Certificate) []Certificate {
	_, ids := identifyEmployers(nil, certs)
	return resolveCertificatesWith(certs, ids)
}

func resolveCertificatesWith(certs []Certificate, ids []string) []Certificate {
	out := slices.Clone(certs)
	groups := map[string][]int{}
	var order []string
	for i, c := range out {
		key := ids[i] + "|" + strconv.Itoa(c.Year)
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], i)
	}
	dated := func(c Certificate) bool { _, _, d := certSpan(c); return d }
	for _, key := range order {
		idx := slices.Clone(groups[key])
		slices.SortFunc(idx, func(a, b int) int {
			x, y := out[a], out[b]
			return cmp.Or(
				cmp.Compare(boolInt(x.Review != ""), boolInt(y.Review != "")),
				cmp.Compare(boolInt(!dated(x)), boolInt(!dated(y))),
				cmp.Compare(boolInt(y.Corrected), boolInt(x.Corrected)),
				dateOr(y.IssuedOn).Compare(dateOr(x.IssuedOn)),
				// Same print: prefer the shared copy and the deterministic parser; else the later upload.
				cmp.Compare(boolInt(x.Visibility != scope.Household), boolInt(y.Visibility != scope.Household)),
				cmp.Compare(parserRank(x.Parser), parserRank(y.Parser)),
				y.CreatedAt.Compare(x.CreatedAt), strings.Compare(x.ID.String(), y.ID.String()))
		})
		var accepted []int
		for _, i := range idx {
			f, t, _ := certSpan(out[i])
			over := -1
			for _, a := range accepted {
				af, at, _ := certSpan(out[a])
				if !f.After(at) && !af.After(t) {
					over = a
					break
				}
			}
			switch {
			case over < 0:
				out[i].Status, out[i].CanonicalID = SlipCanonical, out[i].ID
				accepted = append(accepted, i)
			case certContentKey(out[i]) == certContentKey(out[over]):
				out[i].Status, out[i].CanonicalID = SlipDuplicate, out[over].ID
			case !dated(out[i]):
				out[i].Status, out[i].CanonicalID = SlipCanonical, out[i].ID
				out[i].Review = strings.Trim(out[i].Review+","+ReviewPeriodMissing, ",")
			default:
				out[i].Status, out[i].CanonicalID = SlipReplaced, out[over].ID
			}
		}
	}
	return out
}

// resolveYear resolves the year's payslips and certificates together (one employer identity for
// both) and marks the payslips a certificate covers.
func resolveYear(slips []Payslip, certs []Certificate) ([]Payslip, []Certificate) {
	sids, cids, named := identify(slips, certs)
	slips, certs = resolvePayslipsWith(slips, sids), resolveCertificatesWith(certs, cids)
	markUnnamedCertificates(certs, cids, named)
	markCovered(slips, certs)
	return slips, certs
}

// markUnnamedCertificates leaves for review a certificate whose employer was not read when its
// person had several employers that year: it cannot say whose months it covers (it would otherwise
// either hide every employer's payslips or count on top of its own employer's).
func markUnnamedCertificates(certs []Certificate, ids []string, named map[string]bool) {
	for i, c := range certs {
		if named[ids[i]] || c.Status != SlipCanonical {
			continue
		}
		others := false
		for id := range named {
			if strings.HasPrefix(id, c.OwnerID.String()+"|") {
				others = true
				break
			}
		}
		if others {
			certs[i].Review = joinReview(c.Review, ReviewEmployerUnknown)
		}
	}
}

// markCovered sets Covered on the payslips whose month a counting certificate of the same person and
// employer covers (any day of it).
func markCovered(slips []Payslip, certs []Certificate) {
	sids, cids := identifyEmployers(slips, certs)
	for i := range slips {
		p := &slips[i]
		for j, c := range certs {
			if c.Status != SlipCanonical || c.Review != "" || c.Year != p.Period.Year() || sids[i] != cids[j] {
				continue
			}
			if f, t := monthSpan(c); int(p.Period.Month()) >= f && int(p.Period.Month()) <= t {
				p.Covered = true
			}
		}
	}
}

// wageGroup collects one person's sources for one employer.
type wageGroup struct {
	owner    uuid.UUID
	employer string
	certs    []Certificate
	slips    []Payslip
}

// summarize builds the year's wages per person and employer from resolved payslips and certificates
// (see port.WageSummary): counting certificates for the months they cover, the canonical plausible
// payslips for the months no certificate covers — never both for one month. The resolver chooses the
// sources; the pack's Summarize sums them (the line mapping, pack_de.go).
func summarize(year int, slips []Payslip, certs []Certificate) []port.WageSummary {
	sids, cids := identifyEmployers(slips, certs)
	var groups []*wageGroup
	byID := map[string]*wageGroup{}
	group := func(id string, owner uuid.UUID) *wageGroup {
		g := byID[id]
		if g == nil {
			g = &wageGroup{owner: owner}
			byID[id] = g
			groups = append(groups, g)
		}
		return g
	}
	for i, c := range certs {
		if c.Year != year {
			continue
		}
		g := group(cids[i], c.OwnerID)
		if g.employer == "" {
			g.employer = c.Employer
		}
		g.certs = append(g.certs, c)
	}
	for i, p := range slips {
		if p.Period.Year() != year {
			continue
		}
		g := group(sids[i], p.OwnerID)
		if g.employer == "" {
			g.employer = p.Employer
		}
		g.slips = append(g.slips, p)
	}
	out := make([]port.WageSummary, 0, len(groups))
	for _, g := range groups {
		// A previous employer's wages may be in this employer's running total (it took over the
		// year's figures): the same person's other employers' sources that end before this one's
		// first month and before the gap explain that much of it.
		prior := func(before int) decimal.Decimal {
			end := min(before, g.firstMonth())
			sum := decimal.Zero
			for _, h := range groups {
				if h != g && h.owner == g.owner {
					sum = sum.Add(h.countedBefore(end))
				}
			}
			return sum
		}
		out = append(out, g.summary(year, prior))
	}
	return out
}

// countingSource reports whether a payslip or certificate is one the summary sums.
func countingSource(status SlipStatus, review string) bool {
	return status == SlipCanonical && review == ""
}

// firstMonth is the first month (1..12) any of the group's counting sources covers; 13 without one.
func (g *wageGroup) firstMonth() int {
	first := 13
	for _, c := range g.certs {
		if countingSource(c.Status, c.Review) {
			f, _ := monthSpan(c)
			first = min(first, f)
		}
	}
	for _, p := range g.slips {
		if countingSource(p.Status, p.Review) {
			first = min(first, int(p.Period.Month()))
		}
	}
	return first
}

// countedBefore is the Steuer-Brutto the group's counting sources hold for months before m: its
// certificates that end before m and its payslips of months before m that no counting certificate
// covers (Steuer-Brutto, else the gross).
func (g *wageGroup) countedBefore(m int) decimal.Decimal {
	sum := decimal.Zero
	var covered [13]bool
	for _, c := range g.certs {
		if !countingSource(c.Status, c.Review) {
			continue
		}
		f, t := monthSpan(c)
		for k := f; k <= t; k++ {
			covered[k] = true
		}
		if t < m {
			sum = sum.Add(c.Gross)
		}
	}
	for _, p := range g.slips {
		k := int(p.Period.Month())
		if !countingSource(p.Status, p.Review) || k >= m || covered[k] {
			continue
		}
		if p.TaxGross != nil {
			sum = sum.Add(*p.TaxGross)
		} else {
			sum = sum.Add(p.Gross)
		}
	}
	return sum
}

func (g *wageGroup) summary(year int, prior func(before int) decimal.Decimal) port.WageSummary {
	w := port.WageSummary{PersonID: g.owner, Employer: g.employer, Year: year, Visibility: scope.Household}
	vis := func(v scope.Visibility) {
		if v == scope.Private {
			w.Visibility = scope.Private
		}
	}
	addDoc := func(id uuid.UUID) {
		if !slices.Contains(w.DocumentIDs, id) {
			w.DocumentIDs = append(w.DocumentIDs, id)
		}
	}
	var covered [13]bool
	var counting []Certificate
	// summed are the sources the year's totals come from, for the pack's line mapping.
	var summed struct {
		slips []payrollsys.Payslip
		certs []payrollsys.Certificate
	}
	for _, c := range g.certs {
		vis(c.Visibility)
		switch {
		case c.Status != SlipCanonical:
			addDoc(c.DocumentID) // a copy or the replaced original: evidence, not summed
			continue
		case c.Review != "":
			w.NeedsReview++
			continue
		}
		counting = append(counting, c)
		f, t := monthSpan(c)
		for m := f; m <= t; m++ {
			covered[m] = true
		}
		w.Certificate = true
		if w.CertificateID == uuid.Nil {
			w.CertificateID = c.ID
		}
		addDoc(c.DocumentID)
		summed.certs = append(summed.certs, certOf(c.CertificateData))
		pf, pt, _ := certSpan(c)
		w.Basis = append(w.Basis, port.WageBasis{Kind: port.BasisCertificate, From: f, To: t, Gross: c.Gross,
			Lohnsteuer: c.Lohnsteuer, CertificateID: c.ID, Corrected: c.Corrected, PeriodFrom: pf, PeriodTo: pt})
	}
	slices.SortFunc(g.slips, func(a, b Payslip) int { return b.Period.Compare(a.Period) })
	chain := ytdChainOf(g.slips)
	derived := chain.deriveTaxGross(g.slips)
	// Payslip totals per month, to check the certificates against.
	monthSum := map[int]decimal.Decimal{}
	var slipBasis *port.WageBasis
	for _, p := range g.slips {
		vis(p.Visibility)
		addDoc(p.DocumentID)
		w.SourcePayslipIDs = append(w.SourcePayslipIDs, p.ID)
		m := int(p.Period.Month())
		switch {
		case p.Status != SlipCanonical:
			w.Duplicates++
			if strings.Contains(p.Review, ReviewCorrectionDelta) && !covered[m] {
				w.NeedsReview++ // a correction that could not replace the month waits for the owner
			}
			continue
		case p.Review != "":
			if !covered[m] {
				w.NeedsReview++
			}
			w.SlipMonths = append(w.SlipMonths, slipMonth(p, m, p.Gross, covered[m]))
			w.SlipMonths[len(w.SlipMonths)-1].Review = true
			continue
		}
		if w.Months == 0 {
			w.TaxClass, w.Faktor = p.TaxClass, p.Faktor != nil
		}
		if w.VacationMonth == 0 && p.VacationTaken != nil { // newest first: the latest counter
			w.VacationTaken, w.VacationMonth = *p.VacationTaken, m
		}
		if p.VacationTaken != nil {
			if w.VacationCounters == nil {
				w.VacationCounters = map[int]decimal.Decimal{}
			}
			if _, seen := w.VacationCounters[m]; !seen { // newest first: a month's latest payslip wins
				w.VacationCounters[m] = *p.VacationTaken
			}
		}
		w.Months++
		w.PayslipIDs = append(w.PayslipIDs, p.ID)
		w.BAV = w.BAV.Add(val(p.BAV))
		if p.Parser == ParserDATEV && p.BAV != nil && p.BAV.IsPositive() {
			// Only the layout parser tells the employer's bAV line apart (an LLM reading or a manual
			// row may hold it inside BAV or not at all): the subsidy check compares these months only.
			w.BAVMonths++
			w.BAVChecked = w.BAVChecked.Add(*p.BAV)
			w.BAVEmployer = w.BAVEmployer.Add(val(p.BAVEmployer))
		}
		gross := p.Gross
		taxGross := p.TaxGross
		if d, ok := derived[p.ID]; ok {
			taxGross = &d
			if !slices.Contains(w.DerivedMonths, m) {
				w.DerivedMonths = append(w.DerivedMonths, m)
			}
		}
		if taxGross != nil {
			gross = *taxGross
		}
		monthSum[m] = monthSum[m].Add(gross)
		w.SlipMonths = append(w.SlipMonths, slipMonth(p, m, gross, covered[m]))
		if covered[m] {
			continue // the certificate says it; the payslip backs it up
		}
		w.SlipMonths[len(w.SlipMonths)-1].Summed = true
		w.PayslipMonths++
		gs := slipOf(p.PayslipData)
		gs.TaxableGross = taxGross // printed, or derived from the year-to-date chain
		summed.slips = append(summed.slips, gs)
		w.RVByMonth[m] = w.RVByMonth[m].Add(val(p.RV))
		if slipBasis == nil {
			slipBasis = &port.WageBasis{Kind: port.BasisPayslips}
		}
		if !slices.Contains(slipBasis.Months, m) {
			slipBasis.Months = append(slipBasis.Months, m)
		}
		slipBasis.Gross = slipBasis.Gross.Add(gross)
	}
	deSummary(&w, dePayroll.Summarize(year, summed.slips, summed.certs))
	if slipBasis != nil {
		slices.Sort(slipBasis.Months)
		slipBasis.From, slipBasis.To = slipBasis.Months[0], slipBasis.Months[len(slipBasis.Months)-1]
		w.Basis = append(w.Basis, *slipBasis)
	}
	// The certificates are checked against the payslips when every month they cover has one
	// (together: two certificates may share a month, 01.01.–15.06. and 16.06.–31.12.).
	if len(counting) > 0 {
		sum, lines, complete := decimal.Zero, decimal.Zero, true
		for m := 1; m <= 12 && complete; m++ {
			if !covered[m] {
				continue
			}
			s, ok := monthSum[m]
			complete = ok
			sum = sum.Add(s)
		}
		for _, c := range counting {
			lines = lines.Add(c.Gross)
		}
		if complete {
			w.MismatchChecked = true
			if diff := sum.Sub(lines); diff.Abs().GreaterThan(cent1) {
				if chain.matches(counting) {
					// The payslips' own year-to-date totals agree with line 3: later payslips restated
					// earlier months (Nachberechnung), which the months' own columns do not show.
					w.Restated = diff
				} else {
					w.Mismatch = diff
				}
			}
		}
	}
	slices.Sort(w.DerivedMonths)
	w.SlipMonths = mergeSlipMonths(w.SlipMonths)
	w.Uncovered, w.UncoveredBefore, w.UncoveredMonth = chain.uncovered(counting, covered, monthSum, prior)
	slices.SortFunc(w.Basis, func(a, b port.WageBasis) int { return cmp.Compare(a.From, b.From) })
	return w
}

// slipMonth is a canonical payslip's month for the SV plausibility check (port.SlipMonth).
func slipMonth(p Payslip, m int, gross decimal.Decimal, covered bool) port.SlipMonth {
	sm := port.SlipMonth{Month: m, Covered: covered, Gross: gross, KV: val(p.KV), PV: val(p.PV), RV: val(p.RV), AV: val(p.AV),
		Lohnsteuer: val(p.Lohnsteuer), OneOff: decimal.Max(val(p.OneOff), val(p.Equity))}
	for _, f := range []struct {
		key string
		v   *decimal.Decimal
	}{{"kv", p.KV}, {"pv", p.PV}, {"rv", p.RV}, {"av", p.AV}} {
		if f.v == nil || f.v.IsZero() {
			sm.Unprinted = append(sm.Unprinted, f.key)
		}
	}
	return sm
}

// mergeSlipMonths sorts the months and joins a month's regular payslip with its supplement (a
// separate Abrechnung of sonstige Bezüge adds to the month): amounts add, a field is unprinted only
// when neither prints it.
func mergeSlipMonths(ms []port.SlipMonth) []port.SlipMonth {
	slices.SortStableFunc(ms, func(a, b port.SlipMonth) int { return cmp.Compare(a.Month, b.Month) })
	var out []port.SlipMonth
	for _, m := range ms {
		if n := len(out); n > 0 && out[n-1].Month == m.Month {
			o := &out[n-1]
			o.Summed, o.Covered, o.Review = o.Summed || m.Summed, o.Covered || m.Covered, o.Review && m.Review
			o.Gross, o.KV, o.PV, o.RV, o.AV = o.Gross.Add(m.Gross), o.KV.Add(m.KV), o.PV.Add(m.PV), o.RV.Add(m.RV), o.AV.Add(m.AV)
			o.Lohnsteuer, o.OneOff = o.Lohnsteuer.Add(m.Lohnsteuer), o.OneOff.Add(m.OneOff)
			o.Unprinted = slices.DeleteFunc(o.Unprinted, func(f string) bool { return !slices.Contains(m.Unprinted, f) })
			continue
		}
		out = append(out, m)
	}
	return out
}

// ytdChain is one person's and employer's year-to-date Steuer-Brutto as the layout parser read it
// from the canonical regular payslips that passed every check (markYTDBreaks among them), by month.
// It is the payroll office's own running total, so it sees what the months' columns miss: wages
// before the first payslip and restated months (Nachberechnung).
type ytdChain map[int]Payslip

func ytdChainOf(slips []Payslip) ytdChain {
	c := ytdChain{}
	for _, p := range slips {
		if p.Status == SlipCanonical && p.Review == "" && p.Kind == PayslipRegular && p.Parser == ParserDATEV &&
			p.YTDTaxGross != nil && p.YTDTaxGross.IsPositive() {
			c[int(p.Period.Month())] = p
		}
	}
	return c
}

// before is the year-to-date Steuer-Brutto up to the end of month m-1: the previous month's total,
// or the month's total minus its own Steuer-Brutto.
func (c ytdChain) before(m int) (decimal.Decimal, bool) {
	if m <= 1 {
		return decimal.Zero, true
	}
	if p, ok := c[m-1]; ok {
		return *p.YTDTaxGross, true
	}
	if p, ok := c[m]; ok && p.TaxGross != nil {
		return p.YTDTaxGross.Sub(*p.TaxGross), true
	}
	return decimal.Zero, false
}

// deriveTaxGross fills a canonical month without a Steuer-Brutto (an LLM reading of a summary) from
// its neighbours' running totals: YTD(next) − YTD(prev) − Steuer-Brutto(next). Only between two
// adjacent chain months, and only when the result is plausible: positive and at most 10 % above the
// month's gross plus benefits (a reading without Steuer-Brutto may also have missed a taxable
// benefit; the running totals of the payroll office are the better figure).
func (c ytdChain) deriveTaxGross(slips []Payslip) map[uuid.UUID]decimal.Decimal {
	out := map[uuid.UUID]decimal.Decimal{}
	for _, p := range slips {
		if p.Status != SlipCanonical || p.Review != "" || p.Kind != PayslipRegular || p.TaxGross != nil {
			continue
		}
		m := int(p.Period.Month())
		prev, okP := c[m-1]
		next, okN := c[m+1]
		if !okP || !okN || next.TaxGross == nil {
			continue
		}
		v := next.YTDTaxGross.Sub(*prev.YTDTaxGross).Sub(*next.TaxGross)
		limit := p.Gross.Abs().Mul(decimal.RequireFromString("1.1")).Add(cent1)
		for _, b := range p.Benefits {
			if b.Amount.IsPositive() {
				limit = limit.Add(b.Amount)
			}
		}
		if v.IsPositive() && !v.GreaterThan(limit) {
			out[p.ID] = v.Round(2)
		}
	}
	return out
}

// matches reports whether the running totals over every counting certificate's months equal its
// line 3 within a euro (each certificate's first and last month must be readable from the chain).
func (c ytdChain) matches(counting []Certificate) bool {
	if len(counting) == 0 {
		return false
	}
	for _, cert := range counting {
		f, t := monthSpan(cert)
		end, ok := c[t]
		if !ok {
			return false
		}
		start, ok := c.before(f)
		if !ok {
			return false
		}
		if end.YTDTaxGross.Sub(start).Sub(cert.Gross).Abs().GreaterThan(cent1) {
			return false
		}
	}
	return true
}

// uncovered is the Steuer-Brutto the latest running total shows that no counting source holds:
// latest YTD − (the certificates up to that month + the payslip months summed). It is reported only
// above max(1 €, 10 % of the median month), with the month before which it first shows (the first
// chain month whose total exceeds the months' own figures) and the payslip month that shows it.
// prior(before) is what other sources of the person hold before that month (a previous employer's
// certificate or payslips); it is taken off the gap.
func (c ytdChain) uncovered(counting []Certificate, covered [13]bool, monthSum map[int]decimal.Decimal,
	prior func(before int) decimal.Decimal) (decimal.Decimal, int, int) {
	last := 0
	for m := range c {
		last = max(last, m)
	}
	if last == 0 {
		return decimal.Zero, 0, 0
	}
	counted := decimal.Zero
	for _, cert := range counting {
		f, t := monthSpan(cert)
		switch {
		case t <= last:
			counted = counted.Add(cert.Gross)
		case f <= last:
			return decimal.Zero, 0, 0 // the certificate runs past the latest total: not comparable
		}
	}
	var months []decimal.Decimal
	for m := 1; m <= last; m++ {
		if s, ok := monthSum[m]; ok {
			months = append(months, s)
			if !covered[m] {
				counted = counted.Add(s)
			}
		}
	}
	threshold := decimal.Max(cent1, medianOf(months).Div(decimal.NewFromInt(10)))
	gap := c[last].YTDTaxGross.Sub(counted)
	if !gap.GreaterThan(threshold) {
		return decimal.Zero, 0, 0
	}
	before := last
	running := decimal.Zero
	for m := 1; m <= last; m++ {
		running = running.Add(monthSum[m])
		if p, ok := c[m]; ok && p.YTDTaxGross.Sub(running).GreaterThan(threshold) {
			// The first month whose total runs ahead of the months' own figures: the missing wages
			// lie before the run of months with a source that ends in it (a month with no source at
			// all is part of the shortfall). When every month from January has one, the months
			// themselves read short, and the shortfall shows in m.
			before = m
			for k := m; k >= 1; k-- {
				if _, ok := monthSum[k]; !ok {
					break
				}
				before = k
			}
			if before == 1 {
				before = m
			}
			break
		}
	}
	if prior != nil {
		if gap = gap.Sub(prior(before)); !gap.GreaterThan(threshold) {
			return decimal.Zero, 0, 0
		}
	}
	return gap.Round(2), before, last
}

func val(d *decimal.Decimal) decimal.Decimal {
	if d == nil {
		return decimal.Zero
	}
	return *d
}
