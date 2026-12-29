package drive

import (
	"context"
	"errors"
	"sync"

	"golang.org/x/oauth2"

	"github.com/siriusfreak/lifeholder/internal/drive/port"
)

// The Drive API client is a plugin's since R2 wave 6 (plugins/gdrive, roadmap X6): it contributes
// a port.FolderLink, which the composition root hands to the module in Bind (Module.UseFolders).
// The names below keep the module's own spelling of the port's types.

// Client is the slice of the Drive v3 API the watcher uses (port.Client).
type Client = port.Client

// ClientFactory builds a Client for one person's token source.
type ClientFactory = port.ClientFactory

const folderMIME = port.FolderMIME

// errNoProvider is why a sync stops while no storage plugin is built (LIFEHOLDER_DISABLE=gdrive):
// the watch shows "not connected", as without Drive access.
var errNoProvider = errors.Join(ErrNotConnected, errors.New("drive: no storage provider is enabled"))

// folders is the ClientFactory over the plugin's, bound in Bind.
type folders struct {
	mu   sync.RWMutex
	link port.FolderLink
}

func (f *folders) Client(ctx context.Context, ts oauth2.TokenSource) (Client, error) {
	f.mu.RLock()
	c := f.link.Clients
	f.mu.RUnlock()
	if c == nil {
		return nil, errNoProvider
	}
	return c.Client(ctx, ts)
}

// UseFolders binds the storage API a plugin contributes (one at most); none leaves watches
// "not connected". A module built with its own Deps.Clients (tests) keeps them.
func (m *Module) UseFolders(links ...port.FolderLink) error {
	switch len(links) {
	case 0:
		return nil
	case 1:
		if links[0].Clients == nil {
			return errors.New("drive: storage provider " + links[0].Provider + " without clients")
		}
		if m.folders != nil {
			m.folders.mu.Lock()
			m.folders.link = links[0]
			m.folders.mu.Unlock()
		}
		return nil
	}
	return errors.New("drive: storage providers " + links[0].Provider + " and " + links[1].Provider + "; one at most")
}
