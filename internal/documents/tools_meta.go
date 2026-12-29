package documents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// documents_plan_meta (AGENT-FIRST §3.2 papers_*, Этап 6): what a person settles about a document —
// its name, its type and the cases («Дела») it belongs to — as a plan the person applies. The name
// and the type are its owner's to change (the page's «Изменить»); a case takes any document the
// caller sees, as the case's «Добавить» does. Each change runs in the plan's transaction and keeps
// the document before and after; the revert sets back what is still as the plan left it.
//
// Tags: a document has none (neither the page nor the approved mockups have them), so the plan has
// no tags either; a person files a document by its type and its cases.

// ActionMeta is the kind of the document action.
const ActionMeta = "documents.meta"

// ToolPlanMeta plans it.
const ToolPlanMeta = "documents_plan_meta"

// subjectCase is how a case appears in refs and in a plan's diff (cases.SubjectCase).
const subjectCase = "case"

const (
	maxMetaDocs  = 20
	maxMetaCases = 10
)

// CaseLinks puts a document into cases and takes it out again, in the plan's transaction
// (cases.Service, adapted in server and bound late: cases is built after documents).
type CaseLinks interface {
	// DocumentInCase says whether the caller's own entry of the document is in the case; an error
	// wrapping ErrNotFound when the caller cannot see the case.
	DocumentInCase(ctx context.Context, tx pgx.Tx, sc scope.Scope, caseID, docID uuid.UUID) (bool, error)
	// LinkDocument adds the caller's entry (with e's day, note and origin when it puts one back).
	LinkDocument(ctx context.Context, tx pgx.Tx, sc scope.Scope, caseID, docID uuid.UUID, e CaseEntry) error
	// UnlinkDocument takes the caller's own entry out; ok is false when there was none.
	UnlinkDocument(ctx context.Context, tx pgx.Tx, sc scope.Scope, caseID, docID uuid.UUID) (CaseEntry, bool, error)
	// CaseVisibility is the visible case's visibility.
	CaseVisibility(ctx context.Context, tx pgx.Tx, caseID uuid.UUID) (scope.Visibility, error)
}

// CaseEntry is a document's entry in a case as it was taken out (YYYY-MM-DD day).
type CaseEntry struct {
	OccurredOn string `json:"occurred_on,omitempty"`
	Note       string `json:"note,omitempty"`
	Origin     string `json:"origin,omitempty"`
}

// UseCases binds the cases port of documents_plan_meta (nil: the plan takes no cases).
func (m *Module) UseCases(c CaseLinks) { m.svc.cases = c }

// MetaItem is one document of the plan: a nil or empty field keeps what the document has.
type MetaItem struct {
	DocumentID uuid.UUID   `json:"document_id"`
	Title      *string     `json:"title,omitempty"`
	Type       string      `json:"type,omitempty"`
	Link       []uuid.UUID `json:"link_cases,omitempty"`
	Unlink     []uuid.UUID `json:"unlink_cases,omitempty"`
}

// MetaParams are the action's parameters.
type MetaParams struct {
	Changes []MetaItem `json:"changes"`
}

// CaseChange is what happened to one case of a document.
type CaseChange struct {
	CaseID     uuid.UUID `json:"case_id"`
	Visibility string    `json:"visibility"`
	Op         string    `json:"op"` // link, unlink
	// Outcome: changed, or unchanged when the document already was (or was not) in the case.
	Outcome string `json:"outcome"`
	// Entry is the entry an unlink took out, for its revert.
	Entry *CaseEntry `json:"entry,omitempty"`
}

// MetaChange is what happened to one document.
type MetaChange struct {
	ID         uuid.UUID    `json:"id"`
	Visibility string       `json:"visibility"`
	Outcome    string       `json:"outcome"`
	BeforeName string       `json:"before_title"`
	AfterName  string       `json:"after_title"`
	BeforeType string       `json:"before_type"`
	AfterType  string       `json:"after_type"`
	Cases      []CaseChange `json:"cases"`
}

// MetaResult is the action's result.
type MetaResult struct {
	Changes []MetaChange `json:"changes"`
}

// MetaAction changes documents in the proposal owner's scope with the page's checks.
type MetaAction struct{ svc *Service }

