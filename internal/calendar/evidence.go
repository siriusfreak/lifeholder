package calendar

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/netguard"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Workday evidence (ARCHITECTURE.md §9.73): days the person's own mail (coworking check-ins, travel
// bookings, HR notices; mail's port) and HiBob (the time-off calendar feed, a time-off export) say
// something about. Stored in workday_evidence and read by the classification as markers of their
// kind (classify.go): below the person's corrections, above the default office weekdays. Private
// to the person like the calendar: the spouse never sees mail-derived days.

// SourcesSubjectKind is the subject of evidence import events.
const SourcesSubjectKind = "workday_sources"

// KindWorkdaysImported says imported evidence changed the classified days (tax re-evaluates).
const KindWorkdaysImported = "calendar.workdays_imported"

// Evidence origins.
const (
	OriginMail = "mail"
	OriginICS  = "ics"
	OriginFile = "file"
)

// HiBob feed states.
const (
	FeedNone    = "none"
	FeedPending = "pending"
	FeedOK      = "ok"
	FeedError   = "error"
)

// Evidence is one imported row.
type Evidence struct {
	ID       uuid.UUID
	Source   Source
	Origin   string
	Ref      string
	Kind     Kind
	From, To time.Time // inclusive
	HalfDay  bool
	Label    string
	Location string
}

func (e Evidence) same(o Evidence) bool {
	return e.Kind == o.Kind && e.From.Equal(o.From) && e.To.Equal(o.To) && e.HalfDay == o.HalfDay &&
		e.Label == o.Label && e.Location == o.Location
}

// Sealer seals the HiBob feed URL (platform/crypto.Sealer).
type Sealer interface {
	Seal(plaintext []byte, ad crypto.AD) (string, error)
	Open(sealed string, ad crypto.AD) ([]byte, error)
}

// EvidenceDeps are the evidence sources; any may be nil (then that source is off).
type EvidenceDeps struct {
	Mail   mailport.WorkdayMail
	Sealer Sealer
	// HTTP fetches the HiBob feed (traced, with a timeout). Its transport must dial public addresses
	// only (observability.PublicHTTPClient); nil = a netguard client.
	HTTP *http.Client
	// FeedHosts are hosts a feed URL may name (suffix match) besides the sources' own
	// (TimeOffSource.FeedHosts); a feed there is read by the first source with a feed reader.
	// AllowHTTP is for tests only.
	FeedHosts []string
	AllowHTTP bool
	// Session is the time-off session adapter (timeoff_session.go); nil = none in this build.
	Session TimeOffSession
	// Sources are the time-off sources (timeoff_source.go); the plugins' are added in Bind
	// (UseTimeOffSources).
	Sources []TimeOffSource
	// Uploads hands over the files of the generic upload endpoint (POST /api/uploads); nil = the
	// export goes up only to the calendar's own upload path.
	Uploads Uploads
}

// UseEvidence wires the evidence sources (server/wire_calendar.go). Sources contributed
// before (UseTimeOffSources) stay when d names none.
func (s *Service) UseEvidence(d EvidenceDeps) {
	if len(d.Sources) == 0 {
		d.Sources = s.evidence.Sources
	}
	s.evidence = d
}

// sourcesRow is the person's workday_sources row.
type sourcesRow struct {
	ID          uuid.UUID
	FeedSealed  *string
	FeedHost    string
	Status      string
	LastFetchAt *time.Time
	LastError   *string
	FileAt      *time.Time
	FileName    string
	MailAt      *time.Time
	APIAt       *time.Time
}

func getSources(ctx context.Context, tx pgx.Tx, lock bool) (sourcesRow, bool, error) {
	q := `SELECT id, hibob_feed_sealed, hibob_feed_host, hibob_status, hibob_last_fetch_at, hibob_last_error, hibob_file_at,
		hibob_file_name, mail_refreshed_at, hibob_api_at FROM workday_sources WHERE owner_id = lh_user_id()`
	if lock {
		q += ` FOR UPDATE`
	}
	var r sourcesRow
	err := tx.QueryRow(ctx, q).Scan(&r.ID, &r.FeedSealed, &r.FeedHost, &r.Status, &r.LastFetchAt, &r.LastError, &r.FileAt,
		&r.FileName, &r.MailAt, &r.APIAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return sourcesRow{Status: FeedNone}, false, nil
	}
	return r, err == nil, err
}

