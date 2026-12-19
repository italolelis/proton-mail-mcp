package app_test

import (
	"context"
	"fmt"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/drafts"
	"github.com/italolelis/proton-mail-mcp/internal/proton"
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
	onEachBackend(t, func(t *testing.T, b backend, h *testkit.Harness) {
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

		drafts := savedDrafts(t, h)
		if len(drafts) != 1 {
			t.Fatalf("%d drafts saved, want 1", len(drafts))
		}
		d := drafts[0]
		if !d.unsent {
			t.Error("saved draft is not an unsent draft")
		}
		for field, c := range map[string]struct{ got, want []string }{
			"From": {d.from, []string{testkit.PrimaryAddress}}, "To": {d.to, []string{"ana@example.org"}},
			"Cc": {d.cc, []string{"ben@example.org"}}, "Bcc": {d.bcc, []string{"cleo@example.org"}},
		} {
			if !slices.Equal(c.got, c.want) {
				t.Errorf("%s = %v, want %v", field, c.got, c.want)
			}
		}
		if d.subject != "Quarterly numbers" {
			t.Errorf("Subject = %q", d.subject)
		}
		if d.body != "Hi Ana,\nthe numbers are attached.\n" {
			t.Errorf("body = %q", d.body)
		}
		if serverDraftID(t, h, d) != got.DraftID {
			t.Errorf("saved draft's Message-ID %q is not the Server draft marker of %q", d.messageID, got.DraftID)
		}
		if h.Proton != nil && (d.parentID != "" || d.action != proton.NoAction) {
			t.Errorf("New draft created with parent %q action %v, want none", d.parentID, d.action)
		}
		if n := sentCount(t, h); n != 0 {
			t.Errorf("a draft write put %d messages in Sent", n)
		}
	})
}

// onEachBackendWith is onEachBackend with the configuration adjusted by opt.
func onEachBackendWith(t *testing.T, opt func(*config.Config), test func(t *testing.T, b backend, h *testkit.Harness)) {
	t.Helper()
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			if b.name == "bridge" {
				test(t, b, testkit.Start(t, opt))
				return
			}
			h := testkit.StartProton(t, opt)
			if err := h.WaitStartup(t); err != nil {
				t.Fatalf("startup: %v", err)
			}
			test(t, b, h)
		})
	}
}

// savedDraft is a draft as the owner finds it in the mailbox.
type savedDraft struct {
	from, to, cc, bcc []string
	subject           string
	// body has LF line endings.
	body string
	// messageID is the draft's Message-ID without angle brackets: on Proton, its ExternalID.
	messageID string
	unsent    bool
	// conversationID, parentID and action are what Proton holds for the draft; empty on
	// Bridge.
	conversationID, parentID string
	action                   proton.DraftAction
}

// savedDrafts are the drafts on h's backend, oldest first.
func savedDrafts(t *testing.T, h *testkit.Harness) []savedDraft {
	t.Helper()
	var out []savedDraft
	if h.Proton != nil {
		lower := func(as []mail.Address) []string {
			out := []string{}
			for _, a := range as {
				out = append(out, strings.ToLower(a.Address))
			}
			return out
		}
		for _, m := range h.Proton.Drafts() {
			parent, action, _ := h.Proton.DraftParent(m.ID)
			out = append(out, savedDraft{
				from: lower([]mail.Address{m.From}), to: lower(m.To), cc: lower(m.CC), bcc: lower(m.BCC),
				subject: m.Subject, body: m.Body, messageID: m.ExternalID, unsent: m.Draft,
				conversationID: m.ConversationID, parentID: parent, action: action,
			})
		}
		return out
	}
	for _, d := range h.IMAP.Messages(t, "Drafts") {
		out = append(out, savedDraft{
			from: d.Addresses(t, "From"), to: d.Addresses(t, "To"), cc: d.Addresses(t, "Cc"), bcc: d.Addresses(t, "Bcc"),
			subject: d.Subject(t), body: strings.ReplaceAll(d.Body(t), "\r\n", "\n"),
			messageID: strings.Trim(d.Header(t, "Message-Id"), "<>"), unsent: d.HasFlag(`\Draft`),
		})
	}
	return out
}

// sentCount is how many messages are in Sent on h's backend.
func sentCount(t *testing.T, h *testkit.Harness) int {
	t.Helper()
	if h.Proton == nil {
		return len(h.IMAP.Messages(t, "Sent"))
	}
	ms, err := h.Proton.MessagePage(context.Background(), 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range ms {
		if slices.Contains(m.LabelIDs, proton.SentLabel) {
			n++
		}
	}
	return n
}

// serverDraftID is the draft ID that a saved draft's marker proves this Mail server made, or
// "" when it carries none. On Proton the marker is the ExternalID, which must be bare.
func serverDraftID(t *testing.T, h *testkit.Harness, d savedDraft) string {
	t.Helper()
	if h.Proton != nil && strings.ContainsAny(d.messageID, "<>") {
		t.Errorf("ExternalID %q has angle brackets, which Proton refuses", d.messageID)
	}
	m, err := drafts.NewCodec(testkit.DraftSecret).Verify(d.messageID)
	if err != nil {
		return ""
	}
	return m.ID
}

// mailboxDown makes h's backend unreachable.
func mailboxDown(h *testkit.Harness) {
	if h.Proton != nil {
		h.Proton.Down()
		return
	}
	h.IMAP.Down()
}

func TestCreateDraftAcceptsAnAllowedAliasAndRejectsOtherSenders(t *testing.T) {
	onEachBackend(t, func(t *testing.T, b backend, h *testkit.Harness) {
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

		// The account has testkit.UnlistedAddress on the Proton backend, but the configuration
		// does not allow it.
		for _, from := range []string{
			"stranger@example.org", "Owner <" + testkit.PrimaryAddress + ">", "owner@example.test.evil.org",
			testkit.UnlistedAddress,
		} {
			args["from"] = from
			res := h.Call(t, cs, "create_draft", args)
			if !res.IsError {
				t.Errorf("create_draft accepted from %q", from)
			}
			if strings.Contains(testkit.Text(res), from) {
				t.Errorf("error echoes the sender: %s", testkit.Text(res))
			}
		}
		drafts := savedDrafts(t, h)
		if len(drafts) != 1 || !slices.Equal(drafts[0].from, []string{testkit.AliasAddress}) {
			t.Errorf("saved drafts = %+v, want only the alias draft", drafts)
		}
	})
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
	onEachBackend(t, func(t *testing.T, b backend, h *testkit.Harness) {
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
		if n := len(savedDrafts(t, h)); n != 0 {
			t.Errorf("%d drafts saved from invalid input", n)
		}
		for _, r := range toolCalls(t, h) {
			if r["outcome"] != "invalid_input" {
				t.Errorf("invalid input recorded as %v", r)
			}
		}
	})
}

func TestDraftWritesShareOneHourlyBudgetAcrossSessions(t *testing.T) {
	onEachBackendWith(t, func(c *config.Config) { c.Limits.DraftWritesPerHour = 3 }, func(t *testing.T, b backend, h *testkit.Harness) {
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
		if n := len(savedDrafts(t, h)); n != 3 {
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
	})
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
	onEachBackend(t, func(t *testing.T, b backend, h *testkit.Harness) {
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
		mailboxDown(h)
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
	})
}
