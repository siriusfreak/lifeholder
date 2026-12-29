package mail

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeMailReader holds emails and extractions as the store would answer them for the caller: an
// email only when the caller owns it (owner_id = lh_user_id()), an extraction when it is the
// caller's or shared with the household.
type fakeMailReader struct {
	emails      map[uuid.UUID]Email
	extractions map[uuid.UUID]Extraction
}

func (f fakeMailReader) GetEmail(_ context.Context, sc scope.Scope, id uuid.UUID) (Email, error) {
	e, ok := f.emails[id]
	if !ok || e.OwnerID != sc.UserID {
		return Email{}, ErrNotFound
	}
	return e, nil
}

func (f fakeMailReader) GetExtraction(_ context.Context, sc scope.Scope, id uuid.UUID) (Extraction, error) {
	x, ok := f.extractions[id]
	if !ok || x.OwnerID != sc.UserID && x.Visibility != scope.Household {
		return Extraction{}, ErrNotFound
	}
	return x, nil
}

func TestReadMailTool(t *testing.T) {
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	spouse := scope.Scope{UserID: uuid.New(), HouseholdID: me.HouseholdID}
	mine, theirs := uuid.New(), uuid.New()
	myX, theirX := uuid.New(), uuid.New()
	doc := uuid.New()
	kind := KindOther
	body := strings.Repeat("Reiseübersicht Zeile. ", 1000) // 22,000 characters
	r := fakeMailReader{
		emails: map[uuid.UUID]Email{
			mine: {ID: mine, OwnerID: me.UserID, FromName: "Reisekostenstelle", FromAddr: "travel@example.com",
				Subject: "Fwd: Reiseübersicht ist abgerechnet", BodyText: body, Kind: &kind,
				Attachments: []Attachment{{Filename: "abrechnung.pdf", MIMEType: "application/pdf", SizeBytes: 1000, DocumentID: &doc}},
				Extractions: []Extraction{{ID: myX}}},
			theirs: {ID: theirs, OwnerID: spouse.UserID, Subject: "private", BodyText: "the spouse's mail"},
		},
		extractions: map[uuid.UUID]Extraction{
			myX:    {ID: myX, OwnerID: me.UserID, EmailID: &mine},
			theirX: {ID: theirX, OwnerID: spouse.UserID, Visibility: scope.Household, EmailID: &theirs},
		},
	}
	ctx := context.Background()
	out, err := readMailForAgent(ctx, r, me, ReadMailInput{Ref: "email:" + mine.String()})
	if err != nil {
		t.Fatal(err)
	}
	if out.BodyChars != 22000 || len([]rune(out.Body)) != readMailDefault || !out.Truncated || out.NextOffset != readMailDefault ||
		out.From != "Reisekostenstelle <travel@example.com>" || out.Kind != "other" || out.Note == "" ||
		len(out.Attachments) != 1 || out.Attachments[0].DocumentRef != "document:"+doc.String() ||
		len(out.Extractions) != 1 || out.Extractions[0] != "mail_extraction:"+myX.String() {
		t.Fatalf("read = %+v", out)
	}
	next, err := readMailForAgent(ctx, r, me, ReadMailInput{Ref: out.Ref, Offset: out.NextOffset, MaxChars: 100000})
	if err != nil || next.Truncated || len([]rune(next.Body)) != 22000-readMailDefault {
		t.Fatalf("next page = %d chars, truncated %v, %v", len([]rune(next.Body)), next.Truncated, err)
	}
	// Through the caller's own extraction.
	if x, err := readMailForAgent(ctx, r, me, ReadMailInput{Ref: "mail_extraction:" + myX.String()}); err != nil || x.Ref != "email:"+mine.String() {
		t.Fatalf("via extraction = %+v %v", x, err)
	}
	// Never the spouse's mail: not by its id, not behind the extraction the spouse shared.
	for _, ref := range []string{"email:" + theirs.String(), "mail_extraction:" + theirX.String()} {
		if _, err := readMailForAgent(ctx, r, me, ReadMailInput{Ref: ref}); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", ref, err)
		}
	}
	for _, bad := range []string{"", "document:" + doc.String(), "email:nope"} {
		if _, err := readMailForAgent(ctx, r, me, ReadMailInput{Ref: bad}); err == nil {
			t.Errorf("ref %q accepted", bad)
		}
	}
	// An MCP token without allow_mail is refused even if it reached the tool.
	noMail := agenttools.WithCaller(ctx, agenttools.Caller{Surface: agenttools.SurfaceMCP, Ref: "tok"})
	if _, err := readMailForAgent(noMail, r, me, ReadMailInput{Ref: "email:" + mine.String()}); err == nil {
		t.Error("read_mail without mail access")
	}
	withMail := agenttools.WithCaller(ctx, agenttools.Caller{Surface: agenttools.SurfaceMCP, Ref: "tok", Mail: true})
	if _, err := readMailForAgent(withMail, r, me, ReadMailInput{Ref: "email:" + mine.String()}); err != nil {
		t.Errorf("read_mail with mail access: %v", err)
	}
}

// read_mail shows the messages inside a forwarded mail and their attachments (§9.85), owner-only.
func TestReadMailInnerMessages(t *testing.T) {
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	spouse := scope.Scope{UserID: uuid.New(), HouseholdID: me.HouseholdID}
	id, doc := uuid.New(), uuid.New()
	sent := time.Date(2025, 3, 4, 9, 0, 0, 0, time.UTC)
	r := fakeMailReader{emails: map[uuid.UUID]Email{id: {ID: id, OwnerID: me.UserID, FromAddr: "me@example.com",
		Subject: "FW: Reisekostenabrechnung",
		Attachments: []Attachment{{Filename: "abrechnung.eml", MIMEType: "message/rfc822", SizeBytes: 5000},
			{MessagePath: "1", Filename: "statement.pdf", MIMEType: "application/pdf", SizeBytes: 900, DocumentID: &doc}},
		Parts: []Part{{Path: "1", Format: "eml", FromName: "Travel Desk", FromAddr: "travel@example.com",
			Subject: "Ihre Reisekostenabrechnung", SentAt: &sent, BodyText: strings.Repeat("x", readMailDefault+5)}}}}}
	ctx := context.Background()
	out, err := readMailForAgent(ctx, r, me, ReadMailInput{Ref: "email:" + id.String()})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Messages) != 1 || out.Messages[0].Path != "1" || out.Messages[0].From != "Travel Desk <travel@example.com>" ||
		out.Messages[0].SentAt == nil || !out.Messages[0].Truncated || out.Messages[0].BodyChars != readMailDefault+5 ||
		len([]rune(out.Messages[0].Body)) != readMailDefault {
		t.Fatalf("messages = %+v", out.Messages)
	}
	if len(out.Attachments) != 2 || out.Attachments[1].MessagePath != "1" || out.Attachments[1].DocumentRef != "document:"+doc.String() {
		t.Fatalf("attachments = %+v", out.Attachments)
	}
	if strings.HasPrefix(out.Note, "The mail has no stored text body") {
		t.Fatalf("note = %q", out.Note)
	}
	if _, err := readMailForAgent(ctx, r, spouse, ReadMailInput{Ref: "email:" + id.String()}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse read = %v", err)
	}
}
