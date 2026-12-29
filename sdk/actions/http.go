package actions

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Decider is the part of Proposals the HTTP API needs.
type Decider interface {
	List(ctx context.Context, s scope.Scope, f ListFilter) ([]Proposal, error)
	Approve(ctx context.Context, s scope.Scope, id uuid.UUID) (Proposal, error)
	Reject(ctx context.Context, s scope.Scope, id uuid.UUID) (Proposal, error)
	RequestRevert(ctx context.Context, s scope.Scope, id uuid.UUID) error
}

var _ Decider = (*Proposals)(nil)

// ProposalJSON is the API shape of a proposal. Diff is the typed field diff the server built from
// the stored preview (AGENT-FIRST A0.1), summary the agent's own explanation, kept apart from it;
// risk_class, approval and provenance are what the server computed. Result and error are what
// Execute stored (error already redacted).
type ProposalJSON struct {
	ID           uuid.UUID        `json:"id"`
	Kind         string           `json:"kind"`
	Params       json.RawMessage  `json:"params"`
	Origin       Origin           `json:"origin"`
	Summary      string           `json:"summary,omitempty"`
	Diff         []DiffRow        `json:"diff"`
	RiskClass    Risk             `json:"risk_class,omitempty"`
	RiskReasons  []string         `json:"risk_reasons"`
	Approval     Approval         `json:"approval,omitempty"`
	NeedsSecond  bool             `json:"needs_second,omitempty"`
	Provenance   Provenance       `json:"provenance"`
	SessionID    *uuid.UUID       `json:"session_id,omitempty"`
	Status       Status           `json:"status"`
	Visibility   scope.Visibility `json:"visibility"`
	IsMine       bool             `json:"is_mine"`
	Consent      Consent          `json:"consent,omitempty"`
	DecidedByMe  bool             `json:"decided_by_me,omitempty"`
	DecisionNote string           `json:"decision_note,omitempty"`
	Result       json.RawMessage  `json:"result,omitempty"`
	RevertReport *RevertReport    `json:"revert_report,omitempty"`
	Error        string           `json:"error,omitempty"`
	CreatedAt    time.Time        `json:"created_at"`
	ExpiresAt    *time.Time       `json:"expires_at,omitempty"`
	DecidedAt    *time.Time       `json:"decided_at,omitempty"`
	ExecutedAt   *time.Time       `json:"executed_at,omitempty"`
	RevertedAt   *time.Time       `json:"reverted_at,omitempty"`
}

// ProposalList is the response of GET /api/actions.
type ProposalList struct {
	Items []ProposalJSON `json:"items"`
}

func toJSON(p Proposal, s scope.Scope) ProposalJSON {
	diff := p.Diff
	if diff == nil {
		diff = []DiffRow{}
	}
	return ProposalJSON{ID: p.ID, Kind: p.Kind, Params: p.Params, Origin: p.Origin, Summary: p.Summary, Diff: diff,
		RiskClass: p.Risk, RiskReasons: p.RiskReasons, Approval: p.Approval, NeedsSecond: p.NeedsSecond, Provenance: p.Provenance,
		SessionID: p.SessionID, Status: p.Status, Visibility: p.Visibility, IsMine: p.OwnerID == s.UserID, Consent: p.Consent,
		DecidedByMe: p.DecidedBy != nil && *p.DecidedBy == s.UserID, DecisionNote: p.DecisionNote, Result: p.Result,
		RevertReport: p.RevertReport, Error: p.Error, CreatedAt: p.CreatedAt, ExpiresAt: p.ExpiresAt, DecidedAt: p.DecidedAt,
		ExecutedAt: p.ExecutedAt, RevertedAt: p.RevertedAt}
}

// Routes mounts the proposal API behind mw (§9.3):
//
//	GET  /api/actions?status=proposed&limit=50
//	POST /api/actions/{id}/approve   enqueues the actions job in the approving transaction
//	POST /api/actions/{id}/reject
//	POST /api/actions/{id}/revert    202; the revert runs as a job
//
// It is hand-written rather than generated because it belongs to the platform, not to a module
// spec under api/.
func Routes(mux *http.ServeMux, mw httpx.Chain, d Decider, logger *slog.Logger) {
	h := &handler{d: d, logger: logger}
	mux.Handle("GET /api/actions", mw.ThenFunc(h.list))
	mux.Handle("POST /api/actions/{id}/approve", mw.ThenFunc(h.decide(d.Approve)))
	mux.Handle("POST /api/actions/{id}/reject", mw.ThenFunc(h.decide(d.Reject)))
	mux.Handle("POST /api/actions/{id}/revert", mw.ThenFunc(h.revert))
}

type handler struct {
	d      Decider
	logger *slog.Logger
}

func (h *handler) list(w http.ResponseWriter, r *http.Request) {
	s, ok := httpx.RequireScope(w, r)
	if !ok {
		return
	}
	f := ListFilter{Status: Status(r.URL.Query().Get("status"))}
	if !validStatus(f.Status) {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "bad_request", "unknown status")
		return
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			httpx.WriteProblem(w, r, http.StatusBadRequest, "bad_request", "limit must be 1..200")
			return
		}
		f.Limit = n
	}
	items, err := h.d.List(r.Context(), s, f)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	out := ProposalList{Items: make([]ProposalJSON, len(items))}
	for i, p := range items {
		out.Items[i] = toJSON(p, s)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (h *handler) decide(fn func(context.Context, scope.Scope, uuid.UUID) (Proposal, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s, id, ok := h.target(w, r)
		if !ok {
			return
		}
		p, err := fn(r.Context(), s, id)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, toJSON(p, s))
	}
}

func (h *handler) revert(w http.ResponseWriter, r *http.Request) {
	s, id, ok := h.target(w, r)
	if !ok {
		return
	}
	if err := h.d.RequestRevert(r.Context(), s, id); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (h *handler) target(w http.ResponseWriter, r *http.Request) (scope.Scope, uuid.UUID, bool) {
	s, ok := httpx.RequireScope(w, r)
	if !ok {
		return scope.Scope{}, uuid.Nil, false
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "bad_request", "invalid id")
		return scope.Scope{}, uuid.Nil, false
	}
	return s, id, true
}

func (h *handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.WriteProblem(w, r, http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrForbidden):
		httpx.WriteProblem(w, r, http.StatusForbidden, "forbidden", "")
	case errors.Is(err, ErrConflict):
		httpx.WriteProblem(w, r, http.StatusConflict, "conflict", "the proposal is not in a state that allows this")
	default:
		h.logger.ErrorContext(r.Context(), "actions api", "error", err)
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "internal", "")
	}
}