func ensureSources(ctx context.Context, tx pgx.Tx, sc scope.Scope) (sourcesRow, error) {
	if _, err := tx.Exec(ctx, `INSERT INTO workday_sources (owner_id, household_id) VALUES ($1, $2)
		ON CONFLICT (owner_id) DO NOTHING`, sc.UserID, sc.HouseholdID); err != nil {
		return sourcesRow{}, err
	}
	r, _, err := getSources(ctx, tx, true)
	return r, err
}

func feedAD(id, owner uuid.UUID) crypto.AD {
	return crypto.AD{Table: "workday_sources", RowID: id.String(), OwnerID: owner, Purpose: "hibob_ics"}
}

// evidenceBetween returns the imported days overlapping [from, to) as marker events (end exclusive,
// start-sorted). Half days are not markers: the rest of the day was worked and keeps its kind.
func evidenceBetween(ctx context.Context, tx pgx.Tx, from, to time.Time) ([]Event, error) {
	rows, err := tx.Query(ctx, `SELECT id, source, kind, start_date, end_date, label, location FROM workday_evidence
		WHERE owner_id = lh_user_id() AND NOT half_day AND start_date < $2 AND end_date >= $1
		ORDER BY start_date, id`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var id uuid.UUID
		var src, kind, label, loc string
		var start, end time.Time
		if err := rows.Scan(&id, &src, &kind, &start, &end, &label, &loc); err != nil {
			return nil, err
		}
		out = append(out, Event{ID: "evidence:" + id.String(), Status: "confirmed", Summary: label, Location: loc,
			EventType: "evidence", AllDay: true, StartDate: civil(start), EndDate: civil(end).AddDate(0, 0, 1),
			Kind: Kind(kind), Source: Source(src)})
	}
	return out, rows.Err()
}

func listEvidence(ctx context.Context, tx pgx.Tx, origin string) (map[string]Evidence, error) {
	rows, err := tx.Query(ctx, `SELECT id, source, origin, ref, kind, start_date, end_date, half_day, label, location
		FROM workday_evidence WHERE owner_id = lh_user_id() AND origin = $1`, origin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Evidence{}
	for rows.Next() {
		var e Evidence
		var src, kind string
		if err := rows.Scan(&e.ID, &src, &e.Origin, &e.Ref, &kind, &e.From, &e.To, &e.HalfDay, &e.Label, &e.Location); err != nil {
			return nil, err
		}
		e.Source, e.Kind, e.From, e.To = Source(src), Kind(kind), civil(e.From), civil(e.To)
		out[e.Ref] = e
	}
	return out, rows.Err()
}

func upsertEvidence(ctx context.Context, tx pgx.Tx, sc scope.Scope, e Evidence) error {
	_, err := tx.Exec(ctx, `INSERT INTO workday_evidence (owner_id, household_id, source, origin, ref, kind, start_date, end_date,
			half_day, label, location) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (owner_id, origin, ref) DO UPDATE SET kind = EXCLUDED.kind, start_date = EXCLUDED.start_date,
			end_date = EXCLUDED.end_date, half_day = EXCLUDED.half_day, label = EXCLUDED.label, location = EXCLUDED.location`,
		sc.UserID, sc.HouseholdID, string(e.Source), e.Origin, e.Ref, string(e.Kind), e.From, e.To, e.HalfDay,
		truncate(e.Label, 200), truncate(e.Location, 200))
	return err
}

func deleteEvidence(ctx context.Context, tx pgx.Tx, origin string, refs []string) error {
	if len(refs) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `DELETE FROM workday_evidence WHERE owner_id = lh_user_id() AND origin = $1 AND ref = ANY($2)`,
		origin, refs)
	return err
}

