package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

type commentsTask struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Notes      string `json:"notes"`
	Status     string `json:"status"`
	Visibility string `json:"visibility"`
}

// TestEndToEndComments runs «Что это за списание?» (§9.63) in the composed binary with the real
// finance and tasks modules: A asks B about a booking on a shared account, B gets a private to-do
// (through tasks/port, so notify pushes it as task.created) whose title names no merchant or amount,
// the badge counts it, B's answer closes it. A's private booking and its private note stay
// invisible to B, and once A unshares the account B's own comment on it is gone for B as well.
func TestEndToEndComments(t *testing.T) {
	e := newE2E(t)
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	bob := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-boris", "boris@example.test")}
	var bobMe struct {
		ID string `json:"id"`
	}
	bob.json("GET", "/api/identity/me", nil, "", 200, &bobMe)

	day := time.Now().UTC().AddDate(0, 0, -2)
	type imported struct {
		AccountID string `json:"account_id"`
		Imported  int    `json:"imported"`
	}
	var priv, shared imported
	alice.upload("/api/finance/imports", "privat.xml",
		settleCAMT("DE02120300000000202051", "CP-1", "Juwelier Geheimname", "DE89370400440532013000", "389.00", "DBIT", day),
		map[string]string{"visibility": "private"}, 201, &priv)
	alice.upload("/api/finance/imports", "joint.xml",
		settleCAMT("DE12500105170648489890", "CS-1", "AMZN Mktp DE", "DE44500105175407324931", "45.90", "DBIT", day),
		map[string]string{"visibility": "household"}, 201, &shared)
	if priv.Imported != 1 || shared.Imported != 1 {
		t.Fatalf("imports %+v %+v", priv, shared)
	}
	var txs struct {
		Items []struct {
			ID        string `json:"id"`
			AccountID string `json:"account_id"`
		} `json:"items"`
	}
	alice.json("GET", "/api/finance/transactions", nil, "", 200, &txs)
	var privTx, sharedTx string
	for _, x := range txs.Items {
		switch x.AccountID {
		case priv.AccountID:
			privTx = x.ID
		case shared.AccountID:
			sharedTx = x.ID
		}
	}
	if privTx == "" || sharedTx == "" {
		t.Fatalf("transactions %+v", txs)
	}

	// A's private note on the private booking: B gets 404 on it and sees nothing in the inbox.
	alice.json("POST", "/api/comments/subjects/transaction/"+privTx+"/comments",
		strings.NewReader(`{"body":"Подарок к годовщине — секрет"}`), "application/json", 201, nil)
	if resp, _ := bob.do("GET", "/api/comments/subjects/transaction/"+privTx, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("B reads A's private booking's comments: %d", resp.StatusCode)
	}
	if resp, _ := bob.do("POST", "/api/comments/subjects/transaction/"+privTx+"/comments",
		strings.NewReader(`{"body":"?"}`), "application/json"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("B comments on A's private booking: %d", resp.StatusCode)
	}

	// «Спросить супруга» on the shared booking.
	alice.json("POST", "/api/comments/subjects/transaction/"+sharedTx+"/requests",
		strings.NewReader(fmt.Sprintf(`{"kind":"question","assignee_id":%q,"body":"Что это за списание?"}`, bobMe.ID)),
		"application/json", 201, nil)
	var tasks struct {
		Items []commentsTask `json:"items"`
	}
	var task commentsTask
	waitFor(t, "B's to-do", func() bool {
		bob.json("GET", "/api/tasks", nil, "", 200, &tasks)
		for _, x := range tasks.Items {
			if strings.Contains(x.Notes, sharedTx) {
				task = x
				return true
			}
		}
		return false
	})
	if task.Visibility != "private" || !strings.Contains(task.Title, "спрашивает про платёж") && !strings.Contains(task.Title, "asks about a payment") {
		t.Errorf("B's to-do %+v", task)
	}
	for _, leak := range []string{"AMZN", "45", "списание"} {
		if strings.Contains(task.Title, leak) {
			t.Errorf("the to-do's title carries %q: %q", leak, task.Title)
		}
	}
	var sum struct {
		Threads int `json:"threads"`
		ForMe   int `json:"for_me"`
		Unread  int `json:"unread"`
	}
	bob.json("GET", "/api/comments/summary", nil, "", 200, &sum)
	if sum.Threads != 1 || sum.ForMe != 1 || sum.Unread != 1 {
		t.Errorf("B's badge %+v", sum)
	}
	_, raw := bob.do("GET", "/api/comments", nil, "")
	for _, leak := range []string{"Juwelier", "Geheimname", "секрет", privTx} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("B's inbox leaks %q", leak)
		}
	}
	if !strings.Contains(string(raw), "Что это за списание?") {
		t.Errorf("B's inbox lacks the question: %s", raw)
	}

	bob.json("POST", "/api/comments/subjects/transaction/"+sharedTx+"/comments",
		strings.NewReader(`{"body":"Мои наушники, @Anna"}`), "application/json", 201, nil)
	waitFor(t, "the answer closes B's to-do", func() bool {
		bob.json("GET", "/api/tasks?state=closed", nil, "", 200, &tasks)
		for _, x := range tasks.Items {
			if x.ID == task.ID {
				return true
			}
		}
		return false
	})
	bob.json("GET", "/api/comments/summary", nil, "", 200, &sum)
	if sum.ForMe != 0 {
		t.Errorf("B's badge after answering %+v", sum)
	}

	// A unshares the account: the thread with B's own comment is gone for B, A still reads it.
	alice.json("PATCH", "/api/finance/accounts/"+shared.AccountID, strings.NewReader(`{"visibility":"private"}`),
		"application/json", 200, nil)
	if resp, _ := bob.do("GET", "/api/comments/subjects/transaction/"+sharedTx, nil, ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("B still reads the unshared booking's comments: %d", resp.StatusCode)
	}
	_, raw = bob.do("GET", "/api/comments", nil, "")
	if strings.Contains(string(raw), "наушники") || strings.Contains(string(raw), sharedTx) {
		t.Errorf("B's inbox keeps the unshared thread: %s", raw)
	}
	var view struct {
		Audience string `json:"audience"`
		Threads  []struct {
			Active   bool              `json:"active"`
			Comments []json1CommentRef `json:"comments"`
		} `json:"threads"`
	}
	alice.json("GET", "/api/comments/subjects/transaction/"+sharedTx, nil, "", 200, &view)
	if view.Audience != "private" || len(view.Threads) != 1 || view.Threads[0].Active || len(view.Threads[0].Comments) != 2 {
		t.Errorf("A's view after unsharing %+v", view)
	}
}

type json1CommentRef struct {
	Body string `json:"body"`
}
