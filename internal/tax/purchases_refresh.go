package tax

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The purchase register refresh (spec §1, §6.1): load the owner's sources for a year's window,
// group them, and make tax_purchases / members / lines match, keeping every decision. Runs in the
// owner's scope; writes only the owner's rows.

// JobClient inserts jobs in a transaction (River, *jobs.Deferred).
type JobClient interface {
	jobs.ManyInserter
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// purchaseWindow is the window a year's refresh reads: the year with its neighbours, so a purchase
// whose order, delivery and payment straddle New Year is grouped whole.
func purchaseWindow(year int) (time.Time, time.Time) {
	return time.Date(year-1, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(year+1, 1, 31, 0, 0, 0, 0, time.UTC)
}

// The register's year range (tax_purchases.year CHECK).
const (
	minRegisterYear = 2020
	maxRegisterYear = 2100
)

// SourceCounts says how many records each source gave.
type SourceCounts struct {
	Mail         int
	Documents    int
	Transactions int
}

// loadPurchaseInput reads the owner's sources for year. A failing source fails the refresh: a
// partial input would detach members that are still there.
func (s *Service) loadPurchaseInput(ctx context.Context, sc scope.Scope, year int) (groupInput, SourceCounts, error) {
	from, to := purchaseWindow(year)
	in := groupInput{Owner: sc.UserID, Matches: map[uuid.UUID]ReceiptMatch{}}
	var counts SourceCounts
	src := s.sources
	var err error
	if src.MailPurchases != nil {
		if in.Mail, err = src.MailPurchases.MailPurchases(ctx, sc, MailPurchaseFilter{From: from, To: to}); err != nil {
			return in, counts, fmt.Errorf("tax: mail purchases: %w", err)
		}
	}
	if src.DocPurchases != nil {
		if in.Docs, err = src.DocPurchases.DocumentPurchases(ctx, sc, from, to, nil); err != nil {
			return in, counts, fmt.Errorf("tax: document purchases: %w", err)
		}
	}
	if src.Outflows != nil {
		if in.Outflows, err = src.Outflows.Outflows(ctx, sc, OutflowFilter{From: from, To: to, OwnOnly: true, WithInflows: true}); err != nil {
			return in, counts, fmt.Errorf("tax: outflows: %w", err)
		}
	}
	counts = SourceCounts{Mail: len(in.Mail), Documents: len(in.Docs), Transactions: len(in.Outflows)}
	extractionIDs := make([]uuid.UUID, 0, len(in.Mail))
	for _, m := range in.Mail {
		extractionIDs = append(extractionIDs, m.ID)
	}
	docIDs := make([]uuid.UUID, 0, len(in.Docs))
	for _, d := range in.Docs {
		docIDs = append(docIDs, d.ID)
	}
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if in.Links, err = paymentLinks(ctx, tx, extractionIDs, docIDs); err != nil {
			return err
		}
		in.Prefs, err = s.purchases.ListPurchasePrefs(ctx, tx)
		return err
	}); err != nil {
		return in, counts, err
	}
	if src.OrderRefunds != nil {
		refunds, err := src.OrderRefunds.OrderRefunds(ctx, sc, from)
		if err != nil {
			return in, counts, fmt.Errorf("tax: order refunds: %w", err)
		}
		in.Links = withOrderRefunds(in.Links, in.Mail, in.Outflows, refunds)
	}
	// Bookings the owner's links point at but the range scan did not return (another date, or the
	// spouse's shared account): fetched by id (§1.1).
	have := map[uuid.UUID]bool{}
	for _, o := range in.Outflows {
		have[o.ID] = true
	}
	var missing []uuid.UUID
	for _, l := range in.Links {
		if !have[l.TxID] {
			have[l.TxID] = true
			missing = append(missing, l.TxID)
		}
	}
	if len(missing) > 0 && src.Outflows != nil {
		more, err := src.Outflows.Outflows(ctx, sc, OutflowFilter{IDs: missing, WithInflows: true})
		if err != nil {
			return in, counts, fmt.Errorf("tax: linked outflows: %w", err)
		}
		in.Outflows = append(in.Outflows, more...)
	}
	if src.ReceiptMatches != nil && len(extractionIDs) > 0 {
		if in.Matches, err = src.ReceiptMatches.ReceiptMatches(ctx, sc, extractionIDs); err != nil {
			return in, counts, fmt.Errorf("tax: receipt matches: %w", err)
		}
	}
	if src.Subscriptions != nil {
		subs, err := src.Subscriptions.TaxSubscriptions(ctx, sc, year)
		if err != nil {
			return in, counts, fmt.Errorf("tax: subscriptions: %w", err)
		}
		for _, x := range subs {
			if x.Kind == "werbungskosten" && x.UserID == sc.UserID {
				in.Subs = append(in.Subs, x)
			}
		}
	}
	if in.FX, err = s.loadFX(ctx, sc, in, from, to); err != nil {
		return in, counts, err
	}
	return in, counts, nil
}

