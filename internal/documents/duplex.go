package documents

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Duplex-scan pairing «лицевые + оборотные» (§9.69). A sheet feeder without duplex scans a
// stack's fronts into one PDF; the owner flips the stack and scans again, and the backs arrive as
// a second PDF a minute later, usually last back first, with blank backs where a sheet was
// one-sided. The detector (DuplexWorker) finds such pairs by the owner's scan profile and the
// per-page facts and proposes them; the owner merges a pair into one interleaved document
// (MergeDuplex) and can split it back (UndoDuplex).

// Pair states.
const (
	PairProposed  = "proposed"
	PairMerged    = "merged"
	PairDismissed = "dismissed"
	PairUndone    = "undone"
	PairStale     = "stale"
)

// Pair origins.
const (
	OriginAuto   = "auto"
	OriginManual = "manual"
	OriginAgent  = "agent"
)

// Errors of the duplex work.
var (
	// ErrHasParts: the merged document was split since; undo the split first.
	ErrHasParts = errors.New("documents: the merged document was split")
	// ErrPairExists: one of the documents is in an open or merged pair already.
	ErrPairExists = errors.New("documents: already paired")
	// ErrPairState: the pair is not in a state the request applies to.
	ErrPairState = errors.New("documents: the pair was decided already")
	// ErrDuplexSource: the document is a scan merged into a two-sided document; undo the merge
	// before deleting it.
	ErrDuplexSource = errors.New("documents: the scan is part of a merged two-sided document")
)

// Limits of a pair.
const (
	minDuplexPages = 2
	maxDuplexPages = 60
)

// ScanProfile says which documents are scanner output and how the scanner pairs (§9.69). One per
// member; Defaults apply without a stored row. Nothing here is specific to one scanner model.
type ScanProfile struct {
	Enabled bool
	Sources []Source
	// FilenamePattern matches a scan's file name; its first group is the scan time in TSLayout
	// (Go reference layout). Only a document whose name matches is scanner output for the
	// detector (an unrelated PDF of the same source imported in the same poll is not); a matching
	// name whose time does not parse falls back to the import time, as does «найти пару».
	FilenamePattern string
	TSLayout        string
	// WindowS bounds the gap between fronts and backs by filename time, CreatedWindowS by import
	// time (the fallback).
	WindowS        int
	CreatedWindowS int
	OrderPrior     string
	AutoMerge      bool
	// Accepted and Flipped count merged pairs taken as proposed or with the other order.
	Accepted, Flipped int
	// Stored: a row exists (false = defaults).
	Stored bool

	re *regexp.Regexp
}

// DefaultScanProfile is the profile without a stored row.
func DefaultScanProfile() ScanProfile {
	p := ScanProfile{Enabled: true, Sources: []Source{SourceDrive}, FilenamePattern: `^(\d{14})_\d{3}\.pdf$`,
		TSLayout: "20060102150405", WindowS: 600, CreatedWindowS: 900, OrderPrior: OrderReversed}
	p.re = regexp.MustCompile(p.FilenamePattern)
	return p
}

// maxScanSources bounds a profile's sources (document_scan_profiles_sources_check).
const maxScanSources = 20

// validate checks a profile a person saves (the pattern must compile and have a time group); the
// sources' names are the vocabulary's (Service.SaveScanProfile).
func (p *ScanProfile) validate() error {
	if len(p.Sources) == 0 || len(p.Sources) > maxScanSources {
		return fmt.Errorf("%w: sources", ErrInvalid)
	}
	if l := len(p.FilenamePattern); l == 0 || l > 200 {
		return fmt.Errorf("%w: filename pattern", ErrInvalid)
	}
	re, err := regexp.Compile(p.FilenamePattern)
	if err != nil || re.NumSubexp() < 1 {
		return fmt.Errorf("%w: filename pattern must be a regular expression with a time group", ErrInvalid)
	}
	if l := len(p.TSLayout); l == 0 || l > 40 {
		return fmt.Errorf("%w: time layout", ErrInvalid)
	}
	if p.WindowS < 10 || p.WindowS > 86400 || p.CreatedWindowS < 10 || p.CreatedWindowS > 86400 {
		return fmt.Errorf("%w: window", ErrInvalid)
	}
	if p.OrderPrior != OrderReversed && p.OrderPrior != OrderSame {
		return fmt.Errorf("%w: order", ErrInvalid)
	}
	p.re = re
	return nil
}

// AutoMergeReady: enough pairs were merged as proposed to let auto-merge be switched on.
func (p ScanProfile) AutoMergeReady() bool { return p.Accepted >= 5 && p.Flipped == 0 }

