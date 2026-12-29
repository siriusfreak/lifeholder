package cases

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	casesv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/cases/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/cases/v1/casesv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// AgentServer is the CasesAgentService (cases_agent.proto): cases_list, «Дела» as an agent reads
// them, over the page's own use cases in the caller's scope (RLS, and the timeline's rule: a
// record the viewer cannot see is left out). It is registered on the in-process Agent server only.
// Every text goes out as an UntrustedText with its run-time source: a person's (title, notes,
// notes on entries), a scan's or a mail's (a document by where it came from), a statement's, and
// mail (with the caller as its mailbox owner) for emails, what was read from them and dunning
// letters, which may come by mail.
type AgentServer struct{ svc *Service }

var _ casesv1connect.CasesAgentServiceHandler = (*AgentServer)(nil)

// caseURL opens the case on «Дела и сроки».
func caseURL(id uuid.UUID) string { return "/papers/tasks?open=" + SubjectCase + ":" + id.String() }

func text(s string, src commonv1.UntrustedSource, owner uuid.UUID) *commonv1.UntrustedText {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	out := &commonv1.UntrustedText{Text: s, Source: src}
	if src == commonv1.UntrustedSource_UNTRUSTED_SOURCE_MAIL {
		out.OwnerRef = owner.String()
	}
	return out
}

// shownTo says whether a case belongs to the scope whose asks for, as «Дела и сроки» narrows it:
// mine (the caller's own), household (shared) or all.
func shownTo(whose string, c Case, me uuid.UUID) bool {
	switch whose {
	case "mine":
		return c.OwnerID == me
	case "household":
		return c.Visibility == scope.Household
	}
	return true
}

// CasesList implements casesv1connect.CasesAgentServiceHandler: cases_list.
func (a *AgentServer) CasesList(ctx context.Context, req *casesv1.CasesAgentServiceCasesListRequest) (*casesv1.CasesAgentServiceCasesListResponse, error) {
	return call(ctx, func(sc scope.Scope) (*casesv1.CasesAgentServiceCasesListResponse, error) {
		whose, err := scope.ListScopeFromProto(req.GetWhose())
		if err != nil {
			return nil, apperr.Under("whose", err)
		}
		out := &casesv1.CasesAgentServiceCasesListResponse{Cases: []*casesv1.AgentCase{}}
		mail := false
		if c, ok := rpc.CallerFrom(ctx); ok {
			mail = c.Mail
		}
		if r := strings.TrimSpace(req.GetCaseRef()); r != "" {
			id, err := uuid.Parse(strings.TrimPrefix(r, SubjectCase+":"))
			if err != nil {
				return nil, apperr.Field("case_ref", "lifeholder.ref", "a ref from cases_list (case:<id>)")
			}
			d, err := a.svc.Get(ctx, sc, id)
			if err != nil {
				return nil, err
			}
			steps, err := a.svc.Steps(ctx, sc, id)
			if err != nil {
				return nil, err
			}
			origins, err := a.mailOrigins(ctx, sc, []Case{d.Case})
			if err != nil {
				return nil, err
			}
			ac := agentCase(d.Case, sc, origins, mail)
			ac.Notes = text(d.Notes, commonv1.UntrustedSource_UNTRUSTED_SOURCE_USER, sc.UserID)
			if ac.Timeline, err = a.timeline(ctx, sc, d.Items, mail); err != nil {
				return nil, err
			}
			for _, s := range steps {
				ac.Steps = append(ac.Steps, &casesv1.AgentCaseStep{Key: s.Key, Text: s.Title, Law: s.Law, Due: dayOf(s.Due)})
			}
			out.Cases = append(out.Cases, ac)
			return out, nil
		}
		cs, err := a.svc.List(ctx, sc, Status(protoconv.Short(req.GetStatus())))
		if err != nil {
			return nil, err
		}
		origins, err := a.mailOrigins(ctx, sc, cs)
		if err != nil {
			return nil, err
		}
		q := strings.ToLower(strings.TrimSpace(req.GetQ()))
		for _, c := range cs {
			if !shownTo(whose, c, sc.UserID) {
				continue
			}
			ac := agentCase(c, sc, origins, mail)
			// A search never matches text the token may not read.
			if q != "" && (ac.MailHidden || !strings.Contains(strings.ToLower(c.Title+" "+c.Reference), q)) {
				continue
			}
			out.Cases = append(out.Cases, ac)
		}
		return out, nil
	})
}

func dayOf(t *time.Time) string {
	if t == nil {
		return ""
	}
	return clock.FormatDate(*t)
}

// agentCase is a case for the agent. Its title and reference are a person's text and, as a
// reference is often what a letter printed, a scan's — unless the case was made from a suggestion
// whose documents include a mail attachment (origins): then both were read from that mail and go
// out as mail with its mailbox owner, or not at all to a token without mail access.
func agentCase(c Case, sc scope.Scope, origins map[uuid.UUID]uuid.UUID, mail bool) *casesv1.AgentCase {
	out := &casesv1.AgentCase{Ref: SubjectCase + ":" + c.ID.String(),
		Kind:     protoconv.Of[casesv1.Kind](string(c.Kind)),
		Status:   protoconv.Of[casesv1.Status](string(c.Status)),
		OpenedOn: clock.FormatDate(c.OpenedOn), ClosedOn: dayOf(c.ClosedOn), Entries: int32(c.Items),
		LastActivity: dayOf(&c.LastActivity), Shared: c.Visibility == scope.Household, Mine: c.OwnerID == sc.UserID,
		Url: caseURL(c.ID)}
	owner, fromMail := origins[c.ID]
	switch {
	case fromMail && !mail:
		out.MailHidden = c.Title != "" || c.Reference != ""
	case fromMail:
		out.Title = text(c.Title, commonv1.UntrustedSource_UNTRUSTED_SOURCE_MAIL, owner)
		out.Reference = text(c.Reference, commonv1.UntrustedSource_UNTRUSTED_SOURCE_MAIL, owner)
	default:
		out.Title = text(c.Title, commonv1.UntrustedSource_UNTRUSTED_SOURCE_USER, sc.UserID)
		out.Reference = text(c.Reference, commonv1.UntrustedSource_UNTRUSTED_SOURCE_SCAN, sc.UserID)
	}
	return out
}

