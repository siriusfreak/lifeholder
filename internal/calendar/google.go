package calendar

import (
	"context"
	"errors"
	"sync"

	"github.com/riverqueue/river"
	"golang.org/x/oauth2"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
)

// The Calendar API client is a plugin's since R2 wave 6 (plugins/gcalendar, roadmap X6): it
// contributes an EventsLink, which the composition root binds to the module's Clients in Bind.
// The slice of the API the module uses stays the module's port.

// ErrNoEventsProvider ends a sync or a calendar write while no calendar plugin is built
// (LIFEHOLDER_DISABLE=gcalendar): the job is cancelled, not retried; the stored days stay.
var ErrNoEventsProvider = errors.New("calendar: no calendar provider is enabled")

// Clients is the ClientFactory over the calendar API a plugin contributes (Use, in Bind).
type Clients struct {
	mu   sync.RWMutex
	link EventsLink
}

// NewClients returns a factory with no provider bound yet.
func NewClients() *Clients { return &Clients{} }

// Use binds the calendar API (one at most; none leaves syncs cancelled).
func (c *Clients) Use(links ...EventsLink) error {
	switch len(links) {
	case 0:
		return nil
	case 1:
		if links[0].Clients == nil {
			return errors.New("calendar: provider " + links[0].Provider + " without clients")
		}
		c.mu.Lock()
		c.link = links[0]
		c.mu.Unlock()
		return nil
	}
	return errors.New("calendar: providers " + links[0].Provider + " and " + links[1].Provider + "; one at most")
}

// Client implements ClientFactory.
func (c *Clients) Client(ctx context.Context, ts oauth2.TokenSource) (Client, error) {
	c.mu.RLock()
	f := c.link.Clients
	c.mu.RUnlock()
	if f == nil {
		return nil, river.JobCancel(jobs.Safe("calendar: no calendar provider", ErrNoEventsProvider))
	}
	return f.Client(ctx, ts)
}

// UseEvents binds the calendar API a plugin contributes to a module built with NewClients (the
// composition root, in Bind); a module built with other clients (tests) keeps them.
func (m *Module) UseEvents(links ...EventsLink) error {
	if c, ok := m.deps.Clients.(*Clients); ok {
		return c.Use(links...)
	}
	return nil
}
