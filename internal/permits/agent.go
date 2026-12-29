package permits

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	permitsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/permits/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/permits/v1/permitsv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// AgentServer is the PermitsAgentService (permits_agent.proto): permits_deadlines, when the
// personal documents «Личные документы» shows run out, over the page's own overview in the
// caller's scope: the caller's own documents and those the spouse shares, a shared one without the
// owner's bookkeeping (the person it is filed under). It is registered on the in-process Agent
// server only.
type AgentServer struct{ svc *Service }

var _ permitsv1connect.PermitsAgentServiceHandler = (*AgentServer)(nil)

// SubjectDocument is how a personal document appears in permits_deadlines.
const SubjectDocument = "permit_document"

const defaultWithinDays = 365

// PermitsDeadlines implements permitsv1connect.PermitsAgentServiceHandler: permits_deadlines.
func (a *AgentServer) PermitsDeadlines(ctx context.Context, req *permitsv1.PermitsAgentServicePermitsDeadlinesRequest) (*permitsv1.PermitsAgentServicePermitsDeadlinesResponse, error) {
	return call(ctx, func(sc scope.Scope) (*permitsv1.PermitsAgentServicePermitsDeadlinesResponse, error) {
		whose, err := scope.ListScopeFromProto(req.GetWhose())
		if err != nil {
			return nil, apperr.Under("whose", err)
		}
		within := int(req.GetWithinDays())
		if within <= 0 {
			within = defaultWithinDays
		}
		ov, err := a.svc.Overview(ctx, sc)
		if err != nil {
			return nil, err
		}
		mail := false
		if c, ok := rpc.CallerFrom(ctx); ok {
			mail = c.Mail
		}
		views := slices.Concat(ov.Documents, ov.Shared)
		fromMail, err := a.svc.mailSourced(ctx, sc, views)
		if err != nil {
			return nil, err
		}
		out := &permitsv1.PermitsAgentServicePermitsDeadlinesResponse{Today: clock.FormatDate(ov.Today),
			Deadlines: []*permitsv1.AgentPermitDeadline{}}
		horizon := ov.Today.AddDate(0, 0, within)
		for _, v := range views {
			if !shown(whose, v) {
				continue
			}
			switch v.State {
			case StateUnlimited, StateUndated:
				out.WithoutEnd++
				continue
			case StateValid, StateExpiring, StateExpired:
			default:
				continue
			}
			end := docEnd(v.Document)
			if end == nil {
				out.WithoutEnd++
				continue
			}
			if v.State != StateExpired && end.After(horizon) {
				continue
			}
			d := v.shown()
			src := commonv1.UntrustedSource_UNTRUSTED_SOURCE_USER
			if v.Source == SourceDoc {
				src = commonv1.UntrustedSource_UNTRUSTED_SOURCE_SCAN
				if fromMail[v.ID] {
					src = commonv1.UntrustedSource_UNTRUSTED_SOURCE_MAIL
				}
			}
			dl := &permitsv1.AgentPermitDeadline{Ref: SubjectDocument + ":" + d.ID.String(),
				Kind: protoconv.Of[permitsv1.DocKind](string(d.Kind)), Country: d.Country, ValidUntil: clock.FormatDate(*end),
				DaysLeft: int32(end.Sub(ov.Today).Hours() / 24), State: protoconv.Of[permitsv1.DocState](v.State),
				Shared: d.Visibility == scope.Household, Mine: v.Mine, Url: "/papers/permits"}
			if v.DueOn != nil {
				dl.RenewBy = clock.FormatDate(*v.DueOn)
			}
			if src != commonv1.UntrustedSource_UNTRUSTED_SOURCE_MAIL || mail {
				dl.Title = untrusted(d.Title, src, d.OwnerID)
				if v.Mine {
					dl.Holder = untrusted(d.HolderName, src, d.OwnerID)
				}
			}
			out.Deadlines = append(out.Deadlines, dl)
		}
		slices.SortStableFunc(out.Deadlines, func(x, y *permitsv1.AgentPermitDeadline) int {
			return strings.Compare(x.GetValidUntil(), y.GetValidUntil())
		})
		return out, nil
	})
}

// shown says whether a document belongs to the scope whose asks for, as the page narrows it: mine
// (the caller's own), household (shared) or all.
func shown(whose string, v DocumentView) bool {
	switch whose {
	case "mine":
		return v.Mine
	case "household":
		return v.Visibility == scope.Household
	}
	return true
}

func untrusted(text string, src commonv1.UntrustedSource, owner uuid.UUID) *commonv1.UntrustedText {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	out := &commonv1.UntrustedText{Text: text, Source: src}
	if src == commonv1.UntrustedSource_UNTRUSTED_SOURCE_MAIL {
		out.OwnerRef = owner.String()
	}
	return out
}

// mailSourced says which documents read from a document came from a mail attachment, as far as
// the caller sees where they came from (RLS): one whose source document the caller cannot see (the
// spouse's private scan or mail) counts as mail, so its text marks the session (fail closed).
func (s *Service) mailSourced(ctx context.Context, sc scope.Scope, views []DocumentView) (map[uuid.UUID]bool, error) {
	out := map[uuid.UUID]bool{}
	var ids []uuid.UUID
	for _, v := range views {
		if v.Source != SourceDoc {
			continue
		}
		if v.DocumentID == nil {
			out[v.ID] = true
			continue
		}
		ids = append(ids, *v.DocumentID)
	}
	if len(ids) == 0 {
		return out, nil
	}
	scanned := map[uuid.UUID]bool{}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM documents WHERE id = ANY($1) AND source <> 'gmail'`, ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			scanned[id] = true
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	for _, v := range views {
		if v.Source == SourceDoc && v.DocumentID != nil && !scanned[*v.DocumentID] {
			out[v.ID] = true
		}
	}
	return out, nil
}
