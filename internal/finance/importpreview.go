package finance

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Import preview (§9.66): what a statement file would add before anything is stored. It reads the
// file as Import does and classifies every row the way ingest will — too old for the household's
// «load data since» date, already stored (same reference or the same booking hash), the same
// booking from another source of the account (bank API vs file: same day and amount, skipped by
// ingest), or new — and explains each match with the stored booking it matched. On top it flags
// what ingest cannot decide: a new row that may still be a duplicate (a stored booking of the
// account with the same amount within ±3 days, e.g. booking vs value date across sources), the
// other side of a new row on another own account (PayPal funding, a card settlement: the pairing
// links them, the purchase counts once), and other own accounts the file overlaps (an Enable
// Banking account of the same card the file would duplicate as a new account). Read-only: one
// transaction in the caller's scope, nothing written, no event, no job.

// PreviewStatus is what ingest will do with a row.
type PreviewStatus string

// Preview statuses.
const (
	PreviewNew         PreviewStatus = "new"
	PreviewDuplicate   PreviewStatus = "duplicate"    // stored already (reference or hash)
	PreviewOtherSource PreviewStatus = "other_source" // the same booking from another source
	PreviewTooOld      PreviewStatus = "too_old"      // before «load data since»
)

// Preview match reasons.
const (
	ReasonReference    = "same_reference"     // the bank's or card issuer's own id
	ReasonHash         = "same_booking"       // day, amount, purpose and IBAN
	ReasonInFile       = "repeated_reference" // the file lists the reference twice
	ReasonDayAmount    = "same_day_amount"    // another source: same day and amount
	ReasonNearAmount   = "near_day_amount"    // possible: same amount within ±3 days
	ReasonPairTransfer = "own_account_pair"   // the other side on another own account
)

// PreviewMatch is a stored booking a row matched.
type PreviewMatch struct {
	ID          uuid.UUID
	Date        time.Time
	Amount      decimal.Decimal
	Currency    string
	Name        string
	AccountName string
	Source      TxSource
	Reason      string
}

// PreviewRow is one booked row of the file (Index: its position among the file's bookings, the
// index Import's SkipRows takes).
type PreviewRow struct {
	Index        int
	Date         time.Time
	Amount       decimal.Decimal
	Currency     string
	Counterparty string
	Purpose      string
	Status       PreviewStatus
	Match        *PreviewMatch // duplicate / other_source: the stored booking
	Possible     *PreviewMatch // new, but perhaps a duplicate: check before importing
	Pair         *PreviewMatch // new, the other side of a movement between own accounts
	// Excluded: new, but the person left the row out when the file was imported before; it stays
	// out unless they tick it again.
	Excluded bool
}

// PreviewAccount is the account the file goes to.
type PreviewAccount struct {
	ID     *uuid.UUID // nil: the import creates it
	Name   string
	Kind   AccountKind
	Source AccountSource
	New    bool
}

// PreviewOverlap is another own account with many bookings of the file's day and amount: perhaps
// the same account from another source.
type PreviewOverlap struct {
	AccountID   uuid.UUID
	AccountName string
	Source      AccountSource
	Matches     int
}

// PreviewCounts sums the rows.
type PreviewCounts struct {
	New, Duplicate, OtherSource, TooOld, Possible, Pairs int
	Excluded                                             int // of New: left out at the earlier import
}

// ImportPreview is what importing a file would do.
type ImportPreview struct {
	Format   string
	Bank     string
	Filename string
	Account  PreviewAccount
	// Cards are the card numbers' last digits a card file names (several: supplementary cards).
	Cards    []string
	From, To *time.Time
	Counts   PreviewCounts
	Rows     []PreviewRow // the first maxPreviewRows
	Total    int
	// Again is the earlier import of the same file (Import answers it as is unless rows that were too
	// old then are in range now or the person ticks rows left out then: Excluded rows).
	Again    *Import
	Overlaps []PreviewOverlap
}

const (
	maxPreviewRows = 1000
	possibleDays   = 3
	pairDays       = 6
)

