package mail

import (
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// What both APIs read and show alike (ARCH-V2 §7.2: /api/mail and lifeholder.mail.v1 serve the
// same use cases, so this lives here once).

// gmailURL opens the message in the right Gmail account.
func gmailURL(accountEmail, gmailID string) string {
	return "https://mail.google.com/mail/?authuser=" + url.QueryEscape(accountEmail) + "#all/" + gmailID
}

// inInbox: Gmail still shows the message in the inbox.
func (e Email) inInbox() bool {
	for _, l := range e.Labels {
		if l == "INBOX" {
			return true
		}
	}
	return false
}

// sourceFor is the extraction's source email as the caller may see it: the mailbox owner only. The
// store already leaves it out for anyone else (RLS on emails); this keeps the rule explicit.
func (x Extraction) sourceFor(sc scope.Scope) *EmailSource {
	if x.Source == nil || x.OwnerID != sc.UserID {
		return nil
	}
	return x.Source
}

// from is the source's sender as shown: the name, else the address.
func (s EmailSource) from() string {
	if s.FromName != "" {
		return s.FromName
	}
	return s.FromAddr
}

// labels are a label action's added and removed labels (none for an archive).
func (a ActionRef) labels() (add, remove []string) {
	var p LabelParams
	if a.Kind == ActionLabel && json.Unmarshal(a.Params, &p) == nil {
		return p.Add, p.Remove
	}
	return nil, nil
}

// actionRequest is a Gmail change as the owner asks for it in the app.
func actionRequest(kind string, add, remove []string, approve bool) (ActionRequest, error) {
	if kind != ActionLabel && kind != ActionArchive {
		return ActionRequest{}, fmt.Errorf("%w: kind", ErrInvalid)
	}
	return ActionRequest{Kind: kind, Add: add, Remove: remove, Approve: approve}, nil
}

func derefSlice(s *[]string) []string {
	if s == nil {
		return nil
	}
	return *s
}
