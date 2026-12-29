package finance

import (
	"context"

	"github.com/google/uuid"

	financev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1/financev1connect"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ReceiptService, LinkService and StoryService of lifeholder.finance.v1 over the use cases the
// receipts, links and stories REST handlers call (receipts_http.go, http_links.go,
// stories_http.go).

var (
	_ financev1connect.ReceiptServiceHandler = (*RPCServer)(nil)
	_ financev1connect.LinkServiceHandler    = (*RPCServer)(nil)
	_ financev1connect.StoryServiceHandler   = (*RPCServer)(nil)
)

// ---- ReceiptService ----

func receiptRPC[R any](ctx context.Context, s *RPCServer, fn func(sc scope.Scope, uc ReceiptUseCases) (R, error)) (R, error) {
	return call(ctx, func(sc scope.Scope) (R, error) {
		if s.srv.receipts == nil {
			var zero R
			return zero, ErrNotFound
		}
		return fn(sc, s.srv.receipts)
	})
}

// receiptCallID is receiptRPC for a request naming one receipt (or transaction).
func receiptCallID[R any](ctx context.Context, s *RPCServer, rawID string, fn func(sc scope.Scope, uc ReceiptUseCases, id uuid.UUID) (R, error)) (R, error) {
	return receiptRPC(ctx, s, func(sc scope.Scope, uc ReceiptUseCases) (R, error) {
		id, err := parseID("id", rawID)
		if err != nil {
			var zero R
			return zero, err
		}
		return fn(sc, uc, id)
	})
}

func txRefToProto(r TxRef) *financev1.TxRef {
	out := &financev1.TxRef{Id: r.ID.String(), BookingDate: clock.FormatDate(r.BookingDate), Amount: moneyOf(r.Amount, r.Currency),
		Name: r.Name, AccountName: r.AccountName, Role: optionalEnum[financev1.TxRefRole](r.Role)}
	if r.Confidence > 0 {
		c := r.Confidence
		out.Confidence = &c
	}
	return out
}

func txRefsToProto(rs []TxRef) []*financev1.TxRef {
	out := make([]*financev1.TxRef, len(rs))
	for i, r := range rs {
		out[i] = txRefToProto(r)
	}
	return out
}

// receiptToProto is receiptToAPI's twin: the email and its attachments are the mailbox owner's
// alone; a document receipt's file is the document, which whoever sees the receipt sees too.
func receiptToProto(r Receipt, sc scope.Scope) *financev1.Receipt {
	out := &financev1.Receipt{Id: r.ID.String(), OwnerId: r.OwnerID.String(), OwnerName: r.OwnerName, IsMine: r.OwnerID == sc.UserID,
		Visibility: scope.VisibilityToProto(r.Visibility), Kind: enumOf[financev1.ReceiptKind](r.Kind), Merchant: r.Merchant,
		Date: clock.FormatDate(docDate(r.Payable)), DueOn: optionalDay(r.DueOn), Total: moneyOf(r.Total, r.Currency),
		OrderRef: r.OrderRef, Items: make([]*financev1.ReceiptItem, len(r.Items)), Status: enumOf[financev1.ReceiptStatus](r.Status),
		Manual: r.Manual, PaidMethod: optionalEnum[financev1.PaidMethod](string(r.PaidMethod)),
		Reason: optionalEnum[financev1.ReceiptReason](r.Reason), Confidence: r.Confidence,
		Transactions: txRefsToProto(r.Links), Candidates: txRefsToProto(r.Candidates), Source: financev1.ReceiptSource_RECEIPT_SOURCE_MAIL}
	if r.Source == SourceDocument {
		out.Source = financev1.ReceiptSource_RECEIPT_SOURCE_DOCUMENT
		out.DocumentSource = optional(r.DocumentSource)
	}
	for i, it := range r.Items {
		out.Items[i] = &financev1.ReceiptItem{Desc: it.Desc, Qty: it.Qty, Amount: optionalMoney(it.Amount, r.Currency)}
	}
	if out.IsMine || r.Source == SourceDocument {
		out.EmailId = optionalUUID(r.EmailID)
		out.EmailSubject = optional(r.EmailSubject)
		out.Documents = make([]*financev1.ReceiptDocument, len(r.Documents))
		for i, d := range r.Documents {
			out.Documents[i] = &financev1.ReceiptDocument{Id: d.ID.String(), Filename: d.Filename}
		}
	}
	return out
}

func receiptsToProto(rs []Receipt, sc scope.Scope) []*financev1.Receipt {
	out := make([]*financev1.Receipt, len(rs))
	for i, r := range rs {
		out[i] = receiptToProto(r, sc)
	}
	return out
}

// ListReceipts implements financev1connect.ReceiptServiceHandler.
func (s *RPCServer) ListReceipts(ctx context.Context, req *financev1.ListReceiptsRequest) (*financev1.ListReceiptsResponse, error) {
	return receiptRPC(ctx, s, func(sc scope.Scope, uc ReceiptUseCases) (*financev1.ListReceiptsResponse, error) {
		var f ReceiptFilter
		var err error
		if req.GetScope() != 0 {
			if f.Scope, err = listScopeOf(req.GetScope()); err != nil {
				return nil, err
			}
		}
		if f.From, err = parseOptionalDay("from", req.From); err != nil {
			return nil, err
		}
		if f.To, err = parseOptionalDay("to", req.To); err != nil {
			return nil, err
		}
		if req.Status != nil {
			f.Status = protoconv.Short(req.GetStatus())
		}
		if req.Kind != nil {
			f.Kind = protoconv.Short(req.GetKind())
		}
		if req.Source != nil {
			f.Source = protoconv.Short(req.GetSource())
		}
		f.Query = req.GetQ()
		if len(req.GetIds()) > 0 || req.GetIdsSet() {
			if f.IDs, err = parseIDs("ids", req.GetIds()); err != nil {
				return nil, err
			}
			if f.IDs == nil {
				f.IDs = []uuid.UUID{}
			}
		}
		list, err := uc.List(ctx, sc, f)
		if err != nil {
			return nil, err
		}
		c := list.Counts
		return &financev1.ListReceiptsResponse{Items: receiptsToProto(list.Items, sc), Truncated: list.Truncated,
			Counts: &financev1.ReceiptCounts{Matched: int32(c.Matched), Unmatched: int32(c.Unmatched), PaidOther: int32(c.PaidOther),
				Awaiting: int32(c.Awaiting)}}, nil
	})
}

// GetReceipt implements financev1connect.ReceiptServiceHandler.
func (s *RPCServer) GetReceipt(ctx context.Context, req *financev1.GetReceiptRequest) (*financev1.GetReceiptResponse, error) {
	return receiptCallID(ctx, s, req.GetId(), func(sc scope.Scope, uc ReceiptUseCases, id uuid.UUID) (*financev1.GetReceiptResponse, error) {
		r, err := uc.Get(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &financev1.GetReceiptResponse{Receipt: receiptToProto(r, sc)}, nil
	})
}

// ListReceiptCandidates implements financev1connect.ReceiptServiceHandler.
func (s *RPCServer) ListReceiptCandidates(ctx context.Context, req *financev1.ListReceiptCandidatesRequest) (*financev1.ListReceiptCandidatesResponse, error) {
	return receiptCallID(ctx, s, req.GetId(), func(sc scope.Scope, uc ReceiptUseCases, id uuid.UUID) (*financev1.ListReceiptCandidatesResponse, error) {
		refs, err := uc.Candidates(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &financev1.ListReceiptCandidatesResponse{Candidates: txRefsToProto(refs)}, nil
	})
}

// MatchReceipt implements financev1connect.ReceiptServiceHandler.
func (s *RPCServer) MatchReceipt(ctx context.Context, req *financev1.MatchReceiptRequest) (*financev1.MatchReceiptResponse, error) {
	return receiptCallID(ctx, s, req.GetId(), func(sc scope.Scope, uc ReceiptUseCases, id uuid.UUID) (*financev1.MatchReceiptResponse, error) {
		ids, err := parseIDs("transaction_ids", req.GetTransactionIds())
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 || len(ids) > 5 {
			return nil, errBody("pick 1 to 5 transactions")
		}
		r, err := uc.MatchManually(ctx, sc, id, ids)
		if err != nil {
			return nil, err
		}
		return &financev1.MatchReceiptResponse{Receipt: receiptToProto(r, sc)}, nil
	})
}

// MarkReceiptPaidOther implements financev1connect.ReceiptServiceHandler.
func (s *RPCServer) MarkReceiptPaidOther(ctx context.Context, req *financev1.MarkReceiptPaidOtherRequest) (*financev1.MarkReceiptPaidOtherResponse, error) {
	return receiptCallID(ctx, s, req.GetId(), func(sc scope.Scope, uc ReceiptUseCases, id uuid.UUID) (*financev1.MarkReceiptPaidOtherResponse, error) {
		if req.GetMethod() == 0 {
			return nil, errBody("method")
		}
		r, err := uc.MarkPaidOther(ctx, sc, id, PaidMethod(protoconv.Short(req.GetMethod())))
		if err != nil {
			return nil, err
		}
		return &financev1.MarkReceiptPaidOtherResponse{Receipt: receiptToProto(r, sc)}, nil
	})
}

// UnlinkReceipt implements financev1connect.ReceiptServiceHandler.
func (s *RPCServer) UnlinkReceipt(ctx context.Context, req *financev1.UnlinkReceiptRequest) (*financev1.UnlinkReceiptResponse, error) {
	return receiptCallID(ctx, s, req.GetId(), func(sc scope.Scope, uc ReceiptUseCases, id uuid.UUID) (*financev1.UnlinkReceiptResponse, error) {
		r, err := uc.Unlink(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &financev1.UnlinkReceiptResponse{Receipt: receiptToProto(r, sc)}, nil
	})
}

// ListTransactionReceipts implements financev1connect.ReceiptServiceHandler.
func (s *RPCServer) ListTransactionReceipts(ctx context.Context, req *financev1.ListTransactionReceiptsRequest) (*financev1.ListTransactionReceiptsResponse, error) {
	return receiptCallID(ctx, s, req.GetId(), func(sc scope.Scope, uc ReceiptUseCases, id uuid.UUID) (*financev1.ListTransactionReceiptsResponse, error) {
		list, err := uc.ForTransaction(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &financev1.ListTransactionReceiptsResponse{Receipts: receiptsToProto(list, sc)}, nil
	})
}

// ---- LinkService ----

func linkRPC[R any](ctx context.Context, s *RPCServer, fn func(sc scope.Scope, lu LinkUseCases) (R, error)) (R, error) {
	return call(ctx, func(sc scope.Scope) (R, error) {
		lu, err := s.srv.linkUseCases()
		if err != nil {
			var zero R
			return zero, err
		}
		return fn(sc, lu)
	})
}

func briefToProto(b TxBrief) *financev1.TxBrief {
	return &financev1.TxBrief{Id: b.ID.String(), AccountId: b.AccountID.String(), AccountName: b.AccountName,
		BookingDate: clock.FormatDate(b.Date), Amount: moneyOf(b.Amount, b.Currency), Name: b.Name,
		Source: enumOf[financev1.TransactionSource](string(b.Source)), Shared: b.Shared, SourceKey: string(b.Source)}
}

func suggestionToProto(l LinkSuggestion) *financev1.LinkSuggestion {
	out := &financev1.LinkSuggestion{Kind: enumOf[financev1.LinkKind](string(l.Kind)), Reason: enumOf[financev1.LinkReason](l.Reason),
		Confidence: l.Confidence, A: briefToProto(l.A)}
	if l.Kind != LinkBroker {
		out.PairKind = optionalEnum[financev1.PairKind](string(l.PairKind))
	}
	if l.B != nil {
		out.B = briefToProto(*l.B)
	}
	if e := l.Event; e != nil {
		out.Event = &financev1.BrokerBrief{Id: e.ID.String(), AccountId: e.AccountID.String(), Broker: enumOf[financev1.Broker](e.Broker),
			AccountLabel: e.AccountLabel, Date: clock.FormatDate(e.Date), Amount: moneyOf(e.Amount, e.Currency), Description: e.Description,
			BrokerKey: e.Broker}
	}
	return out
}

// ListLinkSuggestions implements financev1connect.LinkServiceHandler.
func (s *RPCServer) ListLinkSuggestions(ctx context.Context, _ *financev1.ListLinkSuggestionsRequest) (*financev1.ListLinkSuggestionsResponse, error) {
	return linkRPC(ctx, s, func(sc scope.Scope, lu LinkUseCases) (*financev1.ListLinkSuggestionsResponse, error) {
		items, err := lu.LinkSuggestions(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &financev1.ListLinkSuggestionsResponse{Suggestions: make([]*financev1.LinkSuggestion, len(items))}
		for i, it := range items {
			out.Suggestions[i] = suggestionToProto(it)
		}
		return out, nil
	})
}

// linkDecision reads the kind and the two ids of a confirm or reject.
func linkDecision(kind financev1.LinkKind, rawA, rawB string) (LinkKind, uuid.UUID, uuid.UUID, error) {
	k := LinkKind(protoconv.Short(kind))
	if !k.Valid() {
		return "", uuid.Nil, uuid.Nil, errBody("kind")
	}
	a, err := parseID("a_id", rawA)
	if err != nil {
		return "", uuid.Nil, uuid.Nil, err
	}
	b, err := parseID("b_id", rawB)
	if err != nil {
		return "", uuid.Nil, uuid.Nil, err
	}
	return k, a, b, nil
}

// ConfirmLink implements financev1connect.LinkServiceHandler.
func (s *RPCServer) ConfirmLink(ctx context.Context, req *financev1.ConfirmLinkRequest) (*financev1.ConfirmLinkResponse, error) {
	return linkRPC(ctx, s, func(sc scope.Scope, lu LinkUseCases) (*financev1.ConfirmLinkResponse, error) {
		k, a, b, err := linkDecision(req.GetKind(), req.GetAId(), req.GetBId())
		if err != nil {
			return nil, err
		}
		return &financev1.ConfirmLinkResponse{}, lu.ConfirmLink(ctx, sc, k, a, b)
	})
}

// RejectLink implements financev1connect.LinkServiceHandler.
func (s *RPCServer) RejectLink(ctx context.Context, req *financev1.RejectLinkRequest) (*financev1.RejectLinkResponse, error) {
	return linkRPC(ctx, s, func(sc scope.Scope, lu LinkUseCases) (*financev1.RejectLinkResponse, error) {
		k, a, b, err := linkDecision(req.GetKind(), req.GetAId(), req.GetBId())
		if err != nil {
			return nil, err
		}
		return &financev1.RejectLinkResponse{}, lu.RejectLink(ctx, sc, k, a, b)
	})
}

// ---- StoryService ----

func storyRPC[R any](ctx context.Context, s *RPCServer, fn func(sc scope.Scope, su StoryUseCases) (R, error)) (R, error) {
	return call(ctx, func(sc scope.Scope) (R, error) {
		su, err := s.srv.storyUseCases()
		if err != nil {
			var zero R
			return zero, err
		}
		return fn(sc, su)
	})
}

// storyCallID is storyRPC for a request naming one booking.
func storyCallID[R any](ctx context.Context, s *RPCServer, field, rawID string, fn func(sc scope.Scope, su StoryUseCases, id uuid.UUID) (R, error)) (R, error) {
	return storyRPC(ctx, s, func(sc scope.Scope, su StoryUseCases) (R, error) {
		id, err := parseID(field, rawID)
		if err != nil {
			var zero R
			return zero, err
		}
		return fn(sc, su, id)
	})
}

func storyToProto(st Story) *financev1.Story {
	out := &financev1.Story{Id: st.ID.String(), AnchorId: optionalUUIDOf(st.Anchor), Title: st.Title,
		Status: enumOf[financev1.StoryStatus](string(st.Status)), Net: moneyOf(st.Net, st.Currency), Shared: st.Shared,
		ClosedByHand: st.ClosedByHand, Members: make([]*financev1.StoryMember, len(st.Members)),
		Links: make([]*financev1.StoryLink, len(st.Links)), Expectations: make([]*financev1.StoryExpectation, len(st.Expectations))}
	for i, m := range st.Members {
		d := clock.FormatDate(m.Date)
		if i == 0 {
			out.FirstDate = d
		}
		out.LastDate = d
		out.Members[i] = &financev1.StoryMember{Id: m.ID.String(), BookingDate: d, Amount: moneyOf(m.Amount, m.Currency),
			AccountName: m.AccountName, Name: m.Name, Role: enumOf[financev1.StoryMemberRole](m.Role), Person: optional(m.Person),
			PersonNamed: m.PersonNamed, IsMine: m.Mine, Shared: m.Shared}
	}
	for i, l := range st.Links {
		out.Links[i] = &financev1.StoryLink{FromId: l.From.String(), ToId: l.To.String(), Role: enumOf[financev1.StoryRole](l.Role),
			Manual: l.Manual, Confidence: l.Confidence}
	}
	for i, e := range st.Expectations {
		x := &financev1.StoryExpectation{Kind: enumOf[financev1.ExpectationKind](e.Kind), Amount: moneyOf(e.Amount, st.Currency),
			Counterparty: e.Counterparty, Manual: e.Manual, Overdue: e.Overdue}
		if !e.Since.IsZero() {
			x.Since = optionalDay(&e.Since)
		}
		out.Expectations[i] = x
	}
	return out
}

func txStoryToProto(ts TxStory) *financev1.TxStory {
	out := &financev1.TxStory{CanEdit: ts.CanEdit, Candidates: make([]*financev1.StoryCandidate, len(ts.Candidates))}
	if ts.Story != nil {
		out.Story = storyToProto(*ts.Story)
	}
	for i, c := range ts.Candidates {
		out.Candidates[i] = &financev1.StoryCandidate{Role: enumOf[financev1.StoryRole](c.Role), Confidence: c.Confidence,
			FromId: c.From.String(), ToId: c.To.String(), Tx: briefToProto(c.Tx)}
	}
	return out
}

// ListStories implements financev1connect.StoryServiceHandler.
func (s *RPCServer) ListStories(ctx context.Context, req *financev1.ListStoriesRequest) (*financev1.ListStoriesResponse, error) {
	return storyRPC(ctx, s, func(sc scope.Scope, su StoryUseCases) (*financev1.ListStoriesResponse, error) {
		var status StoryStatus
		if req.Status != nil {
			status = StoryStatus(protoconv.Short(req.GetStatus()))
		}
		list, err := su.ListStories(ctx, sc, status)
		if err != nil {
			return nil, err
		}
		out := &financev1.ListStoriesResponse{Stories: make([]*financev1.Story, len(list))}
		for i, st := range list {
			out.Stories[i] = storyToProto(st)
		}
		return out, nil
	})
}

// GetTransactionStory implements financev1connect.StoryServiceHandler.
func (s *RPCServer) GetTransactionStory(ctx context.Context, req *financev1.GetTransactionStoryRequest) (*financev1.GetTransactionStoryResponse, error) {
	return storyCallID(ctx, s, "id", req.GetId(), func(sc scope.Scope, su StoryUseCases, id uuid.UUID) (*financev1.GetTransactionStoryResponse, error) {
		ts, err := su.TransactionStory(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		return &financev1.GetTransactionStoryResponse{Story: txStoryToProto(ts)}, nil
	})
}

// SetStoryExpectation implements financev1connect.StoryServiceHandler.
func (s *RPCServer) SetStoryExpectation(ctx context.Context, req *financev1.SetStoryExpectationRequest) (*financev1.SetStoryExpectationResponse, error) {
	return storyCallID(ctx, s, "id", req.GetId(), func(sc scope.Scope, su StoryUseCases, id uuid.UUID) (*financev1.SetStoryExpectationResponse, error) {
		amount, err := parseStoryAmount(req.Amount)
		if err != nil {
			return nil, err
		}
		in := StoryExpectationInput{Kind: protoconv.Short(req.GetKind()), Amount: amount, Counterparty: req.GetCounterparty(),
			Note: req.GetNote()}
		ts, err := su.SetStoryExpectation(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &financev1.SetStoryExpectationResponse{Story: txStoryToProto(ts)}, nil
	})
}

// ClearStoryExpectation implements financev1connect.StoryServiceHandler.
func (s *RPCServer) ClearStoryExpectation(ctx context.Context, req *financev1.ClearStoryExpectationRequest) (*financev1.ClearStoryExpectationResponse, error) {
	return storyCallID(ctx, s, "id", req.GetId(), func(sc scope.Scope, su StoryUseCases, id uuid.UUID) (*financev1.ClearStoryExpectationResponse, error) {
		ts, err := su.ClearStoryExpectation(ctx, sc, id, protoconv.Short(req.GetKind()))
		if err != nil {
			return nil, err
		}
		return &financev1.ClearStoryExpectationResponse{Story: txStoryToProto(ts)}, nil
	})
}

// CloseStory implements financev1connect.StoryServiceHandler.
func (s *RPCServer) CloseStory(ctx context.Context, req *financev1.CloseStoryRequest) (*financev1.CloseStoryResponse, error) {
	return storyCallID(ctx, s, "id", req.GetId(), func(sc scope.Scope, su StoryUseCases, id uuid.UUID) (*financev1.CloseStoryResponse, error) {
		ts, err := su.CloseStory(ctx, sc, id, req.GetClosed())
		if err != nil {
			return nil, err
		}
		return &financev1.CloseStoryResponse{Story: txStoryToProto(ts)}, nil
	})
}

// LinkStory implements financev1connect.StoryServiceHandler.
func (s *RPCServer) LinkStory(ctx context.Context, req *financev1.LinkStoryRequest) (*financev1.LinkStoryResponse, error) {
	return storyCallID(ctx, s, "a_id", req.GetAId(), func(sc scope.Scope, su StoryUseCases, a uuid.UUID) (*financev1.LinkStoryResponse, error) {
		b, err := parseID("b_id", req.GetBId())
		if err != nil {
			return nil, err
		}
		role := ""
		if req.Role != nil {
			role = protoconv.Short(req.GetRole())
		}
		ts, err := su.LinkStoryTxs(ctx, sc, a, b, role)
		if err != nil {
			return nil, err
		}
		return &financev1.LinkStoryResponse{Story: txStoryToProto(ts)}, nil
	})
}

// RemoveFromStory implements financev1connect.StoryServiceHandler.
func (s *RPCServer) RemoveFromStory(ctx context.Context, req *financev1.RemoveFromStoryRequest) (*financev1.RemoveFromStoryResponse, error) {
	return storyCallID(ctx, s, "tx_id", req.GetTxId(), func(sc scope.Scope, su StoryUseCases, id uuid.UUID) (*financev1.RemoveFromStoryResponse, error) {
		return &financev1.RemoveFromStoryResponse{}, su.RemoveFromStory(ctx, sc, id)
	})
}

// NamePerson implements financev1connect.StoryServiceHandler.
func (s *RPCServer) NamePerson(ctx context.Context, req *financev1.NamePersonRequest) (*financev1.NamePersonResponse, error) {
	return storyCallID(ctx, s, "tx_id", req.GetTxId(), func(sc scope.Scope, su StoryUseCases, id uuid.UUID) (*financev1.NamePersonResponse, error) {
		return &financev1.NamePersonResponse{}, su.NamePerson(ctx, sc, id, req.GetName())
	})
}
