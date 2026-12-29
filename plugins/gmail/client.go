package gmail

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"time"

	gmailapi "google.golang.org/api/gmail/v1"
	"google.golang.org/api/googleapi"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	mail "github.com/siriusfreak/lifeholder/sdk/ports/mail"
)

// gmailClient implements mail.Mailbox on google.golang.org/api/gmail/v1 for the authorised user ("me").
type gmailClient struct{ svc *gmailapi.Service }

const me = "me"

func (g *gmailClient) Profile(ctx context.Context) (uint64, error) {
	p, err := g.svc.Users.GetProfile(me).Context(ctx).Do()
	if err != nil {
		return 0, gmailErr(err)
	}
	return p.HistoryId, nil
}

func (g *gmailClient) ListMessageIDs(ctx context.Context, query, pageToken string, max int) ([]string, string, error) {
	call := g.svc.Users.Messages.List(me).Q(query).MaxResults(int64(max)).Context(ctx)
	if pageToken != "" {
		call = call.PageToken(pageToken)
	}
	resp, err := call.Do()
	if err != nil {
		return nil, "", gmailErr(err)
	}
	ids := make([]string, 0, len(resp.Messages))
	for _, m := range resp.Messages {
		ids = append(ids, m.Id)
	}
	return ids, resp.NextPageToken, nil
}

func (g *gmailClient) GetRaw(ctx context.Context, id string) (mail.RawMessage, error) {
	m, err := g.svc.Users.Messages.Get(me, id).Format("raw").Context(ctx).Do()
	if err != nil {
		return mail.RawMessage{}, gmailErr(err)
	}
	raw, err := decodeRaw(m.Raw)
	if err != nil {
		return mail.RawMessage{}, jobs.Safe("gmail: undecodable raw message", err)
	}
	return mail.RawMessage{ID: m.Id, ThreadID: m.ThreadId, InternalAt: time.UnixMilli(m.InternalDate).UTC(),
		LabelIDs: m.LabelIds, Raw: raw}, nil
}

func (g *gmailClient) History(ctx context.Context, startID uint64, pageToken string) ([]string, string, uint64, error) {
	call := g.svc.Users.History.List(me).StartHistoryId(startID).HistoryTypes("messageAdded").MaxResults(500).Context(ctx)
	if pageToken != "" {
		call = call.PageToken(pageToken)
	}
	resp, err := call.Do()
	if err != nil {
		var ge *googleapi.Error
		if errors.As(err, &ge) && ge.Code == http.StatusNotFound {
			return nil, "", 0, mail.ErrHistoryGone
		}
		return nil, "", 0, gmailErr(err)
	}
	var added []string
	for _, h := range resp.History {
		for _, ma := range h.MessagesAdded {
			if ma.Message != nil {
				added = append(added, ma.Message.Id)
			}
		}
	}
	return added, resp.NextPageToken, resp.HistoryId, nil
}

func (g *gmailClient) Labels(ctx context.Context) ([]mail.Label, error) {
	resp, err := g.svc.Users.Labels.List(me).Context(ctx).Do()
	if err != nil {
		return nil, gmailErr(err)
	}
	out := make([]mail.Label, 0, len(resp.Labels))
	for _, l := range resp.Labels {
		out = append(out, mail.Label{ID: l.Id, Name: l.Name})
	}
	return out, nil
}

func (g *gmailClient) CreateLabel(ctx context.Context, name string) (mail.Label, error) {
	l, err := g.svc.Users.Labels.Create(me, &gmailapi.Label{Name: name, LabelListVisibility: "labelShow",
		MessageListVisibility: "show"}).Context(ctx).Do()
	if err != nil {
		return mail.Label{}, gmailErr(err)
	}
	return mail.Label{ID: l.Id, Name: l.Name}, nil
}

func (g *gmailClient) ModifyLabels(ctx context.Context, id string, add, remove []string) ([]string, error) {
	m, err := g.svc.Users.Messages.Modify(me, id, &gmailapi.ModifyMessageRequest{AddLabelIds: add, RemoveLabelIds: remove}).
		Context(ctx).Do()
	if err != nil {
		return nil, gmailErr(err)
	}
	return m.LabelIds, nil
}

// gmailErr maps API errors to what workers act on: 404 = gone, 429 = snooze, the rest content-free.
func gmailErr(err error) error {
	var ge *googleapi.Error
	if errors.As(err, &ge) {
		switch {
		case ge.Code == http.StatusNotFound:
			return mail.ErrMessageGone
		case ge.Code == http.StatusTooManyRequests || (ge.Code == http.StatusForbidden && rateLimited(ge)):
			return &jobs.RateLimitError{Service: "gmail", RetryAfter: jobs.ParseRetryAfter(ge.Header.Get("Retry-After"), time.Now())}
		}
		return jobs.Safe("gmail api error "+http.StatusText(ge.Code), err)
	}
	return err
}

// rateLimited recognises Gmail's 403 flavour of rate limiting (userRateLimitExceeded, rateLimitExceeded).
func rateLimited(ge *googleapi.Error) bool {
	for _, e := range ge.Errors {
		if strings.HasSuffix(e.Reason, "ateLimitExceeded") {
			return true
		}
	}
	return false
}

// decodeRaw decodes Gmail's base64url raw field (padding varies).
func decodeRaw(s string) ([]byte, error) {
	if b, err := base64.URLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}
