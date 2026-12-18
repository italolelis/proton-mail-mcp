package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
	"github.com/italolelis/proton-mail-mcp/internal/threads"
)

type labelThreadOut struct {
	ThreadID       string `json:"thread_id"`
	Label          string `json:"label"`
	Messages       int    `json:"messages"`
	NewlyLabeled   int    `json:"newly_labeled"`
	AlreadyLabeled int    `json:"already_labeled"`
}

// planThreadID seeds the Project plan exchange and returns its Thread ID.
func planThreadID(t *testing.T, h *testkit.Harness) string {
	t.Helper()
	seedExchange(t, h)
	list := listThreads(t, h, nil)
	if len(list.Threads) == 0 || list.Threads[0].Subject != "Project plan" {
		t.Fatalf("threads = %+v, want Project plan first", list.Threads)
	}
	return list.Threads[0].ThreadID
}

func TestLabelThreadAcceptsOnlyTheTriageLabels(t *testing.T) {
	h := testkit.Start(t)
	id := planThreadID(t, h)
	cs := h.Connect(t)

	for _, bad := range []string{"Personal", "triage: reply", "Labels/Triage: Reply", "Triage: Later", ""} {
		res := h.Call(t, cs, "label_thread", map[string]any{"thread_id": id, "label": bad})
		if !res.IsError {
			t.Errorf("label %q accepted, want a tool error", bad)
		}
	}
	if got := len(h.IMAP.Messages(t, "Labels/Triage: Reply")); got != 1 {
		t.Errorf("Labels/Triage: Reply holds %d messages after rejected calls, want the 1 seeded", got)
	}
	for _, r := range toolCalls(t, h) {
		if r["tool"] == "label_thread" && r["outcome"] != "invalid_input" {
			t.Errorf("rejected label call audited as %v", r["outcome"])
		}
	}
}

func labelThread(t *testing.T, h *testkit.Harness, cs *mcp.ClientSession, id, label string) labelThreadOut {
	t.Helper()
	res := h.Call(t, cs, "label_thread", map[string]any{"thread_id": id, "label": label})
	if res.IsError {
		t.Fatalf("label_thread %q: tool error: %s", label, testkit.Text(res))
	}
	var out labelThreadOut
	testkit.Structured(t, res, &out)
	return out
}

func messageIDs(t *testing.T, h *testkit.Harness, mailbox string) []string {
	t.Helper()
	var ids []string
	for _, m := range h.IMAP.Messages(t, mailbox) {
		ids = append(ids, m.Header(t, "Message-ID"))
	}
	slices.Sort(ids)
	return ids
}

func TestLabelThreadLabelsEveryMessageAndKeepsFoldersAndLabels(t *testing.T) {
	h := testkit.Start(t)
	id := planThreadID(t, h)
	h.IMAP.CreateMailbox("Labels/Triage: Waiting")
	before := map[string][]string{}
	for _, mb := range []string{"INBOX", "Sent", "Folders/Work", "Labels/Triage: Reply"} {
		before[mb] = messageIDs(t, h, mb)
	}

	got := labelThread(t, h, h.Connect(t), id, "Triage: Waiting")

	if got.ThreadID != id || got.Label != "Triage: Waiting" || got.Messages != 3 || got.NewlyLabeled != 3 || got.AlreadyLabeled != 0 {
		t.Errorf("result = %+v, want 3 messages newly labeled", got)
	}
	want := []string{"<answer-3@sender.test>", "<plan-1@sender.test>", "<reply-2@example.test>"}
	if ids := messageIDs(t, h, "Labels/Triage: Waiting"); !slices.Equal(ids, want) {
		t.Errorf("Labels/Triage: Waiting holds %v, want %v", ids, want)
	}
	for mb, ids := range before {
		if after := messageIDs(t, h, mb); !slices.Equal(after, ids) {
			t.Errorf("%s changed from %v to %v", mb, ids, after)
		}
	}
	for _, m := range h.IMAP.Messages(t, "Labels/Triage: Waiting") {
		if m.Header(t, "Message-ID") == "<answer-3@sender.test>" && m.HasFlag(imap.FlagSeen) {
			t.Error("labelling marked the unread answer as read")
		}
	}
	for _, m := range h.IMAP.Messages(t, "INBOX") {
		if m.Header(t, "Message-ID") == "<answer-3@sender.test>" && m.HasFlag(imap.FlagSeen) {
			t.Error("labelling marked the unread answer in INBOX as read")
		}
	}
}

