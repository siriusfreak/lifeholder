package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// SSE writes a text/event-stream response. Each write extends the write deadline, so the server's
// WriteTimeout (sized for ordinary requests) does not cut long-lived streams.
type SSE struct {
	w            http.ResponseWriter
	rc           *http.ResponseController
	writeTimeout time.Duration
}

// NewSSE sends the stream headers and flushes them.
func NewSSE(w http.ResponseWriter) (*SSE, error) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no") // proxies must not buffer
	w.WriteHeader(http.StatusOK)
	s := &SSE{w: w, rc: http.NewResponseController(w), writeTimeout: 30 * time.Second}
	if err := s.flush(); err != nil {
		return nil, err
	}
	return s, nil
}

// Event is one SSE message. Data is JSON-encoded unless it is already a string.
type Event struct {
	ID    string
	Event string
	Data  any
	Retry time.Duration
}

// Send writes one event.
func (s *SSE) Send(e Event) error {
	var b strings.Builder
	if e.ID != "" {
		if strings.ContainsAny(e.ID, "\r\n") {
			return errors.New("httpx: sse id contains newline")
		}
		fmt.Fprintf(&b, "id: %s\n", e.ID)
	}
	if e.Event != "" {
		if strings.ContainsAny(e.Event, "\r\n") {
			return errors.New("httpx: sse event contains newline")
		}
		fmt.Fprintf(&b, "event: %s\n", e.Event)
	}
	if e.Retry > 0 {
		fmt.Fprintf(&b, "retry: %d\n", e.Retry.Milliseconds())
	}
	var data string
	switch v := e.Data.(type) {
	case nil:
	case string:
		data = v
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		data = string(raw)
	}
	for line := range strings.SplitSeq(data, "\n") {
		fmt.Fprintf(&b, "data: %s\n", strings.TrimSuffix(line, "\r"))
	}
	b.WriteString("\n")
	return s.write(b.String())
}

// Comment writes a comment line; used as heartbeat so proxies and the browser keep the stream.
func (s *SSE) Comment(text string) error {
	return s.write(": " + strings.ReplaceAll(text, "\n", " ") + "\n\n")
}

func (s *SSE) write(p string) error {
	_ = s.rc.SetWriteDeadline(time.Now().Add(s.writeTimeout))
	if _, err := s.w.Write([]byte(p)); err != nil {
		return err
	}
	return s.flush()
}

func (s *SSE) flush() error {
	if err := s.rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

// Stream sends events from ch with a heartbeat every interval until ctx ends, ch closes or a
// write fails. Closing ch (hub shutdown on SIGTERM) ends the stream cleanly; the browser
// reconnects with Last-Event-ID.
func (s *SSE) Stream(ctx context.Context, interval time.Duration, ch <-chan Event) error {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case e, ok := <-ch:
			if !ok {
				return nil
			}
			if err := s.Send(e); err != nil {
				return err
			}
		case <-t.C:
			if err := s.Comment("ping"); err != nil {
				return err
			}
		}
	}
}

// LastEventID returns the id the browser resumes from: the Last-Event-ID header that
// EventSource sends on reconnect, or a lastEventId query parameter for the first connection.
func LastEventID(r *http.Request) string {
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		return v
	}
	return r.URL.Query().Get("lastEventId")
}
