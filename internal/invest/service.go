package invest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	payrollport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// DB is the part of db.DB the use cases need: scoped transactions only.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// Inserter enqueues jobs inside a transaction (River client or jobs.Deferred).
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Sealer seals the IBKR token (*crypto.Sealer).
type Sealer interface {
	Seal(plaintext []byte, ad crypto.AD) (string, error)
	Open(sealed string, ad crypto.AD) ([]byte, error)
}

// Extractor is the part of llm.Extractor the PDF import needs.
type Extractor interface {
	Extract(ctx context.Context, req llm.ExtractRequest) (*llm.Extraction, error)
}

// BrokerFile is a broker PDF handed to document storage.
type BrokerFile struct {
	Filename   string
	Data       []byte
	Visibility scope.Visibility
}

// DocumentSink stores broker PDFs as documents of the caller (source "broker") and reads them
// back for extraction. main adapts the documents module to it.
type DocumentSink interface {
	StoreBrokerFile(ctx context.Context, s scope.Scope, f BrokerFile) (uuid.UUID, error)
	OpenBrokerFile(ctx context.Context, s scope.Scope, id uuid.UUID) (data []byte, mimeType string, err error)
}

// Event kinds this module publishes. events_imported and position_changed are what rules and the
// tax module react to; the others keep the UI in sync.
const (
	KindEventsImported     = "invest.events_imported"
	KindPositionChanged    = "invest.position_changed"
	KindImportFinished     = "invest.import_finished"
	KindAccountUpdated     = "invest.account_updated"
	KindInstrumentUpdated  = "invest.instrument_updated"
	KindConnectionUpdated  = "invest.connection_updated"
	KindTaxStatementStored = "invest.tax_statement_stored"
	SubjectInstrument      = "instrument"
	SubjectTaxStatement    = "broker_tax_statement"
)

// KindSpecs declares the kinds for the event catalog.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindEventsImported, SubjectKind: SubjectAccount, Description: "new broker events were imported into an account"},
		{Kind: KindPositionChanged, SubjectKind: SubjectPosition, Description: "the quantity of a holding changed (opened, changed or closed)"},
		{Kind: KindImportFinished, SubjectKind: SubjectImport, Description: "an import run finished or failed"},
		{Kind: KindAccountUpdated, SubjectKind: SubjectAccount, Description: "a broker account was created, renamed or re-shared"},
		{Kind: KindInstrumentUpdated, SubjectKind: SubjectInstrument, Description: "a security was classified or got a price"},
		{Kind: KindConnectionUpdated, SubjectKind: SubjectIBKR, Description: "the IBKR Flex connection changed state"},
		{Kind: KindTaxStatementStored, SubjectKind: SubjectTaxStatement, Description: "a Jahressteuerbescheinigung was read or confirmed"},
		{Kind: KindTransferUpdated, SubjectKind: SubjectEvent, Description: "the acquisition lots of an incoming depot transfer changed, or a transfer was entered or removed by hand"},
	}
}

// Service holds the invest use cases.
type Service struct {
	db        DB
	publisher events.Publisher
	jobs      Inserter
	sealer    Sealer
	docs      DocumentSink
	clock     clock.Clock
	logger    *slog.Logger
	// equity reads RSU/ESPP vests from payroll for lot suggestions (nil: not wired).
	equity payrollport.EquityCompensation
	// fx converts EquatePlus plan currencies to EUR (nil: not wired).
	fx fxport.Reader
	// vocab checks the brokers a write stores (ADR 0002 §3; Module.UseVocabulary).
	vocab *vocab.Holder
	// brokers are the broker plugins' sources (UseBrokerSources, brokers.go).
	brokers brokerSources
}

