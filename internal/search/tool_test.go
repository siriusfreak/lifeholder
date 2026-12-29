package search

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// kindSearcher records the query and answers with one hit per asked kind (every kind when none).
type kindSearcher struct {
	all  []string
	seen []Query
}

func (f *kindSearcher) Search(_ context.Context, _ scope.Scope, q Query) (Result, error) {
	f.seen = append(f.seen, q)
	kinds := q.Kinds
	if len(kinds) == 0 {
		kinds = f.all
	}
	var res Result
	for _, k := range kinds {
		res.Hits = append(res.Hits, Hit{Ref: refs.Ref{Kind: k, ID: uuid.New(), Title: k}})
	}
	return res, nil
}

// A caller without mail (an MCP token or a schedule without allow_mail) never searches mail kinds:
// no kinds means every other kind, mail kinds are dropped from the asked ones, and only mail is
// refused with forbidden_scope. The chat agent (no caller restriction) searches everything.
func TestToolWithoutMail(t *testing.T) {
	all := []string{"document", "email", "mail_extraction", "transaction"}
	mk := MailKinds{Mail: []string{"email", "mail_extraction"}, All: func() []string { return all }}
	noMail := []context.Context{
		agenttools.WithCaller(context.Background(), agenttools.Caller{Surface: agenttools.SurfaceSchedule, Ref: "s"}),
		agenttools.WithCaller(context.Background(), agenttools.Caller{Surface: agenttools.SurfaceMCP, Ref: "t"}),
	}
	for _, ctx := range noMail {
		for _, tc := range []struct {
			name  string
			kinds []string
			want  []string
		}{
			{"no kinds", nil, []string{"document", "transaction"}},
			{"empty kind", []string{""}, []string{"document", "transaction"}},
			{"mail removed", []string{"email", "document", "mail_extraction"}, []string{"document"}},
			{"duplicates", []string{"document", "document"}, []string{"document"}},
		} {
			f := &kindSearcher{all: all}
			out, err := searchTool(f, mk)(ctx, scope.Scope{}, ToolInput{Query: "x", Kinds: tc.kinds})
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if got := f.seen[0].Kinds; !slices.Equal(got, tc.want) {
				t.Errorf("%s: searched %v, want %v", tc.name, got, tc.want)
			}
			for _, h := range out.Results {
				if slices.Contains(mk.Mail, h.Kind) {
					t.Errorf("%s: mail hit %+v", tc.name, h)
				}
			}
		}
		for _, only := range [][]string{{"email"}, {"mail_extraction"}, {"email", "mail_extraction"}} {
			f := &kindSearcher{all: all}
			_, err := searchTool(f, mk)(ctx, scope.Scope{}, ToolInput{Query: "x", Kinds: only})
			if te, ok := errors.AsType[*agenttools.ToolError](err); !ok || te.Code != agenttools.CodeForbiddenScope || len(f.seen) != 0 {
				t.Errorf("only %v: %v, searched %v", only, err, f.seen)
			}
		}
	}
	// A mail-only index leaves nothing to search.
	onlyMail := MailKinds{Mail: mk.Mail, All: func() []string { return []string{"email"} }}
	if _, err := searchTool(&kindSearcher{}, onlyMail)(noMail[0], scope.Scope{}, ToolInput{Query: "x"}); err == nil {
		t.Error("a mail-only index searched")
	}
	// With mail (the chat agent, or a caller allowed mail) the kinds are left as asked.
	for _, ctx := range []context.Context{context.Background(), agenttools.WithCaller(context.Background(), agenttools.ChatCaller),
		agenttools.WithCaller(context.Background(), agenttools.Caller{Surface: agenttools.SurfaceSchedule, Mail: true})} {
		f := &kindSearcher{all: all}
		out, err := searchTool(f, mk)(ctx, scope.Scope{}, ToolInput{Query: "x"})
		if err != nil || f.seen[0].Kinds != nil || len(out.Results) != len(all) {
			t.Errorf("with mail: %v %v %+v", err, f.seen, out)
		}
	}
}
