package notify

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	notifyv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/notify/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/notify/v1/notifyv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
)

// The contract between /api/notify and lifeholder.notify.v1.NotifyService (ARCH-V2 §7.2): Anna's
// preferences, two channels (one with quiet hours), a calendar feed and a muted topic, Boris's own
// channel, through both APIs as each of them, the answers in the REST shape and refusals by their
// code. Everything here is the person's own: Boris's answers hold nothing of Anna's, and neither API
// lets him change, test, delete or revoke her channel or feed.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractNotify(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	if _, err := f.svc.SavePrefs(ctx, a, Prefs{Events: true, Due: true, LeadDays: 5, Digest: true}); err != nil {
		t.Fatal(err)
	}
	quietA := f.channel(t, a, &Quiet{Start: 22 * 60, End: 7 * 60})
	plainA, err := f.svc.CreateChannel(ctx, a, NewChannel{Kind: KindWebhook, Label: "Annas Hook", Detail: "minimal",
		Target: Target{URL: "https://hooks.example.test/anna", Secret: "s3cret"}})
	if err != nil {
		t.Fatal(err)
	}
	feedA, err := f.svc.CreateFeed(ctx, a, FeedMine)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetMute(ctx, a, "task.finance.receipt", "muted"); err != nil {
		t.Fatal(err)
	}
	chB := f.channel(t, b, nil)

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, f.svc, discard) },
		func(s *rpc.Servers) { NewRPCServer(&Server{svc: f.svc}).Register(s.Public) })
	settings := op("GET", "/api/notify/settings", "", notifyv1connect.NotifyServiceGetNotifySettingsProcedure,
		&notifyv1.GetNotifySettingsRequest{}, &notifyv1.GetNotifySettingsResponse{})

	got := rpctest.Same(t, h, "GetNotifySettings as Anna", settings, rpctest.Shape{}).(map[string]any)
	if len(got["channels"].([]any)) != 2 || len(got["feeds"].([]any)) != 1 || len(got["mutes"].([]any)) != 1 {
		t.Errorf("Anna's settings: %v", got)
	}
	who = b
	got = rpctest.Same(t, h, "GetNotifySettings as Boris", settings, rpctest.Shape{}).(map[string]any)
	if len(got["channels"].([]any)) != 1 || got["feeds"] != nil && len(got["feeds"].([]any)) != 0 {
		t.Errorf("Boris's settings: %v", got)
	}
	rpctest.Hidden(t, h, "GetNotifySettings as Boris", settings, quietA.ID.String(), plainA.ID.String(), plainA.Label,
		feedA.Feed.ID.String(), "task.finance.receipt", "/anna")

	// Boris cannot touch Anna's channel or feed through either API.
	for _, c := range []struct {
		name string
		op   rpctest.Op
	}{
		{"UpdateNotifyChannel", op("PUT", "/api/notify/channels/"+plainA.ID.String(), `{"label":"x","enabled":false,"detail":"full"}`,
			notifyv1connect.NotifyServiceUpdateNotifyChannelProcedure, &notifyv1.UpdateNotifyChannelRequest{Id: plainA.ID.String(),
				Label: "x", Detail: notifyv1.Detail_DETAIL_FULL}, &notifyv1.UpdateNotifyChannelResponse{})},
		{"TestNotifyChannel", op("POST", "/api/notify/channels/"+plainA.ID.String()+"/test", "",
			notifyv1connect.NotifyServiceTestNotifyChannelProcedure, &notifyv1.TestNotifyChannelRequest{Id: plainA.ID.String()},
			&notifyv1.TestNotifyChannelResponse{})},
		{"DeleteNotifyChannel", op("DELETE", "/api/notify/channels/"+plainA.ID.String(), "",
			notifyv1connect.NotifyServiceDeleteNotifyChannelProcedure, &notifyv1.DeleteNotifyChannelRequest{Id: plainA.ID.String()},
			&notifyv1.DeleteNotifyChannelResponse{})},
		{"RevokeNotifyFeed", op("DELETE", "/api/notify/feeds/"+feedA.Feed.ID.String(), "",
			notifyv1connect.NotifyServiceRevokeNotifyFeedProcedure, &notifyv1.RevokeNotifyFeedRequest{Id: feedA.Feed.ID.String()},
			&notifyv1.RevokeNotifyFeedResponse{})},
	} {
		rpctest.Fails(t, h, c.name+" of Anna's as Boris", "not_found", c.op)
	}
	if st, err := f.svc.Settings(ctx, a); err != nil || len(st.Channels) != 2 || len(st.Feeds) != 1 {
		t.Fatalf("Anna's settings after Boris tried: %+v %v", st, err)
	}
	// Boris's clearing a mute he does not have leaves Anna's.
	rpctest.Fails(t, h, "ClearNotifyMute as Boris", "not_found", op("DELETE", "/api/notify/mutes/task.finance.receipt", "",
		notifyv1connect.NotifyServiceClearNotifyMuteProcedure, &notifyv1.ClearNotifyMuteRequest{Topic: "task.finance.receipt"},
		&notifyv1.ClearNotifyMuteResponse{}))

	// Boris tests his own channel: each API sends one test push.
	f.messages()
	rpctest.Same(t, h, "TestNotifyChannel as Boris", op("POST", "/api/notify/channels/"+chB.ID.String()+"/test", "",
		notifyv1connect.NotifyServiceTestNotifyChannelProcedure, &notifyv1.TestNotifyChannelRequest{Id: chB.ID.String()},
		&notifyv1.TestNotifyChannelResponse{}), rpctest.Shape{})
	if msgs := f.messages(); len(msgs) != 2 {
		t.Errorf("test pushes: %d, want 2", len(msgs))
	}

	// Anna's mutations, RPC first.
	who = a
	prefs := op("PUT", "/api/notify/prefs", `{"events":false,"due":true,"lead_days":9,"digest":false}`,
		notifyv1connect.NotifyServiceSaveNotifyPrefsProcedure, &notifyv1.SaveNotifyPrefsRequest{Due: true, LeadDays: 9},
		&notifyv1.SaveNotifyPrefsResponse{})
	rpctest.Same(t, h, "SaveNotifyPrefs", prefs, rpctest.Shape{Wrap: "notify_prefs", RPCFirst: true})
	if st, err := f.svc.Settings(ctx, a); err != nil || st.Prefs.Events || !st.Prefs.Due || st.Prefs.LeadDays != 9 || st.Prefs.Digest {
		t.Errorf("Anna's prefs: %+v %v", st.Prefs, err)
	}
	if st, err := f.svc.Settings(ctx, b); err != nil || st.Prefs.LeadDays == 9 {
		t.Errorf("Boris's prefs changed: %+v %v", st.Prefs, err)
	}

	qs, qe := int32(60), int32(300)
	create := op("POST", "/api/notify/channels", `{"kind":"ntfy","label":"Tablet","detail":"minimal","quiet_start":60,"quiet_end":300,"ntfy_topic":"anna-tablet-topic"}`,
		notifyv1connect.NotifyServiceCreateNotifyChannelProcedure, &notifyv1.CreateNotifyChannelRequest{Kind: notifyv1.ChannelKind_CHANNEL_KIND_NTFY,
			Label: "Tablet", Detail: notifyv1.Detail_DETAIL_MINIMAL.Enum(), QuietStart: &qs, QuietEnd: &qe, NtfyTopic: proto.String("anna-tablet-topic")},
		&notifyv1.CreateNotifyChannelResponse{})
	rpctest.Same(t, h, "CreateNotifyChannel", create, rpctest.Shape{Wrap: "notify_channel", RPCFirst: true, Ignore: []string{"id", "created_at"}})
	st, err := f.svc.Settings(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	var twins []Channel
	for _, c := range st.Channels {
		if c.Label == "Tablet" {
			twins = append(twins, c)
		}
	}
	if len(twins) != 2 {
		t.Fatalf("Tablet channels: %+v", twins)
	}
	for _, c := range twins {
		if c.Kind != KindNtfy || c.Detail != "minimal" || c.Quiet == nil || c.Quiet.Start != 60 || c.Quiet.End != 300 ||
			!strings.Contains(c.TargetHint, "anna-tablet") && c.TargetHint == "" {
			t.Errorf("created channel %+v", c)
		}
	}
	// A sixth channel is refused by both.
	if _, err := f.svc.CreateChannel(ctx, a, NewChannel{Kind: KindNtfy, Label: "five", Target: Target{Topic: "five-topic"}}); err != nil {
		t.Fatal(err)
	}
	rpctest.Fails(t, h, "CreateNotifyChannel over the limit", "too_many", create)

	update := op("PUT", "/api/notify/channels/"+plainA.ID.String(), `{"label":"Hook neu","enabled":false,"detail":"full"}`,
		notifyv1connect.NotifyServiceUpdateNotifyChannelProcedure, &notifyv1.UpdateNotifyChannelRequest{Id: plainA.ID.String(),
			Label: "Hook neu", Detail: notifyv1.Detail_DETAIL_FULL}, &notifyv1.UpdateNotifyChannelResponse{})
	rpctest.Same(t, h, "UpdateNotifyChannel", update, rpctest.Shape{Wrap: "notify_channel", RPCFirst: true})
	if st, _ := f.svc.Settings(ctx, a); !hasChannel(st.Channels, plainA.ID, func(c Channel) bool {
		return c.Label == "Hook neu" && !c.Enabled && c.Detail == "full" && c.Quiet == nil
	}) {
		t.Errorf("updated channel: %+v", st.Channels)
	}

	// Deletes: the RPC's channel is gone, then REST's; a second delete is not_found in both.
	del := func(id uuid.UUID) rpctest.Op {
		return op("DELETE", "/api/notify/channels/"+id.String(), "", notifyv1connect.NotifyServiceDeleteNotifyChannelProcedure,
			&notifyv1.DeleteNotifyChannelRequest{Id: id.String()}, &notifyv1.DeleteNotifyChannelResponse{})
	}
	if code, reason := rpctest.Call(t, h, del(twins[0].ID).Procedure, del(twins[0].ID).Req, &notifyv1.DeleteNotifyChannelResponse{}); code != http.StatusOK {
		t.Fatalf("RPC delete: %d %s", code, reason)
	}
	if st, _ := f.svc.Settings(ctx, a); hasChannel(st.Channels, twins[0].ID, nil) {
		t.Error("the RPC's deleted channel is still there")
	}
	if code, body := rpctest.Do(t, h, "DELETE", del(twins[1].ID).Target, ""); code != http.StatusNoContent {
		t.Fatalf("REST delete: %d %s", code, body)
	}
	rpctest.Fails(t, h, "DeleteNotifyChannel again", "not_found", del(twins[0].ID))

	// Feeds: each API issues its own token (the url is shown once); revoke through the RPC.
	feed := op("POST", "/api/notify/feeds", `{"feed":"household"}`, notifyv1connect.NotifyServiceCreateNotifyFeedProcedure,
		&notifyv1.CreateNotifyFeedRequest{Feed: notifyv1.FeedKind_FEED_KIND_HOUSEHOLD}, &notifyv1.CreateNotifyFeedResponse{})
	rest := rpctest.Same(t, h, "CreateNotifyFeed", feed, rpctest.Shape{RPCFirst: true,
		Ignore: []string{"id", "url", "token_hint", "created_at"}}).(map[string]any)
	rpcURL := feed.Resp.(*notifyv1.CreateNotifyFeedResponse).GetUrl()
	if u, _ := rest["url"].(string); !strings.HasPrefix(u, "https://lh.test/ics/") || !strings.HasPrefix(rpcURL, "https://lh.test/ics/") || u == rpcURL {
		t.Errorf("feed urls: REST %q, RPC %q", u, rpcURL)
	}
	newID := feed.Resp.(*notifyv1.CreateNotifyFeedResponse).GetFeed().GetId()
	revoke := op("DELETE", "/api/notify/feeds/"+newID, "", notifyv1connect.NotifyServiceRevokeNotifyFeedProcedure,
		&notifyv1.RevokeNotifyFeedRequest{Id: newID}, &notifyv1.RevokeNotifyFeedResponse{})
	if code, reason := rpctest.Call(t, h, revoke.Procedure, revoke.Req, revoke.Resp); code != http.StatusOK {
		t.Fatalf("RPC revoke: %d %s", code, reason)
	}
	if _, err := f.svc.Calendar(ctx, strings.TrimSuffix(strings.TrimPrefix(rpcURL, "https://lh.test/ics/"), ".ics")); err == nil {
		t.Error("the revoked feed still answers")
	}
	rpctest.Fails(t, h, "RevokeNotifyFeed again", "not_found", revoke)

	// Mutes: set through the RPC first, clear through the RPC; a bad topic is refused.
	mute := op("PUT", "/api/notify/mutes/task.tax.deadline", `{"state":"declined"}`, notifyv1connect.NotifyServiceSetNotifyMuteProcedure,
		&notifyv1.SetNotifyMuteRequest{Topic: "task.tax.deadline", State: notifyv1.NotifyMuteState_NOTIFY_MUTE_STATE_DECLINED},
		&notifyv1.SetNotifyMuteResponse{})
	rpctest.Same(t, h, "SetNotifyMute", mute, rpctest.Shape{Wrap: "notify_mute", RPCFirst: true, Ignore: []string{"updated_at"}})
	// A bad topic: REST's handler refuses it (bad_request), the RPC's validation before it (the
	// topic's pattern, invalid_argument).
	badMute := op("PUT", "/api/notify/mutes/Bad%20Topic", `{"state":"muted"}`,
		notifyv1connect.NotifyServiceSetNotifyMuteProcedure, &notifyv1.SetNotifyMuteRequest{Topic: "Bad Topic",
			State: notifyv1.NotifyMuteState_NOTIFY_MUTE_STATE_MUTED}, &notifyv1.SetNotifyMuteResponse{})
	if code, body := rpctest.Do(t, h, badMute.Method, badMute.Target, badMute.Body); code != http.StatusBadRequest || rpctest.Problem(t, body) != "bad_request" {
		t.Errorf("REST bad topic: %d %s", code, body)
	}
	if code, reason := rpctest.Call(t, h, badMute.Procedure, badMute.Req, badMute.Resp); code != http.StatusBadRequest || reason != "invalid_argument" {
		t.Errorf("RPC bad topic: %d %s", code, reason)
	}
	clearMute := op("DELETE", "/api/notify/mutes/task.tax.deadline", "", notifyv1connect.NotifyServiceClearNotifyMuteProcedure,
		&notifyv1.ClearNotifyMuteRequest{Topic: "task.tax.deadline"}, &notifyv1.ClearNotifyMuteResponse{})
	if code, reason := rpctest.Call(t, h, clearMute.Procedure, clearMute.Req, clearMute.Resp); code != http.StatusOK {
		t.Fatalf("RPC clear mute: %d %s", code, reason)
	}
	rpctest.Fails(t, h, "ClearNotifyMute again", "not_found", clearMute)
	got = rpctest.Same(t, h, "GetNotifySettings as Anna after", settings, rpctest.Shape{}).(map[string]any)
	if len(got["mutes"].([]any)) != 1 {
		t.Errorf("Anna's mutes: %v", got["mutes"])
	}

	// Boris still sees only his own channel.
	who = b
	rpctest.Hidden(t, h, "GetNotifySettings as Boris after", settings, plainA.ID.String(), "Hook neu", "Tablet", newID)
}

func hasChannel(cs []Channel, id uuid.UUID, ok func(Channel) bool) bool {
	for _, c := range cs {
		if c.ID == id {
			return ok == nil || ok(c)
		}
	}
	return false
}
