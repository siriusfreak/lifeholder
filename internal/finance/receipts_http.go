package finance

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/finance/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ReceiptUseCases is what the HTTP layer needs from ReceiptService.
type ReceiptUseCases interface {
	List(ctx context.Context, sc scope.Scope, f ReceiptFilter) (ReceiptList, error)
	Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (Receipt, error)
	ForTransaction(ctx context.Context, sc scope.Scope, txID uuid.UUID) ([]Receipt, error)
	Candidates(ctx context.Context, sc scope.Scope, id uuid.UUID) ([]TxRef, error)
	MatchManually(ctx context.Context, sc scope.Scope, id uuid.UUID, txIDs []uuid.UUID) (Receipt, error)
	MarkPaidOther(ctx context.Context, sc scope.Scope, id uuid.UUID, method PaidMethod) (Receipt, error)
	Unlink(ctx context.Context, sc scope.Scope, id uuid.UUID) (Receipt, error)
}

// receiptCall runs one receipt use case with the scope, mapping known errors to problems.
func receiptCall[R any](ctx context.Context, s *Server, problem func(problemResponse) R, fn func(scope.Scope, ReceiptUseCases) (R, error)) (R, error) {
	sc, err := scope.Require(ctx)
	if err == nil && s.receipts == nil {
		err = ErrNotFound
	}
	var out R
	if err == nil {
		out, err = fn(sc, s.receipts)
	}
	if err != nil {
		if pr, ok := errProblem(err); ok {
			return problem(pr), nil
		}
		var zero R
		return zero, err
	}
	return out, nil
}

// ListReceipts implements api.StrictServerInterface.
func (s *Server) ListReceipts(ctx context.Context, req api.ListReceiptsRequestObject) (api.ListReceiptsResponseObject, error) {
	return receiptCall(ctx, s, func(pr problemResponse) api.ListReceiptsResponseObject {
		return api.ListReceiptsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, uc ReceiptUseCases) (api.ListReceiptsResponseObject, error) {
		q := req.Params
		f := ReceiptFilter{From: dateOf(q.From), To: dateOf(q.To)}
		if q.Scope != nil {
			if !q.Scope.Valid() {
				return nil, fmt.Errorf("%w: scope", ErrInvalid)
			}
			f.Scope = ListScope(*q.Scope)
		}
		if q.Status != nil {
			if !q.Status.Valid() {
				return nil, fmt.Errorf("%w: status", ErrInvalid)
			}
			f.Status = string(*q.Status)
		}
		if q.Kind != nil {
			if !q.Kind.Valid() {
				return nil, fmt.Errorf("%w: kind", ErrInvalid)
			}
			f.Kind = string(*q.Kind)
		}
		if q.Source != nil {
			if !q.Source.Valid() {
				return nil, fmt.Errorf("%w: source", ErrInvalid)
			}
			f.Source = string(*q.Source)
		}
		if q.Q != nil {
			f.Query = *q.Q
		}
		if q.Ids != nil {
			if len(*q.Ids) > 200 {
				return nil, fmt.Errorf("%w: too many ids", ErrInvalid)
			}
			f.IDs = *q.Ids
			if f.IDs == nil {
				f.IDs = []uuid.UUID{}
			}
		}
		list, err := uc.List(ctx, sc, f)
		if err != nil {
			return nil, err
		}
		out := api.ListReceipts200JSONResponse{Items: make([]api.Receipt, len(list.Items)), Truncated: list.Truncated,
			Counts: api.ReceiptCounts{Matched: list.Counts.Matched, Unmatched: list.Counts.Unmatched,
				PaidOther: list.Counts.PaidOther, Awaiting: list.Counts.Awaiting}}
		for i, r := range list.Items {
			out.Items[i] = receiptToAPI(r, sc)
		}
		return out, nil
	})
}

