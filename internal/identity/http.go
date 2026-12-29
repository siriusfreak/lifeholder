package identity

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/identity/api"
	"github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Profiles is the part of Service the HTTP layer needs.
type Profiles interface {
	Me(ctx context.Context, s scope.Scope) (Me, error)
	Update(ctx context.Context, s scope.Scope, p Patch) (Me, error)
	UpdateHousehold(ctx context.Context, s scope.Scope, p HouseholdPatch) (Me, error)
}

// Server implements the generated strict server interface.
type Server struct {
	profiles Profiles
}

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(p Profiles) *Server { return &Server{profiles: p} }

// Mount registers the identity routes under /api on mux, each behind mw.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv api.StrictServerInterface, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

func problem(status int, code, detail string) apicommon.Problem {
	return apicommon.NewProblem(status, code, detail)
}

// GetMe implements api.StrictServerInterface.
func (s *Server) GetMe(ctx context.Context, _ api.GetMeRequestObject) (api.GetMeResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.GetMedefaultApplicationProblemPlusJSONResponse{StatusCode: http.StatusUnauthorized, Body: problem(http.StatusUnauthorized, "unauthenticated", "")}, nil
	}
	me, err := s.profiles.Me(ctx, sc)
	if errors.Is(err, ErrNotFound) {
		return api.GetMedefaultApplicationProblemPlusJSONResponse{StatusCode: http.StatusNotFound, Body: problem(http.StatusNotFound, "not_found", "")}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.GetMe200JSONResponse(toAPI(me)), nil
}

// UpdateMe implements api.StrictServerInterface.
func (s *Server) UpdateMe(ctx context.Context, req api.UpdateMeRequestObject) (api.UpdateMeResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.UpdateMedefaultApplicationProblemPlusJSONResponse{StatusCode: http.StatusUnauthorized, Body: problem(http.StatusUnauthorized, "unauthenticated", "")}, nil
	}
	var p Patch
	if req.Body != nil {
		if req.Body.Locale != nil {
			l := Locale(*req.Body.Locale)
			p.Locale = &l
		}
		p.LocaleTag = req.Body.LocaleTag
		p.DisplayName = req.Body.DisplayName
		p.LLMFallbackPrivate = req.Body.LlmFallbackPrivate
	}
	me, err := s.profiles.Update(ctx, sc, p)
	if status, body, ok := updateProblem(err); ok {
		return api.UpdateMedefaultApplicationProblemPlusJSONResponse{StatusCode: status, Body: body}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.UpdateMe200JSONResponse(toAPI(me)), nil
}

// UpdateHousehold implements api.StrictServerInterface.
func (s *Server) UpdateHousehold(ctx context.Context, req api.UpdateHouseholdRequestObject) (api.UpdateHouseholdResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.UpdateHouseholddefaultApplicationProblemPlusJSONResponse{StatusCode: http.StatusUnauthorized, Body: problem(http.StatusUnauthorized, "unauthenticated", "")}, nil
	}
	var p HouseholdPatch
	if b := req.Body; b != nil {
		if b.HistoryStart != nil {
			d := b.HistoryStart.Time
			p.HistoryStart = &d
		}
		p.Country, p.Region, p.Timezone, p.Currency, p.LocaleDefault = b.Country, b.Region, b.Timezone, b.Currency, b.LocaleDefault
		p.ContentLanguages = b.ContentLanguages
		if b.ConfirmRelationships != nil {
			for _, c := range *b.ConfirmRelationships {
				rc := RelationshipConfirmation{ID: c.Id}
				if c.Kind != nil {
					k := string(*c.Kind)
					rc.Kind = &k
				}
				if c.ValidFrom != nil {
					d := c.ValidFrom.Time
					rc.ValidFrom = &d
				}
				p.ConfirmRelationships = append(p.ConfirmRelationships, rc)
			}
		}
		if a := b.Address; a != nil {
			p.Address = &port.Address{Street: deref(a.Street), PostalCode: deref(a.PostalCode), Locality: deref(a.Locality)}
		}
	}
	me, err := s.profiles.UpdateHousehold(ctx, sc, p)
	if status, body, ok := updateProblem(err); ok {
		return api.UpdateHouseholddefaultApplicationProblemPlusJSONResponse{StatusCode: status, Body: body}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.UpdateHousehold200JSONResponse(toAPI(me)), nil
}

