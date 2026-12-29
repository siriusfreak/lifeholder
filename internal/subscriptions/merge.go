package subscriptions

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Merging duplicates. One subscription can be found twice: from the bank and from mail receipts
// («ANTHROPIC* CLAUDE SUB» / «Anthropic, PBC»), or as two bank series of one merchant (through
// PayPal, later directly). A merge keeps one subscription, the survivor, and turns the other into a
// tombstone (merged_into): lists hide it, the detection keeps matching its series to it (so the
// duplicate never comes back), and the survivor's detail reads the tombstone's bank charges,
// signals and documents, each under its own RLS. Nothing moves, so a split is exact, and an
// owner-private mail signal never becomes visible to the spouse through a shared survivor.
//
// The survivor is the bank subscription (charges are the truth), then a manual one, then mail;
// between two of one origin the one charged last (the current payment route). It takes the most
// advanced status (active over suggested; a cancelled or ignored one is never revived) and, where
// it has none of its own, the person's edits of the absorbed one: name, category, amount, cadence,
// terms, notes and the tax mark. Name, terms and notes are copied only when that reveals nothing:
// from a shared subscription, or into a private non-bank one (see mergeCopies); the tax mark never
// moves to another member's subscription. The detection merges only the caller's own pairs, and a
// split gives the survivor back exactly what it took over (merge_undo, see undoMerge).

// MergeFacts is what the merge rule compares.
type MergeFacts struct {
	Name     string
	Merchant string
	Origin   Origin
	Amount   decimal.Decimal
	Cadence  Cadence
	Next     *time.Time
	Last     *time.Time
	First    *time.Time
}

func factsOf(x Subscription) MergeFacts {
	return MergeFacts{Name: x.Name, Merchant: x.Merchant, Origin: x.Origin, Amount: x.Amount, Cadence: x.Cadence,
		Next: x.NextCharge, Last: x.LastCharge, First: x.FirstCharge}
}

// Merge rule thresholds.
const (
	mergeAmountTol = 0.02 // «the same amount»: within 2 % (VAT and FX jitter)
	mergeDateDays  = 5    // next (or last) charges this close are the same payment
	brandDateDays  = 10   // one brand at one amount: a debit may come days after its invoice mail
	procDateDays   = 3    // an anonymous processor series and a receipt series: the same days, both ends
)