// GetReceipt implements api.StrictServerInterface.
func (s *Server) GetReceipt(ctx context.Context, req api.GetReceiptRequestObject) (api.GetReceiptResponseObject, error) {
	return receiptCall(ctx, s, func(pr problemResponse) api.GetReceiptResponseObject {
		return api.GetReceiptdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, uc ReceiptUseCases) (api.GetReceiptResponseObject, error) {
		r, err := uc.Get(ctx, sc, req.Id)
		if err != nil {
			return nil, err
		}
		return api.GetReceipt200JSONResponse(receiptToAPI(r, sc)), nil
	})
}

// ListReceiptCandidates implements api.StrictServerInterface.
func (s *Server) ListReceiptCandidates(ctx context.Context, req api.ListReceiptCandidatesRequestObject) (api.ListReceiptCandidatesResponseObject, error) {
	return receiptCall(ctx, s, func(pr problemResponse) api.ListReceiptCandidatesResponseObject {
		return api.ListReceiptCandidatesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, uc ReceiptUseCases) (api.ListReceiptCandidatesResponseObject, error) {
		refs, err := uc.Candidates(ctx, sc, req.Id)
		if err != nil {
			return nil, err
		}
		out := make(api.ListReceiptCandidates200JSONResponse, len(refs))
		for i, r := range refs {
			out[i] = txRefToAPI(r)
		}
		return out, nil
	})
}

// MatchReceipt implements api.StrictServerInterface.
func (s *Server) MatchReceipt(ctx context.Context, req api.MatchReceiptRequestObject) (api.MatchReceiptResponseObject, error) {
	return receiptCall(ctx, s, func(pr problemResponse) api.MatchReceiptResponseObject {
		return api.MatchReceiptdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, uc ReceiptUseCases) (api.MatchReceiptResponseObject, error) {
		if req.Body == nil || len(req.Body.TransactionIds) == 0 || len(req.Body.TransactionIds) > 5 {
			return nil, fmt.Errorf("%w: pick 1 to 5 transactions", ErrInvalid)
		}
		r, err := uc.MatchManually(ctx, sc, req.Id, req.Body.TransactionIds)
		if err != nil {
			return nil, err
		}
		return api.MatchReceipt200JSONResponse(receiptToAPI(r, sc)), nil
	})
}

// MarkReceiptPaidOther implements api.StrictServerInterface.
func (s *Server) MarkReceiptPaidOther(ctx context.Context, req api.MarkReceiptPaidOtherRequestObject) (api.MarkReceiptPaidOtherResponseObject, error) {
	return receiptCall(ctx, s, func(pr problemResponse) api.MarkReceiptPaidOtherResponseObject {
		return api.MarkReceiptPaidOtherdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, uc ReceiptUseCases) (api.MarkReceiptPaidOtherResponseObject, error) {
		if req.Body == nil || !req.Body.Method.Valid() {
			return nil, fmt.Errorf("%w: method", ErrInvalid)
		}
		r, err := uc.MarkPaidOther(ctx, sc, req.Id, PaidMethod(req.Body.Method))
		if err != nil {
			return nil, err
		}
		return api.MarkReceiptPaidOther200JSONResponse(receiptToAPI(r, sc)), nil
	})
}

// UnlinkReceipt implements api.StrictServerInterface.
func (s *Server) UnlinkReceipt(ctx context.Context, req api.UnlinkReceiptRequestObject) (api.UnlinkReceiptResponseObject, error) {
	return receiptCall(ctx, s, func(pr problemResponse) api.UnlinkReceiptResponseObject {
		return api.UnlinkReceiptdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, uc ReceiptUseCases) (api.UnlinkReceiptResponseObject, error) {
		r, err := uc.Unlink(ctx, sc, req.Id)
		if err != nil {
			return nil, err
		}
		return api.UnlinkReceipt200JSONResponse(receiptToAPI(r, sc)), nil
	})
}

