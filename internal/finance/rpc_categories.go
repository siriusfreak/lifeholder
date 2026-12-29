package finance

import (
	"context"
	"strconv"

	"github.com/google/uuid"

	financev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// CategoryService of RPCServer (rpc.go).

// protoRule is what CreateRuleRequest, PreviewRuleRequest and BulkRule share.
type protoRule struct {
	field      financev1.RuleField
	op         financev1.RuleOp
	value      string
	name       *string
	direction  *financev1.RuleDirection
	min, max   *string
	account    *string
	tag        *financev1.TaxTag
	visibility *commonv1.Visibility
	priority   *int32
}

// rule reads the conditions as ruleConditions does the REST ones.
func (p protoRule) rule(category string) (Rule, error) {
	c := ruleConditions{field: RuleField(protoconv.Short(p.field)), op: RuleOp(protoconv.Short(p.op)), value: p.value, name: p.name,
		min: p.min, max: p.max, tag: taxTagOf(p.tag)}
	if p.direction != nil {
		d := RuleDirection(protoconv.Short(*p.direction))
		c.direction = &d
	}
	var err error
	if c.account, err = parseOptionalID("account_id", p.account); err != nil {
		return Rule{}, err
	}
	if c.visibility, err = visibilityOf("visibility", p.visibility); err != nil {
		return Rule{}, err
	}
	if p.priority != nil {
		n := int(*p.priority)
		c.priority = &n
	}
	return c.rule(category)
}

// catCall is call with the category use cases (404 when they are not wired, as catScope).
func catCall[R any](ctx context.Context, s *RPCServer, fn func(sc scope.Scope, uc CategoryUseCases) (R, error)) (R, error) {
	return call(ctx, func(sc scope.Scope) (R, error) {
		if s.srv.cats == nil {
			var zero R
			return zero, errNotWired
		}
		return fn(sc, s.srv.cats)
	})
}

// scopeCall is call with the scoped-correction use cases.
func scopeCall[R any](ctx context.Context, s *RPCServer, fn func(sc scope.Scope, uc CatScopeUseCases) (R, error)) (R, error) {
	return call(ctx, func(sc scope.Scope) (R, error) {
		if s.srv.scopes == nil {
			var zero R
			return zero, ErrNotFound
		}
		return fn(sc, s.srv.scopes)
	})
}

func parseIDs(field string, raw []string) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, len(raw))
	for i, r := range raw {
		id, err := parseID(field+"["+strconv.Itoa(i)+"]", r)
		if err != nil {
			return nil, err
		}
		out[i] = id
	}
	return out, nil
}

// ListCategories implements financev1connect.CategoryServiceHandler.
func (s *RPCServer) ListCategories(ctx context.Context, _ *financev1.ListCategoriesRequest) (*financev1.ListCategoriesResponse, error) {
	return call(ctx, func(scope.Scope) (*financev1.ListCategoriesResponse, error) {
		out := &financev1.ListCategoriesResponse{Categories: make([]*financev1.Category, len(Categories))}
		for i, c := range Categories {
			out.Categories[i] = &financev1.Category{Key: c.Key, Parent: optional(c.Parent), Kind: enumOf[financev1.CategoryKind](string(c.Kind)),
				NameDe: c.DE, NameRu: c.RU, NameEn: c.EN, TaxTag: optionalEnum[financev1.TaxTag](string(c.TaxTag)),
				TaxTagKey: optional(string(c.TaxTag))}
		}
		return out, nil
	})
}