// PreviewImport reads a statement file and says what Import would do with it. Nothing is stored.
func (s *Service) PreviewImport(ctx context.Context, sc scope.Scope, in ImportInput) (ImportPreview, error) {
	if len(in.Data) == 0 {
		return ImportPreview{}, fmt.Errorf("%w: empty file", ErrInvalid)
	}
	if int64(len(in.Data)) > s.cfg.MaxUploadBytes {
		return ImportPreview{}, ErrTooLarge
	}
	imp, err := s.importers.Pick(in.Filename, in.Data)
	if err != nil {
		return ImportPreview{}, err
	}
	st, err := imp.Parse(in.Data)
	if err != nil {
		return ImportPreview{}, err
	}
	since, err := s.historyStart(ctx, sc)
	if err != nil {
		return ImportPreview{}, err
	}
	src := sourceOfFormat(imp.Format())
	out := ImportPreview{Format: imp.Format(), Bank: st.BankName, Filename: in.Filename, Total: len(st.Transactions)}
	for _, uid := range cardUIDs(st) {
		if d := cardDigits(uid); d != "" {
			out.Cards = append(out.Cards, d)
		}
	}
	for _, t := range st.Transactions {
		d := t.BookingDate
		if out.From == nil || d.Before(*out.From) {
			out.From = &d
		}
		if out.To == nil || d.After(*out.To) {
			out.To = &d
		}
	}
	sum := sha256.Sum256(in.Data)
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if prev, err := findImport(ctx, tx, sum[:]); err == nil {
			out.Again = &prev
			if in.AccountID == nil {
				id := prev.AccountID
				in.AccountID = &id
			}
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		acct, err := previewAccount(ctx, tx, sc, in, st)
		if err != nil {
			return err
		}
		out.Account = acct
		rows, err := classifyRows(ctx, tx, acct, src, st.Transactions, since)
		if err != nil {
			return err
		}
		if err := markPairs(ctx, tx, acct, rows); err != nil {
			return err
		}
		if out.Overlaps, err = overlaps(ctx, tx, acct, rows); err != nil {
			return err
		}
		if out.Again != nil {
			left := map[int]bool{}
			for _, i := range out.Again.SkippedRows {
				left[i] = true
			}
			for i := range rows {
				if rows[i].Status == PreviewNew && left[rows[i].Index] {
					rows[i].Excluded = true
					out.Counts.Excluded++
				}
			}
		}
		for _, r := range rows {
			switch r.Status {
			case PreviewNew:
				out.Counts.New++
			case PreviewDuplicate:
				out.Counts.Duplicate++
			case PreviewOtherSource:
				out.Counts.OtherSource++
			case PreviewTooOld:
				out.Counts.TooOld++
			}
			if r.Possible != nil {
				out.Counts.Possible++
			}
			if r.Pair != nil {
				out.Counts.Pairs++
			}
		}
		if len(rows) > maxPreviewRows {
			rows = rows[:maxPreviewRows]
		}
		out.Rows = rows
		return nil
	})
	return out, err
}

func sourceOfFormat(format string) TxSource {
	switch format {
	case string(TxCAMT053):
		return TxCAMT053
	case string(TxMT940):
		return TxMT940
	}
	return TxCSV
}

func cardUIDs(st Statement) []string {
	if len(st.AccountUIDs) > 0 {
		return st.AccountUIDs
	}
	if st.AccountUID != "" {
		return []string{st.AccountUID}
	}
	return nil
}

// ownCardAccount finds the caller's account of a card statement by any card key the file names.
func ownCardAccount(ctx context.Context, tx pgx.Tx, st Statement) (Account, error) {
	for _, uid := range cardUIDs(st) {
		a, err := ownAccountByKey(ctx, tx, uid, "")
		if !errors.Is(err, ErrNotFound) {
			return a, err
		}
	}
	return Account{}, ErrNotFound
}