// mailOrigins says which of the cases were made from a suggestion that read their title and
// reference from a mail attachment, with the mailbox owner. A suggestion's case holds its documents
// as entries of origin «suggestion»; one that is a mail attachment, or that the caller cannot see,
// counts as mail (fail closed, owned by the case's owner when unseen). A caller who is not the
// case's owner may not see all of its entries (a private document's entry stays the owner's), so
// for them every suggestion case counts as mail. A title the person typed over a suggestion's keeps
// that origin: the case does not remember the edit, and reading too much as mail is the safe side.
func (a *AgentServer) mailOrigins(ctx context.Context, sc scope.Scope, cs []Case) (map[uuid.UUID]uuid.UUID, error) {
	out := map[uuid.UUID]uuid.UUID{}
	ids := make([]uuid.UUID, 0, len(cs))
	for _, c := range cs {
		ids = append(ids, c.ID)
	}
	if len(ids) == 0 {
		return out, nil
	}
	err := a.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT c.id, c.owner_id, m.owner
			FROM cases c
			LEFT JOIN LATERAL (
				SELECT COALESCE(d.owner_id, c.owner_id) AS owner
				FROM case_items i LEFT JOIN documents d ON d.id = i.subject_id
				WHERE i.case_id = c.id AND i.origin = 'suggestion' AND i.subject_kind = $2
					AND (d.id IS NULL OR d.source = 'gmail')
				ORDER BY d.owner_id NULLS LAST LIMIT 1) m ON true
			WHERE c.id = ANY($1) AND c.suggestion IS NOT NULL`, ids, ItemDocument)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, owner uuid.UUID
			var mailOwner *uuid.UUID
			if err := rows.Scan(&id, &owner, &mailOwner); err != nil {
				return err
			}
			switch {
			case mailOwner != nil:
				out[id] = *mailOwner
			case owner != sc.UserID:
				out[id] = owner
			}
		}
		return rows.Err()
	})
	return out, err
}

// itemSource is where an entry's record text comes from: a mail for emails, what was read from
// them and dunning letters (a letter may have come by mail), the document's own source for a
// document (mail when it is a mail attachment, or when the caller cannot see where it came from),
// a statement for a booking, a person for a to-do.
func itemSource(kind string, docMail bool) commonv1.UntrustedSource {
	switch kind {
	case ItemEmail, ItemExtraction, ItemDunning:
		return commonv1.UntrustedSource_UNTRUSTED_SOURCE_MAIL
	case ItemDocument:
		if docMail {
			return commonv1.UntrustedSource_UNTRUSTED_SOURCE_MAIL
		}
		return commonv1.UntrustedSource_UNTRUSTED_SOURCE_SCAN
	case ItemTransaction:
		return commonv1.UntrustedSource_UNTRUSTED_SOURCE_STATEMENT
	}
	return commonv1.UntrustedSource_UNTRUSTED_SOURCE_USER
}

// timeline is the case's entries for the agent, newest first. An entry whose text came from a mail
// keeps it back from a token without mail access (mail_hidden).
func (a *AgentServer) timeline(ctx context.Context, sc scope.Scope, items []Item, mail bool) ([]*casesv1.AgentCaseEntry, error) {
	var docs []uuid.UUID
	for _, it := range items {
		if it.Kind == ItemDocument && it.SubjectID != nil {
			docs = append(docs, *it.SubjectID)
		}
	}
	notMail := map[uuid.UUID]bool{}
	if len(docs) > 0 {
		// Where each document came from, as far as the caller sees it (RLS); one they cannot see
		// counts as mail (fail closed).
		err := a.svc.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT id FROM documents WHERE id = ANY($1) AND source <> 'gmail'`, docs)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id uuid.UUID
				if err := rows.Scan(&id); err != nil {
					return err
				}
				notMail[id] = true
			}
			return rows.Err()
		})
		if err != nil {
			return nil, err
		}
	}
	out := make([]*casesv1.AgentCaseEntry, 0, len(items))
	for _, it := range slices.Backward(items) {
		e := &casesv1.AgentCaseEntry{Kind: protoconv.Of[casesv1.ItemKind](it.Kind),
			Note: text(it.Note, commonv1.UntrustedSource_UNTRUSTED_SOURCE_USER, sc.UserID), On: dayOf(it.OccurredOn),
			Shared: it.Visibility == scope.Household, Mine: it.OwnerID == sc.UserID, Unavailable: it.Unavailable}
		if it.SubjectID != nil {
			e.Record = it.Kind + ":" + it.SubjectID.String()
			src := itemSource(it.Kind, !notMail[*it.SubjectID])
			if src == commonv1.UntrustedSource_UNTRUSTED_SOURCE_MAIL && !mail {
				e.MailHidden = it.Title != ""
			} else {
				e.Title = text(it.Title, src, it.OwnerID)
			}
		}
		out = append(out, e)
	}
	return out, nil
}