// CategoryReview implements financev1connect.CategoryServiceHandler.
func (s *RPCServer) CategoryReview(ctx context.Context, req *financev1.CategoryReviewRequest) (*financev1.CategoryReviewResponse, error) {
	return catCall(ctx, s, func(sc scope.Scope, uc CategoryUseCases) (*financev1.CategoryReviewResponse, error) {
		ls, err := listScopeOf(req.GetScope())
		if err != nil {
			return nil, err
		}
		q, err := uc.CategoryReview(ctx, sc, ls, req.Low == nil || req.GetLow())
		if err != nil {
			return nil, err
		}
		out := &financev1.CategoryReviewResponse{Total: int32(q.Total), Review: int32(q.Review), Uncategorised: int32(q.Pending),
			LowConfidence: int32(q.Low), Truncated: q.Truncated, Groups: make([]*financev1.ReviewGroup, len(q.Groups))}
		for i, g := range q.Groups {
			pg := &financev1.ReviewGroup{Key: g.Key, Kind: enumOf[financev1.ReviewGroupKind](g.Kind), Label: g.Label, Count: int32(g.Count),
				ReviewCount: int32(g.ReviewCount), LowCount: int32(g.LowCount), Total: moneyOf(g.Total, g.Currency),
				FirstDate: clock.FormatDate(g.First), LastDate: clock.FormatDate(g.Last), SuggestedCategory: optional(g.Suggested),
				Accounts: g.Accounts, Ids: make([]string, len(g.IDs)), Items: make([]*financev1.ReviewItem, len(g.Items)),
				RuleField: optionalEnum[financev1.RuleField](string(g.RuleField)), RuleValue: optional(g.RuleValue)}
			for j, id := range g.IDs {
				pg.Ids[j] = id.String()
			}
			for j, it := range g.Items {
				pg.Items[j] = &financev1.ReviewItem{Id: it.ID.String(), BookingDate: clock.FormatDate(it.Date),
					Amount: moneyOf(it.Amount, it.Currency), Name: it.Name, Purpose: it.Purpose, AccountName: it.AccountName,
					Category: optional(it.Category), SuggestedCategory: optional(it.Suggested),
					CategorySource: optionalEnum[financev1.CategorySource](string(it.Source)), CategoryConfidence: it.Confidence,
					Reason: enumOf[financev1.ReviewItemReason](it.Reason()), Shared: it.Shared, IsMine: it.Mine}
			}
			out.Groups[i] = pg
		}
		return out, nil
	})
}

// Recategorize implements financev1connect.CategoryServiceHandler.
func (s *RPCServer) Recategorize(ctx context.Context, req *financev1.RecategorizeRequest) (*financev1.RecategorizeResponse, error) {
	return catCall(ctx, s, func(sc scope.Scope, uc CategoryUseCases) (*financev1.RecategorizeResponse, error) {
		ids, err := parseIDs("ids", req.GetIds())
		if err != nil {
			return nil, err
		}
		ch := BulkCategoryChange{IDs: ids, Category: req.GetCategory(), TaxTag: optionalTaxTagString(req.TaxTag),
			Retro: req.GetApplyToExisting()}
		if br := req.GetRule(); br != nil {
			r, err := protoRule{field: br.GetField(), op: br.GetOp(), value: br.GetValue(), name: br.Name, direction: br.Direction,
				min: br.AmountMin, max: br.AmountMax, account: br.AccountId, tag: br.TaxTag, visibility: br.Visibility}.rule(req.GetCategory())
			if err != nil {
				return nil, apperr.Under("rule", err)
			}
			ch.Rule = &r
		}
		res, err := uc.Recategorize(ctx, sc, ch)
		if err != nil {
			return nil, err
		}
		return &financev1.RecategorizeResponse{Changed: int32(res.Changed), Skipped: int32(res.Skipped),
			Rule: optionalRuleToProto(res.Rule, sc), RuleCreated: res.RuleCreated, RuleApplied: int32(res.RuleApplied)}, nil
	})
}

