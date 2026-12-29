package tax

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The misc checks R135–R137 (pure functions of the RuleContext, like rules_small.go):
//
//   - R135 §35a window around a move: payments within ±3 months of a moving day that look like a
//     service (movers, furniture assembly, cleaning, handyman, Entrümpelung; PayPal/Klarna without a
//     clear payee) become a question — an invoice with a labour part gives 20 % of the labour cost
//     (§35a Abs. 2: max. 4,000 €; Abs. 3 Handwerker: max. 1,200 €).
//   - R136 December tax-loss harvesting (November–December of the running year): unrealised share
//     losses against the year's realised share gains (Aktientopf, §20 Abs. 6 Satz 4 EStG), with the
//     tax a sale would save; informational, an investment decision.
//   - R137 Fünftelregelung (§34 Abs. 1, Abs. 2 Nr. 4 EStG) for RSU vests: each tranche on its own
//     — one whose time from grant to vest exceeds twelve months across two years can be multi-year
//     pay (BFH VI R 136/01), whether or not other tranches vest in other years (BFH VI R 62/05). A
//     known grant date decides; else a grant at the employment's start is assumed (a tranche
//     within twelve months of it cannot qualify), else only the employer's first vest in the data.
//     The effect on those with the year's tariff, «≈0» when the income lies entirely in a linear
//     zone; since 2025 only the return applies it.

func miscRules() []Rule {
	return []Rule{
		{"R135", ruleMoveServices},
		{"R136", ruleLossHarvest},
		{"R137", ruleFuenftel},
	}
}

// miscRuleVariants lists every variant the rules above produce (TestTextsComplete).
var miscRuleVariants = map[string][]string{
	"R135": {MoveServiceHousehold, MoveServiceCraft, MoveServiceUnclear},
	"R136": {"", "joint"},
	"R137": {FuenftelMaterial, FuenftelSmall, FuenftelLinear, FuenftelRegular},
}

// --- R135: §35a services around a move ---

// Move service kinds (the R135 variants).
const (
	MoveServiceHousehold = "household" // movers, cleaning, Entrümpelung: §35a Abs. 2
	MoveServiceCraft     = "craft"     // assembly, handyman: §35a Abs. 3
	MoveServiceUnclear   = "unclear"   // PayPal/Klarna without a payee: ask what it was
)

var (
	moveHouseholdRe = regexp.MustCompile(`(?i)umz(ü|ue|u)g|spedition|m(ö|oe)beltransport|\bmovers?\b|\bremovals?\b|` +
		`reinigung|putz(frau|dienst|kraft|hilfe)|\bcleaning\b|helpling|book ?a ?tiger|batmaid|` +
		`entr(ü|ue)mpel|haushaltsaufl(ö|oe)sung|sperrm(ü|ue)ll`)
	moveCraftRe = regexp.MustCompile(`(?i)montage|m(ö|oe)belaufbau|aufbauservice|\bassembly\b|monteur|handwerker|` +
		`hausmeister|handyman|malerbetrieb|\bmaler\b|elektriker|installateur|sanit(ä|ae)r|schl(ü|ue)sseldienst|` +
		`tischlerei|schreinerei|taskrabbit|my ?hammer|bodenleger|fliesenleger`)
	// moveWalletRe marks a payee that is only the payment service; moveWalletNoise are the words
	// left of such a payee once the wallet's name is gone.
	moveWalletRe    = regexp.MustCompile(`(?i)\b(paypal|klarna)\b`)
	moveWalletNoise = regexp.MustCompile(`(?i)\b(paypal|klarna|europe|s\.?\s?a\.?\s?r\.?\s?l\.?|sarl|et cie|s\.?c\.?a\.?|ab|bank|gmbh|pp|zahlung|payment|ratenkauf|rechnung|sofort|\d+)\b|[*.,:/#-]`)
)

// moveServiceKind classifies a payee and its line texts ("" = no service).
func moveServiceKind(merchant string, texts []string) string {
	all := merchant + " " + strings.Join(texts, " ")
	switch {
	case moveHouseholdRe.MatchString(all):
		return MoveServiceHousehold
	case moveCraftRe.MatchString(all):
		return MoveServiceCraft
	case moveWalletRe.MatchString(merchant) && strings.TrimSpace(moveWalletNoise.ReplaceAllString(merchant, " ")) == "":
		return MoveServiceUnclear
	}
	return ""
}

// MoveService is one payment near a move that may be a §35a service.
type MoveService struct {
	Purchase *Purchase
	Kind     string
	Amount   decimal.Decimal
	Move     MoveEvent
	// Credit is the upper bound of the §35a credit: the saving if the whole amount were labour
	// (20 %, within the paragraph's cap left after the household's other claims, at most the tax).
	Credit decimal.Decimal
	Cap    Param
}

