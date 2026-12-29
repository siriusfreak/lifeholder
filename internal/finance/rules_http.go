package finance

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// CategoryUseCases is what the HTTP layer needs for the category queue and rule editing.
type CategoryUseCases interface {
	CreateRuleWith(ctx context.Context, sc scope.Scope, r Rule, retro bool) (Rule, int, error)
	UpdateRule(ctx context.Context, sc scope.Scope, id uuid.UUID, p RulePatch) (Rule, error)
	ReorderRules(ctx context.Context, sc scope.Scope, ids []uuid.UUID) ([]Rule, error)
	ApplyRule(ctx context.Context, sc scope.Scope, id uuid.UUID) (int, error)
	PreviewRule(ctx context.Context, sc scope.Scope, r Rule) (RulePreview, error)
	CategoryReview(ctx context.Context, sc scope.Scope, ls ListScope, withLow bool) (CategoryQueue, error)
	Recategorize(ctx context.Context, sc scope.Scope, ch BulkCategoryChange) (BulkResult, error)
	ExplainCategory(ctx context.Context, sc scope.Scope, id uuid.UUID) (CategoryExplanation, error)
	ListRules(ctx context.Context, sc scope.Scope) ([]Rule, error)
}

var _ CategoryUseCases = (*Service)(nil)

// errNotWired: the category use cases are not wired (404).
var errNotWired = fmt.Errorf("%w: not wired", ErrNotFound)

// ruleProblem adds the rule errors to errProblem.
func ruleProblem(err error) (problemResponse, bool) {
	if errors.Is(err, ErrRuleExists) {
		return problemResponse{http.StatusConflict, apicommon.NewProblem(http.StatusConflict, "rule_exists",
			"a rule with these conditions exists")}, true
	}
	return errProblem(err)
}

// catScope returns the caller's scope and the category use cases.
func (s *Server) catScope(ctx context.Context) (scope.Scope, CategoryUseCases, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return sc, nil, err
	}
	if s.cats == nil {
		return sc, nil, errNotWired
	}
	return sc, s.cats, nil
}

func parseRuleAmount(s *string) (*decimal.Decimal, error) {
	if s == nil || *s == "" {
		return nil, nil
	}
	d, err := decimal.NewFromString(*s)
	if err != nil {
		return nil, fmt.Errorf("%w: rule amount", ErrInvalid)
	}
	return &d, nil
}

// ruleConditions is what NewRule, RulePreviewRequest and BulkRule share (REST and RPC).
type ruleConditions struct {
	field      RuleField
	op         RuleOp
	value      string
	name       *string
	direction  *RuleDirection
	min, max   *string
	account    *uuid.UUID
	tag        *TaxTag
	visibility *scope.Visibility
	priority   *int
}

// apiRuleConditions is ruleConditions from the REST types.
func apiRuleConditions(field api.RuleField, op api.RuleOp, value string, name *string, direction *api.RuleDirection,
	min, max *string, account *uuid.UUID, tag *api.TaxTag, visibility *apicommon.Visibility, priority *int) ruleConditions {
	c := ruleConditions{field: RuleField(field), op: RuleOp(op), value: value, name: name, min: min, max: max, account: account,
		priority: priority}
	if direction != nil {
		d := RuleDirection(*direction)
		c.direction = &d
	}
	if tag != nil {
		t := TaxTag(*tag)
		c.tag = &t
	}
	if visibility != nil {
		v := scope.Visibility(*visibility)
		c.visibility = &v
	}
	return c
}

func (c ruleConditions) rule(category string) (Rule, error) {
	r := Rule{Field: c.field, Op: c.op, Value: c.value, CategoryKey: category, AccountID: c.account}
	if c.name != nil {
		r.Name = *c.name
	}
	if c.direction != nil {
		r.Direction = *c.direction
	}
	if c.tag != nil {
		r.TaxTag = *c.tag
	}
	if c.visibility != nil {
		r.Visibility = *c.visibility
	}
	if c.priority != nil {
		r.Priority = *c.priority
	}
	var err error
	if r.AmountMin, err = parseRuleAmount(c.min); err != nil {
		return Rule{}, err
	}
	if r.AmountMax, err = parseRuleAmount(c.max); err != nil {
		return Rule{}, err
	}
	return r, nil
}

