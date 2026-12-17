package app_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

// allowedAuditKeys is every key an audit record may carry. Anything else could be a leak.
var allowedAuditKeys = map[string]bool{
	"time": true, "level": true, "msg": true, "event": true,
	"tool": true, "thread_id": true, "outcome": true, "duration_ms": true,
}

func toolCalls(t *testing.T, h *testkit.Harness) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, r := range h.AuditRecords(t) {
		if r["event"] == "tool_call" {
			out = append(out, r)
		}
	}
	return out
}

func TestEachToolCallWritesOneAuditRecordWithItsOutcome(t *testing.T) {
	h := testkit.Start(t)
	cs := h.Connect(t)

	h.Call(t, cs, "mailbox_status", nil)
	h.IMAP.Down()
	h.Call(t, cs, "mailbox_status", nil)

	recs := toolCalls(t, h)
	if len(recs) != 2 {
		t.Fatalf("%d tool_call records, want 2: %v", len(recs), recs)
	}
	for i, want := range []string{"ok", "backend_unavailable"} {
		if recs[i]["tool"] != "mailbox_status" || recs[i]["outcome"] != want {
			t.Errorf("record %d = %v, want tool=mailbox_status outcome=%s", i, recs[i], want)
		}
		if _, ok := recs[i]["duration_ms"]; !ok {
			t.Errorf("record %d has no duration_ms", i)
		}
		if _, ok := recs[i]["thread_id"]; ok {
			t.Errorf("record %d has a thread_id for a call without a Thread", i)
		}
	}
}

func TestRejectedCallsAreAudited(t *testing.T) {
	h := testkit.Start(t)
	cs := h.Connect(t)

	res := h.Call(t, cs, "mailbox_status", map[string]any{"unexpected": "x"})
	if !res.IsError {
		t.Fatal("mailbox_status accepted an unknown argument")
	}
	_, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "send_message", Arguments: map[string]any{}})
	if err == nil {
		t.Fatal("call to an unregistered tool succeeded")
	}

	recs := toolCalls(t, h)
	if len(recs) != 2 {
		t.Fatalf("%d tool_call records, want 2: %v", len(recs), recs)
	}
	if recs[0]["tool"] != "mailbox_status" || recs[0]["outcome"] != "invalid_input" {
		t.Errorf("invalid arguments recorded as %v", recs[0])
	}
	// The agent chooses the name of an unknown tool, so it is not logged verbatim.
	if recs[1]["tool"] != "unknown" || recs[1]["outcome"] != "invalid_input" {
		t.Errorf("unknown tool recorded as %v", recs[1])
	}
}

func TestUnauthenticatedRequestsAreAudited(t *testing.T) {
	h := testkit.Start(t)

	req, _ := http.NewRequest(http.MethodPost, h.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Authorization", "Bearer guessed-token-canary")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	var rejected int
	for _, r := range h.AuditRecords(t) {
		if r["event"] == "request_rejected" && r["outcome"] == "unauthorized" {
			rejected++
		}
	}
	if rejected != 1 {
		t.Fatalf("%d unauthorized records, want 1: %s", rejected, h.AuditLog())
	}
	if strings.Contains(h.AuditLog(), "guessed-token-canary") {
		t.Error("audit log contains the presented token")
	}
}

func TestAuditRecordsCarryNoMailboxContentOrSecrets(t *testing.T) {
	h := testkit.Start(t)
	h.IMAP.CreateMailbox("Labels/Triage: Reply")
	cs := h.Connect(t)

	h.Call(t, cs, "mailbox_status", nil)
	h.Call(t, cs, "mailbox_status", map[string]any{"probe": "body-canary alias@example.test"})
	h.IMAP.SignOut()
	h.Call(t, cs, "mailbox_status", nil)

	log := h.AuditLog()
	for _, secret := range []string{
		testkit.Token, h.IMAP.Password(), h.IMAP.Username(), testkit.PrimaryAddress, testkit.AliasAddress,
		"body-canary", "Triage: Reply", h.IMAP.Addr(),
	} {
		if strings.Contains(log, secret) {
			t.Errorf("audit log contains %q", secret)
		}
	}
	for _, rec := range h.AuditRecords(t) {
		for k := range rec {
			if !allowedAuditKeys[k] {
				t.Errorf("audit record has unexpected key %q: %v", k, rec)
			}
		}
	}
}