// RentSwitches are the moving days the contracts register shows: a rent whose charges start while
// another one's stop within three months (DetectMoves without the new-employer condition).
func RentSwitches(rents []RentContract) []time.Time {
	var out []time.Time
	for _, r := range rents {
		if r.FirstCharge == nil {
			continue
		}
		if !slices.ContainsFunc(rents, func(o RentContract) bool {
			return o.ID != r.ID && o.LastCharge != nil && absDays(*o.LastCharge, *r.FirstCharge) <= 92
		}) {
			continue
		}
		day := dayOnly(*r.FirstCharge)
		if !slices.ContainsFunc(out, func(d time.Time) bool { return d.Equal(day) }) {
			out = append(out, day)
		}
	}
	slices.SortFunc(out, func(a, b time.Time) int { return a.Compare(b) })
	return out
}

// mergeMoves joins moving days of claims and rents: a claim's day wins over a rent switch within
// two weeks of it (the claim was detected from that rent).
func mergeMoves(claims, rents []time.Time) []MoveEvent {
	var out []MoveEvent
	for _, d := range claims {
		out = append(out, MoveEvent{On: dayOnly(d), Source: MoveFromClaim})
	}
	for _, d := range rents {
		if slices.ContainsFunc(out, func(m MoveEvent) bool { return absDays(m.On, d) <= 14 }) {
			continue
		}
		out = append(out, MoveEvent{On: dayOnly(d), Source: MoveFromRent})
	}
	slices.SortFunc(out, func(a, b MoveEvent) int { return a.On.Compare(b.On) })
	return out
}

// nearestMove is the move whose ±window holds day (the closest one).
func nearestMove(moves []MoveEvent, day time.Time, months int) (MoveEvent, bool) {
	var best MoveEvent
	found := false
	for _, m := range moves {
		if day.Before(m.On.AddDate(0, -months, 0)) || day.After(m.On.AddDate(0, months, 0)) {
			continue
		}
		if !found || absDays(m.On, day) < absDays(best.On, day) {
			best, found = m, true
		}
	}
	return best, found
}

// moveClaimSources are the payments a move claim of the trips register already carries as a cost
// (kind|id): R104 handles them — as Werbungskosten, or as §35a when there is no office day — and
// §35a Abs. 5 Satz 1 rules out the credit for costs deducted as Werbungskosten.
func (c *RuleContext) moveClaimSources() map[string]bool {
	out := map[string]bool{}
	for _, cl := range c.Facts.Trips.Claims {
		if cl.Kind != ClaimMove || cl.Status == ClaimDismissed {
			continue
		}
		for _, k := range cl.Costs {
			if k.SourceID != nil {
				out[k.SourceKind+"|"+k.SourceID.String()] = true
			}
		}
	}
	return out
}

// MoveServices lists the year's payments near a move that may be §35a services. Purchases whose
// lines were classified (as §35a they are R040's; as anything else they are not a service) or
// decided by a person are left out, and so are cash payments (§35a Abs. 5 Satz 3), payments a move
// claim already carries (R104) and purchases backed by a Nebenkostenabrechnung (R080).
func (c *RuleContext) MoveServices() []MoveService {
	mp, ok := MiscParamsFor(c.Year.Year)
	if !ok || len(c.Facts.Moves) == 0 {
		return nil
	}
	claimed := c.moveClaimSources()
	type acc struct {
		p     *Purchase
		sum   decimal.Decimal
		texts []string
		skip  bool
	}
	by := map[uuid.UUID]*acc{}
	var order []uuid.UUID
	for _, rl := range c.lines {
		p, l, lc := rl.P, rl.L, rl.C
		if lc.TaxYear != c.Year.Year || excludedStatus(*p) {
			continue
		}
		a := by[p.ID]
		if a == nil {
			a = &acc{p: p}
			by[p.ID] = a
			order = append(order, p.ID)
		}
		classified := l.Class.Category != LineUnclassified && l.Class.Category != LineNone && l.Class.Category != ""
		decided := l.Class.Classifier == "user" || (l.Decision != "" && l.Decision != DecisionPending)
		if lc.Category != "" || classified || decided || p.PaymentChannel == channelCash {
			a.skip = true
			continue
		}
		a.sum = a.sum.Add(lc.Base)
		if l.Description != "" {
			a.texts = append(a.texts, l.Description)
		}
	}
	var out []MoveService
	for _, id := range order {
		a := by[id]
		if a.skip || a.sum.LessThan(mp.MoveMinAmount.Value) || c.nkCoversPurchase(a.p) ||
			slices.ContainsFunc(a.p.Members, func(m PurchaseMember) bool { return claimed[m.SubjectKind+"|"+m.SubjectID.String()] }) {
			continue
		}
		kind := moveServiceKind(a.p.Merchant, a.texts)
		if kind == "" {
			continue
		}
		m, ok := nearestMove(c.Facts.Moves, a.p.PaidOn, mp.MoveWindowMonths)
		if !ok {
			continue
		}
		capP := c.Params.Cap35aHaushaltsnah
		if kind == MoveServiceCraft {
			capP = c.Params.Cap35aHandwerker
		}
		amount := a.sum.Round(2)
		// The bound goes through the year's calculation: the cap is shared with what the household
		// already claims, and the credit cannot exceed the tariff tax.
		credit := c.Saving(func(in *Input) {
			if kind == MoveServiceCraft {
				in.Handwerker = in.Handwerker.Add(amount)
			} else {
				in.Haushaltsnah = in.Haushaltsnah.Add(amount)
			}
		})
		out = append(out, MoveService{Purchase: a.p, Kind: kind, Amount: amount, Move: m, Cap: capP, Credit: credit})
	}
	return out
}