// updateProblem maps the update use cases' known errors to problem responses.
func updateProblem(err error) (int, apicommon.Problem, bool) {
	var verr *ValidationError
	switch {
	case errors.As(err, &verr):
		fields := make([]apicommon.FieldError, len(verr.Fields))
		for i, f := range verr.Fields {
			fields[i] = apicommon.FieldError{Field: f.Field, Message: f.Message}
		}
		return http.StatusUnprocessableEntity, problem(http.StatusUnprocessableEntity, "invalid", "").WithErrors(fields...), true
	case errors.Is(err, ErrNotFound):
		return http.StatusNotFound, problem(http.StatusNotFound, "not_found", ""), true
	case errors.Is(err, ErrOwnerOnly):
		return http.StatusForbidden, problem(http.StatusForbidden, "forbidden", "only the household's owner changes this setting"), true
	}
	return 0, apicommon.Problem{}, false
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func toAPI(me Me) api.Me {
	members := make([]api.Member, len(me.Household.Members))
	for i, m := range me.Household.Members {
		members[i] = api.Member{Id: m.ID, Email: m.Email, DisplayName: m.DisplayName, Role: api.Role(m.Role), IsMe: m.ID == me.ID}
	}
	set := me.Household.Settings
	return api.Me{
		Id:          me.ID,
		Email:       me.Email,
		DisplayName: me.DisplayName,
		Locale:      apicommon.Locale(me.Locale),
		LocaleTag:   string(me.LocaleTag),
		Role:        api.Role(me.Role),
		Household: api.Household{Id: me.Household.ID, Name: me.Household.Name, Members: members,
			HistoryStart: openapi_types.Date{Time: me.Household.HistoryStart},
			Country:      set.Country, Region: set.Region, Timezone: set.Timezone, Currency: set.Currency,
			LocaleDefault: set.LocaleDefault, ContentLanguages: nonNil(set.ContentLanguages),
			Address: api.Address{Street: set.Address.Street, PostalCode: set.Address.PostalCode,
				Locality: set.Address.Locality},
			Persons: personsToAPI(me.Household.Persons, me.Household.Relationships)},

		LlmFallbackPrivate: me.LLMFallbackPrivate,
		EnabledModules:     nonNil(me.EnabledModules),
		Packs:              nonNil(me.Packs),
	}
}

// nonNil keeps an empty list a JSON [] instead of null.
func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// personsToAPI lists the persons, each with the relationships it is the first party of.
func personsToAPI(persons []port.Person, rels []port.Relationship) []api.Person {
	out := make([]api.Person, len(persons))
	for i, p := range persons {
		x := api.Person{Id: p.ID, Kind: p.Kind, DisplayName: p.DisplayName, BirthDate: apiDate(p.BirthDate),
			Relationships: []api.Relationship{}}
		if p.UserID != uuid.Nil {
			id := p.UserID
			x.UserId = &id
		}
		for _, r := range rels {
			if r.PersonA != p.ID {
				continue
			}
			y := api.Relationship{Id: r.ID, Kind: r.Kind, PersonId: r.PersonA, OtherPersonId: r.PersonB,
				ValidFrom: apiDate(r.ValidFrom), ValidTo: apiDate(r.ValidTo), Source: r.Source,
				NeedsConfirmation: r.NeedsConfirmation(), ConfirmedAt: r.ConfirmedAt}
			if r.ConfirmedBy != uuid.Nil {
				by := r.ConfirmedBy
				y.ConfirmedBy = &by
			}
			x.Relationships = append(x.Relationships, y)
		}
		out[i] = x
	}
	return out
}

func apiDate(d *time.Time) *openapi_types.Date {
	if d == nil {
		return nil
	}
	return &openapi_types.Date{Time: *d}
}
