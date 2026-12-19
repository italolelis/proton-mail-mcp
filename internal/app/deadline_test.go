package app_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

func TestAToolCallWithoutADeadlineEndsAtTheServersCallTimeout(t *testing.T) {
	h := testkit.StartOnWithCallTimeout(t, testkit.NewAccount(), 300*time.Millisecond)
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup: %v", err)
	}
	cs := h.Connect(t)
	// Proton stops answering: catching up on its events hangs.
	h.Proton.HoldEvents()
	t.Cleanup(h.Proton.ReleaseEvents)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	began := time.Now()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_threads", Arguments: map[string]any{}})

	if err != nil {
		t.Fatalf("list_threads did not answer within 5 s: %v", err)
	}
	if !res.IsError || !strings.Contains(testkit.Text(res), "mailbox unavailable") {
		t.Errorf("list_threads = %v %q, want mailbox unavailable", res.IsError, testkit.Text(res))
	}
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("list_threads took %s, want it to end near the 300 ms call timeout", took)
	}
}

func TestACallEndsAtItsOwnDeadlineWhileAnotherCallWaitsOnProton(t *testing.T) {
	h := testkit.StartOnWithCallTimeout(t, testkit.NewAccount(), 10*time.Second)
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup: %v", err)
	}
	slow, quick := h.Connect(t), h.Connect(t)
	h.Proton.HoldEvents()
	t.Cleanup(h.Proton.ReleaseEvents)

	// The slow call catches up on events Proton does not deliver, for up to 10 s.
	slowDone := make(chan struct{})
	go func() {
		defer close(slowDone)
		_, _ = slow.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_threads", Arguments: map[string]any{}})
	}()
	waitFor(t, "the slow call to wait on Proton", func() bool { return h.Proton.HeldEvents() > 0 })

	// The quick call gives up after 200 ms; the server must end it then, not when the slow
	// call's wait ends.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, _ = quick.CallTool(ctx, &mcp.CallToolParams{Name: "list_threads", Arguments: map[string]any{}})
	waitFor(t, "the quick call's audit record", func() bool { return len(toolCalls(t, h)) == 1 })
	select {
	case <-slowDone:
		t.Fatal("the slow call ended first; the test needs it still waiting")
	default:
	}
}

// waitFor polls cond for up to 2 s and fails the test naming what if it never holds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestMailboxStatusAnswersPromptlyWhileProtonsEventsHang(t *testing.T) {
	h := start(t)
	h.Proton.HoldEvents()
	t.Cleanup(h.Proton.ReleaseEvents)

	began := time.Now()
	st := status(t, h)

	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("mailbox_status took %s, want a prompt answer", took)
	}
	if st.Access != "ok" || !slices.Equal(st.TriageLabels, mailboxTriageLabels) {
		t.Errorf("access = %q, triage_labels = %v; want ok and %v", st.Access, st.TriageLabels, mailboxTriageLabels)
	}
}