// ExplainCategory implements financev1connect.CategoryServiceHandler.
func (s *RPCServer) ExplainCategory(ctx context.Context, req *financev1.ExplainCategoryRequest) (*financev1.ExplainCategoryResponse, error) {
	return catCall(ctx, s, func(sc scope.Scope, uc CategoryUseCases) (*financev1.ExplainCategoryResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		e, err := uc.ExplainCategory(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		out := &financev1.ExplainCategoryResponse{Category: optional(e.Category),
			CategorySource: optionalEnum[financev1.CategorySource](string(e.Source)), Confidence: e.Confidence,
			NeedsReview: e.NeedsReview, SuggestedCategory: optional(e.Suggested), CategorizedAt: optionalTimestamp(e.CategorizedAt),
			Rule: optionalRuleToProto(e.Rule, sc), RuleGone: e.RuleGone, Hard: optionalEnum[financev1.HardRule](e.Hard),
			Keyword: optional(e.Keyword), Merchant: optional(e.Merchant), MerchantKey: optional(e.MerchantKey),
			MerchantKnowledge: optionalEnum[financev1.MerchantKnowledge](e.MerchantKnowledge), Model: optional(e.Model),
			Pair: pairToProto(e.Pair), PairOverride: optionalEnum[financev1.PairOverride](string(e.PairOverride)), ByMe: e.ByMe,
			NowRule: optionalRuleToProto(e.NowRule, sc)}
		if l := e.LastChange; l != nil {
			out.LastChange = &financev1.CategoryChangeLog{At: timestamp(l.At), From: optional(l.From),
				FromSource: optionalEnum[financev1.CategorySource](string(l.FromSrc)), To: l.To, Proposal: l.Proposal}
		}
		return out, nil
	})
}

// PreviewCategoryScope implements financev1connect.CategoryServiceHandler.
func (s *RPCServer) PreviewCategoryScope(ctx context.Context, req *financev1.PreviewCategoryScopeRequest) (*financev1.PreviewCategoryScopeResponse, error) {
	return scopeCall(ctx, s, func(sc scope.Scope, uc CatScopeUseCases) (*financev1.PreviewCategoryScopeResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		vis, err := visibilityOf("rule_visibility", req.RuleVisibility)
		if err != nil {
			return nil, err
		}
		p, err := uc.PreviewCategoryScope(ctx, sc, id, req.GetCategory(), derefVisibility(vis))
		if err != nil {
			return nil, err
		}
		out := &financev1.PreviewCategoryScopeResponse{NoAuto: p.NoAuto, Future: int32(p.Future), Retro: int32(p.Retro),
			Locked: int32(p.Locked), Protected: int32(p.Protected), Shadowed: int32(p.Shadowed), Same: int32(p.Same), Auto: int32(p.Auto),
			Sample: ruleMatchesToProto(p.Sample), ExistingRule: optionalRuleToProto(p.ExistingRule, sc)}
		if k := p.Key; k != nil {
			out.Key = &financev1.ScopeKey{Field: enumOf[financev1.MerchantField](string(k.Field)), Value: k.Value, Label: k.Label,
				Intermediary: k.Intermediary}
		}
		return out, nil
	})
}

func derefVisibility(v *scope.Visibility) scope.Visibility {
	if v == nil {
		return ""
	}
	return *v
}

// CategorizeScoped implements financev1connect.CategoryServiceHandler.
func (s *RPCServer) CategorizeScoped(ctx context.Context, req *financev1.CategorizeScopedRequest) (*financev1.CategorizeScopedResponse, error) {
	return scopeCall(ctx, s, func(sc scope.Scope, uc CatScopeUseCases) (*financev1.CategorizeScopedResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		vis, err := visibilityOf("rule_visibility", req.RuleVisibility)
		if err != nil {
			return nil, err
		}
		in := ScopeInput{Category: req.GetCategory(), TaxTag: optionalTaxTagString(req.TaxTag),
			Scope: CorrectionScope(protoconv.Short(req.GetScope())), RuleVisibility: derefVisibility(vis), NeverAuto: req.NeverAuto}
		r, err := uc.CategorizeScoped(ctx, sc, id, in)
		if err != nil {
			return nil, err
		}
		return &financev1.CategorizeScopedResponse{Transaction: txToProto(r.Transaction, sc), Rule: optionalRuleToProto(r.Rule, sc),
			Applied: int32(r.Applied), Locked: int32(r.Locked), NoAuto: r.NoAuto}, nil
	})
}

// ListRules implements financev1connect.CategoryServiceHandler.
func (s *RPCServer) ListRules(ctx context.Context, _ *financev1.ListRulesRequest) (*financev1.ListRulesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.ListRulesResponse, error) {
		rules, err := s.srv.uc.ListRules(ctx, sc)
		if err != nil {
			return nil, err
		}
		return &financev1.ListRulesResponse{Rules: rulesToProto(rules, sc)}, nil
	})
}