// NewService builds the service; sealer and docs may be nil (IBKR linking and PDF import then
// answer ErrNoSealer / ErrNoDocument).
func NewService(db DB, pub events.Publisher, ins Inserter, sealer Sealer, docs DocumentSink, c clock.Clock, logger *slog.Logger) *Service {
	return &Service{db: db, publisher: pub, jobs: ins, sealer: sealer, docs: docs, clock: c, logger: logger, vocab: newVocab()}
}

func (s *Service) publish(ctx context.Context, tx pgx.Tx, kind, subjectKind string, subject, owner, household uuid.UUID,
	v scope.Visibility, origin string, payload map[string]string) error {
	var raw json.RawMessage
	if len(payload) > 0 {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		raw = b
	}
	return s.publisher.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: subjectKind, SubjectID: subject,
		OwnerID: owner, HouseholdID: household, Visibility: v, Origin: origin, Payload: raw})
}

// ---- accounts ----

// ListAccounts returns the accounts visible in sc.
func (s *Service) ListAccounts(ctx context.Context, sc scope.Scope, ls ListScope) ([]Account, error) {
	var out []Account
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = listAccounts(ctx, tx, ls)
		return err
	})
	return out, err
}

// CreateAccountInput is an account added by hand (Trade Republic, other domestic brokers).
type CreateAccountInput struct {
	Broker     Broker
	AccountRef string
	Label      string
	Domestic   *bool
	Visibility scope.Visibility
}

var accountRefPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{0,64}$`)

// CreateAccount adds an account; created is false when the caller already had it.
func (s *Service) CreateAccount(ctx context.Context, sc scope.Scope, in CreateAccountInput) (Account, bool, error) {
	label := strings.TrimSpace(in.Label)
	if err := s.checkBroker(in.Broker); err != nil {
		return Account{}, false, err
	}
	if !accountRefPattern.MatchString(in.AccountRef) || len([]rune(label)) > 120 {
		return Account{}, false, fmt.Errorf("%w: broker, account number or label", ErrInvalid)
	}
	if in.Visibility != "" && !in.Visibility.Valid() {
		return Account{}, false, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	if label == "" {
		label = in.Broker.DisplayName()
	}
	domestic := in.Broker.DefaultDomestic()
	if in.Domestic != nil {
		domestic = *in.Domestic
	}
	var out Account
	var created bool
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, created, err = ensureAccount(ctx, tx, sc, newAccount{broker: in.Broker, ref: in.AccountRef, label: label,
			domestic: domestic, visibility: in.Visibility})
		if err != nil || !created {
			return err
		}
		return s.publish(ctx, tx, KindAccountUpdated, SubjectAccount, out.ID, out.OwnerID, out.HouseholdID, out.Visibility, "user", nil)
	})
	return out, created, err
}

// AccountPatch changes an account; nil fields stay.
type AccountPatch struct {
	Label      *string
	Visibility *scope.Visibility
}

// UpdateAccount renames or re-shares an account (owner only). Sharing shares its events,
// positions, imports, statements and the securities it holds; unsharing takes them back.
func (s *Service) UpdateAccount(ctx context.Context, sc scope.Scope, id uuid.UUID, p AccountPatch) (Account, error) {
	if p.Label != nil {
		l := strings.TrimSpace(*p.Label)
		if l == "" || len([]rune(l)) > 120 {
			return Account{}, fmt.Errorf("%w: label", ErrInvalid)
		}
		p.Label = &l
	}
	if p.Visibility != nil && !p.Visibility.Valid() {
		return Account{}, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	var out Account
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		a, err := s.lockOwnedAccount(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		changed, eventVis := false, a.Visibility
		if p.Label != nil && *p.Label != a.Label {
			if err := setAccountLabel(ctx, tx, id, *p.Label); err != nil {
				return err
			}
			changed = true
		}
		if p.Visibility != nil && *p.Visibility != a.Visibility {
			if err := setAccountVisibility(ctx, tx, id, *p.Visibility); err != nil {
				return err
			}
			// Tell the household either way, so the spouse's UI drops an account that became private.
			changed, eventVis = true, scope.Household
		}
		if changed {
			if err := s.publish(ctx, tx, KindAccountUpdated, SubjectAccount, a.ID, a.OwnerID, a.HouseholdID, eventVis, "user", nil); err != nil {
				return err
			}
		}
		out, err = getAccount(ctx, tx, id, false)
		return err
	})
	return out, err
}

// lockOwnedAccount reads first without a lock: FOR UPDATE applies the owner-only UPDATE policy,
// which would turn the spouse's "not yours" into a misleading "not found" for a shared account.
func (s *Service) lockOwnedAccount(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) (Account, error) {
	a, err := getAccount(ctx, tx, id, false)
	if err != nil {
		return Account{}, err
	}
	if a.OwnerID != sc.UserID {
		return Account{}, ErrForbidden
	}
	if a.Broker == BrokerIBKR || a.Broker == BrokerEquatePlus {
		// The IBKR sync and the internal-transfer pass lock all the owner's IBKR accounts in id
		// order; taking this one alone first could deadlock with them. A share plan comes after
		// them as well: the IBKR sync writes the plan's inferred transfers (eqpinfer.go), and a
		// plan import links its transfers after locking the plan.
		if err := lockIBKRAccounts(ctx, tx); err != nil {
			return Account{}, err
		}
	}
	return getAccount(ctx, tx, id, true)
}

// SetExemption records the Freistellungsauftrag filed with an account's broker for a year. A
// single person's order is at most the Sparer-Pauschbetrag (1 000 €), a joint one twice that.
func (s *Service) SetExemption(ctx context.Context, sc scope.Scope, accountID uuid.UUID, year int, amount decimal.Decimal, joint bool) error {
	params, ok := ParamsFor(year)
	limit := decimal.NewFromInt(1000)
	if ok {
		limit = params.SparerPauschbetrag
	}
	if joint {
		limit = limit.Mul(decimal.NewFromInt(2))
	}
	if year < 2000 || year > 2100 || amount.IsNegative() || amount.GreaterThan(limit) || amount.Exponent() < -2 {
		return fmt.Errorf("%w: amount must be 0..%s", ErrInvalid, limit.String())
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		a, err := s.lockOwnedAccount(ctx, tx, sc, accountID)
		if err != nil {
			return err
		}
		if err := upsertExemption(ctx, tx, sc, a, year, amount, joint); err != nil {
			return err
		}
		return s.publish(ctx, tx, KindAccountUpdated, SubjectAccount, a.ID, a.OwnerID, a.HouseholdID, a.Visibility, "user", nil)
	})
}

// ---- positions, events, imports ----

// Positions returns the open holdings visible in sc with their open FIFO lots (acquisition date,
// cost; replayed from the events, which RLS limits to what the caller may see).
func (s *Service) Positions(ctx context.Context, sc scope.Scope, ls ListScope, account *uuid.UUID) ([]Position, error) {
	var out []Position
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if out, err = listPositions(ctx, tx, ls, account); err != nil {
			return err
		}
		return s.attachOpenLots(ctx, tx, out)
	})
	return out, err
}

// positionsOnly is Positions without the lots (no replay).
func (s *Service) positionsOnly(ctx context.Context, sc scope.Scope, ls ListScope) ([]Position, error) {
	var out []Position
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = listPositions(ctx, tx, ls, nil)
		return err
	})
	return out, err
}

// attachOpenLots replays each account of ps once and hangs its open lots on the positions.
func (s *Service) attachOpenLots(ctx context.Context, tx pgx.Tx, ps []Position) error {
	ledgers := map[uuid.UUID]map[uuid.UUID][]OpenLot{}
	for i := range ps {
		p := &ps[i]
		lots, ok := ledgers[p.AccountID]
		if !ok {
			a, err := getAccount(ctx, tx, p.AccountID, false)
			if err != nil {
				return err
			}
			l, err := s.replay(ctx, tx, a)
			if err != nil {
				return err
			}
			lots = map[uuid.UUID][]OpenLot{}
			for _, lp := range l.Positions() {
				lots[lp.Instrument.ID] = lp.Lots
			}
			ledgers[p.AccountID] = lots
		}
		p.Lots = lots[p.Instrument.ID]
	}
	return s.lotNotices(ctx, tx, ps)
}

// EventPage is one page of events.
type EventPage struct {
	Items      []Event
	NextCursor string
}

type eventCursor struct {
	Date time.Time `json:"d"`
	Seq  int64     `json:"s"`
}

func (c eventCursor) encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (*eventCursor, error) {
	if s == "" {
		return nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, ErrBadCursor
	}
	var c eventCursor
	if err := json.Unmarshal(b, &c); err != nil || c.Date.IsZero() {
		return nil, ErrBadCursor
	}
	return &c, nil
}

// Events returns one page of events, newest first.
func (s *Service) Events(ctx context.Context, sc scope.Scope, f EventFilter) (EventPage, error) {
	if f.Limit <= 0 {
		f.Limit = 50
	}
	if f.Limit > 500 || (f.Kind != "" && !f.Kind.Valid()) || (f.Scope != "" && !f.Scope.Valid()) {
		return EventPage{}, fmt.Errorf("%w: filter", ErrInvalid)
	}
	after, err := decodeCursor(f.Cursor)
	if err != nil {
		return EventPage{}, err
	}
	var items []Event
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		items, err = listEvents(ctx, tx, f, after)
		return err
	})
	if err != nil {
		return EventPage{}, err
	}
	page := EventPage{Items: items}
	if len(items) > f.Limit {
		page.Items = items[:f.Limit]
		last := page.Items[f.Limit-1]
		page.NextCursor = eventCursor{Date: last.TradeDate, Seq: last.seq}.encode()
	}
	return page, nil
}

// Imports returns the latest import runs visible in sc.
func (s *Service) Imports(ctx context.Context, sc scope.Scope, ls ListScope) ([]Import, error) {
	var out []Import
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = listImports(ctx, tx, ls, 50)
		return err
	})
	return out, err
}

// ImportFile is an uploaded broker file.
type ImportFile struct {
	AccountID *uuid.UUID // nil = the caller's Trade Republic account (created if needed)
	Filename  string
	Data      []byte
	// SkipRows are events the person excluded after the preview (§9.66), by PreviewEvent.Index.
	SkipRows []int
	// EquatePlus only: the plan's security when the export names no ISIN, its name, and the
	// currency of rows that print none.
	ISIN, Name, Currency string
	// DateOrder is the EquatePlus CSV's slash-date order when the file does not settle it
	// (DateDMY, DateMDY; "" = from the file, ambiguous dates are rejected).
	DateOrder string
	// Broker picks the default account of a PDF upload without AccountID (EquatePlus: the
	// caller's EquatePlus account; otherwise Trade Republic).
	Broker Broker
	// EquatePlus allocations only (§9.75): the vest's (or transfer's) day when the owner gives it,
	// and how the vest's tax was paid (TaxPaidSold, TaxPaidPayroll; "" = from the payslip).
	Date    *time.Time
	TaxPaid string
}

// resolveFileAccount returns the target account of an upload: the given one (owner only) or the
// caller's Trade Republic account.
func (s *Service) resolveFileAccount(ctx context.Context, tx pgx.Tx, sc scope.Scope, id *uuid.UUID) (Account, error) {
	if id != nil {
		a, err := s.lockOwnedAccount(ctx, tx, sc, *id)
		if err != nil {
			return Account{}, err
		}
		if a.Broker == BrokerIBKR {
			return Account{}, fmt.Errorf("%w: IBKR accounts are filled by the Flex sync", ErrInvalid)
		}
		return a, nil
	}
	// Without an account the file is Trade Republic's: a new one only while its plugin is enabled.
	if err := s.requireBroker(BrokerTradeRepublic); err != nil {
		return Account{}, err
	}
	a, created, err := ensureAccount(ctx, tx, sc, newAccount{broker: BrokerTradeRepublic, label: "Trade Republic", domestic: true})
	if err != nil {
		return Account{}, err
	}
	if created {
		err = s.publish(ctx, tx, KindAccountUpdated, SubjectAccount, a.ID, a.OwnerID, a.HouseholdID, a.Visibility, "user", nil)
	}
	return a, err
}

// ImportTRCSV parses and stores a Trade Republic Transaktionsexport at once: the traderepublic
// plugin reads the file (its BrokerSource.Statement), invest stores the batch.
func (s *Service) ImportTRCSV(ctx context.Context, sc scope.Scope, f ImportFile) (Import, error) {
	read, err := s.statementReader(BrokerTradeRepublic)
	if err != nil {
		return Import{}, err
	}
	b, err := read(f.Data)
	if err != nil {
		return Import{}, err
	}
	if b, err = skipEvents(b, f.SkipRows); err != nil {
		return Import{}, err
	}
	var out Import
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		a, err := s.resolveFileAccount(ctx, tx, sc, f.AccountID)
		if err != nil {
			return err
		}
		id, err := insertImport(ctx, tx, sc, a.Visibility, &a.ID, SourceTRCSV, ImportRunning, f.Filename, nil)
		if err != nil {
			return err
		}
		res, err := s.apply(ctx, tx, sc, a, b, id, SourceTRCSV, nil, "user")
		if err != nil {
			return err
		}
		res.status, res.account = ImportDone, &a
		if err := s.finish(ctx, tx, sc, id, a.Visibility, res, "user"); err != nil {
			return err
		}
		out, err = getImport(ctx, tx, id)
		return err
	})
	return out, err
}

// ImportPDF stores a broker PDF as a document and queues its extraction.
func (s *Service) ImportPDF(ctx context.Context, sc scope.Scope, f ImportFile) (Import, error) {
	if s.docs == nil {
		return Import{}, ErrNoDocument
	}
	if http.DetectContentType(f.Data) != "application/pdf" {
		return Import{}, fmt.Errorf("%w: not a PDF", ErrBadFile)
	}
	if f.Broker == BrokerEquatePlus {
		if err := s.requireBroker(BrokerEquatePlus); err != nil {
			return Import{}, err
		}
	}
	// A Computershare «Confirmation of transfer» is read from its text layer and booked at once.
	if read, err := s.planReader(BrokerEquatePlus); err == nil && (f.Broker == "" || f.Broker == BrokerEquatePlus) {
		if t, ok, err := read.ReadConfirmation(s.pdfTexts(ctx, f.Data)); ok {
			if err != nil {
				return Import{}, err
			}
			return s.importPlanConfirmation(ctx, sc, f, t)
		}
	}
	// Resolve the account first (and its visibility), then store the document outside the
	// transaction: the documents module runs its own.
	var a Account
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if f.Broker == BrokerEquatePlus {
			a, err = s.resolveEquatePlusAccount(ctx, tx, sc, f)
		} else {
			a, err = s.resolveFileAccount(ctx, tx, sc, f.AccountID)
		}
		return err
	})
	if err != nil {
		return Import{}, err
	}
	docID, err := s.docs.StoreBrokerFile(ctx, sc, BrokerFile{Filename: f.Filename, Data: f.Data, Visibility: a.Visibility})
	if err != nil {
		return Import{}, err
	}
	var out Import
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		id, err := insertImport(ctx, tx, sc, a.Visibility, &a.ID, SourcePDF, ImportQueued, f.Filename, &docID)
		if err != nil {
			return err
		}
		if _, err := s.jobs.InsertTx(ctx, tx, PDFArgs{ScopedArgs: jobs.Scoped(sc), ImportID: id}, nil); err != nil {
			return err
		}
		out, err = getImport(ctx, tx, id)
		return err
	})
	return out, err
}

// ---- applying a batch ----

// apply stores a batch in the account idempotently, refreshes the derived positions and publishes
// what changed. Everything happens in tx, in the account owner's scope.
func (s *Service) apply(ctx context.Context, tx pgx.Tx, sc scope.Scope, a Account, b Batch, importID uuid.UUID,
	source Source, doc *uuid.UUID, origin string) (importResult, error) {
	res := importResult{skipped: b.Skipped}
	instIDs := map[string]uuid.UUID{}
	for isin, info := range b.Instruments {
		if !ValidISIN(isin) {
			continue
		}
		id, err := upsertInstrument(ctx, tx, sc, info)
		if err != nil {
			return res, err
		}
		instIDs[isin] = id
	}
	for _, e := range b.Events {
		var inst *uuid.UUID
		if e.ISIN != "" {
			id, ok := instIDs[e.ISIN]
			if !ok {
				res.skipped++
				continue
			}
			inst = &id
		}
		if source == SourcePDF && doc != nil {
			matched, err := enrichFromDocument(ctx, tx, a.ID, inst, e, *doc)
			if err != nil {
				return res, err
			}
			if matched {
				res.duplicates++
				continue
			}
		}
		_, ok, err := insertEvent(ctx, tx, insertEventArgs{sc: sc, account: a, instrument: inst, importID: importID,
			documentID: doc, source: source, e: e})
		if err != nil {
			return res, err
		}
		if ok {
			res.added++
		} else {
			res.duplicates++
		}
	}
	for _, p := range b.Prices {
		id, ok := instIDs[p.ISIN]
		if !ok {
			continue
		}
		if err := upsertPrice(ctx, tx, sc, id, scope.Private, p.AsOf, p.PriceEUR, SourceIBKR); err != nil {
			return res, err
		}
	}
	if err := syncInstrumentVisibility(ctx, tx); err != nil {
		return res, err
	}
	if err := s.refreshPositions(ctx, tx, sc, a, origin); err != nil {
		return res, err
	}
	if err := touchAccountImport(ctx, tx, a.ID, s.clock.Now()); err != nil {
		return res, err
	}
	if res.added > 0 {
		if err := s.publish(ctx, tx, KindEventsImported, SubjectAccount, a.ID, a.OwnerID, a.HouseholdID, a.Visibility, origin,
			map[string]string{"import_id": importID.String(), "source": string(source)}); err != nil {
			return res, err
		}
	}
	return res, nil
}

// refreshPositions replays the account and stores its positions, publishing quantity changes.
func (s *Service) refreshPositions(ctx context.Context, tx pgx.Tx, sc scope.Scope, a Account, origin string) error {
	l, err := s.replay(ctx, tx, a)
	if err != nil {
		return err
	}
	changes, err := replacePositions(ctx, tx, sc, a, l.Positions())
	if err != nil {
		return err
	}
	if err := syncInstrumentVisibility(ctx, tx); err != nil {
		return err
	}
	for _, c := range changes {
		if err := s.publish(ctx, tx, KindPositionChanged, SubjectPosition, c.id, a.OwnerID, a.HouseholdID, a.Visibility, origin,
			map[string]string{"account_id": a.ID.String(), "instrument_id": c.instrument.String()}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) replay(ctx context.Context, tx pgx.Tx, a Account) (*Ledger, error) {
	evs, err := accountEvents(ctx, tx, a.ID)
	if err != nil {
		return nil, err
	}
	seen := map[uuid.UUID]bool{}
	var ids []uuid.UUID
	for _, e := range evs {
		if e.Instrument != nil && !seen[e.Instrument.ID] {
			seen[e.Instrument.ID] = true
			ids = append(ids, e.Instrument.ID)
		}
	}
	prices, err := loadPrices(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	return Replay(a, evs, prices, s.clock.Now()), nil
}

// finish records an import's result and tells the UI.
func (s *Service) finish(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, v scope.Visibility, r importResult, origin string) error {
	if err := finishImport(ctx, tx, id, r, s.clock.Now()); err != nil {
		return err
	}
	if r.account != nil {
		v = r.account.Visibility
	}
	return s.publish(ctx, tx, KindImportFinished, SubjectImport, id, sc.UserID, sc.HouseholdID, v, origin,
		map[string]string{"status": string(r.status)})
}

// ---- IBKR connection ----

// tokenPattern accepts IBKR Flex tokens (digits, currently 24-25) with room for format changes.
var (
	tokenPattern   = regexp.MustCompile(`^[A-Za-z0-9]{10,64}$`)
	queryIDPattern = regexp.MustCompile(`^[0-9]{1,20}$`)
)

func tokenAD(id, owner uuid.UUID) crypto.AD {
	return crypto.AD{Table: "ibkr_connections", RowID: id.String(), OwnerID: owner, Purpose: "flex_token"}
}

// ---- instruments ----

// ClassifyInstrument sets a security's kind and fund category (owner only); imports never
// overwrite it afterwards.
func (s *Service) ClassifyInstrument(ctx context.Context, sc scope.Scope, id uuid.UUID, kind InstrumentKind, cat FundCategory) (Instrument, error) {
	if !kind.Valid() || (cat != "" && (!cat.Valid() || !kind.IsFund())) || (kind.IsFund() && cat == "") {
		return Instrument{}, fmt.Errorf("%w: a fund needs its category, other kinds none", ErrInvalid)
	}
	var out Instrument
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		in, err := getInstrument(ctx, tx, id)
		if err != nil {
			return err
		}
		if in.OwnerID != sc.UserID {
			return ErrForbidden
		}
		if err := classifyInstrument(ctx, tx, id, kind, cat); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, KindInstrumentUpdated, SubjectInstrument, id, sc.UserID, sc.HouseholdID, in.Visibility, "user", nil); err != nil {
			return err
		}
		out, err = getInstrument(ctx, tx, id)
		return err
	})
	return out, err
}

// SetPrice records a unit price in EUR on a day (owner only), e.g. the year-start and year-end
// prices the Vorabpauschale needs, and revalues the caller's positions.
func (s *Service) SetPrice(ctx context.Context, sc scope.Scope, id uuid.UUID, asOf time.Time, price decimal.Decimal) error {
	if !price.IsPositive() || asOf.IsZero() || asOf.After(s.clock.Now()) {
		return fmt.Errorf("%w: price and date", ErrInvalid)
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		in, err := getInstrument(ctx, tx, id)
		if err != nil {
			return err
		}
		if in.OwnerID != sc.UserID {
			return ErrForbidden
		}
		if err := upsertPrice(ctx, tx, sc, id, in.Visibility, asOf, price, SourceManual); err != nil {
			return err
		}
		accounts, err := listAccounts(ctx, tx, ListMine)
		if err != nil {
			return err
		}
		for _, a := range accounts {
			if err := s.refreshPositions(ctx, tx, sc, a, "user"); err != nil {
				return err
			}
		}
		return s.publish(ctx, tx, KindInstrumentUpdated, SubjectInstrument, id, sc.UserID, sc.HouseholdID, in.Visibility, "user", nil)
	})
}

// ConfirmTaxStatement marks an extracted Jahressteuerbescheinigung as checked by its owner.
func (s *Service) ConfirmTaxStatement(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		owner, vis, err := statementOwner(ctx, tx, id)
		if err != nil {
			return err
		}
		if owner != sc.UserID {
			return ErrForbidden
		}
		if err := confirmTaxStatement(ctx, tx, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, KindTaxStatementStored, SubjectTaxStatement, id, owner, sc.HouseholdID, vis, "user", nil)
	})
}