// previewAccount resolves the target account as importAccount does, without creating one.
func previewAccount(ctx context.Context, tx pgx.Tx, sc scope.Scope, in ImportInput, st Statement) (PreviewAccount, error) {
	found := func(a Account) PreviewAccount {
		id := a.ID
		return PreviewAccount{ID: &id, Name: a.Name, Kind: a.Kind, Source: a.Source}
	}
	if in.AccountID != nil {
		a, err := getAccount(ctx, tx, *in.AccountID, false)
		if err != nil {
			return PreviewAccount{}, err
		}
		if a.OwnerID != sc.UserID {
			return PreviewAccount{}, ErrForbidden
		}
		if st.IBAN != "" && a.IBAN != "" && st.IBAN != a.IBAN {
			return PreviewAccount{}, fmt.Errorf("%w: the file belongs to another account (IBAN mismatch)", ErrInvalid)
		}
		return found(a), nil
	}
	if st.IBAN == "" && st.AccountUID != "" {
		a, err := ownCardAccount(ctx, tx, st)
		if err == nil {
			return found(a), nil
		}
		if !errors.Is(err, ErrNotFound) {
			return PreviewAccount{}, err
		}
		return PreviewAccount{Name: truncate(firstNonEmpty(st.AccountName, st.BankName, "Karte"), 120), Kind: st.Kind,
			Source: AccountFile, New: true}, nil
	}
	if st.IBAN == "" {
		return PreviewAccount{}, ErrNeedAccount
	}
	a, err := ownAccountByKey(ctx, tx, "", st.IBAN)
	if err == nil {
		return found(a), nil
	}
	if !errors.Is(err, ErrNotFound) {
		return PreviewAccount{}, err
	}
	if shared, err := sharedBySpouse(ctx, tx, st.IBAN); err != nil {
		return PreviewAccount{}, err
	} else if shared {
		return PreviewAccount{}, ErrSharedBySpouse
	}
	name := firstNonEmpty(st.BankName, "Konto")
	return PreviewAccount{Name: truncate(name+" …"+st.IBAN[len(st.IBAN)-4:], 120), Kind: st.Kind, Source: AccountFile,
		New: true}, nil
}

// storedBooking is a booking of an own account a preview compares rows with.
type storedBooking struct {
	PreviewMatch
	AccountID uuid.UUID
	Hash      string
	Ref       string
	Kind      AccountKind
	Text      string
}

// accountBookings returns the bookings of the caller's account(s) between from and to. With
// account set, only that account; else every own account but exclude.
func accountBookings(ctx context.Context, tx pgx.Tx, account, exclude *uuid.UUID, from, to time.Time) ([]storedBooking, error) {
	rows, err := tx.Query(ctx, `SELECT t.id, t.account_id, t.booking_date, t.amount::text, t.currency, t.display_name, a.name,
		t.source, t.dedupe_hash, COALESCE(t.source_tx_id, ''), a.kind, t.counterparty || ' ' || t.purpose
		FROM transactions t JOIN accounts a ON a.id = t.account_id
		WHERE a.owner_id = lh_user_id() AND t.booking_date BETWEEN $1 AND $2
		  AND ($3::uuid IS NULL OR t.account_id = $3) AND ($4::uuid IS NULL OR t.account_id <> $4)
		ORDER BY t.booking_date, t.id LIMIT 50000`, from, to, account, exclude)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (storedBooking, error) {
		var b storedBooking
		var amount, src, kind string
		if err := r.Scan(&b.ID, &b.AccountID, &b.Date, &amount, &b.Currency, &b.Name, &b.AccountName, &src, &b.Hash, &b.Ref,
			&kind, &b.Text); err != nil {
			return b, err
		}
		a, err := parseDecimal(amount)
		b.Amount, b.Source, b.Kind = a, TxSource(src), AccountKind(kind)
		return b, err
	})
}