func ruleMoveServices(c *RuleContext) []Draft {
	var out []Draft
	for _, ms := range c.MoveServices() {
		p := ms.Purchase
		src := srcEStG35aAbs2
		if ms.Kind == MoveServiceCraft {
			src = srcEStG35aAbs3
		}
		d := Draft{Key: p.ID.String(), Variant: ms.Kind, Severity: SevHint, Form: FormHaushaltsnah,
			// Moving days come from the viewer's own trips register and contracts: never shared.
			Private: true,
			Params: map[string]string{"payee": truncate(p.Merchant, 80), "paid_on": date(p.PaidOn), "amount_eur": money(ms.Amount),
				"date": date(ms.Move.On), "credit_eur": money(ms.Credit), "cap_eur": money(ms.Cap.Value),
				"rate": pct(c.Params.Rate35a.Value)},
			Cites: append(purchaseCite(p), lawCite(src), lawCite(srcBMF35a2016), lawCite(srcEStG35aAbs5),
				paramCite("§35a Satz", c.Params.Rate35a))}
		if ms.Kind == MoveServiceUnclear {
			d.Severity = SevInfo
		} else {
			d.Effect = positive(ms.Credit)
		}
		out = append(out, d)
	}
	return out
}

// noOfficeDays reports that the viewer's calendar counts working days in the year but no office
// day: a move then shortens no commute, so it is no Werbungskosten move (R104 points to §35a
// instead). A calendar without any classified day says nothing.
func (c *RuleContext) noOfficeDays() bool {
	for _, w := range c.Facts.Workdays {
		if w.UserID == c.Viewer {
			return w.OfficeDays == 0 && w.HomeofficeDays > 0
		}
	}
	return false
}

// --- R136: December tax-loss harvesting ---

// HarvestCheck is one person's share losses that a sale this year could offset, or, when the
// spouses are assessed jointly, the household's: the Finanzamt then offsets one spouse's share
// losses against the other's share gains and grants the Sparer-Pauschbetrag jointly (§26b, §20
// Abs. 6 Satz 4, §20 Abs. 9 Satz 2 EStG; srcEStG43aSpouses).
type HarvestCheck struct {
	PersonID uuid.UUID // uuid.Nil for the joint check
	Person   string
	Joint    bool
	// Gainers are the members whose share gains the offset lowers (the person; jointly, the spouses
	// with net share gains): the KiSt rate the text names is theirs.
	Gainers []uuid.UUID
	// Realised is the year's net share result at all brokers (Aktientopf, positive = gains).
	Realised decimal.Decimal
	// Losses are the unrealised share losses (positive), Positions the loss positions, largest first.
	Losses    decimal.Decimal
	Positions []OpenStock
	// Harvestable is what a sale could offset: the smaller of the two.
	Harvestable decimal.Decimal
	// Effect is the tax the offset saves with the year's calculation (Abgeltungsteuer + Soli + KiSt
	// after the Sparer-Pauschbetrag; in the tariff with the Günstigerprüfung).
	Effect     decimal.Decimal
	Domestic   bool // a loss position is at a domestic broker
	Visibility scope.Visibility
}

