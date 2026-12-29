package subscriptions

import (
	"context"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/subscriptions/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func promoToAPI(v PromoView, sc scope.Scope) api.SubscriptionPromo {
	amount := func(d *decimal.Decimal) *api.Amount {
		if d == nil {
			return nil
		}
		s := d.StringFixed(2)
		return &s
	}
	return api.SubscriptionPromo{Id: v.ID, SubscriptionId: v.SubscriptionID, Source: api.SubscriptionPromoSource(v.Source),
		Status: api.SubscriptionPromoStatus(v.Status), Visibility: apicommon.Visibility(v.Visibility), IsMine: v.OwnerID == sc.UserID,
		PromoUntil: date(v.Until), PromoPrice: amount(v.PromoPrice), RegularPrice: amount(v.RegularPrice),
		YearlyIncrease: amount(v.YearlyIncrease), BonusAmount: amount(v.BonusAmount), BonusExpectedOn: date(v.BonusExpected),
		BonusPaidOn: date(v.BonusPaidOn), JumpOn: date(v.JumpOn), JumpAmount: amount(v.JumpAmount), CancelBy: date(v.CancelBy),
		TermEnd: date(v.TermEnd), CancelAnytime: v.AnyTime}
}

// ListSubscriptionPromos implements api.StrictServerInterface.
func (s *Server) ListSubscriptionPromos(ctx context.Context, req api.ListSubscriptionPromosRequestObject) (api.ListSubscriptionPromosResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var views []PromoView
		if views, err = s.svc.Promos(ctx, sc, req.Id); err == nil {
			out := api.PromoList{Items: make([]api.SubscriptionPromo, 0, len(views))}
			for _, v := range views {
				out.Items = append(out.Items, promoToAPI(v, sc))
			}
			return api.ListSubscriptionPromos200JSONResponse(out), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListSubscriptionPromosdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetSubscriptionPromo implements api.StrictServerInterface.
func (s *Server) SetSubscriptionPromo(ctx context.Context, req api.SetSubscriptionPromoRequestObject) (api.SetSubscriptionPromoResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		b := req.Body
		in := PromoInput{Until: fromDate(b.PromoUntil), BonusExpected: fromDate(b.BonusExpectedOn), Private: b.Private != nil && *b.Private}
		if in.PromoPrice, err = parseOptionalAmount(b.PromoPrice); err == nil {
			if in.RegularPrice, err = parseOptionalAmount(b.RegularPrice); err == nil {
				in.BonusAmount, err = parseOptionalAmount(b.BonusAmount)
			}
		}
		if err == nil {
			var v PromoView
			if v, err = s.svc.SetPromo(ctx, sc, req.Id, in); err == nil {
				return api.SetSubscriptionPromo200JSONResponse(promoToAPI(v, sc)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetSubscriptionPromodefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DismissSubscriptionPromo implements api.StrictServerInterface.
func (s *Server) DismissSubscriptionPromo(ctx context.Context, req api.DismissSubscriptionPromoRequestObject) (api.DismissSubscriptionPromoResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.svc.DismissPromo(ctx, sc, req.Id, req.PromoId); err == nil {
			return api.DismissSubscriptionPromo204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DismissSubscriptionPromodefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
