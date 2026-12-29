package notify

import (
	"errors"
	"time"
)

// Errors returned by the service.
var (
	ErrInvalid = errors.New("notify: invalid input")
	// ErrHostNotAllowed: a webhook host or ntfy server outside NOTIFY_ALLOWED_HOSTS.
	ErrHostNotAllowed = errors.New("notify: host not allowed")
)

// ChannelKind is where pushes go.
type ChannelKind string

// Target is a channel's secret part (sealed at rest).
type Target struct {
	// ntfy
	Server string `json:"server,omitempty"`
	Topic  string `json:"topic,omitempty"`
	Token  string `json:"token,omitempty"`
	// webhook
	URL    string `json:"url,omitempty"`
	Secret string `json:"secret,omitempty"`
}

// Reason is why a delivery exists.
type Reason string

const (
	ReasonEvent    Reason = "event"
	ReasonDue      Reason = "due"
	ReasonDueToday Reason = "due_today"
	ReasonDigest   Reason = "digest"
	ReasonTest     Reason = "test"
)

// Message is what a channel sends: title, an optional short line, the due day and a deep link.
type Message struct {
	Title string
	Body  string
	Due   *time.Time
	Link  string
	// Reason and EventKind let a webhook receiver route the message.
	Reason    Reason
	EventKind string
	// Topic and MuteLink: the push's kind and the in-app page that mutes it in one tap (event
	// pushes only; never on a «minimal» channel, where even the kind stays off the push server).
	Topic    string
	MuteLink string
	// The recipient's locale and the label of a «mute this kind» button in it (InLocale).
	locale, muteLabel string
}

// InLocale is m composed for a recipient of locale, with the label of its «mute this kind» button
// in that language (the notify module composes both, from its catalogue).
func (m Message) InLocale(locale, muteLabel string) Message {
	m.locale, m.muteLabel = locale, muteLabel
	return m
}