// classifyRows decides every row as ingest will (see the file comment).
func classifyRows(ctx context.Context, tx pgx.Tx, acct PreviewAccount, src TxSource, raws []RawTransaction,
	since time.Time) ([]PreviewRow, error) {
	out := make([]PreviewRow, len(raws))
	var kept []RawTransaction
	var keptIdx []int
	var from, to time.Time
	for i, r := range raws {
		out[i] = PreviewRow{Index: i, Date: r.BookingDate, Amount: r.Amount, Currency: r.Currency,
			Counterparty: truncate(r.Counterparty, 200), Purpose: truncate(r.Purpose, 200), Status: PreviewNew}
		if r.BookingDate.Before(since) {
			out[i].Status = PreviewTooOld
			continue
		}
		kept = append(kept, r)
		keptIdx = append(keptIdx, i)
		if from.IsZero() || r.BookingDate.Before(from) {
			from = r.BookingDate
		}
		if r.BookingDate.After(to) {
			to = r.BookingDate
		}
	}
	seenRef := map[string]bool{}
	if acct.ID == nil {
		// A new account has nothing stored: only a reference the file repeats is a duplicate.
		for k, r := range kept {
			if ref := truncate(r.SourceTxID, 200); ref != "" {
				if seenRef[ref] {
					out[keptIdx[k]].Status = PreviewDuplicate
					out[keptIdx[k]].Match = &PreviewMatch{Reason: ReasonInFile}
				}
				seenRef[ref] = true
			}
		}
		return out, nil
	}
	if len(kept) == 0 {
		return out, nil
	}
	stored, err := accountBookings(ctx, tx, acct.ID, nil, from.AddDate(0, 0, -possibleDays), to.AddDate(0, 0, possibleDays))
	if err != nil {
		return nil, err
	}
	byHash, byRef := map[string]*storedBooking{}, map[string]*storedBooking{}
	other := map[string][]*storedBooking{} // other sources by day and amount, as ingest consumes them
	for i := range stored {
		b := &stored[i]
		byHash[b.Hash] = b
		if b.Ref != "" {
			byRef[b.Ref] = b
		}
		if b.Source != src {
			k := bookingKey(b.Date, b.Amount)
			other[k] = append(other[k], b)
		}
	}
	used := map[uuid.UUID]bool{}
	hashes := dedupeHashes(*acct.ID, kept)
	for k, r := range kept {
		row := &out[keptIdx[k]]
		key := bookingKey(r.BookingDate, r.Amount)
		if list := other[key]; len(list) > 0 {
			b := list[0]
			other[key] = list[1:]
			used[b.ID] = true
			row.Status, row.Match = PreviewOtherSource, matchOf(b, ReasonDayAmount)
			continue
		}
		ref := truncate(r.SourceTxID, 200)
		switch b := byRef[ref]; {
		case ref != "" && b != nil:
			used[b.ID] = true
			row.Status, row.Match = PreviewDuplicate, matchOf(b, ReasonReference)
			continue
		case ref != "" && seenRef[ref]:
			row.Status, row.Match = PreviewDuplicate, &PreviewMatch{Reason: ReasonInFile}
			continue
		}
		if b := byHash[hashes[k]]; b != nil {
			used[b.ID] = true
			row.Status, row.Match = PreviewDuplicate, matchOf(b, ReasonHash)
			continue
		}
		if ref != "" {
			seenRef[ref] = true
		}
	}
	// Possible duplicates: a stored booking of the account no row matched, same amount within ±3
	// days (closest first), each standing for one row.
	for i := range out {
		row := &out[i]
		if row.Status != PreviewNew {
			continue
		}
		var best *storedBooking
		bestGap := possibleDays + 1
		for j := range stored {
			b := &stored[j]
			if used[b.ID] || !b.Amount.Equal(row.Amount) {
				continue
			}
			gap := dayGap(b.Date, row.Date)
			if gap <= possibleDays && gap < bestGap {
				best, bestGap = b, gap
			}
		}
		if best != nil {
			used[best.ID] = true
			row.Possible = matchOf(best, ReasonNearAmount)
		}
	}
	return out, nil
}

func matchOf(b *storedBooking, reason string) *PreviewMatch {
	m := b.PreviewMatch
	m.Reason = reason
	return &m
}

func dayGap(a, b time.Time) int {
	d := int(a.Sub(b).Hours() / 24)
	if d < 0 {
		d = -d
	}
	return d
}

// pairKinds are account kinds whose bookings are one side of a movement between own accounts.
var pairKinds = map[AccountKind]bool{KindCard: true, KindWallet: true, KindBNPL: true}

// markPairs flags new rows whose other side (opposite amount within ±6 days) is on another own
// account when one of the two is a card, wallet or BNPL account: the pairing links them (§9.14).
func markPairs(ctx context.Context, tx pgx.Tx, acct PreviewAccount, rows []PreviewRow) error {
	from, to, ok := newRange(rows)
	if !ok {
		return nil
	}
	others, err := accountBookings(ctx, tx, nil, acct.ID, from.AddDate(0, 0, -pairDays), to.AddDate(0, 0, pairDays))
	if err != nil {
		return err
	}
	used := map[uuid.UUID]bool{}
	for i := range rows {
		row := &rows[i]
		if row.Status != PreviewNew || row.Amount.IsZero() {
			continue
		}
		var best *storedBooking
		bestGap := pairDays + 1
		for j := range others {
			b := &others[j]
			if used[b.ID] || !b.Amount.Equal(row.Amount.Neg()) || !(pairKinds[acct.Kind] || pairKinds[b.Kind]) {
				continue
			}
			if !pairKinds[acct.Kind] && !namesInstitution(row.Counterparty+" "+row.Purpose, b.Kind) {
				// A bank row must name the wallet or card it pays (PayPal, American Express, …).
				continue
			}
			if gap := dayGap(b.Date, row.Date); gap <= pairDays && gap < bestGap {
				best, bestGap = b, gap
			}
		}
		if best != nil {
			used[best.ID] = true
			row.Pair = matchOf(best, ReasonPairTransfer)
		}
	}
	return nil
}