// prior is the order the profile expects: the stored one, unless the owner flipped it more often
// than not on at least three pairs (learned from the counters).
func (p ScanProfile) prior() (order string, strong bool) {
	order = p.OrderPrior
	if p.Flipped >= 3 && p.Flipped > p.Accepted {
		if order == OrderReversed {
			order = OrderSame
		} else {
			order = OrderReversed
		}
		return order, false
	}
	return order, p.Accepted >= 3 && p.Flipped == 0
}

// isScan: the document is scanner output by the profile (a PDF of its sources whose name matches
// its pattern).
func (p ScanProfile) isScan(d Document) bool {
	return p.Enabled && d.MIMEType == "application/pdf" && slices.Contains(p.Sources, d.Source) && p.scanName(d.Filename)
}

// scanName: the file name matches the profile's pattern.
func (p ScanProfile) scanName(name string) bool { return p.re != nil && p.re.MatchString(name) }

// scanTime is when a document was scanned: the filename time when the pattern matches, else the
// import time. byName says which.
func (p ScanProfile) scanTime(d Document) (t time.Time, byName bool) {
	if p.re != nil {
		if m := p.re.FindStringSubmatch(d.Filename); len(m) > 1 {
			if t, err := time.Parse(p.TSLayout, m[1]); err == nil {
				return t, true
			}
		}
	}
	return d.CreatedAt, false
}

// loadProfile reads the caller's profile (defaults without a row).
func loadProfile(ctx context.Context, tx pgx.Tx) (ScanProfile, error) {
	p := DefaultScanProfile()
	var sources []string
	err := tx.QueryRow(ctx, `SELECT enabled, sources, filename_pattern, ts_layout, window_s, created_window_s, order_prior,
			auto_merge, accepted, flipped FROM document_scan_profiles WHERE owner_id = lh_user_id()`).
		Scan(&p.Enabled, &sources, &p.FilenamePattern, &p.TSLayout, &p.WindowS, &p.CreatedWindowS, &p.OrderPrior,
			&p.AutoMerge, &p.Accepted, &p.Flipped)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	p.Stored = true
	p.Sources = p.Sources[:0]
	for _, s := range sources {
		p.Sources = append(p.Sources, Source(s))
	}
	if re, err := regexp.Compile(p.FilenamePattern); err == nil {
		p.re = re
	} else {
		p.re = nil
	}
	return p, nil
}

// ScanProfileOf returns the caller's scan profile.
func (s *Service) ScanProfileOf(ctx context.Context, sc scope.Scope) (ScanProfile, error) {
	var p ScanProfile
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		p, err = loadProfile(ctx, tx)
		return err
	})
	return p, err
}

