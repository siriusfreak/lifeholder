package inventory

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contents"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB runs work in the caller's scope.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the daily fan-out.
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Inserter enqueues a job inside a transaction.
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// JobClient enqueues single jobs and fan-out batches.
type JobClient interface {
	Inserter
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

// Tasks creates and closes the module's to-dos (tasks/port).
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// Event kinds and subjects.
const (
	KindItemChanged    = "inventory.item_changed"
	KindHausratChanged = "inventory.hausrat_changed"

	SubjectItem    = "inventory_item"
	SubjectHausrat = "inventory_hausrat"
)

// KindSpecs declares the module's events.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindItemChanged, SubjectKind: SubjectItem,
			Description: "an inventory item was added, edited, shared, deleted or got an attachment (item's visibility)"},
		{Kind: KindHausratChanged, SubjectKind: SubjectHausrat,
			Description: "the household's Hausrat policy data or a member's private-items opt-in changed (household)"},
	}
}

// Service holds the use cases.
type Service struct {
	db        ModuleDB
	publisher events.Publisher
	jobs      JobClient
	src       Sources
	tasks     Tasks
	contents  regimes.Resolver[contents.Check]
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
}

// today is the household day as a UTC date.
func (s *Service) today() time.Time { return civil(s.clock.Now().In(s.loc)) }

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, kind, subject string, id uuid.UUID, v scope.Visibility) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: subject, SubjectID: id, OwnerID: sc.UserID,
		HouseholdID: sc.HouseholdID, Visibility: v, Origin: "user"})
}

// ---- items ----

// ItemList is the inventory as the caller sees it.
type ItemList struct {
	Items     []Item
	Rooms     []string
	Count     int
	Total     decimal.Decimal
	Valuables decimal.Decimal
	Unvalued  int
}

func withAttachments(ctx context.Context, tx pgx.Tx, items []Item) error {
	ids := make([]uuid.UUID, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	att, err := listAttachments(ctx, tx, ids)
	if err != nil {
		return err
	}
	for i := range items {
		items[i].Attachments = att[items[i].ID]
	}
	return nil
}

// List returns the visible items (gone ones only with withGone) and their sums.
func (s *Service) List(ctx context.Context, sc scope.Scope, withGone bool) (ItemList, error) {
	var out ItemList
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		items, err := listItems(ctx, tx, true, nil)
		if err != nil {
			return err
		}
		rooms := map[string]bool{}
		for _, it := range items {
			if it.Room != "" {
				rooms[it.Room] = true
			}
			if it.Gone() {
				if withGone {
					out.Items = append(out.Items, it)
				}
				continue
			}
			out.Items = append(out.Items, it)
			out.Count++
			out.Total = out.Total.Add(it.Total())
			if it.Valuable {
				out.Valuables = out.Valuables.Add(it.Total())
			}
			if !it.Valued() {
				out.Unvalued++
			}
		}
		for r := range rooms {
			out.Rooms = append(out.Rooms, r)
		}
		slices.SortFunc(out.Rooms, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
		return withAttachments(ctx, tx, out.Items)
	})
	return out, err
}

// Get returns one visible item with its attachments.
func (s *Service) Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (Item, error) {
	var it Item
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if it, err = getItem(ctx, tx, id, false); err != nil {
			return err
		}
		items := []Item{it}
		err = withAttachments(ctx, tx, items)
		it = items[0]
		return err
	})
	return it, err
}

// afterItems keeps the caller's opted-in private amounts current, queues the household's check and
// tells the clients.
func (s *Service) afterItems(ctx context.Context, tx pgx.Tx, sc scope.Scope, changed map[uuid.UUID]scope.Visibility) error {
	if err := refreshOwnShare(ctx, tx); err != nil {
		return err
	}
	if err := s.queueHausratCheck(ctx, tx, sc); err != nil {
		return err
	}
	for id, v := range changed {
		if err := s.publish(ctx, tx, sc, KindItemChanged, SubjectItem, id, v); err != nil {
			return err
		}
	}
	return nil
}

// queueHausratCheck queues the check of the household's settings owner (who holds the to-do),
// debounced so a burst of edits makes one run.
func (s *Service) queueHausratCheck(ctx context.Context, tx pgx.Tx, sc scope.Scope) error {
	set, err := getHausrat(ctx, tx, false)
	if err != nil || !set.Configured {
		return err
	}
	o := CheckArgs{}.InsertOpts()
	o.ScheduledAt = s.clock.Now().Add(checkDebounce)
	return queueCheck(ctx, s.jobs, tx, scope.Scope{UserID: set.OwnerID, HouseholdID: sc.HouseholdID}, &o)
}

