package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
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
	id, _ := planThread(t, h)
	return id
}

// planThread seeds the Project plan exchange and returns its Thread ID and its unread answer.
func planThread(t *testing.T, h *testkit.Harness) (string, delivered) {
	t.Helper()
	answer := seedExchange(t, h)
	list := listThreads(t, h, nil)
	if len(list.Threads) == 0 || list.Threads[0].Subject != "Project plan" {
		t.Fatalf("threads = %+v, want Project plan first", list.Threads)
	}
	return list.Threads[0].ThreadID, answer
}

// labeled returns the Message-IDs, in angle brackets and sorted, of the messages that carry
// the label called name in h's Proton account.
func labeled(t *testing.T, h *testkit.Harness, name string) []string {
	t.Helper()
	ids := protonLabelIDs(h, name)
	var out []string
	for _, m := range protonMessages(t, h) {
		if slices.ContainsFunc(m.LabelIDs, func(l string) bool { return slices.Contains(ids, l) }) {
			out = append(out, "<"+m.ExternalID+">")
		}
	}
	slices.Sort(out)
	return out
}

// locations describes where every message of h's Proton account is: the locations and labels
// of each message, leaving out the label called except.
func locations(t *testing.T, h *testkit.Harness, except string) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	skip := protonLabelIDs(h, except)
	for _, m := range protonMessages(t, h) {
		ls := slices.DeleteFunc(slices.Clone(m.LabelIDs), func(l string) bool { return slices.Contains(skip, l) })
		slices.Sort(ls)
		out["<"+m.ExternalID+">"] = ls
	}
	return out
}

// protonLabelIDs are the IDs of the Proton labels (not folders) called name.
func protonLabelIDs(h *testkit.Harness, name string) []string {
	var out []string
	for _, l := range h.Proton.LabelsNamed(name) {
		if l.Kind == proton.KindLabel {
			out = append(out, l.ID)
		}
	}
	return out
}

// protonMessages returns the metadata of every message in h's Proton account.
func protonMessages(t *testing.T, h *testkit.Harness) []proton.Message {
	t.Helper()
	var out []proton.Message
	for page := 0; ; page++ {
		ms, err := h.Proton.MessagePage(t.Context(), page, 100)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, ms...)
		if len(ms) < 100 {
			return out
		}
	}
}

// labelRequests is how many label requests h's Proton account has served.
func labelRequests(h *testkit.Harness) int { return h.Proton.LabelRequests() }

