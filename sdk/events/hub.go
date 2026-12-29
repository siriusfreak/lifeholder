package events

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Hub fans notices out to SSE connections (§9.7).
type Hub interface {
	Subscribe(s scope.Scope) (<-chan Notice, func())
}

// Connector opens the dedicated LISTEN connection (pgx.Connect with the app DSN). A pooled
// connection would be returned to the pool with LISTEN state, so this must be its own conn.
type Connector func(ctx context.Context) (*pgx.Conn, error)

// PGHub listens on Channel and forwards each notice to the subscribers allowed to see it.
type PGHub struct {
	connect Connector
	logger  *slog.Logger
	buffer  int
	backoff time.Duration

	mu     sync.Mutex
	subs   map[*subscriber]struct{}
	closed bool
}

type subscriber struct {
	scope scope.Scope
	ch    chan Notice
	// lagging is set when a notice was dropped for a full buffer; the next delivery is a reset.
	lagging bool
}

var _ Hub = (*PGHub)(nil)

// NewHub returns a hub; call Run to start listening.
func NewHub(connect Connector, logger *slog.Logger) *PGHub {
	return &PGHub{connect: connect, logger: logger, buffer: 64, backoff: time.Second, subs: map[*subscriber]struct{}{}}
}

// Subscribe registers a listener for s. The returned func unsubscribes and closes the channel.
func (h *PGHub) Subscribe(s scope.Scope) (<-chan Notice, func()) {
	sub := &subscriber{scope: s, ch: make(chan Notice, h.buffer)}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		close(sub.ch)
		return sub.ch, func() {}
	}
	h.subs[sub] = struct{}{}
	h.mu.Unlock()
	var once sync.Once
	return sub.ch, func() {
		once.Do(func() {
			h.mu.Lock()
			if _, ok := h.subs[sub]; ok {
				delete(h.subs, sub)
				close(sub.ch)
			}
			h.mu.Unlock()
		})
	}
}

// Broadcast delivers n to every subscriber passing Visible. It never blocks: a slow subscriber
// loses notices and gets a reset instead.
func (h *PGHub) Broadcast(n Notice) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.subs {
		if !Visible(sub.scope, n) {
			continue
		}
		out := n
		if sub.lagging {
			out = Notice{Kind: KindReset}
		}
		select {
		case sub.ch <- out:
			sub.lagging = false
		default:
			sub.lagging = true
		}
	}
}

// Run listens until ctx ends, reconnecting with capped backoff. After every reconnect all
// subscribers get a reset, because notifications sent while disconnected are lost.
func (h *PGHub) Run(ctx context.Context) error {
	backoff := h.backoff
	first := true
	for {
		err := h.listen(ctx, func() {
			if !first {
				h.Broadcast(Notice{Kind: KindReset})
			}
			first = false
			backoff = h.backoff
		})
		if ctx.Err() != nil {
			h.closeAll()
			return nil
		}
		h.logger.WarnContext(ctx, "event hub disconnected", "error", err, "retry_in", backoff)
		select {
		case <-ctx.Done():
			h.closeAll()
			return nil
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (h *PGHub) listen(ctx context.Context, onConnected func()) error {
	conn, err := h.connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	if _, err := conn.Exec(ctx, "LISTEN "+Channel); err != nil {
		return err
	}
	onConnected()
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		var w wire
		if err := json.Unmarshal([]byte(n.Payload), &w); err != nil {
			h.logger.WarnContext(ctx, "event hub: bad payload", "error", err)
			continue
		}
		h.Broadcast(w.notice())
	}
}

func (h *PGHub) closeAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for sub := range h.subs {
		close(sub.ch)
		delete(h.subs, sub)
	}
}

func visibility(s string) scope.Visibility { return scope.Visibility(s) }