// NewMetaAction is documents_plan_meta's action.
func NewMetaAction(svc *Service) MetaAction { return MetaAction{svc: svc} }

var (
	_ actions.Action        = MetaAction{}
	_ actions.DryRunner     = MetaAction{}
	_ actions.MCPApplicable = MetaAction{}
	_ actions.EmptyRefuser  = MetaAction{}
	_ actions.Differ        = MetaAction{}
	_ actions.DiffSpecer    = MetaAction{}
	_ actions.RiskClasser   = MetaAction{}
)

// Kind implements actions.Action.
func (MetaAction) Kind() string { return ActionMeta }

// DryRunSafe implements actions.DryRunner: database rows and events only.
func (MetaAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (MetaAction) MCPApplicable() {}

// RefuseEmpty implements actions.EmptyRefuser: documents already as planned are refused, not a card.
func (MetaAction) RefuseEmpty() {}

// BaseRisk implements actions.RiskClasser: C1 for the person's own private document; the server
// raises it for a shared document or case (documents_plan_meta's option says the same).
func (MetaAction) BaseRisk() actions.Risk { return actions.RiskC1 }

// DiffSpec implements actions.DiffSpecer: the rows are documents (and cases), whose resolvers say
// who sees them.
func (MetaAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: SubjectKind, Table: "documents"}
}

