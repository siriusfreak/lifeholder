package payroll

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The salary matcher (roadmap #8, G6): each payslip's Auszahlungsbetrag against the bank credit from
// the employer. Pure functions over the owner's payslips and the bookings the owner can see; the
// service stores the verdicts, the evidence links and the to-dos.

// Matching windows and tolerances.
const (
	// A month's salary is looked for within this many days around the employer's pay day (the month's
	// end unless the employer's credits show another day).
	windowHalfDays = 15
	// The pay day is learnt from credits between this many days before the month starts (Bezüge paid
	// in advance) and searchAfterDays into the next month.
	searchBeforeDays = 20
	searchAfterDays  = 16
	// Credits whose day differs by at most this many days count as the same pay day.
	payDayTolerance = 3
	// An offset this close to monthEndOffset is the month's end (28 to 31 days).
	monthEndOffset = 29
	// The bank books a few days late: a payslip is missing only this long after its window closed.
	missingGraceDays = 3
	// nearCents: a credit within this much of the payout is the payout (rounding, bank fees).
	nearCents = 100
	// A negative payout (the wage tax on an RSU vest above the month's cash pay) is paid back to the
	// employer between this many days before and after the pay day.
	repayBeforeDays = 10
	repayAfterDays  = 45
	// A payout this much above the employer's usual one marks a bonus month.
	bonusFactor = "1.25"
	// Payouts of at least this many other months are needed to call one unusual.
	bonusMinMonths = 3
)

// salaryWordRe finds salary wording in a booking (purpose code SALA, "LOHN/GEHALT 10/2026", "Bezüge").
var salaryWordRe = regexp.MustCompile(`(?i)\b(lohn|l(ö|oe)hne|gehalt|geh(ä|ae)lter|bez(ü|ue)ge|entgelt|verg(ü|ue)tung|` +
	`salary|payroll|sala)\b`)

// repayWorded reports whether a booking says it pays back the tax on an equity vest.
func repayWorded(b finport.Booking) bool { return finport.EquityTaxWorded(b.Name + " " + b.Purpose) }

// legalForms are words of a company name that say nothing about which company it is: legal forms,
// articles, and the generic or regional words many unrelated names start with ("Deutsche Telekom"
// and "Deutsche Rentenversicherung").
var legalForms = map[string]bool{"gmbh": true, "mbh": true, "ag": true, "se": true, "kg": true, "co": true, "kgaa": true,
	"ug": true, "gbr": true, "ohg": true, "ev": true, "e": true, "v": true, "ggmbh": true, "ltd": true, "inc": true,
	"llc": true, "plc": true, "bv": true, "nv": true, "sa": true, "sarl": true, "holding": true, "group": true,
	"gruppe": true, "deutschland": true, "germany": true, "der": true, "die": true, "das": true, "und": true, "the": true,
	"deutsche": true, "deutscher": true, "deutsches": true, "deutschen": true, "german": true, "berliner": true,
	"berlin": true, "hamburger": true, "münchner": true, "muenchner": true, "frankfurter": true, "kölner": true,
	"europe": true, "european": true, "europa": true, "international": true, "internationale": true, "global": true,
	"firma": true, "gesellschaft": true, "aktiengesellschaft": true, "unternehmen": true, "verwaltung": true, "services": true, "service": true,
	"for": true, "für": true, "fuer": true, "von": true, "mit": true, "neue": true, "new": true}

// employerTokens are the distinctive words of an employer name ("Muster Software GmbH" → muster,
// software).
func employerTokens(name string) []string {
	var out []string
	for _, w := range words(name) {
		if len([]rune(w)) >= 3 && !legalForms[w] {
			out = append(out, w)
		}
	}
	return out
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r > 127)
	})
}

// namesEmployer says whether a booking names the employer: its first two distinctive words (the one
// word of a one-word name) appear as words in the booking's name or purpose.
func namesEmployer(tokens []string, b finport.Booking) bool {
	if len(tokens) == 0 {
		return false
	}
	ws := words(b.Name + " " + b.MerchantName + " " + b.Purpose)
	for _, t := range tokens[:min(2, len(tokens))] {
		if !slices.Contains(ws, t) {
			return false
		}
	}
	return true
}