func TestLabelThreadIsIdempotent(t *testing.T) {
	h := testkit.Start(t)
	id := planThreadID(t, h)
	cs := h.Connect(t)

	first := labelThread(t, h, cs, id, "Triage: Reply")
	again := labelThread(t, h, h.Connect(t), id, "Triage: Reply")

	if first.NewlyLabeled != 2 || first.AlreadyLabeled != 1 {
		t.Errorf("first call = %+v, want 2 newly labeled and the seeded 1 already labeled", first)
	}
	if again.NewlyLabeled != 0 || again.AlreadyLabeled != 3 {
		t.Errorf("repeated call = %+v, want nothing newly labeled", again)
	}
	want := []string{"<answer-3@sender.test>", "<plan-1@sender.test>", "<reply-2@example.test>"}
	if ids := messageIDs(t, h, "Labels/Triage: Reply"); !slices.Equal(ids, want) {
		t.Errorf("Labels/Triage: Reply holds %v, want each message once: %v", ids, want)
	}
}

func TestLabelThreadReportsPartialProgressAndRetryFinishes(t *testing.T) {
	h := testkit.Start(t)
	id := planThreadID(t, h)
	h.IMAP.CreateMailbox("Labels/Triage: FYI")
	cs := h.Connect(t)

	h.IMAP.FailCopiesAfter(1)
	res := h.Call(t, cs, "label_thread", map[string]any{"thread_id": id, "label": "Triage: FYI"})
	if !res.IsError {
		t.Fatalf("partial label call succeeded: %s", testkit.Text(res))
	}
	text := testkit.Text(res)
	if !strings.Contains(text, "1 of 3") || !strings.Contains(text, "retry") {
		t.Errorf("partial failure text %q does not say how far it got and to retry", text)
	}
	if got := len(h.IMAP.Messages(t, "Labels/Triage: FYI")); got != 1 {
		t.Fatalf("Labels/Triage: FYI holds %d messages after a partial call, want 1", got)
	}
	recs := toolCalls(t, h)
	if last := recs[len(recs)-1]; last["tool"] != "label_thread" || last["outcome"] != "partial" || last["thread_id"] == nil {
		t.Errorf("partial call audited as %v, want outcome partial with the thread_id", last)
	}

	h.IMAP.ClearCopyFailures()
	got := labelThread(t, h, cs, id, "Triage: FYI")
	if got.NewlyLabeled != 2 || got.AlreadyLabeled != 1 {
		t.Errorf("retry = %+v, want the 2 missing messages labeled", got)
	}
	want := []string{"<answer-3@sender.test>", "<plan-1@sender.test>", "<reply-2@example.test>"}
	if ids := messageIDs(t, h, "Labels/Triage: FYI"); !slices.Equal(ids, want) {
		t.Errorf("after retry Labels/Triage: FYI holds %v, want %v", ids, want)
	}
}

func TestLabelApplicationsShareOneHourlyLimitAcrossSessions(t *testing.T) {
	h := testkit.Start(t, func(c *config.Config) { c.Limits.LabelApplicationsPerHour = 2 })
	id := planThreadID(t, h)
	for _, l := range []string{"Triage: Waiting", "Triage: FYI", "Triage: Seen"} {
		h.IMAP.CreateMailbox("Labels/" + l)
	}
	sessions := []*mcp.ClientSession{h.Connect(t), h.Connect(t)}

	var wg sync.WaitGroup
	var mu sync.Mutex
	var applied, limited []string
	for i, label := range []string{"Triage: Reply", "Triage: Waiting", "Triage: FYI", "Triage: Seen"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := h.Call(t, sessions[i%2], "label_thread", map[string]any{"thread_id": id, "label": label})
			mu.Lock()
			defer mu.Unlock()
			if res.IsError {
				limited = append(limited, label)
				if !strings.Contains(testkit.Text(res), "limit") {
					t.Errorf("rejection does not name the limit: %s", testkit.Text(res))
				}
			} else {
				applied = append(applied, label)
			}
		}()
	}
	wg.Wait()

	if len(applied) != 2 || len(limited) != 2 {
		t.Fatalf("applied %v and limited %v, want 2 and 2", applied, limited)
	}
	for _, l := range limited {
		if n := len(h.IMAP.Messages(t, "Labels/"+l)); n > 1 {
			t.Errorf("limited label %q was applied to %d messages", l, n)
		}
	}
	// A repeat that has nothing left to change uses no budget.
	if again := labelThread(t, h, sessions[0], id, applied[0]); again.NewlyLabeled != 0 {
		t.Errorf("repeat = %+v, want a no-op", again)
	}
	var outcomes []string
	for _, r := range toolCalls(t, h) {
		if r["tool"] == "label_thread" {
			outcomes = append(outcomes, r["outcome"].(string))
		}
	}
	slices.Sort(outcomes)
	if want := []string{"limit_exceeded", "limit_exceeded", "ok", "ok", "ok"}; !slices.Equal(outcomes, want) {
		t.Errorf("audit outcomes = %v, want %v", outcomes, want)
	}
}

