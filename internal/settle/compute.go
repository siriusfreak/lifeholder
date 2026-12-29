package settle

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
)

var hundred = decimal.NewFromInt(100)

// monthOf is the first day of t's month (UTC civil date).
func monthOf(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC) }

func civil(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// normIBAN upper-cases an IBAN and drops spaces; "" when it does not look like one.
func normIBAN(s string) string {
	s = strings.ToUpper(strings.Join(strings.Fields(s), ""))
	if len(s) < 15 || len(s) > 34 || s[0] < 'A' || s[0] > 'Z' || s[1] < 'A' || s[1] > 'Z' {
		return ""
	}
	return s
}

// ibanHash is what settle_members stores for an IBAN: the other member's run recognises a
// transfer to it without the IBAN itself leaving its owner's run.
func ibanHash(household uuid.UUID, iban string) string {
	n := normIBAN(iban)
	if n == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("settle|" + household.String() + "|" + n))
	return hex.EncodeToString(sum[:])
}

// countedCategory reports whether key is one of the counted categories (a top-level key covers its
// children).
func countedCategory(categories []string, key string) bool {
	for _, c := range categories {
		if key == c || strings.HasPrefix(key, c+".") {
			return true
		}
	}
	return false
}

// agreedCategories is what every list covers: a key counts only when each member chose it (or a
// parent of it). {groceries} and {groceries.supermarket, housing} agree on groceries.supermarket.
func agreedCategories(lists [][]string) []string {
	if len(lists) == 0 {
		return []string{}
	}
	cur := slices.Clone(lists[0])
	for _, l := range lists[1:] {
		var next []string
		for _, c := range cur {
			if countedCategory(l, c) {
				next = append(next, c)
			}
		}
		for _, c := range l {
			if countedCategory(cur, c) {
				next = append(next, c)
			}
		}
		cur = next
	}
	slices.Sort(cur)
	cur = slices.Compact(cur)
	// Drop a key its parent already covers.
	out := make([]string, 0, len(cur))
	for _, c := range cur {
		if i := strings.IndexByte(c, '.'); i > 0 && slices.Contains(cur, c[:i]) {
			continue
		}
		out = append(out, c)
	}
	return out
}

// ownCategories is a member's own choice, the defaults until they saved the split.
func ownCategories(m memberRow) []string {
	if m.Categories == nil {
		return slices.Clone(DefaultCategories)
	}
	return slices.Clone(*m.Categories)
}

// resolve fills what the household's row leaves to the members: the caller's own categories, the
// categories every member chose, and the effective start (no member's run publishes a month before
// the one that member agreed to).
func resolve(st Settings, members []memberRow, me uuid.UUID) Settings {
	lists := make([][]string, 0, len(members))
	st.Categories = slices.Clone(DefaultCategories)
	st.EffectiveStart = st.StartMonth
	for _, m := range members {
		own := ownCategories(m)
		lists = append(lists, own)
		if m.ID == me {
			st.Categories = own
		}
		from := st.createdMonth
		if m.ShareFrom != nil {
			from = *m.ShareFrom
		}
		if from.After(st.EffectiveStart) {
			st.EffectiveStart = from
		}
	}
	slices.Sort(st.Categories)
	st.CountedCategories = agreedCategories(lists)
	return st
}

// classifyEnv is what a run knows when it classifies the caller's own bookings.
type classifyEnv struct {
	me         uuid.UUID
	categories []string
	// accounts the caller sees, by id; modes of shared accounts (missing = joint).
	accounts map[uuid.UUID]Account
	modes    map[uuid.UUID]string
	// jointIBANs maps the normalised IBAN of every joint account to its id.
	jointIBANs map[string]uuid.UUID
	// spouse maps the other members' IBAN hashes to the member.
	spouse    map[string]uuid.UUID
	household uuid.UUID
	overrides map[uuid.UUID]bool
}

// classified is one own booking and what it means for the household.
type classified struct {
	b        finport.Outflow
	role     string
	override string
	// parts that count (cost: per category, positive = paid; deposit: one part, category "").
	parts []Contribution
	// entry is the settlement a transfer to or from the other member makes.
	entry *Entry
}

func (c classified) counted() decimal.Decimal {
	var sum decimal.Decimal
	for _, p := range c.parts {
		sum = sum.Add(p.Amount)
	}
	if c.entry != nil && !c.entry.Voided {
		sum = c.entry.Amount
	}
	return sum
}

