package shipments

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/internal/shipments/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/region"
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

// Event kinds this module publishes. status_changed and delivered are the §9.9 ones rules react to;
// created/updated/deleted keep the UI in sync.
const (
	KindCreated       = "shipment.created"
	KindUpdated       = "shipment.updated"
	KindDeleted       = "shipment.deleted"
	KindStatusChanged = "shipment.status_changed"
	KindDelivered     = "shipment.delivered"
)

// KindSpecs declares the kinds for the event catalog.
func KindSpecs() []events.KindSpec {
	return append([]events.KindSpec{
		{Kind: KindCreated, SubjectKind: SubjectKind, Description: "a parcel is tracked (added by hand or found in mail)"},
		{Kind: KindUpdated, SubjectKind: SubjectKind, Description: "label, carrier or visibility changed"},
		{Kind: KindDeleted, SubjectKind: SubjectKind, Description: "a parcel is no longer tracked"},
		{Kind: KindStatusChanged, SubjectKind: SubjectKind, Description: "a parcel changed status"},
		{Kind: KindDelivered, SubjectKind: SubjectKind, Description: "a parcel was delivered or is ready for pickup"},
	}, purchaseKindSpecs()...)
}

// ServiceConfig tunes polling.
type ServiceConfig struct {
	// PollInterval between two carrier API calls for one active parcel whose status has no
	// cadence of its own (§9.9: 2 h).
	PollInterval time.Duration
	// Cadence is the interval per status (DefaultCadence when nil): a parcel out for delivery is
	// asked hourly, one waiting to be sent every 6 h, so the DHL key's 250 calls a day cover about
	// 30 parcels at once.
	Cadence map[StatusCode]time.Duration
	// Horizon after which a parcel without news is no longer polled (§9.9: 30 days).
	Horizon time.Duration
}

// Defaults of §9.9.
const (
	DefaultPollInterval = 2 * time.Hour
	DefaultHorizon      = 30 * 24 * time.Hour
	// UnknownNumberCutoff: polling stops after a carrier API has said «number unknown» for this
	// long in a row; the expire run closes the parcel later (ExpireUnknownNumber).
	UnknownNumberCutoff = 3 * 24 * time.Hour
	// MailStaleAfter: a parcel first seen in a mail older than this is created closed (expired),
	// so a mail backfill does not reopen history.
	MailStaleAfter = 30 * 24 * time.Hour
)

// DefaultCadence is the poll interval per status.
func DefaultCadence() map[StatusCode]time.Duration {
	return map[StatusCode]time.Duration{
		StatusOutForDelivery: time.Hour,
		StatusInTransit:      3 * time.Hour,
		StatusReadyForPickup: 6 * time.Hour,
		StatusPending:        6 * time.Hour,
		StatusException:      6 * time.Hour,
	}
}

// Service holds the shipment use cases.
type Service struct {
	db        DB
	publisher events.Publisher
	jobs      Inserter
	carriers  Carriers
	clock     clock.Clock
	cfg       ServiceConfig
	logger    *slog.Logger
	// purchases are the sources of orders, returns and refunds (BindPurchases).
	purchases PurchaseSources
	// regions resolves the household's deadline rules (Deps.Regions; nil: the installation default).
	regions region.Resolver
	// contracts is the household's consumer-contract law (Deps.ContractLaw; nil: the EU minimum).
	contracts regimes.Resolver[contractlaw.Law]
	// vocab checks the carriers a write stores (ADR 0002 §3): the module's own until the
	// composition's registry arrives (Module.UseVocabulary).
	vocab *vocab.Holder
}

var _ port.Recorder = (*Service)(nil)

// NewService builds the service.
func NewService(db DB, pub events.Publisher, ins Inserter, carriers Carriers, c clock.Clock, cfg ServiceConfig, logger *slog.Logger) *Service {
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = DefaultPollInterval
	}
	if cfg.Horizon <= 0 {
		cfg.Horizon = DefaultHorizon
	}
	if cfg.Cadence == nil {
		cfg.Cadence = DefaultCadence()
	}
	return &Service{db: db, publisher: pub, jobs: ins, carriers: carriers, clock: c, cfg: cfg, logger: logger,
		vocab: newVocab()}
}

// Now is the service clock's time (days since news in API answers).
func (s *Service) Now() time.Time { return s.clock.Now() }