func TestLabelApplicationLimitDefaultsTo100PerHour(t *testing.T) {
	h := testkit.Start(t)
	h.IMAP.CreateMailbox("Labels/Triage: Seen")
	cs := h.Connect(t)
	var ids []string
	for i := range 101 {
		mid := fmt.Sprintf("<lone-%d@sender.test>", i)
		h.IMAP.Append("INBOX", msg{id: mid, from: "ann@sender.test", to: testkit.PrimaryAddress,
			subject: "Lone", date: rfcDate(1), body: "x\n"}.raw(), seen(), day(1))
		ids = append(ids, loneThreadID(mid))
	}

	for i, id := range ids[:100] {
		if res := h.Call(t, cs, "label_thread", map[string]any{"thread_id": id, "label": "Triage: Seen"}); res.IsError {
			t.Fatalf("application %d refused: %s", i+1, testkit.Text(res))
		}
	}
	res := h.Call(t, cs, "label_thread", map[string]any{"thread_id": ids[100], "label": "Triage: Seen"})
	if !res.IsError || !strings.Contains(testkit.Text(res), "limit") {
		t.Errorf("101st application in the hour = %s, want a limit error", testkit.Text(res))
	}
}

// loneThreadID is the Thread ID of a lone message with Message-ID mid, as list_threads issues it.
func loneThreadID(mid string) string {
	return threads.EncodeID(threads.Ref{Kind: threads.RootMessageID, Value: strings.Trim(mid, "<>")})
}

func TestStartupEnsuresTriageLabelsAndARestartPreservesThem(t *testing.T) {
	h := testkit.Start(t)
	if err := h.RunStartup(t); err != nil {
		t.Fatalf("first startup: %v", err)
	}
	if st := status(t, h); !slices.Equal(st.TriageLabels, mailboxTriageLabels) {
		t.Fatalf("triage_labels after startup = %v, want %v", st.TriageLabels, mailboxTriageLabels)
	}

	// Mail the owner already filed and labeled, one message carrying a Triage label.
	h.IMAP.CreateMailbox("Labels/Personal")
	h.IMAP.CreateMailbox("Folders/Work")
	original := msg{id: "<p-1@sender.test>", from: "ann@sender.test", to: testkit.PrimaryAddress,
		subject: "Personal", date: rfcDate(1), body: "x\n"}.raw()
	h.IMAP.Append("Folders/Work", original, seen(), day(1))
	h.IMAP.Append("Labels/Personal", original, seen(), day(1))
	h.IMAP.Append("Labels/Triage: Waiting", original, seen(), day(1))
	h.IMAP.Append("INBOX", msg{id: "<i-1@sender.test>", from: "bob@sender.test", to: testkit.PrimaryAddress,
		subject: "Inbox", date: rfcDate(2), body: "y\n"}.raw(), nil, day(2))
	before := map[string][]string{}
	for _, mb := range []string{"INBOX", "Folders/Work", "Labels/Personal", "Labels/Triage: Reply", "Labels/Triage: Waiting"} {
		before[mb] = messageIDs(t, h, mb)
	}

	if err := h.RunStartup(t); err != nil {
		t.Fatalf("second startup: %v", err)
	}
	if st := status(t, h); !slices.Equal(st.TriageLabels, mailboxTriageLabels) {
		t.Errorf("triage_labels after restart = %v, want %v", st.TriageLabels, mailboxTriageLabels)
	}
	for mb, ids := range before {
		if after := messageIDs(t, h, mb); !slices.Equal(after, ids) {
			t.Errorf("restart changed %s from %v to %v", mb, ids, after)
		}
	}
}

func TestStartupWithBridgeDownFailsWithoutStoppingTheServer(t *testing.T) {
	h := testkit.Start(t)
	h.IMAP.Down()
	if err := h.RunStartup(t); err == nil {
		t.Error("startup reported success with Bridge down")
	}
	h.IMAP.Up()
	if st := status(t, h); st.Access != "ok" {
		t.Errorf("access after Bridge returns = %q, want ok", st.Access)
	}
}