// ListRules implements api.StrictServerInterface.
func (s *Server) ListRules(ctx context.Context, _ api.ListRulesRequestObject) (api.ListRulesResponseObject, error) {
	fail := func(err error) (api.ListRulesResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ListRulesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	rules, err := s.uc.ListRules(ctx, sc)
	if err != nil {
		return fail(err)
	}
	out := make(api.ListRules200JSONResponse, len(rules))
	for i, r := range rules {
		out[i] = ruleToAPI(r, sc)
	}
	return out, nil
}

// CreateRule implements api.StrictServerInterface.
func (s *Server) CreateRule(ctx context.Context, req api.CreateRuleRequestObject) (api.CreateRuleResponseObject, error) {
	fail := func(err error) (api.CreateRuleResponseObject, error) {
		if pr, ok := ruleProblem(err); ok {
			return api.CreateRuledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid))
	}
	b := req.Body
	r, err := apiRuleConditions(b.Field, b.Op, b.Value, b.Name, b.Direction, b.AmountMin, b.AmountMax, b.AccountId, b.TaxTag,
		b.Visibility, b.Priority).rule(b.Category)
	if err != nil {
		return fail(err)
	}
	created, err := s.createRule(ctx, sc, r, b.ApplyToExisting != nil && *b.ApplyToExisting)
	if err != nil {
		return fail(err)
	}
	return api.CreateRule201JSONResponse(ruleToAPI(created, sc)), nil
}

// createRule creates r; retro (apply to existing bookings) needs the category use cases.
func (s *Server) createRule(ctx context.Context, sc scope.Scope, r Rule, retro bool) (Rule, error) {
	if !retro {
		return s.uc.CreateRule(ctx, sc, r)
	}
	if s.cats == nil {
		return Rule{}, errNotWired
	}
	created, _, err := s.cats.CreateRuleWith(ctx, sc, r, true)
	return created, err
}

// UpdateRule implements api.StrictServerInterface.
func (s *Server) UpdateRule(ctx context.Context, req api.UpdateRuleRequestObject) (api.UpdateRuleResponseObject, error) {
	fail := func(err error) (api.UpdateRuleResponseObject, error) {
		if pr, ok := ruleProblem(err); ok {
			return api.UpdateRuledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	b := req.Body
	if b == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid))
	}
	onlyStatus := b.Name == nil && b.Field == nil && b.Op == nil && b.Value == nil && b.AmountMin == nil && b.AmountMax == nil &&
		b.Clear == nil && b.Direction == nil && b.AccountId == nil && b.Category == nil && b.TaxTag == nil &&
		b.Visibility == nil && b.Priority == nil
	p := RulePatch{Name: b.Name, Value: b.Value, Category: b.Category, Priority: b.Priority, AccountID: b.AccountId}
	if b.Status != nil {
		st := RuleStatus(*b.Status)
		p.Status = &st
	}
	if b.Field != nil {
		f := RuleField(*b.Field)
		p.Field = &f
	}
	if b.Op != nil {
		op := RuleOp(*b.Op)
		p.Op = &op
	}
	if b.Direction != nil {
		d := RuleDirection(*b.Direction)
		p.Direction = &d
	}
	if b.TaxTag != nil {
		tag := TaxTag(*b.TaxTag)
		p.TaxTag = &tag
	}
	if b.Visibility != nil {
		v := scope.Visibility(*b.Visibility)
		p.Visibility = &v
	}
	if p.AmountMin, err = parseRuleAmount(b.AmountMin); err != nil {
		return fail(err)
	}
	if p.AmountMax, err = parseRuleAmount(b.AmountMax); err != nil {
		return fail(err)
	}
	if b.Clear != nil {
		for _, c := range *b.Clear {
			switch c {
			case api.AmountMin:
				p.ClearAmountMin = true
			case api.AmountMax:
				p.ClearAmountMax = true
			case api.AccountId:
				p.ClearAccount = true
			}
		}
	}
	r, err := s.patchRule(ctx, sc, req.Id, p, onlyStatus)
	if err != nil {
		return fail(err)
	}
	return api.UpdateRule200JSONResponse(ruleToAPI(r, sc)), nil
}

