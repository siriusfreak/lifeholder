package identity

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/identity/api"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Shell preferences (research3 backlog 23): the modules each member
// pinned to «Избранное» or hid from the sidebar, so the second spouse sees a short, personal
// navigation. The row is private (CHECK visibility = 'private'): the other member never sees it.

// ShellPrefs are one member's shell preferences.
// «/» is the decision queue for everyone (stage 2): the landing choice is gone, its column
// (user_prefs.landing) is no longer read or written.
type ShellPrefs struct {
	Pinned []string
	Hidden []string
	// Saved is false until the member saved them once (defaults until then).
	Saved bool
}

// DefaultShellPrefs apply until the member saves their own.
func DefaultShellPrefs() ShellPrefs {
	return ShellPrefs{Pinned: []string{}, Hidden: []string{}}
}

const maxShellModules = 64

var moduleIDRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

// cleanModules validates ids and drops duplicates, keeping the first position.
func cleanModules(field string, ids []string) ([]string, error) {
	if len(ids) > maxShellModules {
		return nil, &ValidationError{Fields: []FieldError{{Field: field, Message: "too many modules"}}}
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !moduleIDRe.MatchString(id) {
			return nil, &ValidationError{Fields: []FieldError{{Field: field, Message: "invalid module id"}}}
		}
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, nil
}

// ShellPrefs returns the caller's shell preferences (defaults when none were saved).
func (s *Service) ShellPrefs(ctx context.Context, sc scope.Scope) (ShellPrefs, error) {
	out := DefaultShellPrefs()
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT pinned, hidden FROM user_prefs WHERE owner_id = lh_user_id()`).
			Scan(&out.Pinned, &out.Hidden)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		out.Saved = err == nil
		return err
	})
	return out, err
}

// SaveShellPrefs replaces the caller's shell preferences. A module both pinned and hidden stays
// pinned (the person just chose it), so it is dropped from hidden.
func (s *Service) SaveShellPrefs(ctx context.Context, sc scope.Scope, p ShellPrefs) (ShellPrefs, error) {
	var err error
	if p.Pinned, err = cleanModules("pinned", p.Pinned); err != nil {
		return ShellPrefs{}, err
	}
	if p.Hidden, err = cleanModules("hidden", p.Hidden); err != nil {
		return ShellPrefs{}, err
	}
	p.Hidden = slices.DeleteFunc(p.Hidden, func(id string) bool { return slices.Contains(p.Pinned, id) })
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO user_prefs (owner_id, household_id, pinned, hidden)
			VALUES (lh_user_id(), lh_household_id(), $1, $2)
			ON CONFLICT (owner_id) DO UPDATE SET pinned = EXCLUDED.pinned, hidden = EXCLUDED.hidden`, p.Pinned, p.Hidden)
		return err
	})
	p.Saved = err == nil
	return p, err
}

// ShellPrefsStore is the part of Service the prefs endpoints need (a Profiles fake without it
// answers 501).
type ShellPrefsStore interface {
	ShellPrefs(ctx context.Context, s scope.Scope) (ShellPrefs, error)
	SaveShellPrefs(ctx context.Context, s scope.Scope, p ShellPrefs) (ShellPrefs, error)
}

func toAPIShellPrefs(p ShellPrefs) api.ShellPrefs {
	return api.ShellPrefs{Pinned: p.Pinned, Hidden: p.Hidden, Saved: p.Saved}
}

func (s *Server) prefsStore() (ShellPrefsStore, bool) {
	st, ok := s.profiles.(ShellPrefsStore)
	return st, ok
}

// GetShellPrefs implements api.StrictServerInterface.
func (s *Server) GetShellPrefs(ctx context.Context, _ api.GetShellPrefsRequestObject) (api.GetShellPrefsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.GetShellPrefsdefaultApplicationProblemPlusJSONResponse{StatusCode: http.StatusUnauthorized, Body: problem(http.StatusUnauthorized, "unauthenticated", "")}, nil
	}
	st, ok := s.prefsStore()
	if !ok {
		return api.GetShellPrefsdefaultApplicationProblemPlusJSONResponse{StatusCode: http.StatusNotImplemented, Body: problem(http.StatusNotImplemented, "not_implemented", "")}, nil
	}
	p, err := st.ShellPrefs(ctx, sc)
	if err != nil {
		return nil, err
	}
	return api.GetShellPrefs200JSONResponse(toAPIShellPrefs(p)), nil
}

// SaveShellPrefs implements api.StrictServerInterface.
func (s *Server) SaveShellPrefs(ctx context.Context, req api.SaveShellPrefsRequestObject) (api.SaveShellPrefsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return api.SaveShellPrefsdefaultApplicationProblemPlusJSONResponse{StatusCode: http.StatusUnauthorized, Body: problem(http.StatusUnauthorized, "unauthenticated", "")}, nil
	}
	st, ok := s.prefsStore()
	if !ok {
		return api.SaveShellPrefsdefaultApplicationProblemPlusJSONResponse{StatusCode: http.StatusNotImplemented, Body: problem(http.StatusNotImplemented, "not_implemented", "")}, nil
	}
	if req.Body == nil {
		return api.SaveShellPrefsdefaultApplicationProblemPlusJSONResponse{StatusCode: http.StatusBadRequest, Body: problem(http.StatusBadRequest, "bad_request", "body")}, nil
	}
	in := ShellPrefs{Pinned: []string{}, Hidden: []string{}}
	for _, id := range req.Body.Pinned {
		in.Pinned = append(in.Pinned, string(id))
	}
	for _, id := range req.Body.Hidden {
		in.Hidden = append(in.Hidden, string(id))
	}
	p, err := st.SaveShellPrefs(ctx, sc, in)
	if status, body, ok := updateProblem(err); ok {
		return api.SaveShellPrefsdefaultApplicationProblemPlusJSONResponse{StatusCode: status, Body: body}, nil
	}
	if err != nil {
		return nil, err
	}
	return api.SaveShellPrefs200JSONResponse(toAPIShellPrefs(p)), nil
}
