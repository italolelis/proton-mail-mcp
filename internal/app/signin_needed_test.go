package app_test

import (
	"strings"
	"testing"

	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

func TestWriteToolsSaySignInNeededWhenTheSessionIsLost(t *testing.T) {
	h := start(t)
	seedExchange(t, h)
	id := threadIDOfSubject(t, h, "Project plan")
	cs := h.Connect(t)
	h.Proton.SignOut()

	calls := []struct {
		tool string
		args map[string]any
	}{
		{"label_thread", map[string]any{"thread_id": id, "label": "Triage: FYI"}},
		{"create_draft", map[string]any{"to": []string{"ann@sender.test"}, "subject": "Hello", "body": "Hi."}},
		{"save_reply_draft", map[string]any{"thread_id": id, "body": "Thanks."}},
	}
	for _, c := range calls {
		res := h.Call(t, cs, c.tool, c.args)
		if !res.IsError || !strings.Contains(testkit.Text(res), "sign-in needed") {
			t.Errorf("signed out: %s = %v %q, want a sign-in needed error", c.tool, res.IsError, testkit.Text(res))
		}
	}
	var recs []map[string]any
	for _, r := range toolCalls(t, h) {
		if r["tool"] != "list_threads" {
			recs = append(recs, r)
		}
	}
	if len(recs) != len(calls) {
		t.Fatalf("%d tool_call records, want %d", len(recs), len(calls))
	}
	for i, r := range recs {
		if r["tool"] != calls[i].tool || r["outcome"] != "backend_unavailable" {
			t.Errorf("record %v, want %s with outcome backend_unavailable", r, calls[i].tool)
		}
	}
}
