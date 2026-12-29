package documents

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"

	documentsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/documents/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/documents/v1/documentsv1connect"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	pagex "github.com/siriusfreak/lifeholder/sdk/page"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// AgentServer is the DocumentsAgentService (documents_agent.proto): documents_list, «Документы» as
// an agent reads it, and documents_plan_meta, a generated plan tool over the page's own writes. It
// is registered on the in-process Agent server only. Every text of a document goes out as an
// UntrustedText with its run-time source (scan, or mail with its mailbox owner), so the result
// envelope marks the session by what it actually read (AGENT-FIRST §1.4, §1.6).
type AgentServer struct {
	svc *Service
	// planner records documents_plan_meta's plans; nil answers it Unimplemented.
	planner agenttools.Planner
}

var _ documentsv1connect.DocumentsAgentServiceHandler = (*AgentServer)(nil)

// agentError maps a use case's or the plan engine's error to the catalogue.
func agentError(err error) error {
	if _, ok := errors.AsType[*apperr.Error](err); ok {
		// Already a catalogue error (the autonomy policy's refusal carries its own code and hint).
		return err
	}
	switch {
	case errors.Is(err, actions.ErrTooMany):
		return apperr.New(commonv1.AppError_APP_ERROR_BUDGET_EXCEEDED, "apply or discard open plans first").WithCause(err)
	case errors.Is(err, actions.ErrInvalid), errors.Is(err, actions.ErrUnknownKind):
		return apperr.New(commonv1.AppError_APP_ERROR_BAD_REQUEST, err.Error()).WithCause(err)
	case errors.Is(err, actions.ErrForbidden):
		return apperr.New(commonv1.AppError_APP_ERROR_FORBIDDEN, err.Error()).WithCause(err)
	}
	return rpcError(err)
}

// agentListSize is documents_list's page: 20 by default, at most 50 (the 64 KiB result ceiling).
func agentListSize(n int32) int {
	if n <= 0 {
		return 20
	}
	return min(int(n), 50)
}

// mailAllowed says whether the call may read text from the caller's mail: always in the app's
// assistant, only with allow_mail for an MCP token (the Agent server's caller).
func mailAllowed(ctx context.Context) bool {
	c, ok := rpc.CallerFrom(ctx)
	return ok && c.Mail
}

// DocumentURL is a document's page.
func DocumentURL(id uuid.UUID) string { return "/papers/documents/" + id.String() }

// untrusted is text of a document of source src owned by owner: mail for a mail attachment (with
// whose mailbox it came from), scan for everything else. Empty text gives nil.
func untrusted(text string, src Source, owner uuid.UUID) *commonv1.UntrustedText {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if src == SourceGmail {
		return &commonv1.UntrustedText{Text: text, Source: commonv1.UntrustedSource_UNTRUSTED_SOURCE_MAIL, OwnerRef: owner.String()}
	}
	return &commonv1.UntrustedText{Text: text, Source: commonv1.UntrustedSource_UNTRUSTED_SOURCE_SCAN}
}

// agentDocument is d as documents_list shows it to the caller. A document from the caller's mail
// keeps its texts back from a token without mail access (mail_hidden); the spouse's shared mail
// document is the spouse's choice to share, shown as the page shows it.
func agentDocument(d Document, sc scope.Scope, loc *time.Location, mail bool) *documentsv1.AgentDocument {
	v := viewOf(d, sc, loc)
	out := &documentsv1.AgentDocument{Ref: SubjectKind + ":" + d.ID.String(),
		Type: documentsv1.DocTypeFilter_DOC_TYPE_FILTER_UNKNOWN,
		Date: clock.FormatDate(v.Effective), DateSource: documentsv1.DateSource_DATE_SOURCE_DOCUMENT,
		Status: protoconv.Of[documentsv1.DocumentStatus](string(d.Status)), Source: protoconv.Of[documentsv1.Source](string(d.Source)), SourceKey: string(d.Source),
		Shared: d.Visibility == scope.Household, Mine: d.OwnerID == sc.UserID, Copies: int32(v.Copies),
		Superseded: d.SupersededBy != nil, Url: DocumentURL(d.ID)}
	if d.DocType != nil {
		if t, ok := protoconv.Enum[documentsv1.DocTypeFilter](*d.DocType); ok {
			out.Type = t
		}
	}
	if v.Imported {
		out.DateSource = documentsv1.DateSource_DATE_SOURCE_IMPORTED
	}
	if d.Total != nil {
		cur := "EUR"
		if d.Currency != nil && *d.Currency != "" {
			cur = *d.Currency
		}
		out.Total = pmoney.ToProto(pmoney.New(d.Total.Round(2), cur))
	}
	if d.Source == SourceGmail && !mail {
		out.MailHidden = true
		return out
	}
	out.Title = untrusted(d.Label(), d.Source, d.OwnerID)
	out.Issuer = untrusted(deref(d.Issuer), d.Source, d.OwnerID)
	out.Summary = untrusted(deref(d.Summary), d.Source, d.OwnerID)
	var snip strings.Builder
	for _, p := range d.Snippet {
		snip.WriteString(p.Text)
	}
	out.Snippet = untrusted(snip.String(), d.Source, d.OwnerID)
	return out
}

