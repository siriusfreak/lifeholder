package events

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type noDB struct{}

func (noDB) InScope(context.Context, scope.Scope, func(pgx.Tx) error) error { return context.Canceled }

func TestStreamHandler(t *testing.T) {
	hub := NewHub(nil, nil)
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	h := StreamHandler(hub, noDB{}, slog.New(slog.NewTextHandler(io.Discard, nil)), 20*time.Millisecond)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(scope.With(r.Context(), me)))
	}))
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	req.Header.Set("Last-Event-ID", uuid.NewString()) // replay fails -> reset first
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	mine := Notice{ID: uuid.New(), Kind: "document.created", SubjectKind: "document", SubjectID: uuid.New(),
		OwnerID: me.UserID, HouseholdID: me.HouseholdID, Visibility: scope.Private}
	spouse := mine
	spouse.ID, spouse.OwnerID = uuid.New(), uuid.New()
	go func() {
		time.Sleep(100 * time.Millisecond)
		hub.Broadcast(spouse) // private to someone else: must not arrive
		hub.Broadcast(mine)
		time.Sleep(60 * time.Millisecond)
		hub.closeAll()
	}()

	var lines []string
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	all := strings.Join(lines, "\n")
	if !strings.HasPrefix(all, "event: reset") {
		t.Errorf("stream does not start with reset: %q", all)
	}
	if !strings.Contains(all, "id: "+mine.ID.String()+"\nevent: notice") || strings.Contains(all, spouse.ID.String()) {
		t.Errorf("stream = %q", all)
	}
	if strings.Contains(all, mine.OwnerID.String()) {
		t.Errorf("owner id leaked to the browser")
	}
	if !strings.Contains(all, ": ping") {
		t.Errorf("no heartbeat")
	}
}

func TestStreamHandlerNeedsScope(t *testing.T) {
	rr := httptest.NewRecorder()
	StreamHandler(NewHub(nil, nil), noDB{}, slog.Default(), time.Second).ServeHTTP(rr, httptest.NewRequest("GET", "/", nil))
	if rr.Code != 401 {
		t.Fatalf("code = %d", rr.Code)
	}
}