func newEnv(me, household uuid.UUID, categories []string, accounts []Account, modes map[uuid.UUID]string,
	spouseHashes map[uuid.UUID][]string, overrides map[uuid.UUID]bool) classifyEnv {
	env := classifyEnv{me: me, household: household, categories: categories, accounts: map[uuid.UUID]Account{},
		modes: modes, jointIBANs: map[string]uuid.UUID{}, spouse: map[string]uuid.UUID{}, overrides: overrides}
	for _, a := range accounts {
		env.accounts[a.ID] = a
		if a.Shared && env.mode(a.ID) == AccountJoint {
			if n := normIBAN(a.IBAN); n != "" {
				env.jointIBANs[n] = a.ID
			}
		}
	}
	for member, hs := range spouseHashes {
		if member == me {
			continue
		}
		for _, h := range hs {
			env.spouse[h] = member
		}
	}
	return env
}

func (e classifyEnv) mode(account uuid.UUID) string {
	if m := e.modes[account]; m != "" {
		return m
	}
	return AccountJoint
}

// classify decides how one of the caller's own bookings counts. Bookings of others are never
// passed in (the run asks finance for OwnOnly).
func (e classifyEnv) classify(b finport.Outflow) classified {
	c := classified{b: b, override: OverrideAuto}
	include, has := e.overrides[b.ID]
	if has {
		c.override = OverrideExclude
		if include {
			c.override = OverrideInclude
		}
	}
	if has && !include {
		c.role = RoleExcluded
		// A transfer between the spouses the owner said is no settlement stays recorded as voided:
		// the other member's record of the same transfer must not count in its place.
		if en := e.spouseTransfer(b); en != nil {
			en.Voided = true
			c.entry = en
		}
		return c
	}
	if !strings.EqualFold(b.Currency, "EUR") && b.Currency != "" {
		c.role = RoleNotCounted // non-EUR bookings count nowhere (as in budgets)
		return c
	}
	month := monthOf(b.BookingDate)
	// A booking the owner hid from the other member is still the joint account's money: it counts
	// as joint (nowhere), as before it was hidden, so hiding moves no balance between the members.
	joint := (b.Shared || b.Hidden) && e.mode(b.AccountID) == AccountJoint
	cp := normIBAN(b.CounterpartyIBAN)
	if cp != "" {
		// Money into (or back from) a joint account from an account that is not joint.
		if id, ok := e.jointIBANs[cp]; ok && id != b.AccountID && !joint {
			c.role = RoleDeposit
			c.parts = []Contribution{{OwnerID: e.me, Month: month, Kind: KindDeposit, Amount: b.Amount.Neg(), Count: 1}}
			return c
		}
		if _, ok := e.spouse[ibanHash(e.household, cp)]; ok && !joint {
			en := e.spouseTransfer(b)
			switch {
			case en == nil:
				c.role = RoleNotCounted
			case en.PayerID == e.me:
				c.role, c.entry = RoleSettlementOut, en
			default:
				c.role, c.entry = RoleSettlementIn, en
			}
			return c
		}
	}
	if joint {
		c.role = RoleJoint
		return c
	}
	if (b.IsTransfer || b.StoryNet == finport.StoryNetNone) && !include {
		c.role = RoleTransfer
		return c
	}
	for _, p := range b.Portions() {
		if !include && !countedCategory(e.categories, p.CategoryKey) {
			continue
		}
		if !include && b.Amount.Sign() > 0 && strings.HasPrefix(p.CategoryKey, "income") {
			continue
		}
		key := p.CategoryKey
		if !rxCategory.MatchString(key) {
			key = "other" // an uncategorised booking counted by hand
		}
		c.parts = append(c.parts, Contribution{OwnerID: e.me, Month: month, Kind: KindCost, Category: key,
			Amount: p.Amount.Neg(), Count: 1})
	}
	if len(c.parts) == 0 {
		c.role = RoleNotCounted
		return c
	}
	c.role = RoleCost
	return c
}

// spouseTransfer is the settlement a booking between the caller and the other member makes (nil when
// it is none: another currency, a joint account on either side, an unknown IBAN or a zero amount).
func (e classifyEnv) spouseTransfer(b finport.Outflow) *Entry {
	if !strings.EqualFold(b.Currency, "EUR") && b.Currency != "" {
		return nil
	}
	cp := normIBAN(b.CounterpartyIBAN)
	if cp == "" || b.Amount.IsZero() || ((b.Shared || b.Hidden) && e.mode(b.AccountID) == AccountJoint) {
		return nil
	}
	if id, ok := e.jointIBANs[cp]; ok && id != b.AccountID {
		return nil
	}
	other, ok := e.spouse[ibanHash(e.household, cp)]
	if !ok {
		return nil
	}
	en := &Entry{OwnerID: e.me, Kind: EntryTransfer, Source: SourceBank, Amount: b.Amount.Abs(),
		Day: civil(b.BookingDate), TxID: b.ID}
	if b.Amount.Sign() < 0 {
		en.PayerID, en.PayeeID = e.me, other
	} else {
		en.PayerID, en.PayeeID = other, e.me
	}
	return en
}

