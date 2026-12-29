package server

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/export"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestWaveGCrosswire checks the seams between the wave's modules in the composed binary:
//   - comments × calm mode (§9.63 × §9.65): two requests to Boris about one booking make two to-dos
//     about one thread; their pushes share the cause key, so one is merged into the other, and the
//     to-do's topic is one Boris can mute («task.comments.request»);
//   - export × comments × LLM log (§9.61 × §9.63 × §9.62): Anna's archive holds the thread's comments
//     and requests (Boris' reply only with household data ticked) and her own LLM call log, never his.
func TestWaveGCrosswire(t *testing.T) {
	e := newE2E(t)
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	bob := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-boris", "boris@example.test")}
	type me struct {
		ID        string `json:"id"`
		Household struct {
			ID string `json:"id"`
		} `json:"household"`
	}
	var am, bm me
	alice.json("GET", "/api/identity/me", nil, "", 200, &am)
	bob.json("GET", "/api/identity/me", nil, "", 200, &bm)
	as := scope.Scope{UserID: uuid.MustParse(am.ID), HouseholdID: uuid.MustParse(am.Household.ID)}
	bs := scope.Scope{UserID: uuid.MustParse(bm.ID), HouseholdID: uuid.MustParse(bm.Household.ID)}

	// Boris has a push channel (ntfy.sh needs no allowlist; the 2-minute merge hold keeps it unsent).
	bob.json("POST", "/api/notify/channels", strings.NewReader(`{"kind":"ntfy","label":"phone","ntfy_topic":"lh-wg-crosswire"}`),
		"application/json", 201, nil)

	var shared struct {
		AccountID string `json:"account_id"`
		Imported  int    `json:"imported"`
	}
	alice.upload("/api/finance/imports", "joint.xml",
		settleCAMT("DE12500105170648489890", "CS-1", "AMZN Mktp DE", "DE44500105175407324931", "45.90", "DBIT",
			time.Now().UTC().AddDate(0, 0, -2)), map[string]string{"visibility": "household"}, 201, &shared)
	var txs struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	alice.json("GET", "/api/finance/transactions", nil, "", 200, &txs)
	if len(txs.Items) != 1 {
		t.Fatalf("transactions %+v", txs)
	}
	tx := txs.Items[0].ID

	alice.json("POST", "/api/comments/subjects/transaction/"+tx+"/requests",
		strings.NewReader(fmt.Sprintf(`{"kind":"question","assignee_id":%q,"body":"Что это за списание?"}`, bm.ID)),
		"application/json", 201, nil)
	alice.json("POST", "/api/comments/subjects/transaction/"+tx+"/requests",
		strings.NewReader(fmt.Sprintf(`{"kind":"review","assignee_id":%q}`, bm.ID)), "application/json", 201, nil)

	type delivery struct {
		ID         uuid.UUID
		Topic      string
		Status     string
		MergedInto *uuid.UUID
		Keys       []string
	}
	var ds []delivery
	waitFor(t, "Boris' two pushes", func() bool {
		ds = nil
		if err := e.db.InScope(e.ctx, bs, func(q pgx.Tx) error {
			rows, err := q.Query(e.ctx, `SELECT d.id, COALESCE(d.topic, ''), d.status, d.merged_into, COALESCE(d.cause_keys, '{}')
				FROM notify_deliveries d JOIN events ev ON ev.id = d.event_id
				WHERE d.reason = 'event' AND ev.kind = 'task.created' ORDER BY d.created_at`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var d delivery
				if err := rows.Scan(&d.ID, &d.Topic, &d.Status, &d.MergedInto, &d.Keys); err != nil {
					return err
				}
				ds = append(ds, d)
			}
			return rows.Err()
		}); err != nil {
			t.Fatal(err)
		}
		return len(ds) == 2
	})
	// created_at is each planning transaction's start: the merged push's job may have begun before
	// the leader's committed (it then waited on the merge lock), so the leader is the unmerged one,
	// not the first by time.
	var leader uuid.UUID
	for _, d := range ds {
		if d.MergedInto == nil {
			leader = d.ID
		}
	}
	var leaders, merged int
	for _, d := range ds {
		if d.Topic != "task.comments.request" {
			t.Errorf("topic %q: a «спросить супруга» push must be mutable as one kind", d.Topic)
		}
		if !strings.Contains(strings.Join(d.Keys, ","), "src:comment_thread:") {
			t.Errorf("cause keys %v lack the thread", d.Keys)
		}
		if d.MergedInto == nil {
			leaders++
		} else {
			merged++
			if d.Status != "skipped" || *d.MergedInto != leader {
				t.Errorf("merged push %+v (leader %s)", d, leader)
			}
		}
	}
	if leaders != 1 || merged != 1 {
		t.Fatalf("two requests about one booking: %d leaders, %d merged: %+v", leaders, merged, ds)
	}

	// Boris answers; each member has one LLM call in their own log.
	bob.json("POST", "/api/comments/subjects/transaction/"+tx+"/comments",
		strings.NewReader(`{"body":"Мои наушники"}`), "application/json", 201, nil)
	for _, x := range []struct {
		sc    scope.Scope
		model string
	}{{as, "anna-model"}, {bs, "boris-model"}} {
		if err := e.db.InScope(e.ctx, x.sc, func(q pgx.Tx) error {
			_, err := q.Exec(e.ctx, `INSERT INTO llm_calls (owner_id, household_id, task, provider, model, started_at, duration_ms,
				outcome, input_tokens, output_tokens, masked, kept) VALUES ($1, $2, 'mail_triage.v1', 'claude', $3, now(), 120, 'ok',
				1000, 50, '{"iban": 1}', '{"tax_id": {"n": 1, "reason": "setting"}}')`, x.sc.UserID, x.sc.HouseholdID, x.model)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}

	archive := func(household bool) export.Archive {
		t.Helper()
		var r struct {
			ID string `json:"id"`
		}
		alice.json("POST", "/api/export/runs", strings.NewReader(fmt.Sprintf(`{"preset":"full","lang":"en","include_household":%t,
			"include_files":false}`, household)), "application/json", 202, &r)
		waitFor(t, "the archive", func() bool {
			var o struct {
				Runs []struct {
					ID     string `json:"id"`
					Status string `json:"status"`
				} `json:"runs"`
			}
			alice.json("GET", "/api/export", nil, "", 200, &o)
			for _, x := range o.Runs {
				if x.ID == r.ID {
					if x.Status == "failed" {
						t.Fatalf("build failed: %+v", o)
					}
					return x.Status == "done"
				}
			}
			return false
		})
		resp, data := alice.do("GET", "/api/export/runs/"+r.ID+"/download", nil, "")
		if resp.StatusCode != 200 {
			t.Fatalf("download: %d", resp.StatusCode)
		}
		a, err := export.ReadArchive(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range a.Manifest.Skipped {
			if s.Kind == "module" {
				t.Errorf("a module failed: %+v", s)
			}
		}
		return a
	}
	bodies := func(a export.Archive) string {
		var out []string
		for _, r := range a.Tables["comments/comments"] {
			out = append(out, r["body"].(string)+"|"+r["owner"].(string))
		}
		return strings.Join(out, ",")
	}

	full := archive(true)
	if got := bodies(full); got != "Что это за списание?|me,Мои наушники|boris" {
		t.Errorf("household archive comments: %q", got)
	}
	reqs := full.Tables["comments/requests"]
	if len(reqs) != 2 {
		t.Fatalf("requests: %+v", reqs)
	}
	for _, r := range reqs {
		if r["owner"] != "me" || r["assigned_to_me"] != false || r["subject_id"] != tx {
			t.Errorf("request row %+v", r)
		}
	}
	calls := full.Tables["llmlog/calls"]
	if len(calls) != 1 || calls[0]["model"] != "anna-model" || calls[0]["owner"] != "me" {
		t.Fatalf("LLM log: %+v", calls)
	}
	if fmt.Sprint(calls[0]["masked"]) != "[iban:1]" || fmt.Sprint(calls[0]["kept"]) != "[tax_id:1:setting]" {
		t.Errorf("LLM log classes: %+v", calls[0])
	}

	own := archive(false)
	if got := bodies(own); got != "Что это за списание?|me" {
		t.Errorf("own-data archive comments: %q (Boris' reply must stay out)", got)
	}
	if calls := own.Tables["llmlog/calls"]; len(calls) != 1 || calls[0]["model"] != "anna-model" {
		t.Errorf("own-data LLM log: %+v", calls)
	}
}