// CreateRule implements financev1connect.CategoryServiceHandler.
func (s *RPCServer) CreateRule(ctx context.Context, req *financev1.CreateRuleRequest) (*financev1.CreateRuleResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.CreateRuleResponse, error) {
		r, err := protoRule{field: req.GetField(), op: req.GetOp(), value: req.GetValue(), name: req.Name, direction: req.Direction,
			min: req.AmountMin, max: req.AmountMax, account: req.AccountId, tag: req.TaxTag, visibility: req.Visibility,
			priority: req.Priority}.rule(req.GetCategory())
		if err != nil {
			return nil, err
		}
		created, err := s.srv.createRule(ctx, sc, r, req.GetApplyToExisting())
		if err != nil {
			return nil, err
		}
		return &financev1.CreateRuleResponse{Rule: ruleToProto(created, sc)}, nil
	})
}

// UpdateRule implements financev1connect.CategoryServiceHandler.
func (s *RPCServer) UpdateRule(ctx context.Context, req *financev1.UpdateRuleRequest) (*financev1.UpdateRuleResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.UpdateRuleResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		onlyStatus := req.Name == nil && req.Field == nil && req.Op == nil && req.Value == nil && req.AmountMin == nil &&
			req.AmountMax == nil && len(req.GetClear()) == 0 && req.Direction == nil && req.AccountId == nil && req.Category == nil &&
			req.TaxTag == nil && req.Visibility == nil && req.Priority == nil
		p := RulePatch{Name: req.Name, Value: req.Value, Category: req.Category, TaxTag: optionalTaxTagString(req.TaxTag)}
		if req.Status != nil {
			st := RuleStatus(protoconv.Short(req.GetStatus()))
			p.Status = &st
		}
		if req.Field != nil {
			f := RuleField(protoconv.Short(req.GetField()))
			p.Field = &f
		}
		if req.Op != nil {
			op := RuleOp(protoconv.Short(req.GetOp()))
			p.Op = &op
		}
		if req.Direction != nil {
			d := RuleDirection(protoconv.Short(req.GetDirection()))
			p.Direction = &d
		}
		if req.Priority != nil {
			n := int(req.GetPriority())
			p.Priority = &n
		}
		if p.AccountID, err = parseOptionalID("account_id", req.AccountId); err != nil {
			return nil, err
		}
		if p.Visibility, err = visibilityOf("visibility", req.Visibility); err != nil {
			return nil, err
		}
		if p.AmountMin, err = parseRuleAmount(req.AmountMin); err != nil {
			return nil, err
		}
		if p.AmountMax, err = parseRuleAmount(req.AmountMax); err != nil {
			return nil, err
		}
		for _, c := range req.GetClear() {
			switch c {
			case financev1.RuleCondition_RULE_CONDITION_AMOUNT_MIN:
				p.ClearAmountMin = true
			case financev1.RuleCondition_RULE_CONDITION_AMOUNT_MAX:
				p.ClearAmountMax = true
			case financev1.RuleCondition_RULE_CONDITION_ACCOUNT_ID:
				p.ClearAccount = true
			}
		}
		r, err := s.srv.patchRule(ctx, sc, id, p, onlyStatus)
		if err != nil {
			return nil, err
		}
		return &financev1.UpdateRuleResponse{Rule: ruleToProto(r, sc)}, nil
	})
}

// DeleteRule implements financev1connect.CategoryServiceHandler.
func (s *RPCServer) DeleteRule(ctx context.Context, req *financev1.DeleteRuleRequest) (*financev1.DeleteRuleResponse, error) {
	return call(ctx, func(sc scope.Scope) (*financev1.DeleteRuleResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &financev1.DeleteRuleResponse{}, s.srv.uc.DeleteRule(ctx, sc, id)
	})
}