// aggregate sums the counted parts per month, kind and category (sorted), and collects the bank
// entries.
func aggregate(cs []classified) ([]Contribution, []Entry) {
	type key struct {
		month          time.Time
		kind, category string
	}
	sums := map[key]*Contribution{}
	var entries []Entry
	for _, c := range cs {
		if c.entry != nil {
			entries = append(entries, *c.entry)
		}
		seen := map[key]bool{}
		for _, p := range c.parts {
			k := key{p.Month, p.Kind, p.Category}
			s, ok := sums[k]
			if !ok {
				s = &Contribution{OwnerID: p.OwnerID, Month: p.Month, Kind: p.Kind, Category: p.Category}
				sums[k] = s
			}
			s.Amount = s.Amount.Add(p.Amount)
			if !seen[k] {
				s.Count++
				seen[k] = true
			}
		}
	}
	out := make([]Contribution, 0, len(sums))
	for _, s := range sums {
		s.Amount = s.Amount.Round(2)
		if s.Amount.IsZero() {
			continue
		}
		out = append(out, *s)
	}
	sortContributions(out)
	sort.Slice(entries, func(i, j int) bool { return entries[i].TxID.String() < entries[j].TxID.String() })
	return out, entries
}

func sortContributions(cs []Contribution) {
	sort.Slice(cs, func(i, j int) bool {
		a, b := cs[i], cs[j]
		if !a.Month.Equal(b.Month) {
			return a.Month.Before(b.Month)
		}
		if a.OwnerID != b.OwnerID {
			return a.OwnerID.String() < b.OwnerID.String()
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Category < b.Category
	})
}

// shares returns each member's share of the household's costs in percent (summing to 100) and why.
// incomes holds the members' net incomes the runs found (missing or zero: unknown). The income
// split rounds to whole percent: the page never shows more than the ratio.
func shares(st Settings, members []uuid.UUID, incomes map[uuid.UUID]decimal.Decimal) (map[uuid.UUID]decimal.Decimal, string) {
	out := map[uuid.UUID]decimal.Decimal{}
	switch len(members) {
	case 0:
		return out, ReasonSingle
	case 1:
		out[members[0]] = hundred
		return out, ReasonSingle
	}
	equal := func(reason string) (map[uuid.UUID]decimal.Decimal, string) {
		n := decimal.NewFromInt(int64(len(members)))
		rest := hundred
		for i, m := range members {
			if i == len(members)-1 {
				out[m] = rest
				break
			}
			v := hundred.Div(n).Round(2)
			out[m] = v
			rest = rest.Sub(v)
		}
		return out, reason
	}
	switch st.Mode {
	case ModeFixed:
		if len(members) > 2 {
			// N-way: each member's share as set; shares that do not name exactly the members (one
			// joined or left since) split equally until someone sets them again.
			if !fixedSharesFit(st.FixedShares, members) {
				return equal(ReasonEqual)
			}
			for _, m := range members {
				out[m] = st.FixedShares[m].Round(2)
			}
			return out, ReasonFixed
		}
		// Two members: the fixed member's share. Shares left from a larger household (one left since)
		// are not a two-member split (fixed_pct then holds the last setter's N-way share): equal until
		// someone sets the split again, which clears them.
		if !slices.Contains(members, st.FixedUserID) || len(st.FixedShares) > 0 {
			return equal(ReasonEqual)
		}
		for _, m := range members {
			if m == st.FixedUserID {
				out[m] = st.FixedPct.Round(2)
			} else {
				out[m] = hundred.Sub(st.FixedPct.Round(2))
			}
		}
		return out, ReasonFixed
	case ModeIncome:
		var total decimal.Decimal
		for _, m := range members {
			in := incomes[m]
			if in.Sign() <= 0 {
				return equal(ReasonIncomeMissing)
			}
			total = total.Add(in)
		}
		rest := hundred
		for i, m := range members {
			if i == len(members)-1 {
				out[m] = rest
				break
			}
			v := incomes[m].Mul(hundred).Div(total).Round(0)
			out[m] = v
			rest = rest.Sub(v)
		}
		return out, ReasonIncome
	}
	return equal(ReasonEqual)
}

// fixedSharesFit reports whether shares name exactly the members, each from 0 to 100 with at most
// two decimals, summing to 100.
func fixedSharesFit(shares map[uuid.UUID]decimal.Decimal, members []uuid.UUID) bool {
	if len(shares) != len(members) {
		return false
	}
	var sum decimal.Decimal
	for _, m := range members {
		v, ok := shares[m]
		if !ok || v.IsNegative() || v.GreaterThan(hundred) || !v.Equal(v.Round(2)) {
			return false
		}
		sum = sum.Add(v)
	}
	return sum.Equal(hundred)
}

// markCounted sets Counted on every entry: a bank transfer both members' runs recorded (same payer,
// payee and amount, at most 5 days apart) counts once — the payer's record when there is one. A
// voided record counts nowhere and takes the other member's record of the same transfer with it.
func markCounted(entries []Entry) {
	for i := range entries {
		entries[i].Counted = !entries[i].Voided
	}
	order := make([]int, 0, len(entries))
	for i, e := range entries {
		if e.Source == SourceBank {
			order = append(order, i)
		}
	}
	same := func(a, b Entry) bool {
		days := a.Day.Sub(b.Day).Hours() / 24
		return a.OwnerID != b.OwnerID && a.PayerID == b.PayerID && a.PayeeID == b.PayeeID && a.Amount.Equal(b.Amount) &&
			days <= 5 && days >= -5
	}
	used := map[int]bool{}
	for _, i := range order {
		if !entries[i].Voided || used[i] {
			continue
		}
		for _, j := range order {
			if j != i && !used[j] && !entries[j].Voided && same(entries[i], entries[j]) {
				entries[j].Counted, entries[j].Voided = false, true
				used[i], used[j] = true, true
				break
			}
		}
	}
	// The payer's own records first, then by day: they are kept, the others' copies drop.
	sort.SliceStable(order, func(a, b int) bool {
		ea, eb := entries[order[a]], entries[order[b]]
		pa, pb := ea.OwnerID == ea.PayerID, eb.OwnerID == eb.PayerID
		if pa != pb {
			return pa
		}
		return ea.Day.Before(eb.Day)
	})
	for _, i := range order {
		if !entries[i].Counted || used[i] {
			continue
		}
		for _, j := range order {
			if j != i && !used[j] && entries[j].Counted && same(entries[i], entries[j]) {
				entries[j].Counted = false
				used[i], used[j] = true, true
				break
			}
		}
	}
}

// ledger computes the months since start and each member's balance (positive: the others owe
// them). Contributions and entries before start are ignored.
func ledger(start time.Time, members []uuid.UUID, pct map[uuid.UUID]decimal.Decimal, contribs []Contribution,
	entries []Entry) ([]Month, map[uuid.UUID]decimal.Decimal) {
	bal := map[uuid.UUID]decimal.Decimal{}
	isMember := map[uuid.UUID]bool{}
	for _, m := range members {
		isMember[m] = true
		bal[m] = decimal.Zero
	}
	byMonth := map[time.Time][]Contribution{}
	for _, c := range contribs {
		if c.Month.Before(start) || !isMember[c.OwnerID] {
			continue
		}
		byMonth[c.Month] = append(byMonth[c.Month], c)
	}
	keys := make([]time.Time, 0, len(byMonth))
	for k := range byMonth {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].After(keys[j]) })
	months := make([]Month, 0, len(keys))
	for _, k := range keys {
		m := Month{Month: k}
		mm := map[uuid.UUID]*MemberMonth{}
		for _, id := range members {
			mm[id] = &MemberMonth{MemberID: id}
		}
		for _, c := range byMonth[k] {
			x := mm[c.OwnerID]
			if c.Kind == KindDeposit {
				x.Deposits = x.Deposits.Add(c.Amount)
			} else {
				x.Costs = x.Costs.Add(c.Amount)
				m.Categories = append(m.Categories, c)
			}
			x.Paid = x.Paid.Add(c.Amount)
			m.Total = m.Total.Add(c.Amount)
		}
		rest := m.Total
		for i, id := range members {
			x := mm[id]
			if i == len(members)-1 {
				x.Share = rest
			} else {
				x.Share = m.Total.Mul(pct[id]).Div(hundred).Round(2)
				rest = rest.Sub(x.Share)
			}
			x.Delta = x.Paid.Sub(x.Share)
			bal[id] = bal[id].Add(x.Delta)
			m.Members = append(m.Members, *x)
		}
		sort.SliceStable(m.Categories, func(i, j int) bool {
			if !m.Categories[i].Amount.Equal(m.Categories[j].Amount) {
				return m.Categories[i].Amount.GreaterThan(m.Categories[j].Amount)
			}
			return m.Categories[i].Category < m.Categories[j].Category
		})
		months = append(months, m)
	}
	for _, e := range entries {
		if !e.Counted || e.Day.Before(start) || !isMember[e.PayerID] || !isMember[e.PayeeID] {
			continue
		}
		bal[e.PayerID] = bal[e.PayerID].Add(e.Amount)
		bal[e.PayeeID] = bal[e.PayeeID].Sub(e.Amount)
	}
	return months, bal
}

