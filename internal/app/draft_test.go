package app_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

type createdDraft struct {
	DraftID string   `json:"draft_id"`
	Kind    string   `json:"kind"`
	From    string   `json:"from"`
	To      []string `json:"to"`
	Cc      []string `json:"cc"`
	Bcc     []string `json:"bcc"`
	Subject string   `json:"subject"`
	Unsent  bool     `json:"unsent"`
}

func newDraftArgs() map[string]any {
	return map[string]any{
		"to":      []string{"ana@example.org"},
		"cc":      []string{"ben@example.org"},
		"bcc":     []string{"cleo@example.org"},
		"subject": "Quarterly numbers",
		"body":    "Hi Ana,\nthe numbers are attached.\n",
	}
}

func TestCreateDraftSavesAnUnsentNewDraftFromThePrimaryAddress(t *testing.T) {
	h := testkit.Start(t)
	cs := h.Connect(t)

	res := h.Call(t, cs, "create_draft", newDraftArgs())
	if res.IsError {
		t.Fatalf("create_draft failed: %s", testkit.Text(res))
	}
	var got createdDraft
	testkit.Structured(t, res, &got)

	if got.DraftID == "" || got.Kind != "new" || !got.Unsent {
		t.Errorf("result = %+v, want a draft_id, kind new, unsent", got)
	}
	if got.From != testkit.PrimaryAddress {
		t.Errorf("from = %q, want the primary address", got.From)
	}
	if !slices.Equal(got.To, []string{"ana@example.org"}) || !slices.Equal(got.Cc, []string{"ben@example.org"}) ||
		!slices.Equal(got.Bcc, []string{"cleo@example.org"}) || got.Subject != "Quarterly numbers" {
		t.Errorf("result fields = %+v", got)
	}

	drafts := h.IMAP.Messages(t, "Drafts")
	if len(drafts) != 1 {
		t.Fatalf("%d messages in Drafts, want 1", len(drafts))
	}
	d := drafts[0]
	if !d.HasFlag(`\Draft`) {
		t.Errorf("saved message flags %v lack \\Draft", d.Flags)
	}
	for field, want := range map[string][]string{
		"From": {testkit.PrimaryAddress}, "To": {"ana@example.org"}, "Cc": {"ben@example.org"}, "Bcc": {"cleo@example.org"},
	} {
		if v := d.Addresses(t, field); !slices.Equal(v, want) {
			t.Errorf("%s = %v, want %v", field, v, want)
		}
	}
	if v := d.Subject(t); v != "Quarterly numbers" {
		t.Errorf("Subject = %q", v)
	}
	if d.Body(t) != "Hi Ana,\r\nthe numbers are attached.\r\n" {
		t.Errorf("body = %q", d.Body(t))
	}
	if len(h.IMAP.Messages(t, "Sent")) != 0 {
		t.Error("a draft write put something in Sent")
	}
}

func TestCreateDraftAcceptsAnAllowedAliasAndRejectsOtherSenders(t *testing.T) {
	h := testkit.Start(t)
	cs := h.Connect(t)

	args := newDraftArgs()
	args["from"] = "Alias@Example.test"
	res := h.Call(t, cs, "create_draft", args)
	if res.IsError {
		t.Fatalf("create_draft from an allowed alias failed: %s", testkit.Text(res))
	}
	var got createdDraft
	testkit.Structured(t, res, &got)
	if got.From != testkit.AliasAddress {
		t.Errorf("from = %q, want the alias", got.From)
	}

	for _, from := range []string{"stranger@example.org", "Owner <" + testkit.PrimaryAddress + ">", "owner@example.test.evil.org"} {
		args["from"] = from
		res := h.Call(t, cs, "create_draft", args)
		if !res.IsError {
			t.Errorf("create_draft accepted from %q", from)
		}
		if strings.Contains(testkit.Text(res), from) {
			t.Errorf("error echoes the sender: %s", testkit.Text(res))
		}
	}
	if n := len(h.IMAP.Messages(t, "Drafts")); n != 1 {
		t.Errorf("%d drafts saved, want only the alias draft", n)
	}
}

func TestCreateDraftRejectsInvalidFieldsWithoutSaving(t *testing.T) {
	cases := map[string]func(map[string]any){
		"no recipient":          func(a map[string]any) { a["to"] = []string{} },
		"malformed to":          func(a map[string]any) { a["to"] = []string{"not an address"} },
		"malformed cc":          func(a map[string]any) { a["cc"] = []string{"ben@"} },
		"header injection bcc":  func(a map[string]any) { a["bcc"] = []string{"cleo@example.org\r\nX-Evil: 1"} },
		"empty subject":         func(a map[string]any) { a["subject"] = "  " },
		"multi-line subject":    func(a map[string]any) { a["subject"] = "Hi\r\nBcc: spy@example.org" },
		"empty body":            func(a map[string]any) { a["body"] = "" },
		"missing subject field": func(a map[string]any) { delete(a, "subject") },
		"too many recipients": func(a map[string]any) {
			var many []string
			for i := range 51 {
				many = append(many, fmt.Sprintf("r%d@example.org", i))
			}
			a["to"] = many
		},
	}
	h := testkit.Start(t)
	cs := h.Connect(t)
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			args := newDraftArgs()
			mutate(args)
			if res := h.Call(t, cs, "create_draft", args); !res.IsError {
				t.Fatal("create_draft accepted invalid input")
			}
		})
	}
	if n := len(h.IMAP.Messages(t, "Drafts")); n != 0 {
		t.Errorf("%d drafts saved from invalid input", n)
	}
	for _, r := range toolCalls(t, h) {
		if r["outcome"] != "invalid_input" {
			t.Errorf("invalid input recorded as %v", r)
		}
	}
}