// Create adds an item by hand.
func (s *Service) Create(ctx context.Context, sc scope.Scope, in ItemInput) (Item, error) {
	in, err := in.normalize()
	if err != nil {
		return Item{}, err
	}
	it := Item{Visibility: in.Visibility, SourceKind: SourceManual}
	in.apply(&it)
	var id uuid.UUID
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if id, _, err = insertItem(ctx, tx, sc, it); err != nil {
			return err
		}
		return s.afterItems(ctx, tx, sc, map[uuid.UUID]scope.Visibility{id: it.Visibility})
	})
	if err != nil {
		return Item{}, err
	}
	return s.Get(ctx, sc, id)
}

// Update replaces an item's fields (the owner, or either member on a household item).
func (s *Service) Update(ctx context.Context, sc scope.Scope, id uuid.UUID, in ItemInput) (Item, error) {
	in, err := in.normalize()
	if err != nil {
		return Item{}, err
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		it, err := getItem(ctx, tx, id, true)
		if err != nil {
			return err
		}
		in.apply(&it)
		if err := updateItem(ctx, tx, it); err != nil {
			return err
		}
		return s.afterItems(ctx, tx, sc, map[uuid.UUID]scope.Visibility{id: it.Visibility})
	})
	if err != nil {
		return Item{}, err
	}
	return s.Get(ctx, sc, id)
}

// Delete removes an item (owner only); its documents stay.
func (s *Service) Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		it, err := getItem(ctx, tx, id, false)
		if err != nil {
			return err
		}
		if it.OwnerID != sc.UserID {
			return ErrForbidden
		}
		if _, err := tx.Exec(ctx, `DELETE FROM inventory_items WHERE id = $1`, id); err != nil {
			return err
		}
		return s.afterItems(ctx, tx, sc, map[uuid.UUID]scope.Visibility{id: it.Visibility})
	})
}