// SaveScanProfile stores the caller's profile (the counters stay the server's). Auto-merge can be
// switched on only once the profile is AutoMergeReady.
func (s *Service) SaveScanProfile(ctx context.Context, sc scope.Scope, in ScanProfile) (ScanProfile, error) {
	if err := in.validate(); err != nil {
		return ScanProfile{}, err
	}
	for _, src := range in.Sources {
		if err := s.checkSource(src); err != nil {
			return ScanProfile{}, err
		}
	}
	var out ScanProfile
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := loadProfile(ctx, tx)
		if err != nil {
			return err
		}
		if in.AutoMerge && !cur.AutoMerge && !cur.AutoMergeReady() {
			return fmt.Errorf("%w: auto-merge needs five pairs merged as proposed first", ErrInvalid)
		}
		srcs := make([]string, len(in.Sources))
		for i, x := range in.Sources {
			srcs[i] = string(x)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO document_scan_profiles (owner_id, household_id, enabled, sources, filename_pattern,
				ts_layout, window_s, created_window_s, order_prior, auto_merge)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (owner_id) DO UPDATE SET enabled = $3, sources = $4, filename_pattern = $5, ts_layout = $6,
				window_s = $7, created_window_s = $8, order_prior = $9, auto_merge = $10`,
			sc.UserID, sc.HouseholdID, in.Enabled, srcs, in.FilenamePattern, in.TSLayout, in.WindowS, in.CreatedWindowS,
			in.OrderPrior, in.AutoMerge); err != nil {
			return err
		}
		out, err = loadProfile(ctx, tx)
		return err
	})
	return out, err
}

// bumpProfile counts a merged pair: accepted when merged in the proposed order, else flipped.
func bumpProfile(ctx context.Context, tx pgx.Tx, sc scope.Scope, flipped bool) error {
	col := "accepted"
	if flipped {
		col = "flipped"
	}
	_, err := tx.Exec(ctx, `INSERT INTO document_scan_profiles (owner_id, household_id, `+col+`) VALUES ($1, $2, 1)
		ON CONFLICT (owner_id) DO UPDATE SET `+col+` = document_scan_profiles.`+col+` + 1`, sc.UserID, sc.HouseholdID)
	return err
}

// DuplexPair is a proposed or decided pair.
type DuplexPair struct {
	ID            uuid.UUID
	OwnerID       uuid.UUID
	FrontsID      uuid.UUID
	BacksID       uuid.UUID
	FrontsSHA     string
	BacksSHA      string
	State         string
	Origin        string
	Order         string
	DropBacks     []int
	RotateBacks   []int
	Pages         int
	PairScore     int
	OrderScore    int
	Confidence    string
	Signals       []Signal
	MergedID      *uuid.UUID
	ProposalID    *uuid.UUID
	CreatedAt     time.Time
	DecidedAt     *time.Time
	prev          json.RawMessage
	Fronts, Backs *PairDoc
}

// PairDoc is what a pair shows of one of its documents.
type PairDoc struct {
	ID        uuid.UUID
	Title     string
	Filename  string
	PageCount int
	SHA256    string
	Status    Status
}

// mergedBy is the agent proposal whose merge job made the pair's current merge (uuid.Nil when the
// owner merged it, or it is not merged).
func (p DuplexPair) mergedBy() uuid.UUID {
	var prev struct {
		Proposal *uuid.UUID `json:"proposal"`
	}
	if p.State != PairMerged || len(p.prev) == 0 || json.Unmarshal(p.prev, &prev) != nil || prev.Proposal == nil {
		return uuid.Nil
	}
	return *prev.Proposal
}

// Sequence is the merged page order the pair stands for.
func (p DuplexPair) Sequence() []seqRef {
	return duplexSequence(p.Pages, p.Order, p.DropBacks, p.RotateBacks)
}

const pairColumns = `id, owner_id, fronts_id, backs_id, fronts_sha, backs_sha, state, origin, back_order, drop_backs,
	rotate_backs, pages, pair_score, order_score, confidence, signals, merged_id, proposal_id, created_at, decided_at, prev`

func scanPair(row pgx.Row) (DuplexPair, error) {
	var p DuplexPair
	var sig []byte
	err := row.Scan(&p.ID, &p.OwnerID, &p.FrontsID, &p.BacksID, &p.FrontsSHA, &p.BacksSHA, &p.State, &p.Origin, &p.Order,
		&p.DropBacks, &p.RotateBacks, &p.Pages, &p.PairScore, &p.OrderScore, &p.Confidence, &sig, &p.MergedID,
		&p.ProposalID, &p.CreatedAt, &p.DecidedAt, &p.prev)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	_ = json.Unmarshal(sig, &p.Signals)
	if p.DropBacks == nil {
		p.DropBacks = []int{}
	}
	if p.RotateBacks == nil {
		p.RotateBacks = []int{}
	}
	return p, nil
}

func getPair(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (DuplexPair, error) {
	q := `SELECT ` + pairColumns + ` FROM document_duplex_pairs WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanPair(tx.QueryRow(ctx, q, id))
}

// fillPairDocs reads the pair's two documents (as far as the caller sees them).
func fillPairDocs(ctx context.Context, tx pgx.Tx, p *DuplexPair) error {
	for _, side := range []struct {
		id  uuid.UUID
		dst **PairDoc
	}{{p.FrontsID, &p.Fronts}, {p.BacksID, &p.Backs}} {
		d, err := getDocument(ctx, tx, side.id, false, false)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		pd := &PairDoc{ID: d.ID, Title: d.Title, Filename: d.Filename, SHA256: hex.EncodeToString(d.SHA256), Status: d.Status}
		if d.PageCount != nil {
			pd.PageCount = *d.PageCount
		} else {
			pd.PageCount = p.Pages
		}
		*side.dst = pd
	}
	return nil
}

// staleOpenPairs marks the caller's proposed pairs stale whose scans changed since the proposal:
// retired (the backs' blank-pages proposal accepted, split or merged otherwise), locked, or with
// another file (turned or cleaned up by hand). Such a pair no longer stands for what the owner
// would merge; the card goes and the backs' own page card comes back.
func staleOpenPairs(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `UPDATE document_duplex_pairs p SET state = 'stale'
		FROM documents f, documents b
		WHERE p.owner_id = lh_user_id() AND p.state = 'proposed' AND f.id = p.fronts_id AND b.id = p.backs_id
		  AND (f.status IN ('split', 'merged', 'needs_password') OR b.status IN ('split', 'merged', 'needs_password')
		       OR encode(f.sha256, 'hex') <> p.fronts_sha OR encode(b.sha256, 'hex') <> p.backs_sha)`)
	return err
}