func TestDraftWritesShareOneHourlyBudgetAcrossSessions(t *testing.T) {
	h := testkit.Start(t, func(c *config.Config) { c.Limits.DraftWritesPerHour = 3 })
	sessions := []*mcp.ClientSession{h.Connect(t), h.Connect(t)}

	var wg sync.WaitGroup
	var mu sync.Mutex
	var ok, limited int
	for i := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := h.Call(t, sessions[i%2], "create_draft", newDraftArgs())
			mu.Lock()
			defer mu.Unlock()
			if res.IsError {
				limited++
				if !strings.Contains(testkit.Text(res), "limit") {
					t.Errorf("rejection does not name the limit: %s", testkit.Text(res))
				}
			} else {
				ok++
			}
		}()
	}
	wg.Wait()

	if ok != 3 || limited != 3 {
		t.Errorf("%d saved and %d limited, want 3 and 3", ok, limited)
	}
	if n := len(h.IMAP.Messages(t, "Drafts")); n != 3 {
		t.Errorf("%d drafts in Drafts, want 3", n)
	}
	var outcomes []string
	for _, r := range toolCalls(t, h) {
		outcomes = append(outcomes, r["outcome"].(string))
	}
	slices.Sort(outcomes)
	if want := []string{"limit_exceeded", "limit_exceeded", "limit_exceeded", "ok", "ok", "ok"}; !slices.Equal(outcomes, want) {
		t.Errorf("audit outcomes = %v, want %v", outcomes, want)
	}
}

func TestCreateDraftFailsWhenBridgeChangesTheSender(t *testing.T) {
	h := testkit.Start(t)
	// Bridge in combined mode falls back to the primary address for a From it cannot send as.
	h.IMAP.RewriteDraftSender(testkit.PrimaryAddress)
	cs := h.Connect(t)

	args := newDraftArgs()
	args["from"] = testkit.AliasAddress
	res := h.Call(t, cs, "create_draft", args)
	if !res.IsError {
		t.Fatal("create_draft reported success for a draft saved with another sender")
	}
	if recs := toolCalls(t, h); len(recs) != 1 || recs[0]["outcome"] != "backend_error" {
		t.Errorf("audit = %v, want one backend_error", recs)
	}

	// The error names the saved draft, so it stays addressable: the agent can revise it.
	id := draftIDIn(testkit.Text(res))
	stored := h.IMAP.Messages(t, "Drafts")
	if id == "" || len(stored) != 1 || !strings.Contains(stored[0].Header(t, "Message-Id"), id) {
		t.Fatalf("error %q does not name the draft_id of the one saved draft", testkit.Text(res))
	}
	h.IMAP.StopRewritingDraftSender()
	got := updateDraft(t, h, map[string]any{"draft_id": id, "body": "Revised.\n"})
	if got.DraftID != id {
		t.Errorf("update_draft of the unverified draft = %+v", got)
	}
}

var draftIDPattern = regexp.MustCompile(`mcp1\.[a-z]\.[a-z0-9]+\.[a-z0-9]+`)

// draftIDIn is the draft ID named in an error text, or "".
func draftIDIn(text string) string { return draftIDPattern.FindString(text) }

func TestCreateDraftAuditRecordsCarryNoDraftContent(t *testing.T) {
	h := testkit.Start(t)
	cs := h.Connect(t)

	args := newDraftArgs()
	args["subject"] = "subject-canary"
	args["body"] = "body-canary"
	args["from"] = testkit.AliasAddress
	res := h.Call(t, cs, "create_draft", args)
	var got createdDraft
	testkit.Structured(t, res, &got)
	args["from"] = "outsider-canary@example.org"
	h.Call(t, cs, "create_draft", args)
	h.IMAP.Down()
	delete(args, "from")
	h.Call(t, cs, "create_draft", args)

	log := h.AuditLog()
	for _, secret := range []string{
		"subject-canary", "body-canary", "outsider-canary", "ana@example.org", "ben@example.org", "cleo@example.org",
		testkit.AliasAddress, testkit.PrimaryAddress, testkit.DraftSecret, got.DraftID,
	} {
		if strings.Contains(log, secret) {
			t.Errorf("audit log contains %q", secret)
		}
	}
	var outcomes []string
	for _, r := range toolCalls(t, h) {
		outcomes = append(outcomes, r["outcome"].(string))
		for k := range r {
			if !allowedAuditKeys[k] {
				t.Errorf("audit record has unexpected key %q", k)
			}
		}
	}
	if want := []string{"ok", "forbidden", "backend_unavailable"}; !slices.Equal(outcomes, want) {
		t.Errorf("outcomes = %v, want %v", outcomes, want)
	}
}