// Carriers returns the configured carriers.
func (s *Service) Carriers() Carriers { return s.carriers }

// nextCheck is when a parcel should be polled next, or nil when it should not be polled at all:
// mail-only carrier, terminal status, or no news (activeSince: Shipment.LastNews, the mail's date
// for a new parcel) for longer than the horizon.
func (s *Service) nextCheck(c CarrierID, st StatusCode, activeSince, now time.Time) *time.Time {
	if !s.carriers.APITracked(c) || st.Terminal() || now.Sub(activeSince) > s.horizon(c) {
		return nil
	}
	t := now.Add(s.interval(c, st))
	return &t
}

// interval is the poll interval for a parcel of carrier c in status st: the status' cadence, but
// never more often than the carrier allows.
func (s *Service) interval(c CarrierID, st StatusCode) time.Duration {
	d, ok := s.cfg.Cadence[st]
	if !ok || d <= 0 {
		d = s.cfg.PollInterval
	}
	if mp, ok := s.carriers.Get(c).(minPoller); ok {
		d = max(d, mp.MinPollInterval())
	}
	return d
}

// horizon is the polling horizon of carrier c.
func (s *Service) horizon(c CarrierID) time.Duration {
	if h, ok := s.carriers.Get(c).(horizoner); ok && h.PollHorizon() > 0 {
		return min(h.PollHorizon(), s.cfg.Horizon)
	}
	return s.cfg.Horizon
}

// AddInput is a parcel added by hand.
type AddInput struct {
	TrackingNumber string
	Carrier        CarrierID // "" = detect
	Label          string
	Visibility     scope.Visibility // default private
	Shop           string
	OrderRef       string
}

// Add starts tracking a number. created is false when the caller already tracks it at that carrier
// (the existing parcel is returned, nothing is published). A carrier with an API is asked at once.
func (s *Service) Add(ctx context.Context, sc scope.Scope, in AddInput) (Shipment, bool, error) {
	number, ok := NormalizeNumber(in.TrackingNumber)
	if !ok {
		return Shipment{}, false, ErrBadNumber
	}
	carrier := in.Carrier
	if carrier == "" {
		cs := Detect(number, "")
		if len(cs) == 0 {
			return Shipment{}, false, ErrUnknownCarrier
		}
		carrier = cs[0]
	}
	if err := s.checkCarrier(carrier); err != nil {
		return Shipment{}, false, err
	}
	if in.Visibility == "" {
		in.Visibility = scope.Private
	}
	if !in.Visibility.Valid() {
		return Shipment{}, false, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	order, err := orderInput(in.Shop, in.OrderRef)
	if err != nil {
		return Shipment{}, false, err
	}
	now := s.clock.Now()
	var out Shipment
	created := false
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var orderID *uuid.UUID
		if order != nil {
			order.source = SourceManual
			id, err := upsertOrder(ctx, tx, sc, *order)
			if err != nil {
				return err
			}
			orderID = &id
		}
		id, ok, err := insertShipment(ctx, tx, newShipment{scope: sc, visibility: in.Visibility, carrier: carrier,
			number: number, label: cleanLabel(in.Label), orderID: orderID, source: SourceManual,
			nextCheck: s.nextCheck(carrier, StatusPending, now, now)})
		if err != nil {
			return err
		}
		if !ok {
			out, err = getByNumber(ctx, tx, sc.UserID, carrier, number)
			return err
		}
		created = true
		if out, err = getShipment(ctx, tx, id, false); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, out, KindCreated, out.Visibility, "user"); err != nil {
			return err
		}
		if out.NextCheckAt != nil {
			_, err = s.jobs.InsertTx(ctx, tx, TrackArgs{ScopedArgs: jobs.Scoped(sc), ShipmentID: id}, nil)
		}
		return err
	})
	if err != nil {
		return Shipment{}, false, err
	}
	return out, created, nil
}

var orderRefPattern = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._/#-]{0,63}$`)

func orderInput(shop, ref string) (*orderRow, error) {
	shop, ref = strings.TrimSpace(shop), strings.TrimSpace(ref)
	if shop == "" && ref == "" {
		return nil, nil
	}
	key := normalizeShop(shop)
	if key == "" || !orderRefPattern.MatchString(ref) {
		return nil, fmt.Errorf("%w: shop and order number go together", ErrInvalid)
	}
	return &orderRow{shop: key, ref: ref}, nil
}

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sh Shipment, kind string, v scope.Visibility, origin string) error {
	return s.publisher.Publish(ctx, tx, events.Event{
		Kind: kind, SubjectKind: SubjectKind, SubjectID: sh.ID,
		OwnerID: sh.OwnerID, HouseholdID: sh.HouseholdID, Visibility: v, Origin: origin,
	})
}

