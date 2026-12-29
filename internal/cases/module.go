package cases

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/cases/v1/casesv1connect"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Deps are the ports the module is built from.
type Deps struct {
	DB        DB
	Publisher events.Publisher
	// Refs resolves items' records in the viewer's scope (refs.Registry, late-bound in main).
	Refs     RefResolver
	Sources  Sources
	Tasks    Tasks
	Clock    clock.Clock
	Location *time.Location
	Logger   *slog.Logger
	// Regions resolves the deadline rules of the caller's household (ADR 0005): the due days of
	// the suggested steps. nil: the installation default (region.Default).
	Regions region.Resolver
}

// Module is the cases bounded context.
type Module struct {
	module.Base
	svc    *Service
	logger *slog.Logger
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_cases.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Logger == nil {
		return nil, errors.New("cases: db, publisher and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	return &Module{svc: &Service{db: d.DB, publisher: d.Publisher, refs: d.Refs, src: d.Sources, tasks: d.Tasks,
		regions: d.Regions, clock: d.Clock, loc: d.Location, logger: d.Logger, vocab: newVocab()}, logger: d.Logger}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "cases" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.logger)
}

// RPC implements module.Module: lifeholder.cases.v1 next to /api/cases (ARCH-V2 §7.2: both APIs
// serve until the web app has moved over), and the CasesAgentService (cases_list) on the in-process
// Agent server only; the tool itself is generated (gen/go/lhtools).
func (m *Module) RPC(s *rpc.Servers) {
	NewRPCServer(m.svc).Register(s.Public)
	casesv1connect.RegisterCasesAgentServiceHandler(s.Agent, &AgentServer{svc: m.svc})
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }

// Resolvers implements module.Module: a case as a citation or a task's source.
func (m *Module) Resolvers() []refs.Resolver { return []refs.Resolver{Resolver{}} }

// Resolver turns case ids into links for the viewer; hidden ones are left out by RLS.
type Resolver struct{}

// SubjectKind implements refs.Resolver.
func (Resolver) SubjectKind() string { return SubjectCase }

// Resolve implements refs.Resolver.
func (Resolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, title, visibility FROM cases WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	for rows.Next() {
		var r refs.Ref
		var vis string
		if err := rows.Scan(&r.ID, &r.Title, &vis); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility, r.URL = SubjectCase, scope.Visibility(vis), "/cases?case="+r.ID.String()
		out = append(out, r)
	}
	return out, rows.Err()
}

// followVisibility makes the caller's items of these records private when a record stops being
// household (a household item needs a household record); it never widens an item: sharing a record
// again does not share the entries made private.
func followVisibility(ctx context.Context, tx pgx.Tx, kind string, ids []uuid.UUID, v scope.Visibility) error {
	if v == scope.Household || len(ids) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE case_items SET visibility = 'private'
		WHERE subject_kind = $1 AND subject_id = ANY($2) AND owner_id = lh_user_id() AND visibility = 'household'`, kind, ids)
	return err
}

func dropItems(ctx context.Context, tx pgx.Tx, kind string, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `DELETE FROM case_items WHERE subject_kind = $1 AND subject_id = ANY($2) AND owner_id = lh_user_id()`,
		kind, ids)
	return err
}

// DocumentDerived keeps the caller's case items in step with a document (documents.Derived).
type DocumentDerived struct{}

// SetSubjectVisibility implements documents.Derived.
func (DocumentDerived) SetSubjectVisibility(ctx context.Context, tx pgx.Tx, kind string, id uuid.UUID, v scope.Visibility) error {
	if kind != ItemDocument {
		return nil
	}
	return followVisibility(ctx, tx, ItemDocument, []uuid.UUID{id}, v)
}

// DeleteSubject implements documents.Derived: the deleted document leaves the owner's cases.
func (DocumentDerived) DeleteSubject(ctx context.Context, tx pgx.Tx, kind string, id uuid.UUID) error {
	if kind != ItemDocument {
		return nil
	}
	return dropItems(ctx, tx, ItemDocument, []uuid.UUID{id})
}

// TransactionDerived keeps the caller's case items in step with bookings (finance.Derived).
type TransactionDerived struct{}

// SetSubjectsVisibility implements finance.Derived.
func (TransactionDerived) SetSubjectsVisibility(ctx context.Context, tx pgx.Tx, kind string, ids []uuid.UUID, v scope.Visibility) error {
	if kind != ItemTransaction {
		return nil
	}
	return followVisibility(ctx, tx, ItemTransaction, ids, v)
}

// DeleteSubjects implements finance.Derived.
func (TransactionDerived) DeleteSubjects(ctx context.Context, tx pgx.Tx, kind string, ids []uuid.UUID) error {
	if kind != ItemTransaction {
		return nil
	}
	return dropItems(ctx, tx, ItemTransaction, ids)
}

// CarrierName implements documents.SubjectCarrier (§9.69).
func (DocumentDerived) CarrierName() string { return "cases" }

// CarrySubject implements documents.SubjectCarrier: the owner's hand-made case items of a document
// follow it into a duplex merge (to), instead of being dropped when the source is retired. An item
// whose case already holds to stays (and goes with the source). Returns the moved items with the
// visibility each had before (the undo restores it).
func (DocumentDerived) CarrySubject(ctx context.Context, tx pgx.Tx, kind string, from, to uuid.UUID, v scope.Visibility) (map[uuid.UUID]scope.Visibility, error) {
	if kind != ItemDocument {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `UPDATE case_items c SET subject_id = $2,
			visibility = CASE WHEN $3 = 'private' THEN 'private' ELSE c.visibility END
		FROM case_items o
		WHERE o.id = c.id AND c.subject_kind = $1 AND c.subject_id = $4 AND c.owner_id = lh_user_id() AND c.origin = 'manual'
		  AND NOT EXISTS (SELECT 1 FROM case_items x WHERE x.case_id = c.case_id AND x.owner_id = c.owner_id
		                  AND x.subject_kind = $1 AND x.subject_id = $2)
		RETURNING c.id, o.visibility`, kind, to, string(v), from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]scope.Visibility{}
	for rows.Next() {
		var id uuid.UUID
		var vis string
		if err := rows.Scan(&id, &vis); err != nil {
			return nil, err
		}
		out[id] = scope.Visibility(vis)
	}
	return out, rows.Err()
}

// ReturnSubject implements documents.SubjectCarrier: the carried items go back to to (the undo)
// with the visibility they had before the merge, private when to is.
func (DocumentDerived) ReturnSubject(ctx context.Context, tx pgx.Tx, kind string, items map[uuid.UUID]scope.Visibility, to uuid.UUID, v scope.Visibility) error {
	if kind != ItemDocument || len(items) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(items))
	vis := make([]string, 0, len(items))
	for id, x := range items {
		if x != scope.Household || v != scope.Household {
			x = scope.Private
		}
		ids = append(ids, id)
		vis = append(vis, string(x))
	}
	_, err := tx.Exec(ctx, `UPDATE case_items c SET subject_id = $2, visibility = r.vis
		FROM unnest($1::uuid[], $3::text[]) AS r(id, vis)
		WHERE c.id = r.id AND c.owner_id = lh_user_id() AND c.subject_kind = $4`, ids, to, vis, kind)
	return err
}