// DocumentsList implements documentsv1connect.DocumentsAgentServiceHandler: documents_list, the
// page's own list use case in the caller's scope (RLS: a spouse never sees the other's private
// documents).
func (a *AgentServer) DocumentsList(ctx context.Context, req *documentsv1.DocumentsAgentServiceDocumentsListRequest) (*documentsv1.DocumentsAgentServiceDocumentsListResponse, error) {
	return call(ctx, func(sc scope.Scope) (*documentsv1.DocumentsAgentServiceDocumentsListResponse, error) {
		ls, err := scope.ListScopeFromProto(req.GetWhose())
		if err != nil {
			return nil, apperr.Under("whose", err)
		}
		p := listParams{Scope: ls, Status: protoconv.Short(req.GetStatus()), DocType: protoconv.Short(req.GetType()),
			Query: req.GetQ(), CurrentOnly: req.GetCurrentOnly(), Cursor: req.GetPageToken(), Limit: agentListSize(req.GetPageSize())}
		for _, d := range []struct {
			field, in string
			out       **time.Time
		}{{"from", req.GetFrom(), &p.From}, {"to", req.GetTo(), &p.To}} {
			if d.in == "" {
				continue
			}
			t, err := clock.ParseDate(d.in)
			if err != nil {
				return nil, apperr.Field(d.field, "lifeholder.iso_date", "must be a date YYYY-MM-DD")
			}
			*d.out = &t
		}
		f, err := p.filter()
		if err != nil {
			return nil, err
		}
		pg, err := a.svc.List(ctx, sc, f)
		if err != nil {
			return nil, err
		}
		mail := mailAllowed(ctx)
		out := &documentsv1.DocumentsAgentServiceDocumentsListResponse{Documents: make([]*documentsv1.AgentDocument, len(pg.Items)),
			Page: pagex.Info(pg.NextCursor, pg.Total, false)}
		for i, d := range pg.Items {
			out.Documents[i] = agentDocument(d, sc, a.svc.loc, mail)
		}
		return out, nil
	})
}

// PlanMeta implements documentsv1connect.DocumentsAgentServiceHandler: documents_plan_meta.
func (a *AgentServer) PlanMeta(ctx context.Context, req *documentsv1.DocumentsAgentServicePlanMetaRequest) (*agentv1.Plan, error) {
	if a.planner == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, ToolPlanMeta+" is not wired")
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	var p MetaParams
	titles, types, links, unlinks := 0, 0, 0, 0
	for _, c := range req.GetChanges() {
		id, err := refID(c.GetDocument(), SubjectKind, "document: a ref from documents_list (document:<id>)")
		if err != nil {
			return nil, agentError(err)
		}
		it := MetaItem{DocumentID: id}
		if c.Title != nil {
			t := c.GetTitle()
			it.Title = &t
			titles++
		}
		if c.GetType() != documentsv1.DocTypeFilter_DOC_TYPE_FILTER_UNSPECIFIED {
			it.Type = protoconv.Short(c.GetType())
			types++
		}
		for _, list := range []struct {
			in  []string
			out *[]uuid.UUID
			n   *int
		}{{c.GetLinkCases(), &it.Link, &links}, {c.GetUnlinkCases(), &it.Unlink, &unlinks}} {
			for _, r := range list.in {
				cid, err := refID(r, subjectCase, "case: a ref from cases_list (case:<id>)")
				if err != nil {
					return nil, agentError(err)
				}
				*list.out = append(*list.out, cid)
				*list.n++
			}
		}
		p.Changes = append(p.Changes, it)
	}
	if err := p.check(); err != nil {
		return nil, agentError(err)
	}
	// What the plan names must be what the caller may change, before anything is recorded.
	if err := a.svc.checkMeta(ctx, sc, p); err != nil {
		return nil, agentError(err)
	}
	var parts []string
	for _, x := range []struct {
		what string
		n    int
	}{{"title", titles}, {"type", types}, {"case +", links}, {"case -", unlinks}} {
		if x.n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", x.what, x.n))
		}
	}
	out, err := agenttools.RecordPlan(ctx, sc, a.planner, ActionMeta, p, "Documents: "+strings.Join(parts, ", "))
	if err != nil {
		return nil, agentError(err)
	}
	return agenttools.PlanProto(out)
}

// refID reads kind:<id> or a bare id.
func refID(s, kind, what string) (uuid.UUID, error) {
	id, err := uuid.Parse(strings.TrimPrefix(strings.TrimSpace(s), kind+":"))
	if err != nil {
		return uuid.Nil, fmt.Errorf("%w: %s", ErrInvalid, what)
	}
	return id, nil
}
