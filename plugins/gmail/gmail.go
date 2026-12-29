// Package gmail is the Gmail plugin (ADR 0001, roadmap X6): the Gmail API client as mail's mailbox
// (mail.MailboxLink). It imports only lifeholder/sdk/**.
//
// The client is the module's whole view of Gmail (§9.3): read messages and history, list and
// create labels, add or remove labels on one message (removing INBOX archives it). There is no
// send, draft, trash, delete or filter code path, and mail's test pins the port's method set. It
// is authorised by the token source of the account mail linked through the google plugin.
//
// It registers nothing by itself: a build profile links lifeholder/plugins/gmail/register.
package gmail

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"
	gmailapi "google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	mail "github.com/siriusfreak/lifeholder/sdk/ports/mail"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// KeyBaseURL is the manifest's configuration key.
const KeyBaseURL = "MAIL_GMAIL_BASE_URL"

// Provider is emails.provider of the mail this plugin reads.
const Provider = "gmail"

// Def is the plugin's definition; lifeholder/plugins/gmail/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

// clientTimeout bounds one API call (a raw message of up to Gmail's 25 MB included).
const clientTimeout = 60 * time.Second

func build(h plugin.Host) (module.Module, error) {
	base, err := url.Parse(strings.TrimSpace(h.Config().Get(KeyBaseURL)))
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" {
		return nil, fmt.Errorf("gmail: %s must be an absolute http(s) URL", KeyBaseURL)
	}
	if !Manifest.EgressAllows(base.Hostname()) {
		return nil, fmt.Errorf("gmail: %s: host %s is not in the plugin's egress (%v)", KeyBaseURL, base.Hostname(), Manifest.Egress)
	}
	f := NewFactory(h.HTTPClient(clientTimeout), base.String())
	host.Contribute(h, mail.MailboxLink{Provider: Provider, Open: f})
	return &Module{}, nil
}

// Module is the plugin's module: it serves nothing itself (mail syncs and serves the inbox).
type Module struct{ module.Base }

func (m *Module) Name() string                       { return Manifest.ID }
func (m *Module) Routes(*http.ServeMux, httpx.Chain) {}

// NewFactory returns the google.golang.org/api adapter. base is the outbound client (tracing,
// timeout, egress); endpoint is the API's base URL ("" = Google's).
func NewFactory(base *http.Client, endpoint string) mail.MailboxFactory {
	return func(ctx context.Context, ts oauth2.TokenSource) (mail.Mailbox, error) {
		var transport http.RoundTripper = http.DefaultTransport
		timeout := clientTimeout
		if base != nil {
			if base.Transport != nil {
				transport = base.Transport
			}
			if base.Timeout > 0 {
				timeout = base.Timeout
			}
		}
		client := &http.Client{Timeout: timeout, Transport: &oauth2.Transport{Source: ts, Base: transport}}
		opts := []option.ClientOption{option.WithHTTPClient(client)}
		if endpoint != "" {
			opts = append(opts, option.WithEndpoint(strings.TrimRight(endpoint, "/")+"/"))
		}
		svc, err := gmailapi.NewService(ctx, opts...)
		if err != nil {
			return nil, err
		}
		return &gmailClient{svc: svc}, nil
	}
}
