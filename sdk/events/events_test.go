package events

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestVisible(t *testing.T) {
	a, b, h := uuid.New(), uuid.New(), uuid.New()
	sa := scope.Scope{UserID: a, HouseholdID: h}
	sb := scope.Scope{UserID: b, HouseholdID: h}
	stranger := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	priv := Notice{Kind: "document.created", OwnerID: a, HouseholdID: h, Visibility: scope.Private}
	shared := priv
	shared.Visibility = scope.Household
	reset := Notice{Kind: KindReset}
	tests := []struct {
		name string
		s    scope.Scope
		n    Notice
		want bool
	}{
		{"owner private", sa, priv, true},
		{"spouse private", sb, priv, false},
		{"spouse household", sb, shared, true},
		{"stranger household", stranger, shared, false},
		{"stranger private", stranger, priv, false},
		{"reset to anyone", stranger, reset, true},
		{"bad visibility", sb, Notice{Kind: "x.y", OwnerID: a, HouseholdID: h, Visibility: "public"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Visible(tc.s, tc.n); got != tc.want {
				t.Fatalf("Visible = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNoticeJSONHidesOwner(t *testing.T) {
	n := Notice{ID: uuid.New(), Kind: "document.created", SubjectKind: "document", SubjectID: uuid.New(),
		OwnerID: uuid.New(), HouseholdID: uuid.New(), Visibility: scope.Private}
	b, _ := json.Marshal(n)
	if strings.Contains(string(b), n.OwnerID.String()) || strings.Contains(string(b), "visibility") {
		t.Fatalf("notice leaks owner/visibility: %s", b)
	}
}

func validEvent() Event {
	return Event{Kind: "document.created", SubjectKind: "document", SubjectID: uuid.New(), OwnerID: uuid.New(),
		HouseholdID: uuid.New(), Visibility: scope.Private, Origin: "user"}
}

func TestValidate(t *testing.T) {
	cat, err := NewCatalog(KindSpec{Kind: "document.created", SubjectKind: "document"})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		mutate  func(*Event)
		catalog *Catalog
		wantErr string
	}{
		{"ok", func(*Event) {}, cat, ""},
		{"ok action origin", func(e *Event) { e.Origin = "action:0193-ab" }, cat, ""},
		{"bad kind", func(e *Event) { e.Kind = "Document" }, nil, "kind"},
		{"undeclared", func(e *Event) { e.Kind = "document.deleted" }, cat, "undeclared kind"},
		{"subject mismatch", func(e *Event) { e.SubjectKind = "email" }, cat, "does not match"},
		{"missing ids", func(e *Event) { e.OwnerID = uuid.Nil }, nil, "ids"},
		{"visibility", func(e *Event) { e.Visibility = "" }, nil, "visibility"},
		{"origin", func(e *Event) { e.Origin = "agent" }, nil, "origin"},
		{"payload array", func(e *Event) { e.Payload = json.RawMessage(`[1]`) }, nil, "payload"},
		{"negative depth", func(e *Event) { e.Depth = -1 }, nil, "depth"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := validEvent()
			tc.mutate(&e)
			err := e.validate(tc.catalog)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if !errors.Is(err, errInvalid) || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestCatalog(t *testing.T) {
	if _, err := NewCatalog(KindSpec{Kind: "a.b", SubjectKind: "a"}, KindSpec{Kind: "a.b", SubjectKind: "a"}); err == nil {
		t.Error("duplicate accepted")
	}
	if _, err := NewCatalog(KindSpec{Kind: "nodot", SubjectKind: "a"}); err == nil {
		t.Error("invalid kind accepted")
	}
	c, _ := NewCatalog(KindSpec{Kind: "shipment.delivered", SubjectKind: "shipment"})
	if len(c.Specs()) != 1 {
		t.Error("Specs")
	}
}

func TestCausedBy(t *testing.T) {
	root := validEvent()
	root.ID = uuid.New()
	child := validEvent().CausedBy(root)
	if child.CausationID != root.ID || child.CorrelationID != root.ID || child.Depth != 1 {
		t.Fatalf("child = %+v", child)
	}
	grand := validEvent().CausedBy(child)
	if grand.CorrelationID != root.ID || grand.Depth != 2 || grand.CausationID != child.ID {
		t.Fatalf("grand = %+v", grand)
	}
}

func TestHubBroadcast(t *testing.T) {
	h := NewHub(nil, nil)
	h.buffer = 2
	a, b, hh := uuid.New(), uuid.New(), uuid.New()
	chA, unsubA := h.Subscribe(scope.Scope{UserID: a, HouseholdID: hh})
	chB, unsubB := h.Subscribe(scope.Scope{UserID: b, HouseholdID: hh})
	defer unsubA()

	priv := Notice{ID: uuid.New(), Kind: "document.created", OwnerID: a, HouseholdID: hh, Visibility: scope.Private}
	h.Broadcast(priv)
	if got := <-chA; got.ID != priv.ID {
		t.Fatalf("A got %+v", got)
	}
	select {
	case n := <-chB:
		t.Fatalf("B received A's private notice: %+v", n)
	default:
	}

	// Overflow A's buffer: the dropped notice turns into a reset on the next delivery.
	for range 3 {
		h.Broadcast(priv)
	}
	<-chA
	<-chA
	h.Broadcast(priv)
	if got := <-chA; got.Kind != KindReset {
		t.Fatalf("after overflow got %+v, want reset", got)
	}

	unsubB()
	unsubB() // idempotent
	if _, ok := <-chB; ok {
		t.Fatal("channel not closed after unsubscribe")
	}
	h.closeAll()
	if _, ok := <-chA; ok {
		t.Fatal("channel not closed by hub shutdown")
	}
	late, _ := h.Subscribe(scope.Scope{UserID: a, HouseholdID: hh})
	if _, ok := <-late; ok {
		t.Fatal("subscribe after close returned an open channel")
	}
}