// RefreshStats says what a refresh changed.
type RefreshStats struct {
	Created, Updated, Unchanged, Merged, Deleted, Orphaned int
	Reclassified                                           int
	Unclassified                                           int
	// AutoAccepted: lines accepted by a merchant preference the owner opted into.
	AutoAccepted int
	// Resynced: confirmed items of accepted lines brought in step with the register.
	Resynced int
}

// Changed reports whether the refresh wrote anything.
func (r RefreshStats) Changed() bool {
	return r.Created+r.Updated+r.Merged+r.Deleted+r.Orphaned+r.Reclassified+r.AutoAccepted+r.Resynced > 0
}

// RefreshPurchases rebuilds the caller's purchase register for year. bulk sends the follow-up
// classification to the bulk LLM queue (backfill).
func (s *Service) RefreshPurchases(ctx context.Context, sc scope.Scope, year int, bulk bool) (RefreshStats, error) {
	if _, err := s.system(year); err != nil {
		return RefreshStats{}, err
	}
	s.refreshNebenkostenQuiet(ctx, sc) // §9.34: the owner's statements, per owner (queues its own evaluations)
	in, _, err := s.loadPurchaseInput(ctx, sc, year)
	if err != nil {
		return RefreshStats{}, err
	}
	drafts := groupPurchases(in)
	var st RefreshStats
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st = RefreshStats{}
		if err := s.purchases.LockOwnerPurchases(ctx, tx, sc.UserID); err != nil {
			return err
		}
		if err := s.writeRegister(ctx, tx, sc, year, drafts, &st); err != nil {
			return err
		}
		n, err := s.resyncAcceptedItems(ctx, tx, sc, year)
		if err != nil {
			return err
		}
		st.Resynced = n
		if n, err = s.autoAccept(ctx, tx, sc, year); err != nil {
			return err
		}
		st.AutoAccepted = n
		if n, err = s.purchases.CountUnclassified(ctx, tx, classVersion, nil); err != nil {
			return err
		}
		st.Unclassified = n
		if n > 0 {
			if err := s.queueClassify(ctx, tx, sc, bulk); err != nil {
				return err
			}
		}
		if st.Changed() {
			return s.queueEvaluate(ctx, tx, sc, year)
		}
		return nil
	})
	return st, err
}