// payDay is when an employer pays a month: at the month's end, or a fixed number of days after the
// month starts (the 15th of the month, Bezüge paid in advance on the last days of the month before).
type payDay struct {
	offset   int
	monthEnd bool
}

var monthEndPay = payDay{monthEnd: true}

func (d payDay) target(period time.Time) time.Time {
	if d.monthEnd {
		return period.AddDate(0, 1, -1)
	}
	return period.AddDate(0, 0, d.offset)
}

// salaryWindow is the payment window of a payslip month: the pay day ± windowHalfDays.
func salaryWindow(period time.Time, d payDay) (from, to time.Time) {
	t := d.target(period)
	return t.AddDate(0, 0, -windowHalfDays), t.AddDate(0, 0, windowHalfDays+1)
}

// searchWindow is where a month's salary could be at all, for learning the pay day and the IBAN.
func searchWindow(period time.Time) (from, to time.Time) {
	return period.AddDate(0, 0, -searchBeforeDays), period.AddDate(0, 1, searchAfterDays)
}

// salaryResult is the matcher's verdict for one payslip, or an extra employer credit (PayslipID nil).
type salaryResult struct {
	PayslipID  uuid.UUID
	Employer   string
	Period     time.Time
	Status     string
	Booking    *finport.Booking
	Expected   *decimal.Decimal
	Confidence float64
	Bonus      bool
	// Due is the end of the payment window (exclusive).
	Due time.Time
	// Repaid is the owner's debit that pays the employer back a negative payout (status no_payout:
	// the vest's wage tax above the cash pay), RepaidConfidence how sure the matcher is.
	Repaid           *finport.Booking
	RepaidConfidence float64
}

// matchInput is what one run sees.
type matchInput struct {
	Owner    uuid.UUID         // whose run this is
	Slips    []Payslip         // the owner's own payslips
	Bookings []finport.Booking // every booking the owner can see
	// Manual maps a payslip the owner settled by hand to its linked transaction (uuid.Nil: none);
	// the matcher leaves it alone, reserves the transaction and learns the employer's IBAN from it.
	Manual map[uuid.UUID]uuid.UUID
	// Reserved are credits another household member's payslip already claims (a spouse with the same
	// employer, paid to a shared account): never this owner's salary or bonus.
	Reserved map[uuid.UUID]bool
	Now      time.Time
}

type candidate struct {
	slip    int
	booking int
	score   float64
	status  string
	foreign bool // on an account the owner does not own
	days    int  // distance from the employer's pay day, for ties
}