// syncOrigin makes the stored rows of one origin match want: upserts new and changed rows, and
// deletes stored rows missing from want when drop says so. It returns whether anything changed.
func syncOrigin(ctx context.Context, tx pgx.Tx, sc scope.Scope, origin string, want []Evidence, drop func(Evidence) bool) (bool, error) {
	have, err := listEvidence(ctx, tx, origin)
	if err != nil {
		return false, err
	}
	changed := false
	seen := map[string]bool{}
	for _, e := range want {
		e.Origin = origin
		seen[e.Ref] = true
		if h, ok := have[e.Ref]; ok && h.same(e) {
			continue
		}
		if err := upsertEvidence(ctx, tx, sc, e); err != nil {
			return false, err
		}
		changed = true
	}
	var gone []string
	for ref, h := range have {
		if !seen[ref] && drop(h) {
			gone = append(gone, ref)
		}
	}
	if len(gone) > 0 {
		slices.Sort(gone)
		if err := deleteEvidence(ctx, tx, origin, gone); err != nil {
			return false, err
		}
		changed = true
	}
	return changed, nil
}

// mailEvidence maps mail signals to evidence. A coworking day in another city than the office
// address's is a business trip there (a coworking desk while travelling). An HR notice's approval goes
// when a revoke (a cancelled or withdrawn leave) sent at or after it covers its days; an approval
// sent after the revoke (the leave filed again) stays.
func mailEvidence(sigs []mailport.WorkdaySignal, officeAddress string) []Evidence {
	office := strings.ToLower(officeAddress)
	var revokes []mailport.WorkdaySignal
	for _, x := range sigs {
		if x.Kind == mailport.WorkdayRevoke {
			revokes = append(revokes, x)
		}
	}
	revoked := func(x mailport.WorkdaySignal) bool {
		switch x.Kind {
		case mailport.WorkdayVacation, mailport.WorkdaySick, mailport.WorkdayBusinessTrip:
		default:
			return false
		}
		if x.Method != "rule" { // a travel booking (llm) is not an HR approval
			return false
		}
		for _, r := range revokes {
			if !r.At.Before(x.At) && !civil(r.From).After(civil(x.From)) && !civil(r.To).Before(civil(x.To)) {
				return true
			}
		}
		return false
	}
	out := make([]Evidence, 0, len(sigs))
	for _, x := range sigs {
		k := Kind(x.Kind)
		if !k.Valid() || revoked(x) {
			continue
		}
		// One mail may carry several attached messages, each its own evidence (§9.85).
		ref := x.EmailID.String()
		if x.Part != "" {
			ref += "#" + x.Part
		}
		e := Evidence{Source: SourceMail, Origin: OriginMail, Ref: ref, Kind: k, From: civil(x.From),
			To: civil(x.To), HalfDay: x.HalfDay, Label: x.Provider, Location: x.Place}
		if k == KindOffice && x.Place != "" && office != "" && !strings.Contains(office, strings.ToLower(x.Place)) {
			e.Kind = KindBusinessTrip
		}
		if e.Kind != KindBusinessTrip && e.Kind != KindOffice {
			e.Location = ""
		}
		out = append(out, e)
	}
	return out
}

// EvidenceResult reports one refresh.
type EvidenceResult struct {
	Changed    bool
	MailDays   int
	FeedStatus string
}

// WorkdaySignalsChanged implements mail.WorkdayListener: new mail evidence queues a refresh in the
// same transaction.
func (s *Service) WorkdaySignalsChanged(ctx context.Context, tx pgx.Tx, sc scope.Scope) error {
	_, err := s.jobs.InsertTx(ctx, tx, EvidenceRefreshArgs{ScopedArgs: jobs.Scoped(sc)}, nil)
	return err
}

// RequestEvidenceRefresh queues a refresh now.
func (s *Service) RequestEvidenceRefresh(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return s.WorkdaySignalsChanged(ctx, tx, sc) })
}