// writeRegister makes the stored register match the drafts for year (spec §1.1 step 2).
func (s *Service) writeRegister(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int, drafts []purchaseDraft, st *RefreshStats) error {
	var keys []EvidenceKey
	for _, d := range drafts {
		keys = append(keys, d.Keys...)
	}
	hits, err := s.purchases.PurchasesBySubject(ctx, tx, keys)
	if err != nil {
		return err
	}
	ids := map[uuid.UUID]bool{}
	for _, id := range hits {
		ids[id] = true
	}
	own, err := s.purchases.ListPurchases(ctx, tx, PurchaseQuery{Year: year, OwnOnly: true, WithDetail: true})
	if err != nil {
		return err
	}
	existing := map[uuid.UUID]Purchase{}
	for _, p := range own {
		existing[p.ID] = p
	}
	var more []uuid.UUID
	for id := range ids {
		if _, ok := existing[id]; !ok {
			more = append(more, id)
		}
	}
	if len(more) > 0 {
		ps, err := s.purchases.ListPurchases(ctx, tx, PurchaseQuery{OwnOnly: true, IDs: more, WithDetail: true})
		if err != nil {
			return err
		}
		for _, p := range ps {
			existing[p.ID] = p
		}
	}
	// Each stored purchase goes to one draft: the one that holds most of its receipts and
	// documents (a booking that left a receipt's purchase starts its own), then most bookings.
	claim := map[uuid.UUID]int{}
	score := map[uuid.UUID]int{}
	for i, d := range drafts {
		per := map[uuid.UUID]int{}
		for _, k := range d.Keys {
			if id, ok := hits[k]; ok {
				if k.Kind == memberTransaction {
					per[id]++
				} else {
					per[id] += 1000
				}
			}
		}
		for id, sc := range per {
			if prev, ok := score[id]; !ok || sc > prev {
				claim[id], score[id] = i, sc
			}
		}
	}
	touched := map[uuid.UUID]bool{}
	gone := map[uuid.UUID]bool{}
	for i, d := range drafts {
		var hit []uuid.UUID
		for _, k := range d.Keys {
			if id, ok := hits[k]; ok && claim[id] == i && !slices.Contains(hit, id) && !gone[id] {
				hit = append(hit, id)
			}
		}
		if d.Purchase.Year != year && !ownsAny(hit, existing, year) {
			// Another year's refresh owns it: this window may miss its members (a mail before
			// 1 Jan of the previous year, an invoice after 31 Jan of the next), so the draft is
			// partial and must not overwrite the stored purchase.
			continue
		}
		if d.Purchase.Year < minRegisterYear || d.Purchase.Year > maxRegisterYear {
			continue // a linked booking far outside any tax year
		}
		id, err := s.writeDraft(ctx, tx, sc, d, hit, existing, st)
		if err != nil {
			return err
		}
		touched[id] = true
		for _, h := range hit {
			if h != id {
				gone[h] = true
			}
		}
	}
	// Purchases of the year no draft claims any more: a member left (an unmatched link, a deleted
	// receipt). Accepted lines keep their purchase as orphaned (R019), the rest is deleted.
	for _, p := range own {
		if touched[p.ID] || gone[p.ID] {
			continue
		}
		if hasDecided(p, DecisionAccepted) {
			if p.Status == PurchaseOrphaned && len(p.Members) == 0 {
				continue
			}
			p.Status, p.Fingerprint = PurchaseOrphaned, "orphaned"
			if err := s.purchases.UpdatePurchase(ctx, tx, p); err != nil {
				return err
			}
			if err := s.purchases.ReplacePurchaseMembers(ctx, tx, sc, p.ID, nil); err != nil {
				return err
			}
			st.Orphaned++
			continue
		}
		if err := s.purchases.DeletePurchase(ctx, tx, p.ID); err != nil {
			return err
		}
		st.Deleted++
	}
	return nil
}

func hasDecided(p Purchase, d LineDecision) bool {
	for _, l := range p.Lines {
		if l.Decision == d {
			return true
		}
	}
	return false
}

// mergeRank orders merge candidates: a purchase with an accepted line wins, then one with any
// decision, then the oldest.
func mergeRank(p Purchase) int {
	switch {
	case hasDecided(p, DecisionAccepted):
		return 0
	case hasDecided(p, DecisionRejected), hasDecided(p, DecisionPrivate), hasDecided(p, DecisionReimbursed):
		return 1
	}
	return 2
}