// matchSalaries returns one result per payslip that is not settled by hand, plus the extra credits.
func matchSalaries(in matchInput) []salaryResult {
	slips := slices.Clone(in.Slips)
	slices.SortStableFunc(slips, func(a, b Payslip) int {
		return cmp.Or(a.Period.Compare(b.Period), b.CreatedAt.Compare(a.CreatedAt))
	})
	byID := map[uuid.UUID]int{}
	credits := make([]bool, len(in.Bookings))
	used := make([]bool, len(in.Bookings))
	for i, b := range in.Bookings {
		byID[b.ID] = i
		credits[i] = b.Amount.IsPositive() && b.Currency == "EUR" && !b.IsTransfer
		used[i] = in.Reserved[b.ID]
	}
	knownIBAN := map[string]map[string]bool{} // employer key → IBANs its salary came from
	learn := func(key string, b finport.Booking) {
		if b.CounterpartyIBAN == "" {
			return
		}
		if knownIBAN[key] == nil {
			knownIBAN[key] = map[string]bool{}
		}
		knownIBAN[key][b.CounterpartyIBAN] = true
	}
	salaryAccounts := map[string]map[uuid.UUID]bool{} // employer key → accounts its salary arrived on
	salaryAccount := func(key string, b finport.Booking) {
		if salaryAccounts[key] == nil {
			salaryAccounts[key] = map[uuid.UUID]bool{}
		}
		salaryAccounts[key][b.AccountID] = true
	}

	// Primary payslip per employer and month: the canonical one (resolvePayslips); its copies and the
	// payslips a correction replaced are superseded. A supplement is matched on its own.
	results := make([]salaryResult, len(slips))
	primary := make([]bool, len(slips))
	for i, p := range resolvePayslips(slips) {
		results[i] = salaryResult{PayslipID: p.ID, Employer: p.Employer, Period: p.Period, Expected: p.Payout,
			Bonus: positive(p.OneOff) || positive(p.Equity)}
		if p.Status != SlipCanonical {
			results[i].Status = port.SalarySuperseded
			continue
		}
		primary[i] = true
	}
	for i, p := range slips {
		if txID, ok := in.Manual[p.ID]; ok {
			primary[i] = false
			if j, ok := byID[txID]; ok {
				used[j] = true
				learn(employerKey(p.Employer), in.Bookings[j])
				salaryAccount(employerKey(p.Employer), in.Bookings[j])
			}
		}
	}
	markBonus(slips, primary, results)

	// Learn employer IBANs from unambiguous matches first: exact amount and the employer's name.
	for i, p := range slips {
		if !primary[i] || !positive(p.Payout) {
			continue
		}
		from, to := searchWindow(p.Period)
		tokens := employerTokens(p.Employer)
		for j, b := range in.Bookings {
			if credits[j] && !used[j] && inWindow(b, from, to) && b.Amount.Equal(*p.Payout) && namesEmployer(tokens, b) {
				learn(employerKey(p.Employer), b)
			}
		}
	}
	strong := func(key string, tokens []string, b finport.Booking) bool {
		return namesEmployer(tokens, b) || knownIBAN[key][b.CounterpartyIBAN]
	}
	payDays := learnPayDays(slips, primary, in.Bookings, credits, used, strong)
	dayOf := func(p Payslip) payDay {
		if d, ok := payDays[employerKey(p.Employer)]; ok {
			return d
		}
		return monthEndPay
	}

	var cands []candidate
	for i, p := range slips {
		_, results[i].Due = salaryWindow(p.Period, dayOf(p))
		if !primary[i] || !positive(p.Payout) {
			continue
		}
		from, to := salaryWindow(p.Period, dayOf(p))
		target := dayOf(p).target(p.Period)
		key := employerKey(p.Employer)
		tokens := employerTokens(p.Employer)
		for j, b := range in.Bookings {
			if !credits[j] || used[j] || !inWindow(b, from, to) {
				continue
			}
			strong := strong(key, tokens, b)
			worded := salaryWordRe.MatchString(b.Purpose) || salaryWordRe.MatchString(b.Name)
			diff := b.Amount.Sub(*p.Payout).Abs()
			c := candidate{slip: i, booking: j, days: absDays(day(b.BookingDate), target), status: port.SalaryMatched,
				foreign: b.OwnerID != in.Owner}
			switch {
			case diff.LessThanOrEqual(cent) && strong:
				c.score = 1
			case diff.LessThanOrEqual(near) && strong:
				c.score = 0.9
			case diff.LessThanOrEqual(cent) && worded:
				c.score = 0.85
			case diff.LessThanOrEqual(cent):
				c.score = 0.6
			case strong && !expenseCredit(b):
				// The employer paid, but not the payout: the closer the amount, the likelier this is the salary.
				// Never a credit that pays back expenses (finance categorised it so, or its purpose says so).
				rel, _ := diff.Div(*p.Payout).Float64()
				c.score, c.status = 0.5-min(0.3, rel*0.3), port.SalaryDiffers
			default:
				continue
			}
			cands = append(cands, c)
		}
	}
	slices.SortStableFunc(cands, func(a, b candidate) int {
		if a.score != b.score {
			return cmp.Compare(b.score, a.score)
		}
		if a.foreign != b.foreign {
			if a.foreign {
				return 1
			}
			return -1
		}
		return cmp.Compare(a.days, b.days)
	})
	// An exact amount without any sign of the employer counts only when it is the single such credit.
	weakCount := map[int]int{}
	for _, c := range cands {
		if c.score == 0.6 {
			weakCount[c.slip]++
		}
	}
	assigned := make([]bool, len(slips))
	cov := newCoverage(in.Bookings)
	for _, c := range cands {
		if assigned[c.slip] || used[c.booking] || (c.score == 0.6 && weakCount[c.slip] > 1) {
			continue
		}
		// «Differs» needs the whole pay window on the credit's account: a window that starts before
		// the bank data may hold the real salary (a small credit of the employer is something else).
		if c.status == port.SalaryDiffers {
			from, to := salaryWindow(slips[c.slip].Period, dayOf(slips[c.slip]))
			if !cov.covers(map[uuid.UUID]bool{in.Bookings[c.booking].AccountID: true}, in.Owner, from, to) {
				continue
			}
		}
		assigned[c.slip], used[c.booking] = true, true
		b := in.Bookings[c.booking]
		results[c.slip].Booking, results[c.slip].Status, results[c.slip].Confidence = &b, c.status, c.score
		salaryAccount(employerKey(slips[c.slip].Employer), b)
	}

	today := day(in.Now)
	payIBANs := map[string]map[string]bool{} // employer key → IBANs its salary came from, any match
	for key, ibans := range knownIBAN {
		payIBANs[key] = maps.Clone(ibans)
	}
	for i, r := range results {
		if r.Booking != nil && r.Booking.CounterpartyIBAN != "" && assigned[i] {
			key := employerKey(slips[i].Employer)
			if payIBANs[key] == nil {
				payIBANs[key] = map[string]bool{}
			}
			payIBANs[key][r.Booking.CounterpartyIBAN] = true
		}
	}
	repaid := make([]bool, len(in.Bookings))
	for i, p := range slips {
		if !primary[i] || assigned[i] {
			continue
		}
		from, to := salaryWindow(p.Period, dayOf(p))
		switch {
		case !positive(p.Payout):
			results[i].Status = port.SalaryNoPayout
			if p.Payout != nil && p.Payout.IsNegative() {
				if j, conf := findRepayment(p, dayOf(p).target(p.Period), in, payIBANs[employerKey(p.Employer)], repaid); j >= 0 {
					repaid[j] = true
					b := in.Bookings[j]
					results[i].Repaid, results[i].RepaidConfidence = &b, conf
				}
			}
		case today.Before(to.AddDate(0, 0, missingGraceDays)):
			results[i].Status = port.SalaryPending
		case !cov.covers(salaryAccounts[employerKey(p.Employer)], in.Owner, from, to):
			results[i].Status = port.SalaryNoData
		default:
			results[i].Status = port.SalaryMissing
		}
	}

	var out []salaryResult
	for i := range slips {
		if _, manual := in.Manual[slips[i].ID]; !manual {
			out = append(out, results[i])
		}
	}
	return append(out, extraCredits(slips, primary, assigned, in, credits, used, knownIBAN, dayOf, salaryAccounts)...)
}