// RefreshEvidence reads the person's mail signals and HiBob feed into workday_evidence, and when
// anything changed rewrites the workday log and publishes calendar.workdays_imported.
func (s *Service) RefreshEvidence(ctx context.Context, sc scope.Scope) (EvidenceResult, error) {
	from, to := s.window()
	var src sourcesRow
	var office string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if src, _, err = getSources(ctx, tx, false); err != nil {
			return err
		}
		r, err := getSettings(ctx, tx, false)
		switch {
		case err == nil:
			office = r.OfficeAddress
		case !errors.Is(err, ErrNotConfigured):
			return err
		}
		return nil
	})
	if err != nil {
		return EvidenceResult{}, err
	}
	var mailRows []Evidence
	mailOK := false
	if s.evidence.Mail != nil {
		sigs, err := s.evidence.Mail.WorkdaySignals(ctx, sc, from, to)
		if err != nil {
			return EvidenceResult{}, fmt.Errorf("calendar: mail evidence: %w", err)
		}
		mailRows, mailOK = mailEvidence(sigs, office), true
	}
	var feed []Leave
	var feedSrc Source
	feedStatus, feedErr := src.Status, ""
	if src.FeedSealed != nil {
		feed, feedSrc, feedErr = s.fetchFeed(ctx, src, sc)
		feedStatus = FeedOK
		if feedErr != "" {
			feedStatus = FeedError
		}
	}
	res := EvidenceResult{FeedStatus: feedStatus}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		row, err := ensureSources(ctx, tx, sc)
		if err != nil {
			return err
		}
		changed := false
		if mailOK {
			if err := s.checkEvidence(OriginMail, mailRows); err != nil {
				return err
			}
			c, err := syncOrigin(ctx, tx, sc, OriginMail, mailRows, func(Evidence) bool { return true })
			if err != nil {
				return err
			}
			changed = changed || c
			for _, e := range mailRows {
				res.MailDays += int(e.To.Sub(e.From).Hours()/24) + 1
			}
			if _, err := tx.Exec(ctx, `UPDATE workday_sources SET mail_refreshed_at = $2 WHERE id = $1`, row.ID, s.clock.Now()); err != nil {
				return err
			}
		}
		// The feed is applied only if it is still the one fetched (not replaced or removed meanwhile).
		if src.FeedSealed != nil && row.FeedSealed != nil && *row.FeedSealed == *src.FeedSealed {
			if feedErr == "" {
				c, err := s.applyLeaves(ctx, tx, sc, OriginICS, feedSrc, feed, true)
				if err != nil {
					return err
				}
				changed = changed || c
			}
			var msg *string
			if feedErr != "" {
				msg = &feedErr
			}
			if _, err := tx.Exec(ctx, `UPDATE workday_sources SET hibob_status = $2, hibob_last_error = $3, hibob_last_fetch_at = $4
				WHERE id = $1`, row.ID, feedStatus, msg, s.clock.Now()); err != nil {
				return err
			}
		}
		res.Changed = changed
		if !changed {
			return nil
		}
		return s.afterEvidence(ctx, tx, sc, row.ID)
	})
	return res, err
}

// afterEvidence rewrites the log and tells the tax module.
func (s *Service) afterEvidence(ctx context.Context, tx pgx.Tx, sc scope.Scope, sourcesID uuid.UUID) error {
	if err := s.fillLog(ctx, tx, sc, true); err != nil {
		return err
	}
	return s.publisher.Publish(ctx, tx, events.Event{Kind: KindWorkdaysImported, SubjectKind: SourcesSubjectKind,
		SubjectID: sourcesID, OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: scope.Private, Origin: "ingest"})
}

// applyLeaves stores a time-off source's leaves of one origin. A feed is a snapshot of a window:
// rows from the feed's first day on that it no longer lists were cancelled and go; older ones stay
// (the feed stopped showing them). An export only adds and updates (its cancelled rows are removed
// by ImportTimeOffFile). A stored row keeps the source it was written with (the upsert leaves it).
func (s *Service) applyLeaves(ctx context.Context, tx pgx.Tx, sc scope.Scope, origin string, source Source, leaves []Leave, snapshot bool) (bool, error) {
	want := make([]Evidence, 0, len(leaves))
	var first time.Time
	for _, l := range leaves {
		want = append(want, Evidence{Source: source, Ref: l.Ref, Kind: l.Kind, From: l.From, To: l.To, HalfDay: l.HalfDay,
			Label: l.Label})
		if first.IsZero() || l.From.Before(first) {
			first = l.From
		}
	}
	drop := func(Evidence) bool { return false }
	if snapshot && len(leaves) > 0 {
		drop = func(e Evidence) bool { return !e.From.Before(first) }
	}
	if err := s.checkEvidence(origin, want); err != nil {
		return false, err
	}
	return syncOrigin(ctx, tx, sc, origin, want, drop)
}

// maxFeedBytes bounds a fetched feed.
const maxFeedBytes = 5 << 20