// ListTransactionReceipts implements api.StrictServerInterface.
func (s *Server) ListTransactionReceipts(ctx context.Context, req api.ListTransactionReceiptsRequestObject) (api.ListTransactionReceiptsResponseObject, error) {
	return receiptCall(ctx, s, func(pr problemResponse) api.ListTransactionReceiptsResponseObject {
		return api.ListTransactionReceiptsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}
	}, func(sc scope.Scope, uc ReceiptUseCases) (api.ListTransactionReceiptsResponseObject, error) {
		list, err := uc.ForTransaction(ctx, sc, req.Id)
		if err != nil {
			return nil, err
		}
		out := make(api.ListTransactionReceipts200JSONResponse, len(list))
		for i, r := range list {
			out[i] = receiptToAPI(r, sc)
		}
		return out, nil
	})
}

func txRefToAPI(r TxRef) api.TxRef {
	out := api.TxRef{Id: r.ID, BookingDate: openapi_types.Date{Time: r.BookingDate}, Amount: apicommon.NewMoney(r.Amount, r.Currency),
		Name: r.Name, AccountName: r.AccountName}
	if r.Role != "" {
		role := api.TxRefRole(r.Role)
		out.Role = &role
	}
	if r.Confidence > 0 {
		c := r.Confidence
		out.Confidence = &c
	}
	return out
}

func receiptToAPI(r Receipt, sc scope.Scope) api.Receipt {
	out := api.Receipt{Id: r.ID, OwnerId: r.OwnerID, OwnerName: r.OwnerName, IsMine: r.OwnerID == sc.UserID,
		Visibility: apicommon.Visibility(r.Visibility), Kind: api.ReceiptKind(r.Kind), Merchant: r.Merchant,
		Date: openapi_types.Date{Time: docDate(r.Payable)}, Total: apicommon.NewMoney(r.Total, r.Currency),
		OrderRef: r.OrderRef, Items: make([]api.ReceiptItem, len(r.Items)), Status: api.ReceiptStatus(r.Status),
		Manual: r.Manual, Confidence: r.Confidence, Transactions: make([]api.TxRef, len(r.Links)),
		Candidates: make([]api.TxRef, len(r.Candidates)), Documents: make([]api.ReceiptDocument, len(r.Documents)),
		Source: api.ReceiptSource(SourceMail)}
	if r.Source == SourceDocument {
		out.Source = api.ReceiptSource(SourceDocument)
		if r.DocumentSource != "" {
			src := r.DocumentSource
			out.DocumentSource = &src
		}
	}
	for i, it := range r.Items {
		out.Items[i] = api.ReceiptItem{Desc: it.Desc, Qty: it.Qty}
		if it.Amount != nil {
			a := it.Amount.StringFixed(2)
			out.Items[i].Amount = &a
		}
	}
	if r.DueOn != nil {
		out.DueOn = &openapi_types.Date{Time: *r.DueOn}
	}
	if r.PaidMethod != "" {
		m := api.PaidMethod(r.PaidMethod)
		out.PaidMethod = &m
	}
	if r.Reason != "" {
		reason := api.ReceiptReason(r.Reason)
		out.Reason = &reason
	}
	for i, t := range r.Links {
		out.Transactions[i] = txRefToAPI(t)
	}
	for i, t := range r.Candidates {
		out.Candidates[i] = txRefToAPI(t)
	}
	// The email is the mailbox owner's alone (§9.11); the port leaves these empty for anyone else,
	// and the API checks again. A document receipt's file is the document itself, which whoever
	// sees the receipt sees too.
	if out.IsMine || r.Source == SourceDocument {
		out.EmailId = r.EmailID
		if r.EmailSubject != "" {
			subj := r.EmailSubject
			out.EmailSubject = &subj
		}
		for i, d := range r.Documents {
			out.Documents[i] = api.ReceiptDocument{Id: d.ID, Filename: d.Filename}
		}
	} else {
		out.Documents = []api.ReceiptDocument{}
	}
	return out
}