// patchRule applies p; a patch with nothing but the status (onlyStatus: the request named no other
// field) goes through SetRuleStatus, which works without the category use cases.
func (s *Server) patchRule(ctx context.Context, sc scope.Scope, id uuid.UUID, p RulePatch, onlyStatus bool) (Rule, error) {
	if onlyStatus {
		if p.Status == nil {
			return Rule{}, fmt.Errorf("%w: nothing to change", ErrInvalid)
		}
		return s.uc.SetRuleStatus(ctx, sc, id, *p.Status)
	}
	if s.cats == nil {
		return Rule{}, errNotWired
	}
	return s.cats.UpdateRule(ctx, sc, id, p)
}

// DeleteRule implements api.StrictServerInterface.
func (s *Server) DeleteRule(ctx context.Context, req api.DeleteRuleRequestObject) (api.DeleteRuleResponseObject, error) {
	fail := func(err error) (api.DeleteRuleResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.DeleteRuledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if err := s.uc.DeleteRule(ctx, sc, req.Id); err != nil {
		return fail(err)
	}
	return api.DeleteRule204Response{}, nil
}

// PreviewRule implements api.StrictServerInterface.
func (s *Server) PreviewRule(ctx context.Context, req api.PreviewRuleRequestObject) (api.PreviewRuleResponseObject, error) {
	fail := func(err error) (api.PreviewRuleResponseObject, error) {
		if pr, ok := ruleProblem(err); ok {
			return api.PreviewRuledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, uc, err := s.catScope(ctx)
	if err != nil {
		return fail(err)
	}
	b := req.Body
	if b == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid))
	}
	r, err := apiRuleConditions(b.Field, b.Op, b.Value, nil, b.Direction, b.AmountMin, b.AmountMax, b.AccountId, b.TaxTag,
		b.Visibility, b.Priority).rule(b.Category)
	if err != nil {
		return fail(err)
	}
	if b.Id != nil {
		r.ID = *b.Id
	}
	p, err := uc.PreviewRule(ctx, sc, r)
	if err != nil {
		return fail(err)
	}
	out := api.PreviewRule200JSONResponse{Matches: p.Matches, Change: p.Change, Same: p.Same, Protected: p.Protected,
		Shadowed: p.Shadowed, Review: p.Review, Sample: make([]api.RuleMatch, len(p.Sample))}
	for i, m := range p.Sample {
		am := api.RuleMatch{Id: m.ID, BookingDate: openapi_types.Date{Time: m.Date}, Amount: apicommon.NewMoney(m.Amount, m.Currency),
			Name: m.Name, AccountName: m.AccountName, Category: optional(m.Category), NeedsReview: m.Review,
			Outcome: api.RuleMatchOutcome(m.Outcome)}
		if m.Source != "" {
			cs := api.CategorySource(m.Source)
			am.CategorySource = &cs
		}
		out.Sample[i] = am
	}
	return out, nil
}

// ReorderRules implements api.StrictServerInterface.
func (s *Server) ReorderRules(ctx context.Context, req api.ReorderRulesRequestObject) (api.ReorderRulesResponseObject, error) {
	fail := func(err error) (api.ReorderRulesResponseObject, error) {
		if pr, ok := ruleProblem(err); ok {
			return api.ReorderRulesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, uc, err := s.catScope(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid))
	}
	rules, err := uc.ReorderRules(ctx, sc, req.Body.Ids)
	if err != nil {
		return fail(err)
	}
	out := make(api.ReorderRules200JSONResponse, len(rules))
	for i, r := range rules {
		out[i] = ruleToAPI(r, sc)
	}
	return out, nil
}