// validFeedURL checks a time-off feed URL: https (http only in tests), a host under one of the
// allowed domains (feedHosts), no credentials in it. The URL itself is a secret and never in an
// error.
func (s *Service) validFeedURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err == nil && strings.EqualFold(u.Scheme, "webcal") {
		u.Scheme = "https"
	}
	if err != nil || u.Host == "" || u.User != nil || len(raw) > 2000 {
		return nil, fmt.Errorf("%w: not a feed URL", ErrInvalid)
	}
	if u.Scheme != "https" && !(s.evidence.AllowHTTP && u.Scheme == "http") {
		return nil, fmt.Errorf("%w: the feed URL must start with https://", ErrInvalid)
	}
	host := strings.ToLower(u.Hostname())
	ok := false
	for _, h := range s.feedHosts() {
		if hostUnder(host, h) {
			ok = true
		}
	}
	if !ok || net.ParseIP(host) != nil && !s.evidence.AllowHTTP {
		return nil, fmt.Errorf("%w: the feed URL must be a HiBob address", ErrInvalid)
	}
	if p := u.Port(); p != "" && p != "443" && !s.evidence.AllowHTTP {
		return nil, fmt.Errorf("%w: the feed URL must not name a port", ErrInvalid)
	}
	return u, nil
}

// fetchFeed opens and reads the feed with the reader of the time-off source of its host; the last
// result is a content-free error class ("" = ok), never the URL or the server's text.
func (s *Service) fetchFeed(ctx context.Context, src sourcesRow, sc scope.Scope) ([]Leave, Source, string) {
	if s.evidence.Sealer == nil {
		return nil, "", "not_configured"
	}
	plain, err := s.evidence.Sealer.Open(*src.FeedSealed, feedAD(src.ID, sc.UserID))
	if err != nil {
		return nil, "", "unreadable"
	}
	u, err := s.validFeedURL(string(plain))
	if err != nil {
		return nil, "", "bad_url"
	}
	reader, ok := s.feedSource(u.Hostname())
	if !ok {
		return nil, "", "not_configured"
	}
	// The host allowlist is not enough: a listed name may resolve into the cluster. The transport
	// refuses non-public addresses at dial time.
	client := &http.Client{Timeout: 30 * time.Second, Transport: netguard.Transport()}
	if s.evidence.HTTP != nil {
		c := *s.evidence.HTTP
		client = &c
	}
	// A redirect must stay on an allowed host (no following the feed anywhere).
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("calendar: too many redirects")
		}
		if _, err := s.validFeedURL(req.URL.String()); err != nil {
			return errors.New("calendar: redirect off the feed host")
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", "bad_url"
	}
	req.Header.Set("Accept", "text/calendar")
	resp, err := client.Do(req)
	if err != nil {
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return nil, "", "timeout"
		case errors.Is(err, netguard.ErrBlocked):
			return nil, "", "blocked_address"
		}
		return nil, "", "unreachable"
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound:
		return nil, "", "rejected"
	case resp.StatusCode >= 300:
		return nil, "", fmt.Sprintf("http_%d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFeedBytes+1))
	if err != nil {
		return nil, "", "unreachable"
	}
	if len(body) > maxFeedBytes {
		return nil, "", "too_large"
	}
	leaves, err := reader.ParseFeed(body)
	if err != nil {
		return nil, "", "not_a_feed"
	}
	return leaves, reader.Source, ""
}