// writeDraft inserts or updates one purchase; with several hits it merges them into the winner.
func (s *Service) writeDraft(ctx context.Context, tx pgx.Tx, sc scope.Scope, d purchaseDraft, hit []uuid.UUID,
	existing map[uuid.UUID]Purchase, st *RefreshStats) (uuid.UUID, error) {
	p := d.Purchase
	if len(hit) == 0 {
		id, err := s.purchases.InsertPurchase(ctx, tx, sc, p)
		if err != nil {
			return uuid.Nil, err
		}
		if err := s.writeMembersAndLines(ctx, tx, sc, id, d); err != nil {
			return uuid.Nil, err
		}
		st.Created++
		return id, s.applyRules(ctx, tx, id, d, st)
	}
	cands := make([]Purchase, 0, len(hit))
	for _, h := range hit {
		if e, ok := existing[h]; ok {
			cands = append(cands, e)
		}
	}
	if len(cands) == 0 {
		return uuid.Nil, fmt.Errorf("tax: purchase %s vanished during refresh", hit[0])
	}
	slices.SortFunc(cands, func(a, b Purchase) int {
		if r := mergeRank(a) - mergeRank(b); r != 0 {
			return r
		}
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID.String(), b.ID.String())
	})
	winner := cands[0]
	// Lines are matched to the stored ones by text, then amount, so a decision stays with its
	// item when the source lists the items in another order (spec §1.1, I3).
	d.Lines = alignLines(winner.Lines, d.Lines)
	if len(cands) == 1 && winner.Fingerprint == p.Fingerprint {
		st.Unchanged++
		return winner.ID, s.applyRules(ctx, tx, winner.ID, d, st)
	}
	p.ID = winner.ID
	if err := s.purchases.UpdatePurchase(ctx, tx, p); err != nil {
		return uuid.Nil, err
	}
	if err := s.writeMembersAndLines(ctx, tx, sc, p.ID, d); err != nil {
		return uuid.Nil, err
	}
	for _, loser := range cands[1:] {
		if err := s.mergeDecisions(ctx, tx, loser, p.ID); err != nil {
			return uuid.Nil, err
		}
		if err := s.purchases.DeletePurchase(ctx, tx, loser.ID); err != nil {
			return uuid.Nil, err
		}
		st.Merged++
	}
	st.Updated++
	return p.ID, s.applyRules(ctx, tx, p.ID, d, st)
}

func (s *Service) writeMembersAndLines(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, d purchaseDraft) error {
	if err := s.purchases.ReplacePurchaseMembers(ctx, tx, sc, id, d.Members); err != nil {
		return err
	}
	keep := make([]int, 0, len(d.Lines))
	for _, l := range d.Lines {
		line := l.Line
		line.PurchaseID = id
		if _, err := s.purchases.UpsertPurchaseLine(ctx, tx, sc, line); err != nil {
			return err
		}
		keep = append(keep, line.LineNo)
	}
	return s.purchases.DeletePurchaseLinesFrom(ctx, tx, id, keep)
}

// ownsAny reports whether one of the hit purchases is stored in year (it moves to another year
// with this draft); otherwise the hits belong to the other year's refresh.
func ownsAny(hit []uuid.UUID, existing map[uuid.UUID]Purchase, year int) bool {
	for _, h := range hit {
		if e, ok := existing[h]; ok && e.Year == year {
			return true
		}
	}
	return false
}