// namesInstitution reports whether text names an institution of an account of kind k.
func namesInstitution(text string, k AccountKind) bool {
	in, ok := institutionOf(text)
	return ok && in.kind == k
}

func newRange(rows []PreviewRow) (from, to time.Time, ok bool) {
	for _, r := range rows {
		if r.Status != PreviewNew {
			continue
		}
		if !ok || r.Date.Before(from) {
			from = r.Date
		}
		if !ok || r.Date.After(to) {
			to = r.Date
		}
		ok = true
	}
	return from, to, ok
}

// overlaps lists other own accounts holding bookings of the same day and amount as at least three
// and 30 % of the file's new rows: the file may be one of those accounts from another source (a
// card connected through Enable Banking whose CSV would become a second account). Pairs (opposite
// sign) never count.
func overlaps(ctx context.Context, tx pgx.Tx, acct PreviewAccount, rows []PreviewRow) ([]PreviewOverlap, error) {
	from, to, ok := newRange(rows)
	if !ok {
		return nil, nil
	}
	others, err := accountBookings(ctx, tx, nil, acct.ID, from, to)
	if err != nil {
		return nil, err
	}
	pool := map[uuid.UUID]map[string]int{}
	names := map[uuid.UUID]PreviewOverlap{}
	for _, b := range others {
		if pool[b.AccountID] == nil {
			pool[b.AccountID] = map[string]int{}
		}
		pool[b.AccountID][bookingKey(b.Date, b.Amount)]++
		names[b.AccountID] = PreviewOverlap{AccountID: b.AccountID, AccountName: b.AccountName}
	}
	n := 0
	for _, r := range rows {
		if r.Status == PreviewNew {
			n++
		}
	}
	var out []PreviewOverlap
	for id, keys := range pool {
		m := 0
		for _, r := range rows {
			if r.Status != PreviewNew {
				continue
			}
			if k := bookingKey(r.Date, r.Amount); keys[k] > 0 {
				keys[k]--
				m++
			}
		}
		if m >= 3 && m*10 >= n*3 {
			o := names[id]
			o.Matches = m
			out = append(out, o)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Matches != out[j].Matches {
			return out[i].Matches > out[j].Matches
		}
		return out[i].AccountName < out[j].AccountName
	})
	if len(out) > 3 {
		out = out[:3]
	}
	if len(out) > 0 {
		if err := overlapSources(ctx, tx, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func overlapSources(ctx context.Context, tx pgx.Tx, out []PreviewOverlap) error {
	for i := range out {
		var src string
		if err := tx.QueryRow(ctx, `SELECT source FROM accounts WHERE id = $1`, out[i].AccountID).Scan(&src); err != nil {
			return err
		}
		out[i].Source = AccountSource(src)
	}
	return nil
}

// skipRows drops the rows a person excluded after the preview (indices into the file's bookings).
func skipRows(raws []RawTransaction, skip []int) ([]RawTransaction, error) {
	if len(skip) == 0 {
		return raws, nil
	}
	drop := map[int]bool{}
	for _, i := range skip {
		if i < 0 || i >= len(raws) {
			return nil, fmt.Errorf("%w: skip_rows index %d", ErrInvalid, i)
		}
		drop[i] = true
	}
	out := make([]RawTransaction, 0, len(raws))
	for i, r := range raws {
		if !drop[i] {
			out = append(out, r)
		}
	}
	return out, nil
}

// normSkips validates the rows to leave out (indices among n rows) and sorts them without repeats.
func normSkips(skip []int, n int) ([]int, error) {
	out := make([]int, 0, len(skip))
	for _, i := range skip {
		if i < 0 || i >= n {
			return nil, fmt.Errorf("%w: skip_rows index %d", ErrInvalid, i)
		}
		out = append(out, i)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// keptSkips is what stays out of a file imported before when the person sends skip after a new
// preview: skip, plus the rows left out then that the preview did not list (it lists the first
// maxPreviewRows, so the person could not tick those again).
func keptSkips(skip, prev []int) []int {
	out := slices.Clone(skip)
	for _, i := range prev {
		if i >= maxPreviewRows {
			out = append(out, i)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// subsetOf reports whether every element of a is in b.
func subsetOf(a, b []int) bool {
	in := make(map[int]bool, len(b))
	for _, x := range b {
		in[x] = true
	}
	for _, x := range a {
		if !in[x] {
			return false
		}
	}
	return true
}