// ParamsSchema implements actions.Action.
func (MetaAction) ParamsSchema() json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"object","required":["changes"],"additionalProperties":false,
		"properties":{"changes":{"type":"array","minItems":1,"maxItems":%d,"items":{"type":"object",
		"required":["document_id"],"additionalProperties":false,"properties":{
		"document_id":{"type":"string","format":"uuid"},
		"title":{"type":"string","minLength":1,"maxLength":%d},
		"type":{"type":"string","enum":["receipt","invoice","bank_letter","tax_notice","insurance","contract","payslip","broker_statement","other"]},
		"link_cases":{"type":"array","maxItems":%d,"items":{"type":"string","format":"uuid"}},
		"unlink_cases":{"type":"array","maxItems":%d,"items":{"type":"string","format":"uuid"}}}}}}}`,
		maxMetaDocs, MaxTitle, maxMetaCases, maxMetaCases))
}

// title is the item's new name, cleaned as the page cleans it ("" keeps it).
func (it MetaItem) title() (string, error) {
	if it.Title == nil {
		return "", nil
	}
	t := cleanTitle(*it.Title)
	if t == "" {
		return "", fmt.Errorf("%w: title", ErrInvalid)
	}
	return t, nil
}

func (p MetaParams) check() error {
	if len(p.Changes) == 0 || len(p.Changes) > maxMetaDocs {
		return fmt.Errorf("%w: 1..%d documents", ErrInvalid, maxMetaDocs)
	}
	seen := map[uuid.UUID]bool{}
	for _, it := range p.Changes {
		if it.DocumentID == uuid.Nil || seen[it.DocumentID] {
			return fmt.Errorf("%w: one change per document", ErrInvalid)
		}
		seen[it.DocumentID] = true
		if it.Title == nil && it.Type == "" && len(it.Link) == 0 && len(it.Unlink) == 0 {
			return fmt.Errorf("%w: a change sets title, type or cases", ErrInvalid)
		}
		if _, err := it.title(); err != nil {
			return err
		}
		if it.Type != "" && !validDocType[it.Type] {
			return fmt.Errorf("%w: type", ErrInvalid)
		}
		if len(it.Link) > maxMetaCases || len(it.Unlink) > maxMetaCases {
			return fmt.Errorf("%w: at most %d cases each way", ErrInvalid, maxMetaCases)
		}
		cs := map[uuid.UUID]bool{}
		for _, c := range slices.Concat(it.Link, it.Unlink) {
			if c == uuid.Nil || cs[c] {
				return fmt.Errorf("%w: a case once per document", ErrInvalid)
			}
			cs[c] = true
		}
	}
	return nil
}

// checkMeta says whether the caller may make every change of p: a renamed or retyped document is
// their own, a case is one they see (and the cases port is bound), a document they see.
func (s *Service) checkMeta(ctx context.Context, sc scope.Scope, p MetaParams) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, it := range p.Changes {
			d, err := getDocument(ctx, tx, it.DocumentID, false, false)
			if err != nil {
				return err
			}
			if (it.Title != nil || it.Type != "") && d.OwnerID != sc.UserID {
				return ErrForbidden
			}
			if len(it.Link)+len(it.Unlink) > 0 && s.cases == nil {
				return fmt.Errorf("%w: cases are not available", ErrInvalid)
			}
			for _, c := range slices.Concat(it.Link, it.Unlink) {
				if _, err := s.cases.DocumentInCase(ctx, tx, sc, c, it.DocumentID); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// writeMeta stores a document's name and type (the page's rename, and the type a person sets) and
// publishes the change with the document's visibility.
func (s *Service) writeMeta(ctx context.Context, tx pgx.Tx, d Document, title, docType string, origin string) error {
	if title != d.Title {
		if err := setTitle(ctx, tx, d.ID, title); err != nil {
			return err
		}
	}
	if docType != deref(d.DocType) {
		var v any
		if docType != "" {
			v = docType
		}
		if _, err := tx.Exec(ctx, `UPDATE documents SET doc_type = $2 WHERE id = $1`, d.ID, v); err != nil {
			return err
		}
	}
	return s.publishFrom(ctx, tx, d, KindUpdated, d.Visibility, origin)
}

// Execute implements actions.Action; idempotent (a second run finds each document as planned).
func (a MetaAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p MetaParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	origin := "action:" + run.ProposalID.String()
	res := MetaResult{Changes: []MetaChange{}}
	for _, it := range p.Changes {
		d, err := getDocument(ctx, run.Tx, it.DocumentID, false, false)
		if err != nil {
			return nil, err
		}
		ch := MetaChange{ID: d.ID, Visibility: string(d.Visibility), Outcome: "unchanged", BeforeName: d.Title,
			AfterName: d.Title, BeforeType: deref(d.DocType), AfterType: deref(d.DocType), Cases: []CaseChange{}}
		if t, _ := it.title(); t != "" {
			ch.AfterName = t
		}
		if it.Type != "" {
			ch.AfterType = it.Type
		}
		if ch.AfterName != ch.BeforeName || ch.AfterType != ch.BeforeType {
			if d.OwnerID != run.Scope.UserID {
				return nil, ErrForbidden
			}
			if d, err = getDocument(ctx, run.Tx, it.DocumentID, false, true); err != nil {
				return nil, err
			}
			if err := a.svc.writeMeta(ctx, run.Tx, d, ch.AfterName, ch.AfterType, origin); err != nil {
				return nil, err
			}
			ch.Outcome = "changed"
		}
		for _, op := range []struct {
			name string
			ids  []uuid.UUID
		}{{"link", it.Link}, {"unlink", it.Unlink}} {
			for _, cid := range op.ids {
				cc, err := a.caseChange(ctx, run, d.ID, cid, op.name)
				if err != nil {
					return nil, err
				}
				if cc.Outcome == "changed" {
					ch.Outcome = "changed"
				}
				ch.Cases = append(ch.Cases, cc)
			}
		}
		res.Changes = append(res.Changes, ch)
	}
	return json.Marshal(res)
}

func (a MetaAction) caseChange(ctx context.Context, run actions.Run, docID, caseID uuid.UUID, op string) (CaseChange, error) {
	cs := a.svc.cases
	if cs == nil {
		return CaseChange{}, fmt.Errorf("%w: cases are not available", ErrInvalid)
	}
	in, err := cs.DocumentInCase(ctx, run.Tx, run.Scope, caseID, docID)
	if err != nil {
		return CaseChange{}, err
	}
	vis, err := cs.CaseVisibility(ctx, run.Tx, caseID)
	if err != nil {
		return CaseChange{}, err
	}
	cc := CaseChange{CaseID: caseID, Visibility: string(vis), Op: op, Outcome: "unchanged"}
	switch {
	case op == "link" && !in:
		if err := cs.LinkDocument(ctx, run.Tx, run.Scope, caseID, docID, CaseEntry{}); err != nil {
			return CaseChange{}, err
		}
		cc.Outcome = "changed"
	case op == "unlink" && in:
		e, ok, err := cs.UnlinkDocument(ctx, run.Tx, run.Scope, caseID, docID)
		if err != nil {
			return CaseChange{}, err
		}
		if ok {
			cc.Outcome, cc.Entry = "changed", &e
		}
	}
	return cc, nil
}

// Revert implements actions.Action: a document still named and typed as the plan left it gets its
// name and type from before back; a case entry the plan added is taken out again and one it took
// out is put back with its day and note. What changed since, or is gone, is left alone and
// reported.
func (a MetaAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r MetaResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	origin := "action:" + run.ProposalID.String()
	for _, ch := range r.Changes {
		ref := SubjectKind + ":" + ch.ID.String()
		if ch.Outcome != "changed" {
			continue
		}
		d, err := getDocument(ctx, run.Tx, ch.ID, false, false)
		if errors.Is(err, ErrNotFound) {
			run.Skip(ref, actions.SkipDeleted)
			continue
		} else if err != nil {
			return err
		}
		if ch.BeforeName != ch.AfterName || ch.BeforeType != ch.AfterType {
			if d.Title != ch.AfterName || deref(d.DocType) != ch.AfterType || d.OwnerID != run.Scope.UserID {
				run.Skip(ref, actions.SkipChangedSince)
			} else {
				if d, err = getDocument(ctx, run.Tx, ch.ID, false, true); err != nil {
					return err
				}
				if err := a.svc.writeMeta(ctx, run.Tx, d, ch.BeforeName, ch.BeforeType, origin); err != nil {
					return err
				}
			}
		}
		for _, cc := range ch.Cases {
			if err := a.revertCase(ctx, run, ch.ID, cc); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a MetaAction) revertCase(ctx context.Context, run actions.Run, docID uuid.UUID, cc CaseChange) error {
	if cc.Outcome != "changed" || a.svc.cases == nil {
		return nil
	}
	ref := subjectCase + ":" + cc.CaseID.String()
	in, err := a.svc.cases.DocumentInCase(ctx, run.Tx, run.Scope, cc.CaseID, docID)
	if errors.Is(err, ErrNotFound) {
		run.Skip(ref, actions.SkipDeleted)
		return nil
	} else if err != nil {
		return err
	}
	switch cc.Op {
	case "link":
		if !in {
			run.Skip(ref, actions.SkipChangedSince)
			return nil
		}
		_, _, err = a.svc.cases.UnlinkDocument(ctx, run.Tx, run.Scope, cc.CaseID, docID)
		return err
	case "unlink":
		if in {
			run.Skip(ref, actions.SkipChangedSince)
			return nil
		}
		e := CaseEntry{}
		if cc.Entry != nil {
			e = *cc.Entry
		}
		return a.svc.cases.LinkDocument(ctx, run.Tx, run.Scope, cc.CaseID, docID, e)
	}
	return nil
}

// Diff implements actions.Differ: one row per changed field of each document (a new name is free
// text, shown whole), and one row per case the document goes into or out of, on the case itself,
// whose visibility the server reads.
func (MetaAction) Diff(_, preview json.RawMessage) ([]actions.DiffRow, error) {
	var r MetaResult
	if err := json.Unmarshal(preview, &r); err != nil {
		return nil, err
	}
	rows := []actions.DiffRow{}
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" {
			continue
		}
		base := actions.DiffRow{Entity: SubjectKind, ID: ch.ID.String(), Shared: ch.Visibility == string(scope.Household)}
		if ch.BeforeName != ch.AfterName {
			row := base
			row.Field, row.Before, row.After, row.FreeText = "title", ch.BeforeName, ch.AfterName, true
			rows = append(rows, row)
		}
		if ch.BeforeType != ch.AfterType {
			row := base
			row.Field, row.Before, row.After = "type", ch.BeforeType, ch.AfterType
			rows = append(rows, row)
		}
		for _, cc := range ch.Cases {
			if cc.Outcome != "changed" {
				continue
			}
			before, after := "out", "in"
			if cc.Op == "unlink" {
				before, after = "in", "out"
			}
			rows = append(rows, actions.DiffRow{Entity: subjectCase, ID: cc.CaseID.String(), Field: "document", Before: before,
				After: after, Reason: SubjectKind + ":" + ch.ID.String(), Shared: cc.Visibility == string(scope.Household)})
		}
	}
	return rows, nil
}