// alignLines renumbers the draft lines onto the stored lines of the same purchase: same text hash
// first, then same amount, then a stored undecided line of the same number; the rest get new
// numbers above every stored one. A stored decided line is never reused for another item. The
// difference line keeps its number 999 (the rules know it by that number) and is never paired with
// an item line, and new numbers stay within 1..998 (the column's CHECK allows 0..999): a purchase
// stored as one whole line whose source later lists items and a difference got 1000 here, and the
// refresh failed on tax_purchase_lines_line_no_check.
func alignLines(stored []PurchaseLine, draft []lineDraft) []lineDraft {
	out := make([]lineDraft, len(draft))
	copy(out, draft)
	if len(stored) == 0 {
		return out
	}
	taken := map[int]bool{differenceLineNo: true}
	done := make([]bool, len(out))
	maxNo := 0
	for _, l := range stored {
		if l.LineNo != differenceLineNo {
			maxNo = max(maxNo, l.LineNo)
		}
	}
	for i, d := range out {
		if d.Line.LineNo == differenceLineNo {
			done[i] = true
			continue
		}
		maxNo = max(maxNo, d.Line.LineNo)
	}
	match := func(ok func(d PurchaseLine, s PurchaseLine) bool) {
		for i := range out {
			if done[i] {
				continue
			}
			for _, sl := range stored {
				if !taken[sl.LineNo] && ok(out[i].Line, sl) {
					out[i].Line.LineNo, taken[sl.LineNo], done[i] = sl.LineNo, true, true
					break
				}
			}
		}
	}
	match(func(d, s PurchaseLine) bool { return d.TextHash != "" && d.TextHash == s.TextHash })
	match(func(d, s PurchaseLine) bool {
		return d.AmountOrig != nil && s.AmountOrig != nil && d.AmountOrig.Equal(*s.AmountOrig) && d.LineNo == s.LineNo
	})
	match(func(d, s PurchaseLine) bool {
		return d.AmountOrig != nil && s.AmountOrig != nil && d.AmountOrig.Equal(*s.AmountOrig)
	})
	match(func(d, s PurchaseLine) bool { return d.LineNo == s.LineNo && s.Decision == DecisionPending })
	// New numbers never reuse a stored one: an unmatched stored line is deleted, not overwritten.
	for _, l := range stored {
		taken[l.LineNo] = true
	}
	next := maxNo
	for i := range out {
		if done[i] {
			continue
		}
		if out[i].Line.LineNo == 0 && !taken[0] { // the whole-purchase line keeps 0 when it is free
			taken[0] = true
			continue
		}
		n, ok := freeLineNo(taken, next)
		if !ok {
			// More lines than numbers: keep the draft's own numbering (always within range) and
			// give up carrying decisions over for this purchase.
			fresh := make([]lineDraft, len(draft))
			copy(fresh, draft)
			return fresh
		}
		out[i].Line.LineNo, taken[n], next = n, true, n
	}
	slices.SortFunc(out, func(a, b lineDraft) int { return a.Line.LineNo - b.Line.LineNo })
	return out
}

// freeLineNo returns the first item number above after that is not taken, wrapping to the lowest
// free one in 1..maxItemLines.
func freeLineNo(taken map[int]bool, after int) (int, bool) {
	for n := max(after+1, 1); n <= maxItemLines; n++ {
		if !taken[n] {
			return n, true
		}
	}
	for n := 1; n <= min(after, maxItemLines); n++ {
		if !taken[n] {
			return n, true
		}
	}
	return 0, false
}

// mergeDecisions carries the decided lines of a purchase being merged away onto the winner's line
// with the same number (when that one is undecided), with its items and asset.
func (s *Service) mergeDecisions(ctx context.Context, tx pgx.Tx, loser Purchase, winner uuid.UUID) error {
	target, err := s.purchases.ListPurchaseLines(ctx, tx, []uuid.UUID{winner})
	if err != nil {
		return err
	}
	byNo := map[int]PurchaseLine{}
	byHash := map[string]PurchaseLine{}
	for _, l := range target {
		byNo[l.LineNo] = l
		if l.TextHash != "" {
			byHash[l.TextHash] = l
		}
	}
	used := map[uuid.UUID]bool{}
	for _, l := range loser.Lines {
		if l.Decision == DecisionPending {
			continue
		}
		w, ok := byHash[l.TextHash]
		if !ok || l.TextHash == "" {
			w, ok = byNo[l.LineNo]
			ok = ok && (w.TextHash == l.TextHash || w.TextHash == "" || l.TextHash == "")
		}
		if !ok || w.Decision != DecisionPending || used[w.ID] {
			continue
		}
		used[w.ID] = true
		at := time.Now()
		if l.DecidedAt != nil {
			at = *l.DecidedAt
		}
		by := l.OwnerID
		if l.DecidedBy != nil {
			by = *l.DecidedBy
		}
		if err := s.purchases.SetLineVerdict(ctx, tx, w.ID, by, at, LineVerdict{Decision: l.Decision, PersonUserID: l.PersonUserID,
			WorkShare: l.WorkShare, Depreciation: l.Depreciation, UsefulLifeMonths: l.UsefulLifeMonth, LabourEUR: l.LabourEUR}); err != nil {
			return err
		}
		if l.Class.Category != LineUnclassified {
			if _, err := s.purchases.SetLineClass(ctx, tx, w.ID, l.Class); err != nil {
				return err
			}
		}
		if err := moveItemLine(ctx, tx, l.ID, w.ID); err != nil {
			return err
		}
		if err := s.purchases.MoveAssetLine(ctx, tx, l.ID, w.ID); err != nil {
			return err
		}
	}
	return nil
}