// ApplyRule implements api.StrictServerInterface.
func (s *Server) ApplyRule(ctx context.Context, req api.ApplyRuleRequestObject) (api.ApplyRuleResponseObject, error) {
	fail := func(err error) (api.ApplyRuleResponseObject, error) {
		if pr, ok := ruleProblem(err); ok {
			return api.ApplyRuledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, uc, err := s.catScope(ctx)
	if err != nil {
		return fail(err)
	}
	n, r, err := applyRule(ctx, uc, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	return api.ApplyRule200JSONResponse{Changed: n, Rule: ruleToAPI(r, sc)}, nil
}

// applyRule applies the rule to the bookings already categorised and returns how many changed
// and the rule as it is now.
func applyRule(ctx context.Context, uc CategoryUseCases, sc scope.Scope, id uuid.UUID) (int, Rule, error) {
	n, err := uc.ApplyRule(ctx, sc, id)
	if err != nil {
		return 0, Rule{}, err
	}
	rules, err := uc.ListRules(ctx, sc)
	if err != nil {
		return 0, Rule{}, err
	}
	for _, r := range rules {
		if r.ID == id {
			return n, r, nil
		}
	}
	return 0, Rule{}, ErrNotFound
}

// CategoryReview implements api.StrictServerInterface.
func (s *Server) CategoryReview(ctx context.Context, req api.CategoryReviewRequestObject) (api.CategoryReviewResponseObject, error) {
	fail := func(err error) (api.CategoryReviewResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.CategoryReviewdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, uc, err := s.catScope(ctx)
	if err != nil {
		return fail(err)
	}
	ls := ListAll
	if req.Params.Scope != nil {
		ls = ListScope(*req.Params.Scope)
	}
	withLow := req.Params.Low == nil || *req.Params.Low
	q, err := uc.CategoryReview(ctx, sc, ls, withLow)
	if err != nil {
		return fail(err)
	}
	out := api.CategoryReview200JSONResponse{Total: q.Total, Review: q.Review, Uncategorised: q.Pending, LowConfidence: q.Low,
		Truncated: q.Truncated, Groups: make([]api.ReviewGroup, len(q.Groups))}
	for i, g := range q.Groups {
		ag := api.ReviewGroup{Key: g.Key, Kind: api.ReviewGroupKind(g.Kind), Label: g.Label, Count: g.Count,
			ReviewCount: g.ReviewCount, LowCount: g.LowCount, Total: apicommon.NewMoney(g.Total, g.Currency),
			FirstDate: openapi_types.Date{Time: g.First}, LastDate: openapi_types.Date{Time: g.Last},
			SuggestedCategory: optional(g.Suggested), Accounts: g.Accounts, Ids: g.IDs, Items: make([]api.ReviewItem, len(g.Items)),
			RuleValue: optional(g.RuleValue)}
		if ag.Accounts == nil {
			ag.Accounts = []string{}
		}
		if g.RuleField != "" {
			f := api.RuleField(g.RuleField)
			ag.RuleField = &f
		}
		for j, it := range g.Items {
			ai := api.ReviewItem{Id: it.ID, BookingDate: openapi_types.Date{Time: it.Date}, Amount: apicommon.NewMoney(it.Amount, it.Currency),
				Name: it.Name, Purpose: it.Purpose, AccountName: it.AccountName, Category: optional(it.Category),
				SuggestedCategory: optional(it.Suggested), CategoryConfidence: it.Confidence, Reason: api.ReviewItemReason(it.Reason()),
				Shared: it.Shared, IsMine: it.Mine}
			if it.Source != "" {
				cs := api.CategorySource(it.Source)
				ai.CategorySource = &cs
			}
			ag.Items[j] = ai
		}
		out.Groups[i] = ag
	}
	return out, nil
}

// Recategorize implements api.StrictServerInterface.
func (s *Server) Recategorize(ctx context.Context, req api.RecategorizeRequestObject) (api.RecategorizeResponseObject, error) {
	fail := func(err error) (api.RecategorizeResponseObject, error) {
		if pr, ok := ruleProblem(err); ok {
			return api.RecategorizedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, uc, err := s.catScope(ctx)
	if err != nil {
		return fail(err)
	}
	b := req.Body
	if b == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid))
	}
	ch := BulkCategoryChange{IDs: b.Ids, Category: b.Category, Retro: b.ApplyToExisting != nil && *b.ApplyToExisting}
	if b.TaxTag != nil {
		tag := TaxTag(*b.TaxTag)
		ch.TaxTag = &tag
	}
	if br := b.Rule; br != nil {
		r, err := apiRuleConditions(br.Field, br.Op, br.Value, br.Name, br.Direction, br.AmountMin, br.AmountMax, br.AccountId,
			br.TaxTag, br.Visibility, nil).rule(b.Category)
		if err != nil {
			return fail(err)
		}
		ch.Rule = &r
	}
	res, err := uc.Recategorize(ctx, sc, ch)
	if err != nil {
		return fail(err)
	}
	out := api.Recategorize200JSONResponse{Changed: res.Changed, Skipped: res.Skipped, RuleCreated: res.RuleCreated,
		RuleApplied: res.RuleApplied}
	if res.Rule != nil {
		r := ruleToAPI(*res.Rule, sc)
		out.Rule = &r
	}
	return out, nil
}

// ExplainCategory implements api.StrictServerInterface.
func (s *Server) ExplainCategory(ctx context.Context, req api.ExplainCategoryRequestObject) (api.ExplainCategoryResponseObject, error) {
	fail := func(err error) (api.ExplainCategoryResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ExplainCategorydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, uc, err := s.catScope(ctx)
	if err != nil {
		return fail(err)
	}
	e, err := uc.ExplainCategory(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	out := api.ExplainCategory200JSONResponse{Category: optional(e.Category), Confidence: e.Confidence, NeedsReview: e.NeedsReview,
		SuggestedCategory: optional(e.Suggested), CategorizedAt: e.CategorizedAt, RuleGone: e.RuleGone, Keyword: optional(e.Keyword),
		Merchant: optional(e.Merchant), MerchantKey: optional(e.MerchantKey), Model: optional(e.Model), ByMe: e.ByMe}
	if e.Source != "" {
		cs := api.CategorySource(e.Source)
		out.CategorySource = &cs
	}
	if e.Rule != nil {
		r := ruleToAPI(*e.Rule, sc)
		out.Rule = &r
	}
	if e.NowRule != nil {
		r := ruleToAPI(*e.NowRule, sc)
		out.NowRule = &r
	}
	if e.Hard != "" {
		h := api.CategoryExplanationHard(e.Hard)
		out.Hard = &h
	}
	if e.MerchantKnowledge != "" {
		k := api.CategoryExplanationMerchantKnowledge(e.MerchantKnowledge)
		out.MerchantKnowledge = &k
	}
	if e.PairOverride != "" {
		o := api.CategoryExplanationPairOverride(e.PairOverride)
		out.PairOverride = &o
	}
	if p := e.Pair; p != nil {
		tp := txToAPI(Transaction{Pair: p}, sc).Pair
		out.Pair = tp
	}
	if l := e.LastChange; l != nil {
		cl := api.CategoryChangeLog{At: l.At, From: optional(l.From), To: l.To, Proposal: l.Proposal}
		if l.FromSrc != "" {
			cs := api.CategorySource(l.FromSrc)
			cl.FromSource = &cs
		}
		out.LastChange = &cl
	}
	return out, nil
}

// ruleForViewer is r as the caller may see it: the direction defaults to any, and the other
// member's household rule shows no hits (they count that member's private bookings too) and no
// account no longer shared (the name RLS hides must not show up as an id).
func ruleForViewer(r Rule, sc scope.Scope) (Rule, bool) {
	if r.Direction == "" {
		r.Direction = DirAny
	}
	mine := r.OwnerID == sc.UserID
	if !mine {
		r.Hits = 0
		if r.AccountName == "" {
			r.AccountID = nil
		}
	}
	return r, mine
}

func ruleToAPI(r Rule, sc scope.Scope) api.Rule {
	r, mine := ruleForViewer(r, sc)
	out := api.Rule{Id: r.ID, OwnerId: r.OwnerID, IsMine: mine, Visibility: apicommon.Visibility(r.Visibility),
		Field: api.RuleField(r.Field), Op: api.RuleOp(r.Op), Value: r.Value, Category: r.CategoryKey,
		Status: api.RuleStatus(r.Status), Hits: r.Hits, CreatedAt: r.CreatedAt, Name: r.Name, Priority: r.Priority,
		Direction: api.RuleDirection(r.Direction), AccountId: r.AccountID, AccountName: optional(r.AccountName),
		AppliedAt: r.AppliedAt}
	if r.TaxTag != "" {
		tag := api.TaxTag(r.TaxTag)
		out.TaxTag = &tag
	}
	if r.AmountMin != nil {
		v := r.AmountMin.StringFixed(2)
		out.AmountMin = &v
	}
	if r.AmountMax != nil {
		v := r.AmountMax.StringFixed(2)
		out.AmountMax = &v
	}
	return out
}