// List returns one page of parcels visible in sc.
func (s *Service) List(ctx context.Context, sc scope.Scope, f ListFilter) (Page, error) {
	f, err := f.normalize()
	if err != nil {
		return Page{}, err
	}
	after, err := decodeCursor(f.Cursor)
	if err != nil {
		return Page{}, err
	}
	var items []Shipment
	var total int
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if items, err = listShipments(ctx, tx, f, after); err != nil {
			return err
		}
		total, err = countShipments(ctx, tx, f)
		return err
	})
	if err != nil {
		return Page{}, err
	}
	page := Page{Items: items, Total: total}
	if len(items) > f.Limit {
		page.Items = items[:f.Limit]
		last := page.Items[f.Limit-1]
		page.NextCursor = cursor{CreatedAt: last.CreatedAt, ID: last.ID}.encode()
	}
	return page, nil
}

// Get returns one parcel with its history.
func (s *Service) Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (Shipment, error) {
	var sh Shipment
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if sh, err = getShipment(ctx, tx, id, false); err != nil {
			return err
		}
		sh.Events, err = listEvents(ctx, tx, id)
		return err
	})
	return sh, err
}

// Patch changes a parcel; nil fields stay.
type Patch struct {
	Label      *string
	Carrier    *CarrierID
	Visibility *scope.Visibility
}

// Update renames, re-assigns the carrier (a wrong guess for an all-digit number) or re-shares a
// parcel. Only the owner may; the spouse gets ErrForbidden for a shared parcel and ErrNotFound for
// a private one.
func (s *Service) Update(ctx context.Context, sc scope.Scope, id uuid.UUID, p Patch) (Shipment, error) {
	if p.Carrier != nil {
		if err := s.checkCarrier(*p.Carrier); err != nil {
			return Shipment{}, err
		}
	}
	if p.Visibility != nil && !p.Visibility.Valid() {
		return Shipment{}, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	now := s.clock.Now()
	var out Shipment
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		sh, err := s.lockOwned(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		changed, eventVis := false, sh.Visibility
		if p.Label != nil {
			if l := cleanLabel(*p.Label); l != sh.Label {
				if err := setLabel(ctx, tx, id, l); err != nil {
					return err
				}
				changed = true
			}
		}
		requeue := false
		if p.Carrier != nil && *p.Carrier != sh.Carrier {
			next := s.nextCheck(*p.Carrier, sh.Status, sh.LastNews(), now)
			if err := setCarrier(ctx, tx, id, *p.Carrier, next); err != nil {
				return err
			}
			changed, requeue = true, next != nil
		}
		if p.Visibility != nil && *p.Visibility != sh.Visibility {
			if err := setVisibility(ctx, tx, sh, *p.Visibility); err != nil {
				return err
			}
			// Tell the household either way, so the spouse's UI drops a parcel that became private.
			changed, eventVis = true, scope.Household
		}
		if changed {
			if err := s.publish(ctx, tx, sh, KindUpdated, eventVis, "user"); err != nil {
				return err
			}
		}
		if requeue {
			if _, err := s.jobs.InsertTx(ctx, tx, TrackArgs{ScopedArgs: jobs.Scoped(sc), ShipmentID: id}, nil); err != nil {
				return err
			}
		}
		out, err = getShipment(ctx, tx, id, false)
		return err
	})
	if err != nil {
		var pgErr interface{ SQLState() string }
		if errors.As(err, &pgErr) && pgErr.SQLState() == "23505" {
			return Shipment{}, fmt.Errorf("%w: this number is already tracked at that carrier", ErrInvalid)
		}
	}
	return out, err
}

// Delete stops tracking a parcel; its history goes with it.
func (s *Service) Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		sh, err := s.lockOwned(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		if err := deleteShipment(ctx, tx, id); err != nil {
			return err
		}
		return s.publish(ctx, tx, sh, KindDeleted, sh.Visibility, "user")
	})
}

