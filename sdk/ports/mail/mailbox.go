package mail

import (
	"context"
	"errors"
	"time"

	"golang.org/x/oauth2"
)

// Mailbox is the mail module's whole view of a mailbox API (§9.3): read messages and history, list
// and create labels, and add/remove labels on one message (removing INBOX archives it). There is
// no send, draft, trash, delete or filter code path, and a test pins this method set. Its shape is
// Gmail's (history ids, labels): ADR 0002 list 26 keeps the mail columns Google-shaped in R2.
type Mailbox interface {
	Profile(ctx context.Context) (historyID uint64, err error)
	ListMessageIDs(ctx context.Context, query, pageToken string, max int) (ids []string, next string, err error)
	GetRaw(ctx context.Context, id string) (RawMessage, error)
	// History returns ids of messages added since startID, the next page token and the newest
	// history id. ErrHistoryGone means startID is too old and a resync is needed.
	History(ctx context.Context, startID uint64, pageToken string) (added []string, next string, historyID uint64, err error)
	Labels(ctx context.Context) ([]Label, error)
	CreateLabel(ctx context.Context, name string) (Label, error)
	ModifyLabels(ctx context.Context, id string, add, remove []string) (labelIDs []string, err error)
}

// RawMessage is one message in RFC 5322 form with the mailbox's metadata.
type RawMessage struct {
	ID         string
	ThreadID   string
	InternalAt time.Time
	LabelIDs   []string
	Raw        []byte
}

// Label is a mailbox label.
type Label struct {
	ID   string
	Name string
}

// Mailbox errors the sync distinguishes.
var (
	ErrHistoryGone = errors.New("gmail: history id expired")
	ErrMessageGone = errors.New("gmail: message no longer exists")
)

// MailboxFactory opens a mailbox authorised by ts (a token source of the account's provider).
type MailboxFactory func(ctx context.Context, ts oauth2.TokenSource) (Mailbox, error)

// MailboxLink is a mailbox API a plugin contributes (the gmail plugin). Provider is the value of
// emails.provider for the mail it reads; mail takes one at most.
type MailboxLink struct {
	Provider string
	Open     MailboxFactory
}
