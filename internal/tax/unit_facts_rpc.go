package tax

import (
	"context"
	"net/http"

	"google.golang.org/protobuf/types/known/timestamppb"

	taxv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The opt-in of unit facts (unit_facts.go) is only lifeholder.tax.v1's: it has no view of
// api/tax.yaml, as GetTaxCatalogue has none.

// unitSharingUseCases are the opt-in's use cases (Service.UnitSharing, SetUnitSharing).
type unitSharingUseCases interface {
	UnitSharing(ctx context.Context, sc scope.Scope, year int) (UnitSharing, error)
	SetUnitSharing(ctx context.Context, sc scope.Scope, year int, shared bool) (UnitSharing, error)
}

var _ unitSharingUseCases = (*Service)(nil)

func (r TaxRPC) unitSharing(ctx context.Context) (unitSharingUseCases, scope.Scope, error) {
	uc, ok := r.v.uc.(unitSharingUseCases)
	if !ok {
		return nil, scope.Scope{}, rpcError(problemErr(problem{http.StatusNotImplemented,
			apicommon.NewProblem(http.StatusNotImplemented, "not_implemented", "")}))
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, scope.Scope{}, rpcError(err)
	}
	return uc, sc, nil
}

// GetTaxUnitSharing implements taxv1connect.TaxServiceHandler.
func (r TaxRPC) GetTaxUnitSharing(ctx context.Context, req *taxv1.GetTaxUnitSharingRequest) (*taxv1.GetTaxUnitSharingResponse, error) {
	uc, sc, err := r.unitSharing(ctx)
	if err != nil {
		return nil, err
	}
	sh, err := uc.UnitSharing(ctx, sc, int(req.GetYear()))
	if err != nil {
		return nil, rpcError(err)
	}
	return &taxv1.GetTaxUnitSharingResponse{Sharing: unitSharingToProto(sh)}, nil
}

// UpdateTaxUnitSharing implements taxv1connect.TaxServiceHandler.
func (r TaxRPC) UpdateTaxUnitSharing(ctx context.Context, req *taxv1.UpdateTaxUnitSharingRequest) (*taxv1.UpdateTaxUnitSharingResponse, error) {
	uc, sc, err := r.unitSharing(ctx)
	if err != nil {
		return nil, err
	}
	sh, err := uc.SetUnitSharing(ctx, sc, int(req.GetYear()), req.GetShared())
	if err != nil {
		return nil, rpcError(err)
	}
	return &taxv1.UpdateTaxUnitSharingResponse{Sharing: unitSharingToProto(sh)}, nil
}

func unitSharingToProto(sh UnitSharing) *taxv1.TaxUnitSharing {
	out := &taxv1.TaxUnitSharing{Year: int32(sh.Year), Available: sh.Available, UnitKind: sh.UnitKind,
		NeededFacts: append([]string{}, sh.Needed...)}
	for _, m := range sh.Members {
		pm := &taxv1.TaxUnitSharingMember{PersonId: m.PersonID.String(), UserId: m.UserID.String(), DisplayName: m.DisplayName,
			Role: m.Role, Me: m.Me, Shared: m.Shared}
		if m.SharedAt != nil {
			pm.SharedAt = timestamppb.New(*m.SharedAt)
		}
		if m.ComputedAt != nil {
			pm.ComputedAt = timestamppb.New(*m.ComputedAt)
		}
		out.Members = append(out.Members, pm)
	}
	return out
}