// HarvestChecks are the running year's checks, from HarvestFromMonth on (nil otherwise).
func (c *RuleContext) HarvestChecks() []HarvestCheck {
	mp, ok := MiscParamsFor(c.Year.Year)
	if !ok || c.Today.Year() != c.Year.Year || int(c.Today.Month()) < mp.HarvestFromMonth {
		return nil
	}
	// The pools: every person alone, or the couple together when the year is assessed jointly.
	type pool struct {
		h       HarvestCheck
		members []uuid.UUID
	}
	var pools []pool
	if c.harvestJoint() {
		jp := pool{h: HarvestCheck{Joint: true}}
		for _, p := range c.Persons {
			if c.personIndex(p.UserID) >= 0 {
				jp.members = append(jp.members, p.UserID)
			}
		}
		pools = append(pools, jp)
	} else {
		for _, p := range c.Persons {
			if c.personIndex(p.UserID) >= 0 {
				pools = append(pools, pool{h: HarvestCheck{PersonID: p.UserID, Person: p.DisplayName}, members: []uuid.UUID{p.UserID}})
			}
		}
	}
	var out []HarvestCheck
	for _, pl := range pools {
		h := pl.h
		h.Visibility = scope.Household
		// realised is each member's net share result: a sale's loss is set against the gains where
		// they are (in the joint pool across the spouses, §26b with §20 Abs. 6 Satz 4 EStG).
		realised := map[uuid.UUID]decimal.Decimal{}
		for _, b := range c.Facts.Capital {
			if !slices.Contains(pl.members, b.UserID) {
				continue
			}
			h.Realised = h.Realised.Add(b.StockNet)
			realised[b.UserID] = realised[b.UserID].Add(b.StockNet)
			// What the viewer sees of the spouse is only their shared brokers (RLS): a private
			// broker makes the check private, so nothing of it reaches the spouse.
			if b.Visibility != scope.Household {
				h.Visibility = scope.Private
			}
			for _, s := range b.OpenStocks {
				if s.Unrealised.IsNegative() {
					h.Losses = h.Losses.Sub(s.Unrealised)
					h.Positions = append(h.Positions, s)
					h.Domestic = h.Domestic || !b.Foreign
				}
			}
		}
		if !h.Realised.IsPositive() || h.Losses.LessThan(mp.HarvestMinLoss.Value) {
			continue
		}
		slices.SortStableFunc(h.Positions, func(a, b OpenStock) int { return a.Unrealised.Cmp(b.Unrealised) })
		h.Harvestable = decimal.Min(h.Realised, h.Losses).Round(2)
		h.Effect = c.Saving(func(in *Input) {
			// The offset lowers the members' share gains, largest first (Harvestable ≤ their sum).
			left := h.Harvestable
			members := slices.Clone(pl.members)
			slices.SortStableFunc(members, func(a, b uuid.UUID) int { return realised[b].Cmp(realised[a]) })
			for _, id := range members {
				i := c.personIndex(id)
				use := decimal.Min(left, decimal.Max(decimal.Zero, realised[id]))
				if i < 0 || !use.IsPositive() {
					continue
				}
				in.Persons[i].CapitalIncome = in.Persons[i].CapitalIncome.Sub(use)
				left = left.Sub(use)
			}
		})
		for _, id := range pl.members {
			if realised[id].IsPositive() {
				h.Gainers = append(h.Gainers, id)
			}
		}
		if !h.Effect.IsPositive() {
			continue // inside the Sparer-Pauschbetrag: the sale saves nothing this year
		}
		out = append(out, h)
	}
	return out
}

// harvestJoint is whether R136 pools the couple: two persons and the year computed as joint
// assessment (the chosen variant, «auto» when joint is cheaper).
func (c *RuleContext) harvestJoint() bool {
	return len(c.Input.Persons) > 1 && c.Result.Chosen(c.Choice()).Kind == AssessJoint
}

// harvestDeadline is the last trading day whose sale still settles in the year: the Veräußerung
// counts when it settles (Valuta, §20 Abs. 2 EStG with §11 EStG). Xetra is closed on weekends and
// on 24, 25, 26 and 31 December; settlement (T+2) runs on TARGET days (no weekends, 25/26 December,
// 1 January). So the deadline is the last trading day whose second settlement day after it is in
// the year.
func harvestDeadline(year int) time.Time {
	weekend := func(d time.Time) bool { return d.Weekday() == time.Saturday || d.Weekday() == time.Sunday }
	settles := func(d time.Time) bool {
		return !weekend(d) && !(d.Month() == time.December && (d.Day() == 25 || d.Day() == 26)) &&
			!(d.Month() == time.January && d.Day() == 1)
	}
	trades := func(d time.Time) bool {
		return settles(d) && !(d.Month() == time.December && (d.Day() == 24 || d.Day() == 31))
	}
	end := time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC)
	for d := end; ; d = d.AddDate(0, 0, -1) {
		if !trades(d) {
			continue
		}
		s, n := d, 0
		for n < 2 {
			s = s.AddDate(0, 0, 1)
			if settles(s) {
				n++
			}
		}
		if !s.After(end) {
			return d
		}
	}
}