// keys are a subscription's identity keys (name and merchant).
func (f MergeFacts) keys() []string {
	var out []string
	for _, n := range []string{f.Name, f.Merchant} {
		if k := identityKey(n); k != "" && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

func (f MergeFacts) sameIdentity(g MergeFacts) bool {
	kg := g.keys()
	for _, k := range f.keys() {
		if slices.Contains(kg, k) {
			return true
		}
	}
	return false
}

// brandKeys are the well-known brands the name and merchant mean.
func (f MergeFacts) brandKeys() []string {
	var out []string
	for _, n := range []string{f.Name, f.Merchant} {
		if b := brandOf(n); b != "" && !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	return out
}

// otherBrands: both name a well-known brand, and not the same one (Spotify ≠ YouTube however
// alike «Premium Family» reads).
func (f MergeFacts) otherBrands(g MergeFacts) bool {
	bf, bg := f.brandKeys(), g.brandKeys()
	if len(bf) == 0 || len(bg) == 0 {
		return false
	}
	for _, b := range bf {
		if slices.Contains(bg, b) {
			return false
		}
	}
	return true
}

// processorOnly: a bank series named only by its payment processor («PayPal»), the merchant
// behind it unknown to the bank data.
func (f MergeFacts) processorOnly() bool {
	if f.Origin != OriginBank || len(f.keys()) > 0 {
		return false
	}
	proc, _ := processorOf(f.Name, "")
	return proc != ""
}

// processorMatch: an anonymous processor series and a named receipt series (mail or manual) of
// the same amount and cadence, charged on the same days at both ends. The caller also requires
// the pair to be each other's only such match and of one owner: then the receipts name what the
// processor paid (Spotify behind «PayPal» 10.99). A named bank series never matches this way, so
// an amount and a date alone still never merge two named subscriptions (a travel club ≠ Apple).
func processorMatch(p, x MergeFacts) bool {
	if !p.processorOnly() || x.Origin == OriginBank || len(x.keys()) == 0 || p.Cadence != x.Cadence ||
		!amountsEqual(p.Amount, x.Amount, mergeAmountTol) {
		return false
	}
	dn, okn := daysApart(p.Next, x.Next)
	dl, okl := daysApart(p.Last, x.Last)
	return okn && okl && dn <= procDateDays && dl <= procDateDays
}

func (f MergeFacts) sharesToken(g MergeFacts) bool {
	return sharesToken(f.Name+" "+f.Merchant, g.Name+" "+g.Merchant)
}

// amountsEqual: within tol of the larger amount.
func amountsEqual(a, b decimal.Decimal, tol float64) bool {
	hi := decimal.Max(a, b)
	if hi.IsZero() {
		return true
	}
	return a.Sub(b).Abs().Div(hi).InexactFloat64() <= tol
}

func daysApart(a, b *time.Time) (int, bool) {
	if a == nil || b == nil {
		return 0, false
	}
	return int(math.Abs(day(*a).Sub(day(*b)).Hours() / 24)), true
}

// datesClose: the next charges (or the last ones) are within five days.
func datesClose(a, b MergeFacts) bool { return datesWithin(a, b, mergeDateDays) }

// routeChange: two bank series, one taking over where the other stopped (paid through PayPal,
// then directly): the later one's first charge comes within two periods of the earlier one's
// last.
func routeChange(a, b MergeFacts) bool {
	if a.Origin != OriginBank || b.Origin != OriginBank {
		return false
	}
	if a.Last == nil || b.Last == nil || a.First == nil || b.First == nil {
		return false
	}
	if b.Last.Before(*a.Last) {
		a, b = b, a
	}
	gap := b.First.Sub(*a.Last).Hours() / 24
	return gap >= -mergeDateDays && gap <= 2*a.Cadence.days()+mergeDateDays
}

func datesWithin(a, b MergeFacts, days int) bool {
	if d, ok := daysApart(a.Next, b.Next); ok && d <= days {
		return true
	}
	d, ok := daysApart(a.Last, b.Last)
	return ok && d <= days
}

// mergeScore says whether two subscriptions are one (> 0) and how sure that is:
//
//	4  same identity (brand alias or identity name), same amount, charges within five days
//	3  same identity, same amount, charges within ten days (a debit days after its invoice), or
//	   two bank series of which one took over where the other stopped (routeChange)
//	2  a shared identity token, same amount, charges within five days
//
// The cadence and the amount (±2 %) must always agree: two subscriptions of one merchant at other
// prices or cadences are two subscriptions (two creators on Patreon, a yearly and a monthly one;
// Google One and YouTube Premium; Telekom mobile and landline), never one after a price step: a
// person merges those by hand. Two different well-known brands never merge, and an amount and a
// date alone never merge (a travel club ≠ Apple at the same price; category words like «Prime»,
// «Premium», «Cloud», «Fitness» are no identity).
func mergeScore(a, b MergeFacts) int {
	if a.Cadence != b.Cadence || a.otherBrands(b) || !amountsEqual(a.Amount, b.Amount, mergeAmountTol) {
		return 0
	}
	same := a.sameIdentity(b)
	switch {
	case same && datesClose(a, b):
		return 4
	case same && (datesWithin(a, b, brandDateDays) || routeChange(a, b)):
		return 3
	case datesClose(a, b) && a.sharesToken(b):
		return 2
	}
	return 0
}

// platform: a subscription of a platform that sells many (platformBrands), or an anonymous
// processor series.
func (f MergeFacts) platform() bool {
	for _, b := range f.brandKeys() {
		if platformBrands[b] {
			return true
		}
	}
	return f.processorOnly()
}

// sameSubscription says whether the detection may hold two subscriptions for one: the merge rule,
// or an anonymous processor series and its receipts. autoMerge also wants the pair to be each
// other's only match on a platform, and autoMergeBlocked to be quiet.
func sameSubscription(a, b MergeFacts) bool {
	return mergeScore(a, b) > 0 || processorMatch(a, b) || processorMatch(b, a)
}

// originRank orders survivors: bank, manual, mail.
func originRank(o Origin) int {
	switch o {
	case OriginBank:
		return 0
	case OriginManual:
		return 1
	}
	return 2
}

func statusRank(s Status) int {
	switch s {
	case StatusActive:
		return 3
	case StatusSuggested:
		return 2
	case StatusCancelled:
		return 1
	}
	return 0
}

// chooseSurvivor picks which of two duplicates stays.
func chooseSurvivor(a, b Subscription) (surv, abs Subscription) {
	if ra, rb := originRank(a.Origin), originRank(b.Origin); ra != rb {
		if ra < rb {
			return a, b
		}
		return b, a
	}
	if la, lb := a.LastCharge, b.LastCharge; la != nil || lb != nil {
		switch {
		case lb == nil || (la != nil && la.After(*lb)):
			return a, b
		case la == nil || lb.After(*la):
			return b, a
		}
	}
	if sa, sb := statusRank(a.Status), statusRank(b.Status); sa != sb {
		if sa > sb {
			return a, b
		}
		return b, a
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		if a.CreatedAt.Before(b.CreatedAt) {
			return a, b
		}
		return b, a
	}
	if a.ID.String() < b.ID.String() {
		return a, b
	}
	return b, a
}

// mergedStatus is the survivor's status after a merge: the most advanced of the two, but a
// cancelled or ignored survivor stays as it is (nothing is revived).
func mergedStatus(surv, abs Status) Status {
	if surv.Counts() && abs == StatusActive {
		return StatusActive
	}
	return surv
}

// revealsNothing: copying the absorbed one's edits into the survivor shows no one anything new,
// now or later: from a shared subscription, or into a private one whose visibility only a person
// changes. A bank subscription follows its account's visibility on every detection run, so a
// private bank survivor may become shared without anyone looking at what it took over.
func revealsNothing(surv, abs Subscription) bool {
	return abs.Visibility == scope.Household || (surv.Visibility == scope.Private && surv.Origin != OriginBank)
}

// keptApart reports whether a person split the two.
func keptApart(a, b Subscription) bool {
	return slices.Contains(a.KeptApart, b.ID) || slices.Contains(b.KeptApart, a.ID)
}

// overlapping reports whether two bank series were charged side by side (two contracts), not
// one after the other (one contract whose payment route changed).
func overlapping(a, b Subscription) bool {
	if a.FirstCharge == nil || a.LastCharge == nil || b.FirstCharge == nil || b.LastCharge == nil {
		return false
	}
	start := a.FirstCharge
	if b.FirstCharge.After(*start) {
		start = b.FirstCharge
	}
	end := a.LastCharge
	if b.LastCharge.Before(*end) {
		end = b.LastCharge
	}
	return end.Sub(*start) > time.Duration(mergeDateDays)*24*time.Hour
}

// autoMergeBlocked says why the detection leaves a pair alone ("" = it may merge them).
func autoMergeBlocked(me uuid.UUID, surv, abs Subscription) string {
	switch {
	case abs.OwnerID != me:
		return "not mine" // each member's run merges their own duplicates
	case surv.OwnerID != me:
		// Two members' subscriptions of one brand and price are usually two accounts (his and her
		// Spotify); a person merges them by hand if they are one.
		return "another member's subscription"
	case abs.Visibility == scope.Household && surv.Visibility == scope.Private:
		return "would hide a shared subscription"
	case keptApart(surv, abs):
		return "split by a person"
	case !surv.Status.Counts() && abs.Status.Counts():
		return "would bury a running subscription under a stopped one"
	}
	return ruleBlocked(surv, abs)
}

// ruleBlocked says why two subscriptions are never one for the detection, whoever owns them ("" =
// they may be): two bank series charged side by side are two contracts (two creators on Patreon at
// one price), not one whose payment route changed.
func ruleBlocked(a, b Subscription) string {
	if a.Origin == OriginBank && b.Origin == OriginBank && overlapping(a, b) {
		return "two bank series charged side by side"
	}
	return ""
}

// mergeCopies lists what the survivor takes over from the absorbed one. Name, terms and notes
// may come from the owner's mail (a receipt's merchant, a contract in an email) or be the
// person's own words: they move only when that reveals nothing. Category, amount, cadence and the
// tax mark are the person's own decisions about a payment the survivor's charges already show, so
// they move (the tax mark would otherwise drop out of the tax return with the hidden duplicate),
// but the tax mark never moves to another member's subscription: their tax return is theirs.
func mergeCopies(surv, abs Subscription) []string {
	open := revealsNothing(surv, abs)
	var out []string
	if open && abs.NameManual && !surv.NameManual {
		out = append(out, "name")
	}
	if abs.CatManual && !surv.CatManual {
		out = append(out, "category")
	}
	if abs.AmountMan && !surv.AmountMan {
		out = append(out, "amount")
	}
	if abs.CadenceMan && !surv.CadenceMan {
		out = append(out, "cadence")
	}
	if open && abs.Terms.Set() && !surv.Terms.Set() {
		out = append(out, "terms")
	}
	if open && abs.Notes != "" && surv.Notes == "" {
		out = append(out, "notes")
	}
	if abs.TaxKind != "" && surv.TaxKind == "" && abs.OwnerID == surv.OwnerID {
		out = append(out, "tax")
	}
	return out
}

// mergeOutcome is what a merge did.
type mergeOutcome struct {
	Status    Status
	Copies    []string
	CloseKeys []string // to-dos of the absorbed one's alerts
}

// mergeRows merges abs into surv inside tx (both visible roots the caller may edit).
func (s *Service) mergeRows(ctx context.Context, tx pgx.Tx, sc scope.Scope, surv, abs Subscription, manual bool) (mergeOutcome, error) {
	out := mergeOutcome{Status: mergedStatus(surv.Status, abs.Status), Copies: mergeCopies(surv, abs)}
	cp := func(what string) bool { return slices.Contains(out.Copies, what) }
	// What the survivor was before, so a split gives back exactly that (see Split).
	if _, err := tx.Exec(ctx, `UPDATE subscriptions a SET merge_undo = (SELECT (to_jsonb(s) - 'merge_undo') ||
			jsonb_build_object('copies', $3::text[], 'merged_status', $4::text) FROM subscriptions s WHERE s.id = $2)
		WHERE a.id = $1`, abs.ID, surv.ID, append([]string{}, out.Copies...), string(out.Status)); err != nil {
		return out, err
	}
	if out.Status != surv.Status || len(out.Copies) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE subscriptions s SET status = $3,
				cancelled_on = CASE WHEN $3 = s.status THEN s.cancelled_on ELSE NULL END,
				name = CASE WHEN $4 THEN a.name ELSE s.name END, name_manual = s.name_manual OR $4,
				category = CASE WHEN $5 THEN a.category ELSE s.category END, category_manual = s.category_manual OR $5,
				amount = CASE WHEN $6 THEN a.amount ELSE s.amount END, amount_manual = s.amount_manual OR $6,
				cadence = CASE WHEN $7 THEN a.cadence ELSE s.cadence END, cadence_manual = s.cadence_manual OR $7,
				contract_start = CASE WHEN $8 THEN a.contract_start ELSE s.contract_start END,
				contract_end = CASE WHEN $8 THEN a.contract_end ELSE s.contract_end END,
				min_term_months = CASE WHEN $8 THEN a.min_term_months ELSE s.min_term_months END,
				notice_value = CASE WHEN $8 THEN a.notice_value ELSE s.notice_value END,
				notice_unit = CASE WHEN $8 THEN a.notice_unit ELSE s.notice_unit END,
				notice_month_end = CASE WHEN $8 THEN a.notice_month_end ELSE s.notice_month_end END,
				renewal_months = CASE WHEN $8 THEN a.renewal_months ELSE s.renewal_months END,
				consumer_rules = CASE WHEN $8 THEN a.consumer_rules ELSE s.consumer_rules END,
				terms_source = CASE WHEN $8 THEN a.terms_source ELSE s.terms_source END,
				terms_document_id = CASE WHEN $8 THEN a.terms_document_id ELSE s.terms_document_id END,
				cancel_by = CASE WHEN $8 THEN a.cancel_by ELSE s.cancel_by END,
				term_end = CASE WHEN $8 THEN a.term_end ELSE s.term_end END,
				cancel_anytime = CASE WHEN $8 THEN a.cancel_anytime ELSE s.cancel_anytime END,
				notes = CASE WHEN $9 THEN a.notes ELSE s.notes END,
				tax_kind = CASE WHEN $10 THEN a.tax_kind ELSE s.tax_kind END,
				work_share = CASE WHEN $10 THEN a.work_share ELSE s.work_share END
			FROM subscriptions a WHERE s.id = $1 AND a.id = $2`,
			surv.ID, abs.ID, string(out.Status), cp("name"), cp("category"), cp("amount"), cp("cadence"), cp("terms"),
			cp("notes"), cp("tax")); err != nil {
			return out, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE subscriptions SET merged_into = $2, merged_at = now(), merged_manual = $3,
			kept_apart = array_remove(kept_apart, $2) WHERE id = $1`, abs.ID, surv.ID, manual); err != nil {
		return out, err
	}
	// What was merged into the absorbed one now hangs off the survivor (rows the caller may edit;
	// the read side walks the whole tree anyway).
	if _, err := tx.Exec(ctx, `UPDATE subscriptions SET merged_into = $2 WHERE merged_into = $1`, abs.ID, surv.ID); err != nil {
		return out, err
	}
	if manual && slices.Contains(surv.KeptApart, abs.ID) {
		if _, err := tx.Exec(ctx, `UPDATE subscriptions SET kept_apart = array_remove(kept_apart, $2) WHERE id = $1`,
			surv.ID, abs.ID); err != nil {
			return out, err
		}
	}
	// The duplicate's own alerts and reminders end: the survivor raises its own.
	keys, err := resolveOpenEvents(ctx, tx, abs.ID)
	if err != nil {
		return out, err
	}
	out.CloseKeys = keys
	if abs.OwnerID == sc.UserID && (abs.CalendarProposal != nil || abs.CalendarFor != nil) {
		if abs.CalendarProposal != nil && s.calendar != nil {
			if err := s.calendar.WithdrawCalendarEvent(ctx, sc, *abs.CalendarProposal); err != nil {
				s.logger.WarnContext(ctx, "subscriptions: calendar reminder not withdrawn", "error", err)
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE subscriptions SET calendar_proposed_for = NULL, calendar_proposal_id = NULL WHERE id = $1`,
			abs.ID); err != nil {
			return out, err
		}
	}
	origin := "ingest"
	if manual {
		origin = "user"
	}
	if err := s.publish(ctx, tx, KindUpdated, SubjectSubscription, surv.ID, sc, surv.Visibility, origin,
		map[string]string{"change": "merged"}); err != nil {
		return out, err
	}
	return out, s.publish(ctx, tx, KindUpdated, SubjectSubscription, abs.ID, sc, abs.Visibility, origin,
		map[string]string{"change": "merged"})
}

// autoMerge merges the caller's duplicates among the visible subscriptions (each member's run
// absorbs only their own rows). It is idempotent: merged rows are no longer candidates, and a pair
// a person split stays apart. Merges the detection made earlier that its rule no longer makes are
// undone first (unmergeStale).
func (r *run) autoMerge(ctx context.Context) error {
	if err := r.unmergeStale(ctx); err != nil {
		return err
	}
	subs, err := listSubs(ctx, r.tx, false)
	if err != nil {
		return err
	}
	type pair struct {
		a, b  int
		score int
		gap   int
	}
	var pairs []pair
	for i := range subs {
		for j := i + 1; j < len(subs); j++ {
			a, b := subs[i], subs[j]
			if a.OwnerID != r.sc.UserID && b.OwnerID != r.sc.UserID {
				continue
			}
			fa, fb := factsOf(a), factsOf(b)
			if score := mergeScore(fa, fb); score > 0 {
				gap := 1 << 20
				if d, ok := daysApart(fa.Next, fb.Next); ok {
					gap = d
				}
				pairs = append(pairs, pair{a: i, b: j, score: score, gap: gap})
			}
		}
	}
	// An anonymous processor series («PayPal» 10.99) and the one receipt series it matches, when
	// neither has another match: the receipts name what the processor paid.
	procMatches := map[int][]int{}
	for i := range subs {
		for j := range subs {
			a, b := subs[i], subs[j]
			if i == j || a.OwnerID != r.sc.UserID || b.OwnerID != r.sc.UserID || b.Status == StatusIgnored {
				continue
			}
			if processorMatch(factsOf(a), factsOf(b)) {
				procMatches[i] = append(procMatches[i], j)
				procMatches[-1-j] = append(procMatches[-1-j], i)
			}
		}
	}
	for i := range subs {
		js := procMatches[i]
		if len(js) != 1 || len(procMatches[-1-js[0]]) != 1 {
			continue
		}
		gap, _ := daysApart(subs[i].NextCharge, subs[js[0]].NextCharge)
		pairs = append(pairs, pair{a: min(i, js[0]), b: max(i, js[0]), score: 1, gap: gap})
	}
	// Pairs that could never merge (another member's, split by a person, two bank series side by
	// side) are no candidates, neither here nor for the platform rule below.
	pairs = slices.DeleteFunc(pairs, func(p pair) bool {
		surv, abs := chooseSurvivor(subs[p.a], subs[p.b])
		return autoMergeBlocked(r.sc.UserID, surv, abs) != ""
	})
	// On a platform one price can be two subscriptions (two creators at 5 €): a subscription that
	// matches two of it merges with neither (a person decides).
	platformPairs := map[int]int{}
	for _, p := range pairs {
		if factsOf(subs[p.a]).platform() || factsOf(subs[p.b]).platform() {
			platformPairs[p.a]++
			platformPairs[p.b]++
		}
	}
	pairs = slices.DeleteFunc(pairs, func(p pair) bool { return platformPairs[p.a] > 1 || platformPairs[p.b] > 1 })
	if len(pairs) == 0 {
		return nil
	}
	sort.SliceStable(pairs, func(i, j int) bool {
		if pairs[i].score != pairs[j].score {
			return pairs[i].score > pairs[j].score
		}
		return pairs[i].gap < pairs[j].gap
	})
	parent := map[uuid.UUID]int{} // absorbed id → index of its survivor
	root := func(i int) int {
		for {
			p, ok := parent[subs[i].ID]
			if !ok {
				return i
			}
			i = p
		}
	}
	// Each subscription is matched by its best pair only: a second, weaker pair of a brand with
	// several products must not pull in another product through the survivor.
	paired := map[int]bool{}
	var closeKeys []string
	for _, p := range pairs {
		if paired[p.a] && paired[p.b] {
			continue
		}
		ia, ib := root(p.a), root(p.b)
		if ia == ib {
			continue
		}
		surv, abs := chooseSurvivor(subs[ia], subs[ib])
		if why := autoMergeBlocked(r.sc.UserID, surv, abs); why != "" {
			continue
		}
		out, err := r.s.mergeRows(ctx, r.tx, r.sc, surv, abs, false)
		if err != nil {
			return fmt.Errorf("merge: %w", err)
		}
		closeKeys = append(closeKeys, out.CloseKeys...)
		si, ai := ia, ib
		if surv.ID != subs[ia].ID {
			si, ai = ib, ia
		}
		subs[si].Status = out.Status
		parent[subs[ai].ID] = si
		paired[p.a], paired[p.b] = true, true
		r.res.Merged++
	}
	if len(closeKeys) > 0 {
		r.s.closeTasks(ctx, r.sc, closeKeys)
	}
	return nil
}

// unmergeStale undoes the detection's own merges (never a person's) of the caller's duplicates
// that its rule no longer makes (staleMerge): two creators of one platform, a yearly and a monthly
// subscription or two prices merged by an earlier version. Each gets back what the merge changed (undoMerge) and
// is a list row again with its own status (an ignored one stays ignored); unlike a person's split,
// nothing keeps the pair apart should the rule match them again.
func (r *run) unmergeStale(ctx context.Context) error {
	rows, err := r.tx.Query(ctx, `SELECT `+subColumns+subFrom+` WHERE s.merged_into IS NOT NULL AND NOT s.merged_manual
		AND s.owner_id = lh_user_id() ORDER BY s.merged_at DESC, s.id`)
	if err != nil {
		return err
	}
	tombs, err := collectSubs(rows)
	if err != nil {
		return err
	}
	for _, x := range tombs {
		surv, err := getSub(ctx, r.tx, *x.MergedInto, false)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if !staleMerge(surv, x) {
			continue
		}
		if err := undoMerge(ctx, r.tx, x.ID, surv.ID); err != nil {
			return err
		}
		if _, err := r.tx.Exec(ctx, `UPDATE subscriptions SET merged_into = NULL, merged_at = NULL, merge_undo = NULL
			WHERE id = $1`, x.ID); err != nil {
			return err
		}
		for _, y := range []Subscription{x, surv} {
			if err := r.s.publish(ctx, r.tx, KindUpdated, SubjectSubscription, y.ID, r.sc, y.Visibility, "ingest",
				map[string]string{"change": "split"}); err != nil {
				return err
			}
		}
		r.res.Unmerged++
	}
	return nil
}

// staleMerge: the detection merged abs into surv, but they are two subscriptions by today's rule:
// two bank series charged side by side, other cadences, or other prices while both are still
// charged (a merged pair whose one side stopped, like receipts that no longer come, keeps its
// last price and stays merged).
//
// A person's own amount or cadence (net of VAT, or yearly instead of monthly) is no reason: it is
// what they set, not what was charged, so a side set by hand is not compared on that value.
func staleMerge(surv, abs Subscription) bool {
	if ruleBlocked(surv, abs) != "" {
		return true
	}
	if !surv.CadenceMan && !abs.CadenceMan && surv.Cadence != abs.Cadence {
		return true
	}
	if surv.AmountMan || abs.AmountMan || amountsEqual(surv.Amount, abs.Amount, mergeAmountTol) {
		return false
	}
	d, ok := daysApart(surv.LastCharge, abs.LastCharge)
	return ok && float64(d) <= surv.Cadence.days()/2+float64(surv.Cadence.Grace())
}

// MergePreview says what merging two subscriptions does (or did).
type MergePreview struct {
	Survivor  Subscription
	Absorbed  Subscription
	Status    Status   // the survivor's status afterwards
	Copies    []string // what the survivor takes over: name, category, amount, cadence, terms, notes, tax
	Charges   int      // bank charges of the absorbed one shown with the survivor
	Signals   int      // the caller's visible mail signals that come along
	Documents int
	Applied   bool
}

func editable(x Subscription, me uuid.UUID) bool {
	return x.OwnerID == me || x.Visibility == scope.Household
}

// Merge merges two subscriptions a person says are the same («Объединить с…»): dryRun only
// previews. Which one stays follows the same rule as the detection (the bank one), but a shared
// one is never hidden inside a private one.
func (s *Service) Merge(ctx context.Context, sc scope.Scope, id, otherID uuid.UUID, dryRun bool) (MergePreview, error) {
	var out MergePreview
	var closeKeys []string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if id == otherID {
			return fmt.Errorf("%w: a subscription cannot be merged with itself", ErrInvalid)
		}
		a, err := getSub(ctx, tx, id, true)
		if err != nil {
			return err
		}
		b, err := getSub(ctx, tx, otherID, true)
		if err != nil {
			return err
		}
		if a.MergedInto != nil || b.MergedInto != nil {
			return fmt.Errorf("%w: already merged", ErrInvalid)
		}
		if !editable(a, sc.UserID) || !editable(b, sc.UserID) {
			return ErrNotOwner
		}
		surv, abs := chooseSurvivor(a, b)
		if abs.Visibility == scope.Household && surv.Visibility == scope.Private {
			surv, abs = abs, surv
		}
		out = MergePreview{Survivor: surv, Absorbed: abs, Status: mergedStatus(surv.Status, abs.Status),
			Copies: mergeCopies(surv, abs)}
		charges, err := listCharges(ctx, tx, abs.ID)
		if err != nil {
			return err
		}
		own, err := listCharges(ctx, tx, surv.ID)
		if err != nil {
			return err
		}
		seen := map[uuid.UUID]bool{}
		for _, c := range own {
			if c.TransactionID != nil {
				seen[*c.TransactionID] = true
			}
		}
		for _, c := range charges {
			if c.Source == "bank" && c.TransactionID != nil && !seen[*c.TransactionID] {
				out.Charges++
			}
		}
		sigs, err := listSignals(ctx, tx, &abs.ID, false)
		if err != nil {
			return err
		}
		out.Signals = len(sigs)
		docs, err := listDocuments(ctx, tx, abs.ID)
		if err != nil {
			return err
		}
		out.Documents = len(docs)
		if dryRun {
			return nil
		}
		res, err := s.mergeRows(ctx, tx, sc, surv, abs, true)
		if err != nil {
			return err
		}
		closeKeys = res.CloseKeys
		out.Applied = true
		if out.Survivor, err = getSub(ctx, tx, surv.ID, false); err != nil {
			return err
		}
		out.Absorbed, err = getSub(ctx, tx, abs.ID, false)
		return err
	})
	if err != nil {
		return MergePreview{}, err
	}
	s.closeTasks(ctx, sc, closeKeys)
	return out, nil
}

// Split undoes a merge («Разделить»): the absorbed subscription id is a list row again, as it was
// before (status, edits, charges, signals), the survivor gives back what it took over (undoMerge),
// and the detection never merges the two again.
func (s *Service) Split(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	var owner scope.Scope
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		x, err := getSub(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if x.MergedInto == nil {
			return fmt.Errorf("%w: not merged", ErrInvalid)
		}
		if !editable(x, sc.UserID) {
			return ErrNotOwner
		}
		parent := *x.MergedInto
		if err := undoMerge(ctx, tx, id, parent); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE subscriptions SET merged_into = NULL, merged_at = NULL, merged_manual = false, merge_undo = NULL,
				kept_apart = CASE WHEN $2 = ANY(kept_apart) THEN kept_apart ELSE array_append(kept_apart, $2::uuid) END
			WHERE id = $1`, id, parent); err != nil {
			return err
		}
		owner = scope.Scope{UserID: x.OwnerID, HouseholdID: x.HouseholdID}
		if err := s.publish(ctx, tx, KindUpdated, SubjectSubscription, id, sc, x.Visibility, "user",
			map[string]string{"change": "split"}); err != nil {
			return err
		}
		p, err := getSub(ctx, tx, parent, false)
		if err != nil {
			return err
		}
		return s.publish(ctx, tx, KindUpdated, SubjectSubscription, parent, sc, p.Visibility, "user",
			map[string]string{"change": "split"})
	})
	if err != nil {
		return err
	}
	// Its alerts and reminders come back with the owner's next run.
	return s.RequestRefresh(ctx, owner)
}

// undoTerms: the survivor took over the terms and still has them.
const undoTerms = `('terms' = ANY(cp.c) AND s.terms_source IS NOT DISTINCT FROM a.terms_source
	AND s.notice_value IS NOT DISTINCT FROM a.notice_value AND s.notice_unit IS NOT DISTINCT FROM a.notice_unit
	AND s.contract_end IS NOT DISTINCT FROM a.contract_end AND s.min_term_months IS NOT DISTINCT FROM a.min_term_months)`

// undoMerge gives the survivor back what the merge of abs changed on it: its status and each field
// it took over from abs, from the snapshot mergeRows kept (merge_undo). A field a person changed
// since (no longer abs's value) or a status set since stays as it is now. Rows merged into abs
// before it was absorbed carry a snapshot of abs, not of the survivor: those change nothing.
func undoMerge(ctx context.Context, tx pgx.Tx, abs, surv uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE subscriptions s SET
			status = CASE WHEN (s.status = ms.merged AND s.status <> u.status) THEN u.status ELSE s.status END,
			cancelled_on = CASE WHEN (s.status = ms.merged AND s.status <> u.status) THEN u.cancelled_on ELSE s.cancelled_on END,
			name = CASE WHEN ('name' = ANY(cp.c) AND s.name_manual AND s.name = a.name) THEN u.name ELSE s.name END,
			name_manual = CASE WHEN ('name' = ANY(cp.c) AND s.name_manual AND s.name = a.name) THEN u.name_manual ELSE s.name_manual END,
			category = CASE WHEN ('category' = ANY(cp.c) AND s.category_manual AND s.category = a.category) THEN u.category ELSE s.category END,
			category_manual = CASE WHEN ('category' = ANY(cp.c) AND s.category_manual AND s.category = a.category) THEN u.category_manual ELSE s.category_manual END,
			amount = CASE WHEN ('amount' = ANY(cp.c) AND s.amount_manual AND s.amount = a.amount) THEN u.amount ELSE s.amount END,
			amount_manual = CASE WHEN ('amount' = ANY(cp.c) AND s.amount_manual AND s.amount = a.amount) THEN u.amount_manual ELSE s.amount_manual END,
			cadence = CASE WHEN ('cadence' = ANY(cp.c) AND s.cadence_manual AND s.cadence = a.cadence) THEN u.cadence ELSE s.cadence END,
			cadence_manual = CASE WHEN ('cadence' = ANY(cp.c) AND s.cadence_manual AND s.cadence = a.cadence) THEN u.cadence_manual ELSE s.cadence_manual END,
			contract_start = CASE WHEN `+undoTerms+` THEN u.contract_start ELSE s.contract_start END,
			contract_end = CASE WHEN `+undoTerms+` THEN u.contract_end ELSE s.contract_end END,
			min_term_months = CASE WHEN `+undoTerms+` THEN u.min_term_months ELSE s.min_term_months END,
			notice_value = CASE WHEN `+undoTerms+` THEN u.notice_value ELSE s.notice_value END,
			notice_unit = CASE WHEN `+undoTerms+` THEN u.notice_unit ELSE s.notice_unit END,
			notice_month_end = CASE WHEN `+undoTerms+` THEN u.notice_month_end ELSE s.notice_month_end END,
			renewal_months = CASE WHEN `+undoTerms+` THEN u.renewal_months ELSE s.renewal_months END,
			consumer_rules = CASE WHEN `+undoTerms+` THEN u.consumer_rules ELSE s.consumer_rules END,
			terms_source = CASE WHEN `+undoTerms+` THEN u.terms_source ELSE s.terms_source END,
			terms_document_id = CASE WHEN `+undoTerms+` THEN u.terms_document_id ELSE s.terms_document_id END,
			cancel_by = CASE WHEN `+undoTerms+` THEN u.cancel_by ELSE s.cancel_by END,
			term_end = CASE WHEN `+undoTerms+` THEN u.term_end ELSE s.term_end END,
			cancel_anytime = CASE WHEN `+undoTerms+` THEN u.cancel_anytime ELSE s.cancel_anytime END,
			notes = CASE WHEN ('notes' = ANY(cp.c) AND s.notes = a.notes) THEN u.notes ELSE s.notes END,
			tax_kind = CASE WHEN ('tax' = ANY(cp.c) AND s.tax_kind IS NOT DISTINCT FROM a.tax_kind AND s.work_share IS NOT DISTINCT FROM a.work_share) THEN u.tax_kind ELSE s.tax_kind END,
			work_share = CASE WHEN ('tax' = ANY(cp.c) AND s.tax_kind IS NOT DISTINCT FROM a.tax_kind AND s.work_share IS NOT DISTINCT FROM a.work_share) THEN u.work_share ELSE s.work_share END
		FROM subscriptions a
		CROSS JOIN LATERAL jsonb_populate_record(NULL::subscriptions, a.merge_undo) u
		CROSS JOIN LATERAL (SELECT ARRAY(SELECT jsonb_array_elements_text(a.merge_undo->'copies')) AS c) cp
		CROSS JOIN LATERAL (SELECT a.merge_undo->>'merged_status' AS merged) ms
		WHERE a.id = $1 AND s.id = $2 AND a.merge_undo IS NOT NULL AND (a.merge_undo->>'id')::uuid = s.id`, abs, surv)
	return err
}
