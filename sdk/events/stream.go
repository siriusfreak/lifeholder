package events

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

// ReplayLimit caps how many missed events a reconnecting client gets one by one; beyond it the
// client gets a reset and refetches.
const ReplayLimit = 200

// StreamHandler serves GET /api/events/stream behind the auth chain. It subscribes before
// replaying so nothing falls between replay and live delivery (a duplicate notice only causes an
// extra refetch). Hub shutdown closes the channel and ends the stream; the browser reconnects
// with Last-Event-ID to the next pod.
func StreamHandler(hub Hub, db ScopedDB, logger *slog.Logger, heartbeat time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, ok := httpx.RequireScope(w, r)
		if !ok {
			return
		}
		ch, unsubscribe := hub.Subscribe(s)
		defer unsubscribe()

		sse, err := httpx.NewSSE(w)
		if err != nil {
			return
		}
		if last := httpx.LastEventID(r); last != "" {
			var missed []Notice
			complete := false
			after, perr := uuid.Parse(last)
			if perr == nil {
				err = db.InScope(r.Context(), s, func(tx pgx.Tx) error {
					var err error
					missed, complete, err = Replay(r.Context(), tx, after, ReplayLimit)
					return err
				})
				if err != nil {
					logger.WarnContext(r.Context(), "sse replay failed", "error", err)
				}
			}
			if !complete {
				missed = []Notice{{Kind: KindReset}}
			}
			for _, n := range missed {
				if sse.Send(toSSE(n)) != nil {
					return
				}
			}
		}

		tick := time.NewTicker(heartbeat)
		defer tick.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case n, ok := <-ch:
				if !ok {
					return
				}
				if sse.Send(toSSE(n)) != nil {
					return
				}
			case <-tick.C:
				if sse.Comment("ping") != nil {
					return
				}
			}
		}
	})
}

func toSSE(n Notice) httpx.Event {
	if n.Kind == KindReset {
		return httpx.Event{Event: KindReset, Data: "{}"}
	}
	return httpx.Event{ID: n.ID.String(), Event: "notice", Data: n}
}