// PreviewRule implements financev1connect.CategoryServiceHandler.
func (s *RPCServer) PreviewRule(ctx context.Context, req *financev1.PreviewRuleRequest) (*financev1.PreviewRuleResponse, error) {
	return catCall(ctx, s, func(sc scope.Scope, uc CategoryUseCases) (*financev1.PreviewRuleResponse, error) {
		r, err := protoRule{field: req.GetField(), op: req.GetOp(), value: req.GetValue(), direction: req.Direction,
			min: req.AmountMin, max: req.AmountMax, account: req.AccountId, tag: req.TaxTag, visibility: req.Visibility,
			priority: req.Priority}.rule(req.GetCategory())
		if err != nil {
			return nil, err
		}
		if req.Id != nil {
			if r.ID, err = parseID("id", req.GetId()); err != nil {
				return nil, err
			}
		}
		p, err := uc.PreviewRule(ctx, sc, r)
		if err != nil {
			return nil, err
		}
		return &financev1.PreviewRuleResponse{Matches: int32(p.Matches), Change: int32(p.Change), Same: int32(p.Same),
			Protected: int32(p.Protected), Shadowed: int32(p.Shadowed), Review: int32(p.Review), Sample: ruleMatchesToProto(p.Sample)}, nil
	})
}

// ReorderRules implements financev1connect.CategoryServiceHandler.
func (s *RPCServer) ReorderRules(ctx context.Context, req *financev1.ReorderRulesRequest) (*financev1.ReorderRulesResponse, error) {
	return catCall(ctx, s, func(sc scope.Scope, uc CategoryUseCases) (*financev1.ReorderRulesResponse, error) {
		ids, err := parseIDs("ids", req.GetIds())
		if err != nil {
			return nil, err
		}
		rules, err := uc.ReorderRules(ctx, sc, ids)
		if err != nil {
			return nil, err
		}
		return &financev1.ReorderRulesResponse{Rules: rulesToProto(rules, sc)}, nil
	})
}

// ApplyRule implements financev1connect.CategoryServiceHandler.
func (s *RPCServer) ApplyRule(ctx context.Context, req *financev1.ApplyRuleRequest) (*financev1.ApplyRuleResponse, error) {
	return catCall(ctx, s, func(sc scope.Scope, uc CategoryUseCases) (*financev1.ApplyRuleResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		n, r, err := applyRule(ctx, uc, sc, id)
		if err != nil {
			return nil, err
		}
		return &financev1.ApplyRuleResponse{Changed: int32(n), Rule: ruleToProto(r, sc)}, nil
	})
}

// ListMerchantNoAuto implements financev1connect.CategoryServiceHandler.
func (s *RPCServer) ListMerchantNoAuto(ctx context.Context, _ *financev1.ListMerchantNoAutoRequest) (*financev1.ListMerchantNoAutoResponse, error) {
	return scopeCall(ctx, s, func(sc scope.Scope, uc CatScopeUseCases) (*financev1.ListMerchantNoAutoResponse, error) {
		list, err := uc.ListNoAuto(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &financev1.ListMerchantNoAutoResponse{Merchants: make([]*financev1.MerchantNoAuto, len(list))}
		for i, e := range list {
			out.Merchants[i] = noAutoToProto(e)
		}
		return out, nil
	})
}

// AddMerchantNoAuto implements financev1connect.CategoryServiceHandler.
func (s *RPCServer) AddMerchantNoAuto(ctx context.Context, req *financev1.AddMerchantNoAutoRequest) (*financev1.AddMerchantNoAutoResponse, error) {
	return scopeCall(ctx, s, func(sc scope.Scope, uc CatScopeUseCases) (*financev1.AddMerchantNoAutoResponse, error) {
		e, err := uc.AddNoAuto(ctx, sc, RuleField(protoconv.Short(req.GetField())), req.GetValue(), req.GetLabel())
		if err != nil {
			return nil, err
		}
		return &financev1.AddMerchantNoAutoResponse{Merchant: noAutoToProto(e)}, nil
	})
}

// DeleteMerchantNoAuto implements financev1connect.CategoryServiceHandler.
func (s *RPCServer) DeleteMerchantNoAuto(ctx context.Context, req *financev1.DeleteMerchantNoAutoRequest) (*financev1.DeleteMerchantNoAutoResponse, error) {
	return scopeCall(ctx, s, func(sc scope.Scope, uc CatScopeUseCases) (*financev1.DeleteMerchantNoAutoResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &financev1.DeleteMerchantNoAutoResponse{}, uc.DeleteNoAuto(ctx, sc, id)
	})
}