// Refresh queues an immediate carrier check. Only the owner may: the job runs in the owner's scope,
// and the spouse must not be able to start work there.
func (s *Service) Refresh(ctx context.Context, sc scope.Scope, id uuid.UUID) (Shipment, error) {
	var out Shipment
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		sh, err := s.lockOwned(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		out = sh
		if !s.carriers.APITracked(sh.Carrier) {
			return nil
		}
		_, err = s.jobs.InsertTx(ctx, tx, TrackArgs{ScopedArgs: jobs.Scoped(sc), ShipmentID: id}, nil)
		return err
	})
	return out, err
}

func (s *Service) lockOwned(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) (Shipment, error) {
	// Read without a lock first: FOR UPDATE also applies the UPDATE policy (owner only), which
	// would turn the spouse's "not yours" into a misleading "not found" for a shared parcel.
	sh, err := getShipment(ctx, tx, id, false)
	if err != nil {
		return Shipment{}, err
	}
	if sh.OwnerID != sc.UserID {
		return Shipment{}, ErrForbidden
	}
	return getShipment(ctx, tx, id, true)
}

// RecordFromMail implements port.Recorder for the mail module: the parcel (and its order) land in
// the mailbox owner's scope as private rows; a status the mail reports becomes a history entry.
func (s *Service) RecordFromMail(ctx context.Context, sc scope.Scope, m port.MailShipment) (uuid.UUID, error) {
	number, ok := NormalizeNumber(m.TrackingNumber)
	if !ok {
		return uuid.Nil, ErrBadNumber
	}
	carrier := CarrierID(m.Carrier)
	if carrier == "" {
		cs := Detect(number, "")
		if len(cs) == 0 {
			return uuid.Nil, ErrUnknownCarrier
		}
		carrier = cs[0]
	}
	if err := s.checkCarrier(carrier); err != nil {
		return uuid.Nil, err
	}
	status := StatusCode(m.Status)
	if m.Status != "" && !status.Valid() {
		return uuid.Nil, fmt.Errorf("%w: status", ErrInvalid)
	}
	var order *orderRow
	if m.Shop != "" || m.OrderRef != "" {
		o, err := orderInput(m.Shop, m.OrderRef)
		if err != nil {
			return uuid.Nil, err
		}
		o.items, o.total, o.currency, o.source, o.emailID = m.Items, m.Total, m.Currency, SourceMail, m.EmailID
		order = o
	}
	now := s.clock.Now()
	mailAt := now
	if m.At != nil {
		mailAt = *m.At
	}
	// An old mail (a backfill) describes history: the parcel starts closed unless the mail itself
	// says it arrived or went back.
	old := now.Sub(mailAt) > MailStaleAfter && !status.Terminal()
	var id uuid.UUID
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var orderID *uuid.UUID
		if order != nil {
			oid, err := upsertOrder(ctx, tx, sc, *order)
			if err != nil {
				return err
			}
			orderID = &oid
		}
		ns := newShipment{scope: sc, visibility: scope.Private, carrier: carrier, number: number, orderID: orderID,
			source: SourceMail, emailID: m.EmailID, mailAt: &mailAt, nextCheck: s.nextCheck(carrier, StatusPending, mailAt, now)}
		if old {
			ns.status, ns.closed, ns.nextCheck = StatusExpired, ClosedStale, nil
		}
		newID, created, err := insertShipment(ctx, tx, ns)
		if err != nil {
			return err
		}
		var sh Shipment
		if created {
			id = newID
			if sh, err = getShipment(ctx, tx, id, true); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, sh, KindCreated, sh.Visibility, "ingest"); err != nil {
				return err
			}
			if sh.NextCheckAt != nil {
				if _, err := s.jobs.InsertTx(ctx, tx, TrackArgs{ScopedArgs: jobs.Scoped(sc), ShipmentID: id}, nil); err != nil {
					return err
				}
			}
		} else {
			if sh, err = getByNumber(ctx, tx, sc.UserID, carrier, number); err != nil {
				return err
			}
			id = sh.ID
			if err := noteMail(ctx, tx, id, mailAt); err != nil {
				return err
			}
			if sh, err = getShipment(ctx, tx, id, true); err != nil {
				return err
			}
		}
		if status == "" {
			return nil
		}
		return s.apply(ctx, tx, sh, Status{Code: status, Text: m.StatusText, At: &mailAt},
			[]Event{{At: mailAt, Code: status, Description: truncateRunes(m.StatusText, 500)}}, "mail", now)
	})
	return id, err
}