// applyRules runs the deterministic layer over the purchase's undecided lines. A final verdict
// replaces any machine classification (a new merchant preference beats an older LLM answer); a
// line that only had a stale rule verdict goes back to the LLM queue. A user's class is kept.
func (s *Service) applyRules(ctx context.Context, tx pgx.Tx, id uuid.UUID, d purchaseDraft, st *RefreshStats) error {
	lines, err := s.purchases.ListPurchaseLines(ctx, tx, []uuid.UUID{id})
	if err != nil {
		return err
	}
	inputs := map[int]ruleInput{}
	for _, l := range d.Lines {
		inputs[l.Line.LineNo] = l.Rule
	}
	// The item lines' classes after this pass decide the difference line's (differenceClass).
	var items []LineClass
	var diff *PurchaseLine
	wants := make([]*LineClass, len(lines))
	for i, l := range lines {
		in, ok := inputs[l.LineNo]
		cur := l.Class
		if ok && l.Decision == DecisionPending && l.Class.Classifier != classifierUser {
			r := classifyDeterministic(in)
			switch {
			case r.Final:
				wants[i] = &r.Class
			case l.Class.Classifier == classifierPref || (strings.HasPrefix(l.Class.Classifier, "rule:") && l.Class.Classifier != ruleLLMFailed):
				wants[i] = &LineClass{Category: LineUnclassified, Version: classVersion}
			}
			if wants[i] != nil {
				cur = *wants[i]
			}
		}
		if l.LineNo == differenceLineNo {
			if ok && l.Decision == DecisionPending && l.Class.Classifier != classifierUser {
				diff = &lines[i]
			}
			continue
		}
		items = append(items, cur)
	}
	for i, l := range lines {
		if diff != nil && l.ID == diff.ID {
			if c, ok := differenceClass(items, cmp.Or(l.AmountOrig, l.AmountEUR)); ok {
				wants[i] = &c
			}
		}
		if wants[i] == nil {
			continue
		}
		want := *wants[i]
		if sameClass(l.Class, want) {
			continue
		}
		if _, err := s.purchases.SetLineClass(ctx, tx, l.ID, want); err != nil {
			return err
		}
		st.Reclassified++
	}
	return nil
}

func sameClass(a, b LineClass) bool {
	if a.Category != b.Category || a.Subcategory != b.Subcategory || a.Classifier != b.Classifier || a.Version != b.Version ||
		a.Reason != b.Reason {
		return false
	}
	if (a.Confidence == nil) != (b.Confidence == nil) {
		return false
	}
	return a.Confidence == nil || a.Confidence.Equal(*b.Confidence)
}

// queueClassify queues the caller's classification run (when the LLM layer is on).
func (s *Service) queueClassify(ctx context.Context, tx pgx.Tx, sc scope.Scope, bulk bool) error {
	if s.jobs == nil || !s.classify.Enabled || s.extractor == nil {
		return nil
	}
	args := PurchasesClassifyArgs{ScopedArgs: jobs.Scoped(sc), Bulk: bulk}
	_, err := s.jobs.InsertTx(ctx, tx, args, args.opts())
	return err
}

// QueueEvaluate implements taxport.Core (queueEvaluate, for the tax modules).
func (s *Service) QueueEvaluate(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int) error {
	return s.queueEvaluate(ctx, tx, sc, year)
}

// ArbeitszimmerYear implements taxport.Core.
func (s *Service) ArbeitszimmerYear(year int) bool {
	_, ok := AZParamsFor(year)
	return ok
}

// queueEvaluate marks the year's inputs changed and queues the caller's evaluation at once
// (queueEvaluation; refreshes and the registers' own edits).
func (s *Service) queueEvaluate(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int) error {
	return s.queueEvaluateFor(ctx, tx, sc, year, false)
}

