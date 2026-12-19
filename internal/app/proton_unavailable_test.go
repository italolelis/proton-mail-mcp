package app_test

import (
	"strings"
	"testing"

	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

func TestProtonToolsWithoutAProtonImplementationFailClearly(t *testing.T) {
	h := testkit.StartProton(t)
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup: %v", err)
	}
	cs := h.Connect(t)
	// Valid arguments for each tool, so only the backend can refuse the call.
	calls := map[string]map[string]any{
		"list_threads":     {},
		"read_thread":      {"thread_id": "conversation-1"},
		"label_thread":     {"thread_id": "conversation-1", "label": "Triage: FYI"},
		"save_reply_draft": {"thread_id": "conversation-1", "body": "Thanks"},
		"create_draft":     {"to": []string{"ann@sender.test"}, "subject": "Hi", "body": "Hello"},
		"update_draft":     {"draft_id": "message-1", "body": "Hello again"},
	}
	for tool, args := range calls {
		res := h.Call(t, cs, tool, args)
		if !res.IsError {
			t.Errorf("%s succeeded on the Proton backend", tool)
			continue
		}
		if text := testkit.Text(res); !strings.Contains(text, "not yet available on the Proton backend") {
			t.Errorf("%s error = %q, want it to say the tool is not yet available on the Proton backend", tool, text)
		}
	}

	outcomes := map[string]any{}
	for _, r := range h.AuditRecords(t) {
		outcomes[r["tool"].(string)] = r["outcome"]
	}
	for tool := range calls {
		if outcomes[tool] != "not_available" {
			t.Errorf("audit outcome for %s = %v, want not_available", tool, outcomes[tool])
		}
	}
}