func TestLabelThreadAcceptsOnlyTheTriageLabels(t *testing.T) {
	h := start(t)
	id := planThreadID(t, h)
	cs := h.Connect(t)
	requests := labelRequests(h)

	for _, bad := range []string{"Personal", "triage: reply", "Labels/Triage: Reply", "Triage: Later", ""} {
		res := h.Call(t, cs, "label_thread", map[string]any{"thread_id": id, "label": bad})
		if !res.IsError {
			t.Errorf("label %q accepted, want a tool error", bad)
		}
	}
	if got := labeled(t, h, "Triage: Reply"); len(got) != 1 {
		t.Errorf("Triage: Reply is on %v after rejected calls, want only the 1 seeded", got)
	}
	if n := labelRequests(h) - requests; n != 0 {
		t.Errorf("rejected calls sent %d label requests to Proton, want none", n)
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

func TestLabelThreadLabelsEveryMessageAndKeepsFoldersAndLabels(t *testing.T) {
	h := start(t)
	id, answer := planThread(t, h)
	addLabel(t, h, "Triage: Waiting")
	before := locations(t, h, "Triage: Waiting")
	requests := labelRequests(h)

	got := labelThread(t, h, h.Connect(t), id, "Triage: Waiting")

	if got.ThreadID != id || got.Label != "Triage: Waiting" || got.Messages != 3 || got.NewlyLabeled != 3 || got.AlreadyLabeled != 0 {
		t.Errorf("result = %+v, want 3 messages newly labeled", got)
	}
	want := []string{"<answer-3@sender.test>", "<plan-1@sender.test>", "<reply-2@example.test>"}
	if ids := labeled(t, h, "Triage: Waiting"); !slices.Equal(ids, want) {
		t.Errorf("Triage: Waiting is on %v, want %v", ids, want)
	}
	if n := labelRequests(h) - requests; n != 1 {
		t.Errorf("label_thread sent %d label requests to Proton, want 1 for the whole Thread", n)
	}
	after := locations(t, h, "Triage: Waiting")
	for where, ids := range before {
		if !slices.Equal(after[where], ids) {
			t.Errorf("%s changed from %v to %v", where, ids, after[where])
		}
	}
	if !stillUnread(t, h, answer) {
		t.Error("labelling marked the unread answer as read")
	}
	if list := listThreads(t, h, map[string]any{"label": "Triage: Waiting"}); len(list.Threads) != 1 || list.Threads[0].ThreadID != id {
		t.Errorf("list_threads filtered by the new label = %+v, want the labeled Thread", list.Threads)
	}
}

func TestLabelThreadIsIdempotent(t *testing.T) {
	h := start(t)
	id := planThreadID(t, h)
	cs := h.Connect(t)

	first := labelThread(t, h, cs, id, "Triage: Reply")
	requests := labelRequests(h)
	again := labelThread(t, h, h.Connect(t), id, "Triage: Reply")

	if first.NewlyLabeled != 2 || first.AlreadyLabeled != 1 {
		t.Errorf("first call = %+v, want 2 newly labeled and the seeded 1 already labeled", first)
	}
	if again.NewlyLabeled != 0 || again.AlreadyLabeled != 3 {
		t.Errorf("repeated call = %+v, want nothing newly labeled", again)
	}
	if n := labelRequests(h) - requests; n != 0 {
		t.Errorf("repeated call sent %d label requests to Proton, want none", n)
	}
	want := []string{"<answer-3@sender.test>", "<plan-1@sender.test>", "<reply-2@example.test>"}
	if ids := labeled(t, h, "Triage: Reply"); !slices.Equal(ids, want) {
		t.Errorf("Triage: Reply is on %v, want each message once: %v", ids, want)
	}
}

func TestLabelApplicationsShareOneHourlyLimitAcrossSessions(t *testing.T) {
	h := start(t, func(c *config.Config) { c.Limits.LabelApplicationsPerHour = 2 })
	id := planThreadID(t, h)
	for _, l := range []string{"Triage: Waiting", "Triage: FYI", "Triage: Seen"} {
		addLabel(t, h, l)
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
		if n := len(labeled(t, h, l)); n > 1 {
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
	h := start(t)
	addLabel(t, h, "Triage: Seen")
	cs := h.Connect(t)
	for i := range 100 {
		deliver(t, h, msg{id: fmt.Sprintf("<lone-%d@sender.test>", i), from: "ann@sender.test",
			to: testkit.PrimaryAddress, subject: "Lone", date: rfcDate(1), body: "x\n"}, delivery{at: day(1)})
	}
	list := listThreads(t, h, map[string]any{"limit": 100})
	if len(list.Threads) != 100 {
		t.Fatalf("%d threads, want 100", len(list.Threads))
	}

	for i, th := range list.Threads {
		if res := h.Call(t, cs, "label_thread", map[string]any{"thread_id": th.ThreadID, "label": "Triage: Seen"}); res.IsError {
			t.Fatalf("application %d refused: %s", i+1, testkit.Text(res))
		}
	}
	deliver(t, h, msg{id: "<lone-100@sender.test>", from: "ann@sender.test",
		to: testkit.PrimaryAddress, subject: "Last", date: rfcDate(2), body: "x\n"}, delivery{at: day(2)})
	last := listThreads(t, h, map[string]any{"limit": 1})
	if len(last.Threads) != 1 || last.Threads[0].Subject != "Last" {
		t.Fatalf("newest threads = %+v, want Last", last.Threads)
	}
	res := h.Call(t, cs, "label_thread", map[string]any{"thread_id": last.Threads[0].ThreadID, "label": "Triage: Seen"})
	if !res.IsError || !strings.Contains(testkit.Text(res), "limit") {
		t.Errorf("101st application in the hour = %s, want a limit error", testkit.Text(res))
	}
}

func TestARestartPreservesTheTriageLabelsAndTheOwnersMail(t *testing.T) {
	h := start(t)
	// Mail the owner already filed and labeled, one message carrying a Triage label.
	addLabel(t, h, "Personal")
	deliver(t, h, msg{id: "<p-1@sender.test>", from: "ann@sender.test", to: testkit.PrimaryAddress,
		subject: "Personal", date: rfcDate(1), body: "x\n"},
		delivery{at: day(1), labels: []string{"Personal", "Triage: Waiting"}})
	deliver(t, h, msg{id: "<i-1@sender.test>", from: "bob@sender.test", to: testkit.PrimaryAddress,
		subject: "Inbox", date: rfcDate(2), body: "y\n"}, delivery{at: day(2), unread: true})
	before := locations(t, h, "")

	if err := h.RunStartup(t); err != nil {
		t.Fatalf("second startup: %v", err)
	}
	if st := status(t, h); !slices.Equal(st.TriageLabels, mailboxTriageLabels) {
		t.Errorf("triage_labels after restart = %v, want %v", st.TriageLabels, mailboxTriageLabels)
	}
	if after := locations(t, h, ""); !reflect.DeepEqual(after, before) {
		t.Errorf("restart changed the mail from %v to %v", before, after)
	}
	for _, name := range append([]string{"Personal"}, mailboxTriageLabels...) {
		if n := len(protonLabelIDs(h, name)); n != 1 {
			t.Errorf("account has %d labels called %q after a restart, want 1", n, name)
		}
	}
}

func TestStartupRetryingStopsWhenTheServerStops(t *testing.T) {
	account := testkit.NewAccount()
	account.Down()
	h := testkit.StartOn(t, account)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := h.RunStartupRetrying(t, ctx, 10*time.Millisecond, func(error) {}); err == nil {
		t.Error("startup reported success with Proton down")
	}
}

var mailboxTriageLabels = []string{"Triage: Reply", "Triage: Waiting", "Triage: FYI", "Triage: Seen"}

func TestLabelThreadCreatesALabelThatStartupCouldNotEnsure(t *testing.T) {
	h := start(t)
	// Startup ensured every Triage label; the owner has since deleted one.
	for _, id := range protonLabelIDs(h, "Triage: Seen") {
		h.Proton.DeleteLabel(id)
	}
	id := planThreadID(t, h)

	got := labelThread(t, h, h.Connect(t), id, "Triage: Seen")

	if got.NewlyLabeled != 3 {
		t.Errorf("result = %+v, want 3 messages newly labeled", got)
	}
	if st := status(t, h); !slices.Contains(st.TriageLabels, "Triage: Seen") {
		t.Errorf("triage_labels = %v, want Triage: Seen created", st.TriageLabels)
	}
	if n := len(labeled(t, h, "Triage: Seen")); n != 3 {
		t.Errorf("Triage: Seen is on %d messages, want 3", n)
	}
}

func TestLabelThreadAuditRecordsAreRedacted(t *testing.T) {
	h := start(t)
	id := planThreadID(t, h)
	cs := h.Connect(t)
	// A thread_id is Proton's conversation ID: any text is well formed, and one the account
	// lacks is not found.
	missing := "conversation:missing@nowhere.test"

	labelThread(t, h, cs, id, "Triage: Reply")
	h.Call(t, cs, "label_thread", map[string]any{"thread_id": "not-an-id", "label": "Triage: FYI"})
	h.Call(t, cs, "label_thread", map[string]any{"thread_id": missing, "label": "Triage: FYI"})
	h.Call(t, cs, "label_thread", map[string]any{"thread_id": id, "label": "Secret Project"})
	secrets := []string{
		"Triage", "Secret Project", "Project plan", "ann@sender.test", "plan-1@sender.test",
		"Can you review", testkit.PrimaryAddress, testkit.Token,
	}
	h.Proton.Down()
	down := h.Call(t, cs, "label_thread", map[string]any{"thread_id": id, "label": "Triage: FYI"})
	if !down.IsError {
		t.Error("label_thread succeeded with the mailbox down")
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
	if want := []string{"ok", "not_found", "not_found", "invalid_input", "backend_unavailable"}; !slices.Equal(outcomes, want) {
		t.Errorf("label_thread outcomes = %v, want %v", outcomes, want)
	}
	log := h.AuditLog()
	for _, secret := range secrets {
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
	h := start(t)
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