func (s *Service) queueEvaluateFor(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int, members bool) error {
	if _, ok := ParamsFor(year); !ok {
		return nil
	}
	y, _, err := ensureYear(ctx, tx, sc, year)
	if err != nil {
		return err
	}
	return queueEvaluation(ctx, s.jobs, tx, sc, y, 0, s.clock.Now(), members)
}

// queueEvaluateYears queues each distinct year's evaluation for every member who sees it (a
// person's decision on purchase lines).
func (s *Service) queueEvaluateYears(ctx context.Context, tx pgx.Tx, sc scope.Scope, years ...int) error {
	done := map[int]bool{}
	for _, y := range years {
		if done[y] {
			continue
		}
		done[y] = true
		if err := s.queueEvaluateFor(ctx, tx, sc, y, true); err != nil {
			return err
		}
	}
	return nil
}

// resyncAcceptedItems keeps the caller's confirmed items of accepted lines in step with the
// register after a refresh: a decision on a line is a decision on what the line now says (a
// refund, a booking that arrived, a new delivery date). A fully refunded line's item is
// withdrawn (rejected; R019 says so); a line without a reliable amount keeps its item as is. Only
// the caller's own items are rewritten (the spouse's item follows the spouse's decision).
func (s *Service) resyncAcceptedItems(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int) (int, error) {
	ps, err := s.purchases.ListPurchases(ctx, tx, PurchaseQuery{Year: year, OwnOnly: true, WithDetail: true})
	if err != nil {
		return 0, err
	}
	// The lines do not change below (only their items do): their tax view and items are read
	// once for all of them, so the resync stays linear in the register (registerCalc).
	var ids []uuid.UUID
	for _, p := range ps {
		for _, l := range p.Lines {
			if p.Status != PurchaseOrphaned && l.Decision == DecisionAccepted {
				ids = append(ids, l.ID)
			}
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	byLine, err := itemsByLines(ctx, tx, ids)
	if err != nil {
		return 0, err
	}
	rc, err := s.newRegisterCalc(ctx, tx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, p := range ps {
		if p.Status == PurchaseOrphaned {
			continue
		}
		for _, l := range p.Lines {
			if l.Decision != DecisionAccepted {
				continue
			}
			items := byLine[l.ID]
			var cur *Item
			for i := range items {
				it := items[i]
				if it.Origin != "rule:R018" && it.AssetID == nil && it.Status == ItemConfirmed && it.OwnerID == sc.UserID {
					cur = &items[i]
					break
				}
			}
			if cur == nil {
				continue
			}
			lc, err := rc.calc(ctx, p, l)
			if err != nil {
				return n, err
			}
			if lc.Category == "" || !lc.KnownAmount || lc.Has(LineFlagUnpaid) {
				continue
			}
			if !lc.Base.IsPositive() {
				cur.Status = ItemRejected
				if err := rewriteItem(ctx, tx, *cur); err != nil {
					return n, err
				}
				if err := s.publish(ctx, tx, sc, KindItemChanged, SubjectItem, cur.ID, cur.Visibility, "system", nil); err != nil {
					return n, err
				}
				n++
				continue
			}
			if itemInStep(*cur, lineItem(p, l, lc)) {
				continue
			}
			if _, err := s.syncLineItem(ctx, tx, sc, p, l, syncOpts{calc: &lc}); err != nil {
				if errors.Is(err, ErrAlreadyInReturn) || errors.Is(err, ErrInvalid) {
					continue // the late-duplicate check (R019) and the line's flags tell
				}
				return n, err
			}
			n++
		}
	}
	return n, nil
}

// itemInStep reports whether a stored item already says what the line's item would say.
func itemInStep(cur, want Item) bool {
	sameDay := (cur.PaidOn == nil) == (want.PaidOn == nil) && (cur.PaidOn == nil || cur.PaidOn.Equal(*want.PaidOn))
	sameLabour := (cur.LabourAmount == nil) == (want.LabourAmount == nil) &&
		(cur.LabourAmount == nil || cur.LabourAmount.Equal(*want.LabourAmount))
	return cur.Category == want.Category && cur.Amount.Equal(want.Amount) && cur.DedupeKey == want.DedupeKey &&
		cur.Description == want.Description && cur.Kz == want.Kz && sameDay && sameLabour
}