func ruleLossHarvest(c *RuleContext) []Draft {
	var out []Draft
	for _, h := range c.HarvestChecks() {
		var parts []string
		for i, s := range h.Positions {
			if i == 5 {
				parts = append(parts, "…")
				break
			}
			name := cmp.Or(s.Name, s.ISIN)
			parts = append(parts, truncate(name, 40)+" "+wholeEUR(s.Unrealised))
		}
		dl := harvestDeadline(c.Year.Year)
		kist := decimal.Zero // the gain holders' rate (jointly, the higher one when both hold gains)
		for _, p := range c.Input.Persons {
			if slices.Contains(h.Gainers, p.UserID) && p.Church {
				kist = decimal.Max(kist, ChurchRate(p.State))
			}
		}
		church := "0"
		if kist.IsPositive() {
			church = pct(kist)
		}
		params := map[string]string{"gains_eur": eurs(h.Realised), "losses_eur": eurs(h.Losses),
			"harvest_eur": eurs(h.Harvestable), "effect_eur": eurs(h.Effect), "positions": strings.Join(parts, ", "),
			"deadline": date(dl), "church": church, "year": strconv.Itoa(c.Year.Year)}
		cites := []Citation{lawCite(srcEStG20Abs6), lawCite(srcEStG43a), lawCite(srcEStG32d),
			paramCite("Abgeltungsteuer", c.Params.AbgeltungRate), lawCite(srcBVerfG2BvL), lawCite(srcAO363)}
		// One check per person, keyed by them; the joint one is the household's (one finding for the
		// couple: the spouse's evaluation writes the same key, so its narrower shared view stays
		// behind the viewer's own, listFindings).
		d := Draft{Key: h.PersonID.String(), Severity: SevInfo, Form: FormKAP, Person: uid(h.PersonID),
			Effect: positive(h.Effect), Deadline: ptr(dl), Private: private(h.Visibility) || !c.shared,
			Params: params, Cites: cites}
		if h.Joint {
			d.Key, d.Variant, d.Person = "household", "joint", nil
			d.Cites = append(d.Cites, lawCite(srcEStG26), lawCite(srcEStG43aSpouses), lawCite(srcEStG20Abs9))
		} else {
			params["person"] = h.Person
		}
		out = append(out, d)
	}
	return out
}

// --- R137: Fünftelregelung ---

// Fünftelregelung statuses (the R137 variants).
const (
	FuenftelMaterial = "material" // the effect reaches MiscParams.FuenftelMaterial
	FuenftelSmall    = "small"    // an effect, but below it
	FuenftelLinear   = "linear"   // ≈0: the income lies entirely in one linear zone (42 % / 45 %)
	FuenftelRegular  = "regular"  // vests in the year before too: likely regular pay, not §34
)

// FuenftelCalc is the one-fifth method (§34 Abs. 1 EStG) for an extraordinary income inside zvE.
type FuenftelCalc struct {
	Joint bool
	ZvE   decimal.Decimal // with the extraordinary income
	Extra decimal.Decimal
	// Rest is the verbleibende zvE (ZvE − Extra); Fifth is Rest + Extra/5.
	Rest  decimal.Decimal
	Fifth decimal.Decimal
	// Normal is the tax on ZvE, Reduced the one-fifth tax: ESt(Rest) + 5 × (ESt(Fifth) − ESt(Rest)),
	// or 5 × ESt(ZvE/5) when Rest is negative (§34 Abs. 1 Satz 3).
	Normal  decimal.Decimal
	Reduced decimal.Decimal
	// Saving is Normal − Reduced plus the Soli and church tax on it.
	ESt    decimal.Decimal
	Soli   decimal.Decimal
	KiSt   decimal.Decimal
	Saving decimal.Decimal
	// Linear: Rest and ZvE lie in the same linear zone (from LinearFrom: 42 %, or the 45 % zone), so
	// spreading the income over five years changes nothing.
	Linear     bool
	LinearFrom decimal.Decimal
}

// tariffZone is the §32a zone (1–5) of a whole-euro zvE (of one person: halved for splitting).
func tariffZone(t Tariff, x decimal.Decimal) int {
	xi := x.Floor().IntPart()
	switch {
	case xi <= t.Grundfreibetrag:
		return 1
	case xi <= t.Zone2End:
		return 2
	case xi <= t.Zone3End:
		return 3
	case xi <= t.Zone4End:
		return 4
	}
	return 5
}

