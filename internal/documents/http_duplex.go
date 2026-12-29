package documents

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/documents/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DuplexUseCases is what the HTTP layer needs for §9.69.
type DuplexUseCases interface {
	DuplexPairs(ctx context.Context, sc scope.Scope, state string) ([]DuplexPair, error)
	CreateDuplex(ctx context.Context, sc scope.Scope, frontsID, backsID uuid.UUID, origin string) (*DuplexPair, error)
	MergeDuplex(ctx context.Context, sc scope.Scope, pairID uuid.UUID, plan DuplexPlan) (Document, bool, error)
	DismissDuplex(ctx context.Context, sc scope.Scope, id uuid.UUID) (DuplexPair, error)
	UndoDuplex(ctx context.Context, sc scope.Scope, pairID uuid.UUID) ([]Document, error)
	DetectDuplex(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	ScanProfileOf(ctx context.Context, sc scope.Scope) (ScanProfile, error)
	SaveScanProfile(ctx context.Context, sc scope.Scope, in ScanProfile) (ScanProfile, error)
}

// duplexProblem maps the duplex work's errors (then the paper work's).
func duplexProblem(err error) (problemResponse, bool) {
	p := func(status int, code, detail string) (problemResponse, bool) {
		return problemResponse{status, apicommon.NewProblem(status, code, detail)}, true
	}
	switch {
	case errors.Is(err, ErrHasParts):
		return p(http.StatusConflict, "has_parts", "the merged document was split; undo the split first")
	case errors.Is(err, ErrPairExists):
		return p(http.StatusConflict, "pair_exists", "one of the documents is paired already")
	case errors.Is(err, ErrPairState):
		return p(http.StatusConflict, "pair_state", "the pair was decided already")
	case errors.Is(err, ErrDuplexSource):
		return p(http.StatusConflict, "duplex_source", "the scan was merged into a two-sided document; undo the merge first")
	}
	return paperProblem(err)
}

func duplexFail[R any](err error, mk func(status int, body apicommon.Problem) R) (R, error) {
	if pr, ok := duplexProblem(err); ok {
		return mk(pr.status, pr.body), nil
	}
	var zero R
	return zero, err
}

func toPairAPI(p DuplexPair) api.DuplexPair {
	out := api.DuplexPair{Id: p.ID, Order: api.DuplexOrder(p.Order), Confidence: api.DuplexPairConfidence(p.Confidence),
		DropBacks: nonNil(p.DropBacks), RotateBacks: nonNil(p.RotateBacks), State: api.DuplexState(p.State),
		Origin: api.DuplexPairOrigin(p.Origin), Pages: p.Pages, PairScore: p.PairScore, OrderScore: p.OrderScore,
		MergedId: p.MergedID, CreatedAt: p.CreatedAt, Signals: make([]api.DuplexSignal, len(p.Signals))}
	for i, s := range p.Signals {
		out.Signals[i] = api.DuplexSignal{Code: s.Code, Points: s.Points}
		if s.Order != "" {
			o := api.DuplexOrder(s.Order)
			out.Signals[i].Order = &o
		}
	}
	seq := p.Sequence()
	out.Sequence = make([]api.DuplexPage, len(seq))
	for i, r := range seq {
		out.Sequence[i] = api.DuplexPage{Src: api.DuplexPageSrc(r.Src), Page: r.Page}
		if r.Rotate != 0 {
			rot := api.DuplexPageRotate(r.Rotate)
			out.Sequence[i].Rotate = &rot
		}
	}
	doc := func(d *PairDoc) *api.DuplexPairDoc {
		if d == nil {
			return nil
		}
		return &api.DuplexPairDoc{Id: d.ID, Title: d.Title, Filename: d.Filename, PageCount: d.PageCount, Sha256: d.SHA256,
			Status: api.Status(d.Status)}
	}
	out.Fronts, out.Backs = doc(p.Fronts), doc(p.Backs)
	return out
}

func toProfileAPI(p ScanProfile) api.ScanProfile {
	srcs := make([]api.Source, len(p.Sources))
	for i, s := range p.Sources {
		srcs[i] = api.Source(s)
	}
	return api.ScanProfile{Enabled: p.Enabled, Sources: srcs, FilenamePattern: p.FilenamePattern, TsLayout: p.TSLayout,
		WindowS: p.WindowS, CreatedWindowS: p.CreatedWindowS, OrderPrior: api.DuplexOrder(p.OrderPrior), AutoMerge: p.AutoMerge,
		Accepted: p.Accepted, Flipped: p.Flipped, AutoMergeReady: p.AutoMergeReady(), Stored: p.Stored}
}

// ListDuplexPairs implements api.StrictServerInterface.
func (s *Server) ListDuplexPairs(ctx context.Context, req api.ListDuplexPairsRequestObject) (api.ListDuplexPairsResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.ListDuplexPairsResponseObject {
		return api.ListDuplexPairsdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return duplexFail(err, mk)
	}
	state := ""
	if req.Params.State != nil {
		state = string(*req.Params.State)
	}
	ps, err := s.duplex.DuplexPairs(ctx, sc, state)
	if err != nil {
		return duplexFail(err, mk)
	}
	out := api.ListDuplexPairs200JSONResponse{Items: make([]api.DuplexPair, len(ps))}
	for i, p := range ps {
		out.Items[i] = toPairAPI(p)
	}
	return out, nil
}

// CreateDuplexPair implements api.StrictServerInterface.
func (s *Server) CreateDuplexPair(ctx context.Context, req api.CreateDuplexPairRequestObject) (api.CreateDuplexPairResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.CreateDuplexPairResponseObject {
		return api.CreateDuplexPairdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return duplexFail(err, mk)
	}
	if req.Body == nil {
		return duplexFail(ErrInvalid, mk)
	}
	p, err := s.duplex.CreateDuplex(ctx, sc, req.Body.FrontsId, req.Body.BacksId, OriginManual)
	if err != nil {
		return duplexFail(err, mk)
	}
	return api.CreateDuplexPair201JSONResponse(toPairAPI(*p)), nil
}

// AcceptDuplexPair implements api.StrictServerInterface.
func (s *Server) AcceptDuplexPair(ctx context.Context, req api.AcceptDuplexPairRequestObject) (api.AcceptDuplexPairResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.AcceptDuplexPairResponseObject {
		return api.AcceptDuplexPairdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return duplexFail(err, mk)
	}
	if req.Body == nil {
		return duplexFail(ErrInvalid, mk)
	}
	// Absent lists keep the pair's proposal (the blank backs dropped, the upside-down ones turned).
	plan := DuplexPlan{Order: string(req.Body.Order)}
	if req.Body.DropBacks != nil {
		plan.DropBacks = *req.Body.DropBacks
	}
	if req.Body.RotateBacks != nil {
		plan.RotateBacks = *req.Body.RotateBacks
	}
	if req.Body.FrontsSha256 != nil {
		plan.FrontsSHA = *req.Body.FrontsSha256
	}
	if req.Body.BacksSha256 != nil {
		plan.BacksSHA = *req.Body.BacksSha256
	}
	d, created, err := s.duplex.MergeDuplex(ctx, sc, req.Pid, plan)
	if err != nil {
		return duplexFail(err, mk)
	}
	if created {
		return api.AcceptDuplexPair201JSONResponse(toAPI(d, sc, s.loc)), nil
	}
	return api.AcceptDuplexPair200JSONResponse(toAPI(d, sc, s.loc)), nil
}

// DismissDuplexPair implements api.StrictServerInterface.
func (s *Server) DismissDuplexPair(ctx context.Context, req api.DismissDuplexPairRequestObject) (api.DismissDuplexPairResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.DismissDuplexPairResponseObject {
		return api.DismissDuplexPairdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return duplexFail(err, mk)
	}
	p, err := s.duplex.DismissDuplex(ctx, sc, req.Pid)
	if err != nil {
		return duplexFail(err, mk)
	}
	return api.DismissDuplexPair200JSONResponse(toPairAPI(p)), nil
}

// UndoDuplexPair implements api.StrictServerInterface.
func (s *Server) UndoDuplexPair(ctx context.Context, req api.UndoDuplexPairRequestObject) (api.UndoDuplexPairResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.UndoDuplexPairResponseObject {
		return api.UndoDuplexPairdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return duplexFail(err, mk)
	}
	ds, err := s.duplex.UndoDuplex(ctx, sc, req.Pid)
	if err != nil {
		return duplexFail(err, mk)
	}
	out := api.UndoDuplexPair200JSONResponse{Items: make([]api.Document, len(ds))}
	for i, d := range ds {
		out.Items[i] = toAPI(d, sc, s.loc)
	}
	return out, nil
}

// DetectDocumentDuplex implements api.StrictServerInterface.
func (s *Server) DetectDocumentDuplex(ctx context.Context, req api.DetectDocumentDuplexRequestObject) (api.DetectDocumentDuplexResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.DetectDocumentDuplexResponseObject {
		return api.DetectDocumentDuplexdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return duplexFail(err, mk)
	}
	if err := s.duplex.DetectDuplex(ctx, sc, req.Id); err != nil {
		return duplexFail(err, mk)
	}
	return api.DetectDocumentDuplex202Response{}, nil
}

// GetScanProfile implements api.StrictServerInterface.
func (s *Server) GetScanProfile(ctx context.Context, _ api.GetScanProfileRequestObject) (api.GetScanProfileResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.GetScanProfileResponseObject {
		return api.GetScanProfiledefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return duplexFail(err, mk)
	}
	p, err := s.duplex.ScanProfileOf(ctx, sc)
	if err != nil {
		return duplexFail(err, mk)
	}
	return api.GetScanProfile200JSONResponse(toProfileAPI(p)), nil
}

// PutScanProfile implements api.StrictServerInterface.
func (s *Server) PutScanProfile(ctx context.Context, req api.PutScanProfileRequestObject) (api.PutScanProfileResponseObject, error) {
	mk := func(st int, b apicommon.Problem) api.PutScanProfileResponseObject {
		return api.PutScanProfiledefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return duplexFail(err, mk)
	}
	if req.Body == nil {
		return duplexFail(ErrInvalid, mk)
	}
	b := req.Body
	in := ScanProfile{Enabled: b.Enabled, FilenamePattern: b.FilenamePattern, TSLayout: b.TsLayout, WindowS: b.WindowS,
		CreatedWindowS: b.CreatedWindowS, OrderPrior: string(b.OrderPrior), AutoMerge: b.AutoMerge}
	for _, x := range b.Sources {
		in.Sources = append(in.Sources, Source(x))
	}
	p, err := s.duplex.SaveScanProfile(ctx, sc, in)
	if err != nil {
		return duplexFail(err, mk)
	}
	return api.PutScanProfile200JSONResponse(toProfileAPI(p)), nil
}