// apply stores a tracking result for a locked parcel: new history entries, the latest status when
// it is not older than what is known, the next poll, and the events. Mail and API results go
// through here alike.
func (s *Service) apply(ctx context.Context, tx pgx.Tx, sh Shipment, st Status, evs []Event, source string, now time.Time) error {
	if _, err := insertEvents(ctx, tx, sh, evs, source); err != nil {
		return err
	}
	latest := sh.LastEventAt
	for _, e := range evs {
		if latest == nil || e.At.After(*latest) {
			at := e.At
			latest = &at
		}
	}
	if st.At != nil && (latest == nil || st.At.After(*latest)) {
		latest = st.At
	}
	// A stale report (an old mail arriving late) must not move the status backwards, nor does an old
	// report reopen a parcel closed for lack of news.
	stale := st.At != nil && sh.LastEventAt != nil && st.At.Before(*sh.LastEventAt)
	// A parcel the expire run closed (an exception for a pickup left too long) moves only on news
	// newer than what it was closed on: the carrier keeps answering the old ready_for_pickup.
	if sh.ClosedReason != ClosedNone && (st.At == nil || (sh.LastEventAt != nil && !st.At.After(*sh.LastEventAt))) {
		stale = true
	}
	reopensOld := sh.Status == StatusExpired && !st.Code.Terminal() && (st.At == nil || now.Sub(*st.At) > MailStaleAfter)
	if stale || reopensOld || !st.Code.Valid() {
		st = Status{Code: sh.Status, Text: sh.StatusText, ETAFrom: sh.ETAFrom, ETATo: sh.ETATo, PickupPoint: sh.PickupPoint}
	}
	if st.Code != StatusReadyForPickup && !(st.Code == StatusException && sh.ClosedReason == ClosedPickupExpired) {
		st.PickupPoint = ""
	}
	// A carrier that reports a status change without any event or time (a lookup by number alone)
	// gets one history entry at the poll: it is news, so last_event_at (and with it the expire
	// rules and the poll horizon) counts from when the change was seen, not from the last mail.
	if source != "mail" && len(evs) == 0 && st.At == nil && st.Code.Valid() && st.Code != sh.Status {
		text := st.Text
		if text == "" {
			text = string(st.Code)
		}
		if _, err := insertEvents(ctx, tx, sh, []Event{{At: now, Code: st.Code, Description: text}}, source); err != nil {
			return err
		}
		if latest == nil || now.After(*latest) {
			latest = &now
		}
	}
	delivered := sh.DeliveredAt
	if st.Code == StatusDelivered && delivered == nil {
		d := now
		switch {
		case st.At != nil:
			d = *st.At
		default:
			// No time on the status (a page of date-only milestones): the newest delivered event's
			// day, not the poll.
			found := false
			for _, e := range evs {
				if e.Code == StatusDelivered && (!found || e.At.After(d)) && !e.At.After(now) {
					d, found = e.At, true
				}
			}
		}
		delivered = &d
	}
	news := sh
	news.LastEventAt = latest
	next := s.nextCheck(sh.Carrier, st.Code, news.LastNews(), now)
	if source == "mail" && sh.NextCheckAt != nil && next != nil {
		next = sh.NextCheckAt // a mail does not postpone the API poll
	}
	// The reason a parcel was closed holds as long as its status does, and so does «no polling».
	closed := sh.ClosedReason
	if st.Code != sh.Status {
		closed = ClosedNone
	}
	if closed != ClosedNone {
		next = nil
	}
	u := trackingUpdate{status: st, lastEventAt: latest, nextCheck: next, deliveredAt: delivered, closed: closed}
	if source != "mail" {
		u.checkedAt, u.clearUnknown = &now, true
	}
	if err := storeTracking(ctx, tx, sh.ID, u); err != nil {
		return err
	}
	if st.Code == sh.Status {
		return nil
	}
	origin := "ingest"
	if err := s.publish(ctx, tx, sh, KindStatusChanged, sh.Visibility, origin); err != nil {
		return err
	}
	if st.Code.Arrived() && !sh.Status.Arrived() {
		return s.publish(ctx, tx, sh, KindDelivered, sh.Visibility, origin)
	}
	return nil
}
