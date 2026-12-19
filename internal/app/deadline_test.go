package app_test

import (
	"context"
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