// findRepayment finds the owner's debit that pays back a payslip's negative payout: the amount within
// near of it, booked from repayBeforeDays before to repayAfterDays after the pay day, to the employer
// (an IBAN its salary came from, or its name) or saying it pays back the tax on shares. The closest
// amount wins, then the closest day; -1 when there is none. A debit on another member's account
// is never the owner's payback.
func findRepayment(p Payslip, payDay time.Time, in matchInput, ibans map[string]bool, taken []bool) (int, float64) {
	from, to := payDay.AddDate(0, 0, -repayBeforeDays), payDay.AddDate(0, 0, repayAfterDays+1)
	tokens := employerTokens(p.Employer)
	best, bestConf := -1, 0.0
	var bestDiff decimal.Decimal
	bestDays := 0
	for j, b := range in.Bookings {
		if taken[j] || !b.Amount.IsNegative() || b.Currency != "EUR" || b.IsTransfer || b.OwnerID != in.Owner ||
			!inWindow(b, from, to) {
			continue
		}
		diff := b.Amount.Sub(*p.Payout).Abs()
		if diff.GreaterThan(near) {
			continue
		}
		employer := ibans[b.CounterpartyIBAN] || namesEmployer(tokens, b)
		worded := repayWorded(b)
		if !employer && !worded {
			continue
		}
		conf := 0.8
		switch {
		case employer && worded:
			conf = 1
		case employer:
			conf = 0.9
		}
		days := absDays(day(b.BookingDate), payDay)
		if best < 0 || diff.LessThan(bestDiff) || diff.Equal(bestDiff) && (conf > bestConf || conf == bestConf && days < bestDays) {
			best, bestConf, bestDiff, bestDays = j, conf, diff, days
		}
	}
	return best, bestConf
}