// balanceOf turns two members' balances into «debtor owes creditor amount».
func balanceOf(members []uuid.UUID, bal map[uuid.UUID]decimal.Decimal) Balance {
	if len(members) != 2 {
		return Balance{}
	}
	a, b := members[0], members[1]
	v := bal[a].Round(2)
	switch v.Sign() {
	case 1:
		return Balance{Amount: v, DebtorID: b, CreditorID: a}
	case -1:
		return Balance{Amount: v.Neg(), DebtorID: a, CreditorID: b}
	}
	return Balance{}
}

// settlements is the N-way settle-up plan (ADR 0008 §5): transfers that bring every member's balance
// (rounded to cents) to zero, by greedy matching: the largest debt goes to the largest credit, the
// smaller of the two is paid, the one that reached zero drops out, until one side is empty. Each
// transfer clears at least one member and the last one clears two, so there are at most N−1. Ties
// go by the members' order (the household's: oldest first), so the plan is the same on every read.
// A transfer is due when its payer owes at least threshold in total. Balances that do not sum to
// zero (they always do: the shares of a month sum to its total, and an entry moves one amount
// between two members) leave the difference unsettled.
func settlements(members []uuid.UUID, bal map[uuid.UUID]decimal.Decimal, threshold decimal.Decimal) []Transfer {
	type side struct {
		id    uuid.UUID
		rest  decimal.Decimal
		order int
	}
	var debtors, creditors []*side
	owes := map[uuid.UUID]decimal.Decimal{}
	for i, m := range members {
		v := bal[m].Round(2)
		switch v.Sign() {
		case -1:
			debtors = append(debtors, &side{id: m, rest: v.Neg(), order: i})
			owes[m] = v.Neg()
		case 1:
			creditors = append(creditors, &side{id: m, rest: v, order: i})
		}
	}
	largest := func(xs []*side) int {
		best := -1
		for i, x := range xs {
			if x.rest.IsZero() {
				continue
			}
			if best < 0 || x.rest.GreaterThan(xs[best].rest) ||
				(x.rest.Equal(xs[best].rest) && x.order < xs[best].order) {
				best = i
			}
		}
		return best
	}
	var out []Transfer
	for {
		di, ci := largest(debtors), largest(creditors)
		if di < 0 || ci < 0 {
			break
		}
		dd, cc := debtors[di], creditors[ci]
		amount := decimal.Min(dd.rest, cc.rest)
		out = append(out, Transfer{PayerID: dd.id, PayeeID: cc.id, Amount: amount,
			Due: !owes[dd.id].LessThan(threshold)})
		dd.rest = dd.rest.Sub(amount)
		cc.rest = cc.rest.Sub(amount)
	}
	return out
}

// allSettled reports every balance below a cent.
func allSettled(members []uuid.UUID, bal map[uuid.UUID]decimal.Decimal) bool {
	for _, m := range members {
		if !bal[m].Round(2).IsZero() {
			return false
		}
	}
	return true
}

// proposalOf is the settle-up for a balance at or above the threshold: a transfer to the creditor,
// or — when there is a joint account — the deposit into it that settles the same amount (a deposit
// counts as a household payment, so the debtor's balance rises by deposit × creditor's share).
func proposalOf(b Balance, threshold decimal.Decimal, pct map[uuid.UUID]decimal.Decimal, joint []SharedAccount) *Proposal {
	if b.Settled() || b.Amount.LessThan(threshold) || b.Amount.Sign() <= 0 {
		return nil
	}
	p := &Proposal{Amount: b.Amount, DebtorID: b.DebtorID, CreditorID: b.CreditorID}
	if cr := pct[b.CreditorID]; cr.Sign() > 0 && len(joint) > 0 {
		p.JointAccountID, p.JointAccountName = joint[0].ID, joint[0].Name
		p.JointAmount = b.Amount.Mul(hundred).Div(cr).Round(2)
	}
	return p
}