// DuplexPairs lists the caller's pairs in a state ("" = open ones), newest first.
func (s *Service) DuplexPairs(ctx context.Context, sc scope.Scope, state string) ([]DuplexPair, error) {
	if state == "" {
		state = PairProposed
	}
	switch state {
	case PairProposed, PairMerged, PairDismissed, PairUndone, PairStale:
	default:
		return nil, fmt.Errorf("%w: state", ErrInvalid)
	}
	var out []DuplexPair
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := staleOpenPairs(ctx, tx); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+pairColumns+` FROM document_duplex_pairs
			WHERE owner_id = lh_user_id() AND state = $1 ORDER BY created_at DESC, id LIMIT 50`, state)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (DuplexPair, error) { return scanPair(r) })
		if err != nil {
			return err
		}
		for i := range out {
			if err := fillPairDocs(ctx, tx, &out[i]); err != nil {
				return err
			}
		}
		return nil
	})
	if out == nil {
		out = []DuplexPair{}
	}
	return out, err
}

// DuplexPairOf returns one of the caller's pairs.
func (s *Service) DuplexPairOf(ctx context.Context, sc scope.Scope, id uuid.UUID) (DuplexPair, error) {
	var p DuplexPair
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if p, err = getPair(ctx, tx, id, false); err != nil {
			return err
		}
		return fillPairDocs(ctx, tx, &p)
	})
	return p, err
}

// DismissDuplex rejects a proposed pair; the detector never proposes it again.
func (s *Service) DismissDuplex(ctx context.Context, sc scope.Scope, id uuid.UUID) (DuplexPair, error) {
	var out DuplexPair
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		p, err := getPair(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if p.OwnerID != sc.UserID {
			return ErrNotFound
		}
		switch p.State {
		case PairDismissed:
		case PairProposed, PairStale:
			if _, err := tx.Exec(ctx, `UPDATE document_duplex_pairs SET state = 'dismissed', decided_at = now(), decided_by = $2
				WHERE id = $1`, id, sc.UserID); err != nil {
				return err
			}
			if err := s.announcePair(ctx, tx, p); err != nil {
				return err
			}
		default:
			return ErrPairState
		}
		if out, err = getPair(ctx, tx, id, false); err != nil {
			return err
		}
		return fillPairDocs(ctx, tx, &out)
	})
	return out, err
}

// announcePair tells the UI both documents changed (their pair card appears or goes).
func (s *Service) announcePair(ctx context.Context, tx pgx.Tx, p DuplexPair) error {
	for _, id := range []uuid.UUID{p.FrontsID, p.BacksID} {
		d, err := getDocument(ctx, tx, id, false, false)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if err := s.publish(ctx, tx, d, KindUpdated, d.Visibility); err != nil {
			return err
		}
	}
	return nil
}

// DuplexRef is a document's part in a pair (Document.Duplex).
type DuplexRef struct {
	PairID uuid.UUID
	Role   string // fronts, backs, merged
	State  string
}

// duplexRefOf finds the caller's open or merged pair of a document (nil when none). RLS keeps
// the spouse's pairs out: they see no pair of shared scans.
func duplexRefOf(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*DuplexRef, error) {
	if err := staleOpenPairs(ctx, tx); err != nil {
		return nil, err
	}
	var r DuplexRef
	err := tx.QueryRow(ctx, `SELECT id, CASE WHEN merged_id = $1 THEN 'merged' WHEN fronts_id = $1 THEN 'fronts' ELSE 'backs' END, state
		FROM document_duplex_pairs
		WHERE owner_id = lh_user_id() AND (fronts_id = $1 OR backs_id = $1 OR merged_id = $1)
		  AND (state IN ('proposed', 'merged'))
		ORDER BY state = 'proposed' DESC, created_at DESC LIMIT 1`, id).Scan(&r.PairID, &r.Role, &r.State)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// filenameBase is a file name without its extension ("" → fallback).
func filenameBase(name, fallback string) string {
	b := strings.TrimSuffix(name, path.Ext(name))
	if b == "" {
		return fallback
	}
	return b
}