// SetHiBobFeed stores (or with "" removes) the person's time-off feed URL (HiBob's or another
// source's), sealed; a new URL queues a refresh. Removing it drops the feed's days.
func (s *Service) SetHiBobFeed(ctx context.Context, sc scope.Scope, raw string) (Sources, error) {
	raw = strings.TrimSpace(raw)
	var host string
	if raw != "" {
		u, err := s.validFeedURL(raw)
		if err != nil {
			return Sources{}, err
		}
		if s.evidence.Sealer == nil {
			return Sources{}, fmt.Errorf("%w: feed import is not configured", ErrInvalid)
		}
		raw, host = u.String(), u.Hostname()
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		row, err := ensureSources(ctx, tx, sc)
		if err != nil {
			return err
		}
		if raw == "" {
			if _, err := tx.Exec(ctx, `UPDATE workday_sources SET hibob_feed_sealed = NULL, hibob_feed_host = '', hibob_status = 'none',
				hibob_last_error = NULL WHERE id = $1`, row.ID); err != nil {
				return err
			}
			have, err := listEvidence(ctx, tx, OriginICS)
			if err != nil || len(have) == 0 {
				return err
			}
			refs := make([]string, 0, len(have))
			for r := range have {
				refs = append(refs, r)
			}
			if err := deleteEvidence(ctx, tx, OriginICS, refs); err != nil {
				return err
			}
			return s.afterEvidence(ctx, tx, sc, row.ID)
		}
		sealed, err := s.evidence.Sealer.Seal([]byte(raw), feedAD(row.ID, sc.UserID))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE workday_sources SET hibob_feed_sealed = $2, hibob_feed_host = $3, hibob_status = 'pending',
			hibob_last_error = NULL WHERE id = $1`, row.ID, sealed, truncate(host, 200)); err != nil {
			return err
		}
		return s.WorkdaySignalsChanged(ctx, tx, sc)
	})
	if err != nil {
		return Sources{}, err
	}
	return s.Sources(ctx, sc)
}

// MaxExportBytes bounds an uploaded export.
const MaxExportBytes = 2 << 20

// ImportResult reports an export upload.
type ImportResult struct {
	Rows, Imported, Skipped, Removed int
	From, To                         *time.Time
}

// ImportHiBobFile reads a HiBob time-off export into the person's evidence: ImportTimeOffFile with
// DefaultFileSource.
func (s *Service) ImportHiBobFile(ctx context.Context, sc scope.Scope, filename string, data []byte) (ImportResult, error) {
	return s.ImportTimeOffFile(ctx, sc, DefaultFileSource, filename, data)
}

// ImportTimeOffFile reads a time-off export with the reader of the named source ("" =
// DefaultFileSource) into the person's evidence. Idempotent: the same rows upsert onto themselves;
// a row now cancelled or declined removes the day it added.
func (s *Service) ImportTimeOffFile(ctx context.Context, sc scope.Scope, source, filename string, data []byte) (ImportResult, error) {
	src, err := s.fileSource(source)
	if err != nil {
		return ImportResult{}, err
	}
	if len(data) == 0 || len(data) > MaxExportBytes {
		return ImportResult{}, fmt.Errorf("%w: file size", ErrInvalid)
	}
	fi, err := src.ParseFile(filename, data)
	if err != nil {
		return ImportResult{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	res := ImportResult{Rows: fi.Rows, Imported: len(fi.Leaves), Skipped: fi.Skipped}
	for _, l := range fi.Leaves {
		if res.From == nil || l.From.Before(*res.From) {
			f := l.From
			res.From = &f
		}
		if res.To == nil || l.To.After(*res.To) {
			t := l.To
			res.To = &t
		}
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		row, err := ensureSources(ctx, tx, sc)
		if err != nil {
			return err
		}
		changed, err := s.applyLeaves(ctx, tx, sc, OriginFile, src.Source, fi.Leaves, false)
		if err != nil {
			return err
		}
		if len(fi.Gone) > 0 {
			have, err := listEvidence(ctx, tx, OriginFile)
			if err != nil {
				return err
			}
			var gone []string
			for _, r := range fi.Gone {
				if _, ok := have[r]; ok {
					gone = append(gone, r)
				}
			}
			if err := deleteEvidence(ctx, tx, OriginFile, gone); err != nil {
				return err
			}
			res.Removed = len(gone)
			changed = changed || len(gone) > 0
		}
		if _, err := tx.Exec(ctx, `UPDATE workday_sources SET hibob_file_at = $2, hibob_file_name = $3 WHERE id = $1`,
			row.ID, s.clock.Now(), truncate(strings.TrimSpace(filename), 255)); err != nil {
			return err
		}
		if !changed {
			return nil
		}
		return s.afterEvidence(ctx, tx, sc, row.ID)
	})
	return res, err
}

// Sources is the import state shown on the workdays page.
type Sources struct {
	FeedConfigured bool
	FeedHost       string
	FeedStatus     string
	FeedFetchedAt  *time.Time
	FeedError      string
	FileName       string
	FileAt         *time.Time
	MailRefreshed  *time.Time
	// APISyncedAt is the last pasted-session sync (timeoff_session.go).
	APISyncedAt *time.Time
	// SessionSync: this build has a time-off session adapter (ImportSession).
	SessionSync bool
	Evidence    []Evidence
}

// maxEvidenceListed bounds the list on the page.
const maxEvidenceListed = 300

// Sources returns the caller's import state and the imported days, newest first.
func (s *Service) Sources(ctx context.Context, sc scope.Scope) (Sources, error) {
	var out Sources
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, _, err := getSources(ctx, tx, false)
		if err != nil {
			return err
		}
		out = Sources{FeedConfigured: r.FeedSealed != nil, FeedHost: r.FeedHost, FeedStatus: r.Status,
			FeedFetchedAt: r.LastFetchAt, FileName: r.FileName, FileAt: r.FileAt, MailRefreshed: r.MailAt, APISyncedAt: r.APIAt,
			SessionSync: s.SessionSync(), Evidence: []Evidence{}}
		if r.LastError != nil {
			out.FeedError = *r.LastError
		}
		rows, err := tx.Query(ctx, `SELECT id, source, origin, ref, kind, start_date, end_date, half_day, label, location
			FROM workday_evidence WHERE owner_id = lh_user_id() ORDER BY start_date DESC, id LIMIT $1`, maxEvidenceListed)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e Evidence
			var src, kind string
			if err := rows.Scan(&e.ID, &src, &e.Origin, &e.Ref, &kind, &e.From, &e.To, &e.HalfDay, &e.Label, &e.Location); err != nil {
				return err
			}
			e.Source, e.Kind = Source(src), Kind(kind)
			out.Evidence = append(out.Evidence, e)
		}
		return rows.Err()
	})
	return out, err
}

// EvidenceRefreshArgs refreshes one person's imported evidence, in their scope. Ids only (§9.2).
type EvidenceRefreshArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (EvidenceRefreshArgs) Kind() string { return "calendar.evidence_refresh" }

// InsertOpts implements river.JobArgsWithInsertOpts: one waiting per person (a running one does not
// swallow a change that came in meanwhile).
func (EvidenceRefreshArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{rivertype.JobStateAvailable,
			rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}}}
}

// EvidenceRefresher is the part of Service the worker needs.
type EvidenceRefresher interface {
	RefreshEvidence(ctx context.Context, sc scope.Scope) (EvidenceResult, error)
}

// EvidenceRefreshWorker runs EvidenceRefreshArgs.
type EvidenceRefreshWorker struct {
	river.WorkerDefaults[EvidenceRefreshArgs]
	svc EvidenceRefresher
}

// Timeout implements river.Worker: a feed fetch and a full log rewrite.
func (w *EvidenceRefreshWorker) Timeout(*river.Job[EvidenceRefreshArgs]) time.Duration {
	return 3 * time.Minute
}

// Work implements river.Worker.
func (w *EvidenceRefreshWorker) Work(ctx context.Context, _ *river.Job[EvidenceRefreshArgs]) error {
	sc, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	if _, err := w.svc.RefreshEvidence(ctx, sc); err != nil {
		return jobs.Safe("calendar evidence refresh failed", err)
	}
	return nil
}

// EvidencePollArgs is the periodic HiBob feed poll.
type EvidencePollArgs struct{}

// Kind implements river.JobArgs.
func (EvidencePollArgs) Kind() string { return "calendar.evidence_poll" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (EvidencePollArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Minute}}
}

// EvidencePollWorker queues a refresh per person with a HiBob feed (system path: ids and the
// feed status only).
type EvidencePollWorker struct {
	river.WorkerDefaults[EvidencePollArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// Work implements river.Worker.
func (w *EvidencePollWorker) Work(ctx context.Context, _ *river.Job[EvidencePollArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "calendar: HiBob feed poll per configured feed",
		`SELECT id, owner_id, household_id FROM workday_sources WHERE hibob_status <> 'none'`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return EvidenceRefreshArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// PeriodicEvidencePoll reads the feeds every six hours and once at start.
func PeriodicEvidencePoll() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(6*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) { return EvidencePollArgs{}, nil },
		&river.PeriodicJobOpts{RunOnStart: true})
}