// Fuenftel computes the one-fifth method for extra inside zvE with the year's tariff (splitting
// for joint), the Soli on the difference (Freigrenze doubled for joint) and church tax at kistRate.
func Fuenftel(p Params, zvE, extra decimal.Decimal, joint bool, kistRate decimal.Decimal) FuenftelCalc {
	f, div, fg := p.Tariff.Tax, decimal.NewFromInt(1), p.SoliFreigrenze.Value
	if joint {
		f, div, fg = p.Tariff.Splitting, two, fg.Mul(two)
	}
	zvE, extra = zvE.Floor(), decimal.Max(decimal.Zero, extra).Floor()
	fc := FuenftelCalc{Joint: joint, ZvE: zvE, Extra: extra, Rest: zvE.Sub(extra),
		LinearFrom: decimal.NewFromInt(p.Tariff.Zone3End + 1).Mul(div)}
	fc.Normal = f(zvE)
	five := decimal.NewFromInt(5)
	if fc.Rest.IsNegative() {
		fc.Fifth = zvE.Div(five).Floor()
		fc.Reduced = f(fc.Fifth).Mul(five)
	} else {
		fc.Fifth = fc.Rest.Add(extra.Div(five)).Floor()
		fc.Reduced = f(fc.Rest).Add(f(fc.Fifth).Sub(f(fc.Rest)).Mul(five))
	}
	fc.Reduced = decimal.Min(fc.Reduced, fc.Normal)
	fc.ESt = fc.Normal.Sub(fc.Reduced)
	fc.Soli = Soli(fc.Normal, fg).Sub(Soli(fc.Reduced, fg))
	fc.KiSt = fc.ESt.Mul(kistRate).Round(2)
	fc.Saving = fc.ESt.Add(fc.Soli).Add(fc.KiSt).Round(0)
	zr, zt := tariffZone(p.Tariff, fc.Rest.Div(div)), tariffZone(p.Tariff, zvE.Div(div))
	fc.Linear = !fc.Rest.IsNegative() && zr >= 4 && zr == zt
	return fc
}

// FuenftelCheck is one employment's RSU vests of the year with the Fünftelregelung's effect on
// the tranches that can be Arbeitslohn für mehrjährige Tätigkeit (Qualifying, Calc over their sum);
// Others are the recurring tranches §34 does not reach. Without a qualifying tranche (Status
// regular) Calc is the largest tranche's effect, had it been a separate grant's cliff.
type FuenftelCheck struct {
	PersonID   uuid.UUID
	Person     string
	Employer   string
	Vests      []EquityVest
	Qualifying []EquityVest
	Others     []EquityVest
	// Basis is how the qualifying tranches were told apart: FuenftelGrant (their vesting period
	// is known), FuenftelEmployment (assumed: a grant at the employment's start), FuenftelCliff
	// (assumed: the employer's first vest in the data) or more than one (mixed).
	Basis      string
	Regular    bool // the employer's RSUs vested the year before too
	Prior      []time.Time
	Since      time.Time // the employment's first month in the data (zero = unknown)
	Calc       FuenftelCalc
	Status     string
	Visibility scope.Visibility
}

// How R137 decides a tranche is multi-year pay (§34 Abs. 2 Nr. 4 Hs. 2 EStG).
const (
	FuenftelGrant      = "grant"      // its vesting period (grant to vest) is known and exceeds twelve months
	FuenftelEmployment = "employment" // assumed: a grant at the employment's start, more than twelve months before the vest
	FuenftelCliff      = "cliff"      // assumed: the employer's first vest in the data (a cliff of a year or more)
	FuenftelMixed      = "mixed"
)

// vestMonths is the whole months from the start of from's month to period (both first days).
func vestMonths(from, period time.Time) int {
	return (period.Year()-from.Year())*12 + int(period.Month()) - int(from.Month())
}

// fuenftelQualifies tells whether a tranche can be a Vergütung für mehrjährige Tätigkeit (§34
// Abs. 2 Nr. 4 EStG: over at least two Veranlagungszeiträume and more than twelve months; BFH
// VI R 136/01 for share-based pay: grant to vest, each tranche with its own period — tranches
// vesting in several years do not exclude it, BFH VI R 62/05). A known vesting start decides:
// thirteen calendar months or more between their months is more than twelve whatever the days,
// twelve is not certain and counts as not. Unknown: a grant at the employment's start (since, the
// first payslip in the data) is the earliest one possible, so a tranche vesting thirteen months
// or more after it can qualify (a later refresh grant's tranche may not: the text says to check)
// and one vesting sooner cannot. Without even that, only the employer's first vest in the data
// (first: the cliff) is assumed to.
func fuenftelQualifies(e EquityVest, since time.Time, first bool) (bool, string) {
	switch {
	case e.VestingFrom != nil:
		return vestMonths(*e.VestingFrom, e.Period) >= 13, FuenftelGrant
	case !since.IsZero():
		return vestMonths(since, e.Period) >= 13, FuenftelEmployment
	}
	return first, FuenftelCliff
}

