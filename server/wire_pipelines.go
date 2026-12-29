package server

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/pipelines"
	"github.com/siriusfreak/lifeholder/internal/shipments"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wirePipelines builds the rules engine. facts expose subject facts to conditions (one provider per
// subject kind, e.g. newShipmentFacts). newApp binds it to the event catalog and the action
// registry once they exist (Bind) and registers Handler() with the event dispatcher.
// props records propose_rule's proposals like every other agent tool's (toolProposals).
func wirePipelines(d wireDeps, props agenttools.ProposalCreator, facts ...pipelines.SubjectFacts) (*pipelines.Module, error) {
	return pipelines.New(pipelines.Deps{DB: d.Pools.ScopedOnly(), Publisher: d.Publisher, Jobs: d.Jobs, Facts: facts,
		Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger, Proposals: props})
}

// ShipmentGetter is the part of shipments.Service the facts adapter reads.
type ShipmentGetter interface {
	Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (shipments.Shipment, error)
}

// shipmentFacts lets conditions read a parcel's status ("shipment.status == \"ready_for_pickup\"");
// it reads under the rule owner's scope like any other shipments call.
// days_since_event is how many days ago the carrier last reported (0 when it never did): a status
// read from a months-old mail (a re-ingest) is no news.
type shipmentFacts struct {
	svc ShipmentGetter
	now func() time.Time
}

func newShipmentFacts(svc ShipmentGetter) pipelines.SubjectFacts {
	return shipmentFacts{svc: svc, now: time.Now}
}

func (shipmentFacts) SubjectKind() string { return shipments.SubjectKind }

func (shipmentFacts) Fields() pipelines.Fields {
	return pipelines.Fields{"status": pipelines.FieldString, "carrier": pipelines.FieldString,
		"label": pipelines.FieldString, "pickup_point": pipelines.FieldString, "days_since_event": pipelines.FieldInt}
}

func (f shipmentFacts) Facts(ctx context.Context, s scope.Scope, id uuid.UUID) (map[string]any, error) {
	sh, err := f.svc.Get(ctx, s, id)
	if errors.Is(err, shipments.ErrNotFound) {
		return nil, fmt.Errorf("%w: %w", pipelines.ErrNotFound, err)
	}
	if err != nil {
		return nil, err
	}
	days := 0
	if sh.LastEventAt != nil {
		days = max(0, int(f.now().Sub(*sh.LastEventAt).Hours()/24))
	}
	return map[string]any{"status": string(sh.Status), "carrier": sh.Carrier.DisplayName(), "label": sh.Label,
		"pickup_point": sh.PickupPoint, "days_since_event": days}, nil
}