// SetVisibility shares an item or makes it private (owner only); the owner's links follow.
func (s *Service) SetVisibility(ctx context.Context, sc scope.Scope, id uuid.UUID, v scope.Visibility) (Item, error) {
	if !v.Valid() {
		return Item{}, fmt.Errorf("%w: visibility", ErrInvalid)
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		it, err := getItem(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if it.OwnerID != sc.UserID {
			return ErrForbidden
		}
		if it.Visibility == v {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE inventory_items SET visibility = $2 WHERE id = $1`, id, string(v)); err != nil {
			return err
		}
		if err := syncAttachmentVisibility(ctx, tx, &id, nil); err != nil {
			return err
		}
		// Both sides learn of the change: the spouse's view loses (or gains) the item.
		return s.afterItems(ctx, tx, sc, map[uuid.UUID]scope.Visibility{id: scope.Household})
	})
	if err != nil {
		return Item{}, err
	}
	return s.Get(ctx, sc, id)
}

// AddAttachment links a visible document to a visible item.
func (s *Service) AddAttachment(ctx context.Context, sc scope.Scope, id, docID uuid.UUID, role string) (Item, error) {
	if !slices.Contains(attachmentRoles, role) {
		return Item{}, fmt.Errorf("%w: role", ErrInvalid)
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		it, err := getItem(ctx, tx, id, false)
		if err != nil {
			return err
		}
		if err := insertAttachment(ctx, tx, sc, id, docID, role, false); err != nil {
			return err
		}
		return s.publish(ctx, tx, sc, KindItemChanged, SubjectItem, id, it.Visibility)
	})
	if err != nil {
		return Item{}, err
	}
	return s.Get(ctx, sc, id)
}

// DeleteAttachment unlinks a document (whoever linked it).
func (s *Service) DeleteAttachment(ctx context.Context, sc scope.Scope, id, attID uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		it, err := getItem(ctx, tx, id, false)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM inventory_attachments WHERE id = $1 AND item_id = $2`, attID, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM inventory_attachments WHERE id = $1 AND item_id = $2`, attID, id).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return ErrForbidden
			}
			return ErrNotFound
		}
		return s.publish(ctx, tx, sc, KindItemChanged, SubjectItem, id, it.Visibility)
	})
}

// ---- candidates and import ----

// candidateYears is how far back the purchases go (the Hausrat value of older things still counts).
const candidateYears = 6

// Candidates lists purchases not in the inventory yet, priced at least min per piece.
func (s *Service) Candidates(ctx context.Context, sc scope.Scope, min decimal.Decimal) ([]Candidate, error) {
	today := s.today()
	since := today.AddDate(-candidateYears, 0, 0)
	var purchases []SourcePurchase
	var orders []SourceOrder
	var receipts []SourceReceipt
	var err error
	if s.src.Purchases != nil {
		if purchases, err = s.src.Purchases.InventoryPurchases(ctx, sc, since.Year()); err != nil {
			return nil, fmt.Errorf("inventory: purchases: %w", err)
		}
	}
	if s.src.Orders != nil {
		if orders, err = s.src.Orders.InventoryOrders(ctx, sc); err != nil {
			return nil, fmt.Errorf("inventory: orders: %w", err)
		}
	}
	if s.src.Receipts != nil {
		if receipts, err = s.src.Receipts.InventoryReceipts(ctx, sc, since); err != nil {
			return nil, fmt.Errorf("inventory: receipts: %w", err)
		}
	}
	var have map[string]bool
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		have, err = sourceKeys(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return buildCandidates(purchases, orders, receipts, have, min), nil
}

// ImportChoice is one candidate to take over.
type ImportChoice struct {
	Key        string
	Visibility scope.Visibility // "" = the source's
	Room       string
}

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// itemFrom builds the item a candidate becomes.
func itemFrom(c Candidate, ch ImportChoice) Item {
	it := Item{Visibility: c.Visibility, Name: truncate(c.Name, 200), Room: truncate(strings.TrimSpace(ch.Room), 60),
		Category: c.Category, Valuable: c.Category.DefaultValuable(), Quantity: c.Quantity, Merchant: truncate(c.Merchant, 200),
		PurchasedOn: c.Day, PurchasePrice: c.Price, WarrantyUntil: c.WarrantyUntil, GarantieUntil: c.GarantieUntil,
		SourceKind: c.Kind, SourceKey: c.Key, OrderID: c.OrderID, OrderMailID: c.OrderMailID}
	id := c.SourceID
	it.SourceID = &id
	if !it.Category.Valid() {
		it.Category = "other"
	}
	if it.Quantity < 1 {
		it.Quantity = 1
	}
	if it.WarrantyUntil != nil || it.GarantieUntil != nil {
		it.WarrantySource = WarrantyFromOrder
	}
	if ch.Visibility.Valid() {
		it.Visibility = ch.Visibility
	}
	return it
}

// Import takes candidates over: one item per source in the household (a source already in, or
// gone from the candidates, is skipped), with the purchase's receipts linked.
func (s *Service) Import(ctx context.Context, sc scope.Scope, choices []ImportChoice) (created, skipped int, err error) {
	if len(choices) == 0 || len(choices) > 200 {
		return 0, 0, fmt.Errorf("%w: items", ErrInvalid)
	}
	cands, err := s.Candidates(ctx, sc, decimal.Zero)
	if err != nil {
		return 0, 0, err
	}
	byKey := make(map[string]Candidate, len(cands))
	for _, c := range cands {
		byKey[c.Key] = c
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		changed := map[uuid.UUID]scope.Visibility{}
		seen := map[string]bool{}
		for _, ch := range choices {
			c, ok := byKey[ch.Key]
			if !ok || seen[ch.Key] {
				skipped++
				continue
			}
			seen[ch.Key] = true
			if c.OwnerID != sc.UserID {
				// The spouse's shared purchase stays shared: taking it over privately would hide it from
				// its owner and from the household sums (the source is in once per household).
				ch.Visibility = ""
			}
			it := itemFrom(c, ch)
			id, inserted, err := insertItem(ctx, tx, sc, it)
			if err != nil {
				return err
			}
			if !inserted {
				skipped++
				continue
			}
			created++
			changed[id] = it.Visibility
			for _, d := range c.DocumentIDs {
				if err := insertAttachment(ctx, tx, sc, id, d, "receipt", true); err != nil && !errors.Is(err, ErrNotFound) {
					return err
				}
			}
		}
		return s.afterItems(ctx, tx, sc, changed)
	})
	if err != nil {
		return 0, 0, err
	}
	return created, skipped, nil
}