// fuenftelFor runs Fuenftel on variant v for person i of the input (the joint zvE for a joint
// variant, the person's own otherwise); church tax with the person's rate (joint: weighted by the
// church members' shares of the joint tax).
func fuenftelFor(p Params, in Input, v Variant, i int, extra decimal.Decimal) FuenftelCalc {
	joint := v.Kind == AssessJoint
	zve := v.ZvE
	kist := decimal.Zero
	if !joint {
		if i < len(v.PerPerson) {
			zve = v.PerPerson[i].ZvE
		}
		if in.Persons[i].Church {
			kist = ChurchRate(in.Persons[i].State)
		}
	} else if v.ESt.IsPositive() {
		for j, pt := range v.PerPerson {
			if j < len(in.Persons) && in.Persons[j].Church {
				kist = kist.Add(ChurchRate(in.Persons[j].State).Mul(pt.ESt).Div(v.ESt))
			}
		}
	}
	return Fuenftel(p, zve, extra, joint, kist.Round(4))
}

// FuenftelChecks are the year's RSU vests with the effect of the Fünftelregelung on the tranches
// that can qualify, each tranche with its own vesting period (fuenftelQualifies).
func (c *RuleContext) FuenftelChecks() []FuenftelCheck {
	mp, ok := MiscParamsFor(c.Year.Year)
	if !ok {
		return nil
	}
	v := c.Result.Chosen(c.Choice())
	var out []FuenftelCheck
	for _, w := range c.Facts.Wages {
		i := c.personIndex(w.UserID)
		if i < 0 {
			continue
		}
		var vests []EquityVest
		for _, e := range w.RSUVests {
			if e.Period.Year() == c.Year.Year && e.Amount.IsPositive() {
				vests = append(vests, e)
			}
		}
		if len(vests) == 0 {
			continue
		}
		slices.SortStableFunc(vests, func(a, b EquityVest) int { return a.Period.Compare(b.Period) })
		p, _ := c.Person(w.UserID)
		fc := FuenftelCheck{PersonID: w.UserID, Person: p.DisplayName, Employer: employerName(w.Employer), Vests: vests,
			Regular: w.PriorYearVests > 0, Prior: w.PriorVests, Since: w.EmployedSince, Visibility: w.Visibility}
		earlier := w.PriorYearVests > 0 || len(w.PriorVests) > 0
		var extra decimal.Decimal
		for _, e := range vests {
			q, basis := fuenftelQualifies(e, w.EmployedSince, !earlier)
			earlier = true
			if !q {
				fc.Others = append(fc.Others, e)
				continue
			}
			fc.Qualifying = append(fc.Qualifying, e)
			extra = extra.Add(e.Amount)
			switch fc.Basis {
			case "", basis:
				fc.Basis = basis
			default:
				fc.Basis = FuenftelMixed
			}
		}
		if len(fc.Qualifying) == 0 {
			largest := slices.MaxFunc(vests, func(a, b EquityVest) int { return a.Amount.Cmp(b.Amount) })
			fc.Calc, fc.Status = fuenftelFor(c.Params, c.Input, v, i, largest.Amount), FuenftelRegular
			out = append(out, fc)
			continue
		}
		fc.Calc = fuenftelFor(c.Params, c.Input, v, i, extra)
		switch {
		case fc.Calc.Linear:
			// Rest and the whole zvE in one linear zone: ≈0 whatever the threshold says.
			fc.Status = FuenftelLinear
		case fc.Calc.Saving.GreaterThanOrEqual(mp.FuenftelMaterial.Value):
			fc.Status = FuenftelMaterial
		default:
			fc.Status = FuenftelSmall
		}
		out = append(out, fc)
	}
	return out
}

func vestMonthList(vs []EquityVest) string {
	var months []string
	for _, e := range vs {
		months = append(months, e.Period.Format("01/2006"))
	}
	slices.Sort(months)
	return strings.Join(slices.Compact(months), ", ")
}

func vestSum(vs []EquityVest) decimal.Decimal {
	sum := decimal.Zero
	for _, e := range vs {
		sum = sum.Add(e.Amount)
	}
	return sum
}