// learnPayDays finds each employer's pay day from the credits that name it with (about) the payout:
// the day most months have such a credit on, the month's end on a tie. Without such credits in at
// least two months the employer pays at the month's end.
func learnPayDays(slips []Payslip, primary []bool, bookings []finport.Booking, credits, used []bool,
	strong func(key string, tokens []string, b finport.Booking) bool) map[string]payDay {
	offsets := map[string][][]int{} // employer key → per payslip, the offsets of its candidate credits
	for i, p := range slips {
		if !primary[i] || !positive(p.Payout) {
			continue
		}
		key := employerKey(p.Employer)
		tokens := employerTokens(p.Employer)
		from, to := searchWindow(p.Period)
		var os []int
		for j, b := range bookings {
			if credits[j] && !used[j] && inWindow(b, from, to) && b.Amount.Sub(*p.Payout).Abs().LessThanOrEqual(near) &&
				strong(key, tokens, b) {
				os = append(os, int(day(b.BookingDate).Sub(p.Period).Hours()/24))
			}
		}
		if len(os) > 0 {
			offsets[key] = append(offsets[key], os)
		}
	}
	out := map[string]payDay{}
	for key, perSlip := range offsets {
		best, bestCount := 0, 0
		for _, os := range perSlip {
			for _, o := range os {
				count := 0
				for _, other := range perSlip {
					if slices.ContainsFunc(other, func(x int) bool { return iabs(x-o) <= payDayTolerance }) {
						count++
					}
				}
				better := count > bestCount ||
					count == bestCount && (iabs(o-monthEndOffset) < iabs(best-monthEndOffset) ||
						iabs(o-monthEndOffset) == iabs(best-monthEndOffset) && o < best)
				if better {
					best, bestCount = o, count
				}
			}
		}
		// Another pay day than the month's end needs two months showing it.
		if bestCount < 2 || iabs(best-monthEndOffset) <= payDayTolerance+1 {
			out[key] = monthEndPay
		} else {
			out[key] = payDay{offset: best}
		}
	}
	return out
}

func iabs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// bankCoverage is the range of booking days per account.
type bankCoverage struct {
	first, last map[uuid.UUID]time.Time
	owner       map[uuid.UUID]uuid.UUID
}

func newCoverage(bs []finport.Booking) bankCoverage {
	c := bankCoverage{first: map[uuid.UUID]time.Time{}, last: map[uuid.UUID]time.Time{}, owner: map[uuid.UUID]uuid.UUID{}}
	for _, b := range bs {
		d := day(b.BookingDate)
		if f, ok := c.first[b.AccountID]; !ok || d.Before(f) {
			c.first[b.AccountID] = d
		}
		if d.After(c.last[b.AccountID]) {
			c.last[b.AccountID] = d
		}
		c.owner[b.AccountID] = b.OwnerID
	}
	return c
}

// covers says whether the bank data shows [from, to) on an account the salary would arrive on: one
// it arrived on before, else one of the owner's own accounts (else any). Another account still
// syncing says nothing about the salary account whose bank consent ran out.
func (c bankCoverage) covers(salaryAccounts map[uuid.UUID]bool, owner uuid.UUID, from, to time.Time) bool {
	accounts := salaryAccounts
	if len(accounts) == 0 {
		accounts = map[uuid.UUID]bool{}
		for a, o := range c.owner {
			if o == owner {
				accounts[a] = true
			}
		}
	}
	if len(accounts) == 0 {
		accounts = map[uuid.UUID]bool{}
		for a := range c.owner {
			accounts[a] = true
		}
	}
	for a := range accounts {
		f, ok := c.first[a]
		if ok && !f.After(from) && !c.last[a].Before(to) {
			return true
		}
	}
	return false
}