func TestStartupRetriesUntilBridgeIsUpAndThenEnsuresTriageLabels(t *testing.T) {
	h := testkit.Start(t)
	h.IMAP.Down()
	failed := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- h.RunStartupRetrying(t, t.Context(), 10*time.Millisecond, func(error) {
			select {
			case failed <- struct{}{}:
			default:
			}
		})
	}()

	select {
	case <-failed:
	case err := <-done:
		t.Fatalf("startup returned %v with Bridge down, want it to keep retrying", err)
	case <-time.After(5 * time.Second):
		t.Fatal("startup never reported a failed attempt with Bridge down")
	}
	h.IMAP.Up()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("startup after Bridge came up: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("startup did not finish after Bridge came up")
	}
	if st := status(t, h); !slices.Equal(st.TriageLabels, mailboxTriageLabels) {
		t.Errorf("triage_labels = %v, want %v", st.TriageLabels, mailboxTriageLabels)
	}
}

func TestStartupRetryingStopsWhenTheServerStops(t *testing.T) {
	h := testkit.Start(t)
	h.IMAP.Down()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := h.RunStartupRetrying(t, ctx, 10*time.Millisecond, func(error) {}); err == nil {
		t.Error("startup reported success with Bridge down")
	}
}

var mailboxTriageLabels = []string{"Triage: Reply", "Triage: Waiting", "Triage: FYI", "Triage: Seen"}

func TestLabelThreadCreatesALabelThatStartupCouldNotEnsure(t *testing.T) {
	h := testkit.Start(t)
	id := planThreadID(t, h)

	got := labelThread(t, h, h.Connect(t), id, "Triage: Seen")

	if got.NewlyLabeled != 3 {
		t.Errorf("result = %+v, want 3 messages newly labeled", got)
	}
	if st := status(t, h); !slices.Contains(st.TriageLabels, "Triage: Seen") {
		t.Errorf("triage_labels = %v, want Triage: Seen created", st.TriageLabels)
	}
}

func TestLabelThreadAuditRecordsAreRedacted(t *testing.T) {
	h := testkit.Start(t)
	id := planThreadID(t, h)
	cs := h.Connect(t)

	labelThread(t, h, cs, id, "Triage: Reply")
	h.Call(t, cs, "label_thread", map[string]any{"thread_id": "not-an-id", "label": "Triage: FYI"})
	h.Call(t, cs, "label_thread", map[string]any{"thread_id": loneThreadID("<missing@nowhere.test>"), "label": "Triage: FYI"})
	h.Call(t, cs, "label_thread", map[string]any{"thread_id": id, "label": "Secret Project"})
	h.IMAP.Down()
	down := h.Call(t, cs, "label_thread", map[string]any{"thread_id": id, "label": "Triage: FYI"})
	if !down.IsError {
		t.Error("label_thread succeeded with Bridge down")
	}

	var outcomes []string
	for _, r := range toolCalls(t, h) {
		if r["tool"] != "label_thread" {
			continue
		}
		outcomes = append(outcomes, r["outcome"].(string))
		for k := range r {
			if !allowedAuditKeys[k] {
				t.Errorf("audit record has unexpected key %q: %v", k, r)
			}
		}
	}
	if want := []string{"ok", "invalid_input", "not_found", "invalid_input", "backend_unavailable"}; !slices.Equal(outcomes, want) {
		t.Errorf("label_thread outcomes = %v, want %v", outcomes, want)
	}
	log := h.AuditLog()
	for _, secret := range []string{
		"Triage", "Secret Project", "Project plan", "ann@sender.test", "plan-1@sender.test",
		"Can you review", testkit.PrimaryAddress, testkit.Token, h.IMAP.Password(),
	} {
		if strings.Contains(log, secret) {
			t.Errorf("audit log contains %q", secret)
		}
	}
	if strings.Contains(log, id) {
		t.Error("audit log records the raw thread_id instead of its keyed reference")
	}
	for _, r := range toolCalls(t, h) {
		if r["tool"] == "label_thread" && r["outcome"] == "ok" && r["thread_id"] == nil {
			t.Errorf("label_thread record %v has no thread_id reference", r)
		}
	}
}

func TestLabelToolSchemasNameEveryTriageLabel(t *testing.T) {
	h := testkit.Start(t)
	res, err := h.Connect(t).ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if tool.Name != "label_thread" && tool.Name != "list_threads" {
			continue
		}
		schema, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range []string{"Triage: Reply", "Triage: Waiting", "Triage: FYI", "Triage: Seen"} {
			if !strings.Contains(string(schema), l) {
				t.Errorf("%s input schema does not name %q: %s", tool.Name, l, schema)
			}
		}
	}
}