func ruleFuenftel(c *RuleContext) []Draft {
	var out []Draft
	for _, fc := range c.FuenftelChecks() {
		k := fc.Calc
		months := vestMonthList(fc.Qualifying)
		if fc.Status == FuenftelRegular {
			months = vestMonthList(fc.Vests)
		}
		prior := make([]string, 0, len(fc.Prior))
		for _, t := range fc.Prior {
			prior = append(prior, t.Format("01/2006"))
		}
		slices.Sort(prior)
		// Why tranches were left out (r137_others) or none qualifies (r137_none): within twelve
		// months of the employment's start, a known grant date, or only the cliff assumption.
		byGrant, byStart := true, !fc.Since.IsZero()
		for _, e := range fc.Others {
			byGrant = byGrant && e.VestingFrom != nil
			byStart = byStart && e.VestingFrom == nil
		}
		why := "prior"
		switch {
		case len(fc.Others) == 0:
		case byGrant:
			why = "grant"
		case byStart:
			why = "early"
		}
		others := "none"
		if len(fc.Others) > 0 && fc.Status != FuenftelRegular {
			others = map[string]string{"grant": "grant", "early": "early", "prior": "some"}[why]
		}
		none := ""
		if fc.Status == FuenftelRegular {
			none = why
		}
		since := "—"
		if !fc.Since.IsZero() {
			since = fc.Since.Format("01/2006")
		}
		d := Draft{Key: fc.PersonID.String() + "|" + strings.ToLower(fc.Employer), Variant: fc.Status, Severity: SevInfo,
			Form: FormN, Person: uid(fc.PersonID), Private: private(fc.Visibility) || !c.shared,
			Params: map[string]string{"person": fc.Person, "employer": fc.Employer, "extra_eur": eurs(k.Extra),
				"months": months, "zve_eur": eurs(k.ZvE), "rest_eur": eurs(k.Rest),
				"fifth_eur": eurs(k.Fifth), "linear_eur": eurs(k.LinearFrom), "normal_eur": eurs(k.Normal),
				"reduced_eur": eurs(k.Reduced), "saving_eur": eurs(k.Saving), "year": strconv.Itoa(c.Year.Year),
				"total_eur": eurs(vestSum(fc.Vests)), "all_months": vestMonthList(fc.Vests),
				"other_months": vestMonthList(fc.Others), "other_eur": eurs(vestSum(fc.Others)),
				"prior_months": firstText(strings.Join(slices.Compact(prior), ", "), "—"),
				"r137_basis":   fc.Basis, "r137_others": others, "r137_none": none, "since_month": since},
			Cites: []Citation{lawCite(srcEStG34), lawCite(srcEStG34Abs2Nr4), lawCite(srcBFHVIR13601), lawCite(srcBFHVIR6205),
				lawCite(srcWachstumschancen),
				lawCite(c.Params.Tariff.Source)}}
		for _, e := range fc.Vests {
			if e.PayslipID != uuid.Nil {
				d.Cites = append(d.Cites, evidenceCite("payslip", e.PayslipID, cmp.Or(e.Label, "RSU")+" · "+e.Period.Format("01/2006")))
			}
		}
		if fc.Status == FuenftelMaterial {
			d.Severity, d.Effect = SevHint, positive(k.Saving)
		}
		out = append(out, d)
	}
	return out
}

// attachMoves collects the viewer's moving days around the year (R135): the trips register's move
// claims that are not dismissed and the rent switches of the contracts register, from October of
// the year before to March of the year after (the ±3-month window reaches into the year).
func (s *Service) attachMoves(ctx context.Context, sc scope.Scope, snap *Snapshot) {
	var claims, rents []time.Time
	for _, c := range snap.Facts.Trips.Claims {
		if c.Kind == ClaimMove && c.Status != ClaimDismissed && c.MoveOn != nil {
			claims = append(claims, *c.MoveOn)
		}
	}
	if s.sources.Rents != nil {
		rs, err := s.sources.Rents.RentContracts(ctx, sc)
		if err != nil && !errors.Is(err, context.Canceled) {
			s.logger.WarnContext(ctx, "tax: rent contracts failed", "error", err)
		}
		from := time.Date(snap.Year.Year-1, time.October, 1, 0, 0, 0, 0, time.UTC)
		to := time.Date(snap.Year.Year+1, time.March, 31, 0, 0, 0, 0, time.UTC)
		for _, d := range RentSwitches(rs) {
			if !d.Before(from) && !d.After(to) {
				rents = append(rents, d)
			}
		}
	}
	snap.Facts.Moves = mergeMoves(claims, rents)
}