// extraCredits are employer credits in the window of a month whose salary is already accounted for:
// a bonus or a Nachzahlung. Reimbursed expenses paid separately (expenseCredit) are no pay. Only credits on the owner's own
// accounts that the salary arrives on count: a spouse with the same employer is paid to a shared
// account, and that credit is not the owner's bonus.
func extraCredits(slips []Payslip, primary, assigned []bool, in matchInput, credits, used []bool,
	knownIBAN map[string]map[string]bool, dayOf func(Payslip) payDay, salaryAccounts map[string]map[uuid.UUID]bool) []salaryResult {
	var out []salaryResult
	for i, p := range slips {
		_, manual := in.Manual[p.ID]
		if !(primary[i] && assigned[i]) && !manual {
			continue
		}
		from, to := salaryWindow(p.Period, dayOf(p))
		key := employerKey(p.Employer)
		tokens := employerTokens(p.Employer)
		for j, b := range in.Bookings {
			if !credits[j] || used[j] || !inWindow(b, from, to) || b.OwnerID != in.Owner || !salaryAccounts[key][b.AccountID] ||
				expenseCredit(b) {
				continue
			}
			conf := 0.0
			switch {
			case knownIBAN[key][b.CounterpartyIBAN]:
				conf = 0.9
			case namesEmployer(tokens, b):
				conf = 0.7
			default:
				continue
			}
			used[j] = true
			bb := b
			out = append(out, salaryResult{Employer: p.Employer, Status: port.SalaryExtra, Booking: &bb, Confidence: conf,
				Bonus: true, Period: time.Date(b.BookingDate.Year(), b.BookingDate.Month(), 1, 0, 0, 0, 0, time.UTC)})
		}
	}
	return out
}

// expenseCredit reports whether a credit pays back the owner's expenses rather than pay: finance's
// stories run categorised it as a reimbursement, or its purpose says so («Expenses Nov 25»).
func expenseCredit(b finport.Booking) bool {
	return b.CategoryKey == finport.CategoryReimbursement || finport.EmployerExpenseWorded(b.Purpose)
}

// markBonus flags months with Einmalbezüge (already set) and payouts well above the employer's
// median payout. A shared payslip is compared with shared payslips only: its flag may reach the
// spouse, and must not tell them anything about the owner's private payslips (§9.11).
func markBonus(slips []Payslip, primary []bool, results []salaryResult) {
	byEmployer := map[string][]decimal.Decimal{}
	shared := map[string][]decimal.Decimal{}
	for i, p := range slips {
		if primary[i] && positive(p.Payout) {
			k := employerKey(p.Employer)
			byEmployer[k] = append(byEmployer[k], *p.Payout)
			if p.Visibility == scope.Household {
				shared[k] = append(shared[k], *p.Payout)
			}
		}
	}
	factor := decimal.RequireFromString(bonusFactor)
	for i, p := range slips {
		if !primary[i] || !positive(p.Payout) {
			continue
		}
		all := byEmployer[employerKey(p.Employer)]
		if p.Visibility == scope.Household {
			all = shared[employerKey(p.Employer)]
		}
		var others []decimal.Decimal
		skipped := false
		for _, v := range all {
			if !skipped && v.Equal(*p.Payout) {
				skipped = true
				continue
			}
			others = append(others, v)
		}
		if len(others) < bonusMinMonths {
			continue
		}
		if p.Payout.GreaterThan(median(others).Mul(factor)) {
			results[i].Bonus = true
		}
	}
}

func median(vs []decimal.Decimal) decimal.Decimal {
	s := slices.Clone(vs)
	slices.SortFunc(s, func(a, b decimal.Decimal) int { return a.Cmp(b) })
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return s[n/2-1].Add(s[n/2]).Div(decimal.NewFromInt(2))
}

var (
	cent = decimal.RequireFromString("0.01")
	near = decimal.New(nearCents, -2)
)

func positive(d *decimal.Decimal) bool { return d != nil && d.IsPositive() }

func day(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }

func inWindow(b finport.Booking, from, to time.Time) bool {
	d := day(b.BookingDate)
	return !d.Before(from) && d.Before(to)
}

func absDays(a, b time.Time) int {
	d := int(a.Sub(b).Hours() / 24)
	if d < 0 {
		return -d
	}
	return d
}
