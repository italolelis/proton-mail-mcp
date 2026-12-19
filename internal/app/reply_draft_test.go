package app_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

// withHeaders adds header lines to the top of a raw test message.
func withHeaders(raw string, lines ...string) string {
	return strings.Join(lines, "\r\n") + "\r\n" + raw
}

// threadIDOf lists Threads and returns the ID of the one with subject.
func threadIDOf(t *testing.T, h *testkit.Harness, subject string) string {
	t.Helper()
	for _, th := range listThreads(t, h, nil).Threads {
		if th.Subject == subject {
			return th.ThreadID
		}
	}
	t.Fatalf("no Thread with subject %q", subject)
	return ""
}

func saveReply(t *testing.T, h *testkit.Harness, args map[string]any) createdDraft {
	t.Helper()
	res := h.Call(t, h.Connect(t), "save_reply_draft", args)
	if res.IsError {
		t.Fatalf("save_reply_draft failed: %s", testkit.Text(res))
	}
	var got createdDraft
	testkit.Structured(t, res, &got)
	return got
}

func TestSaveReplyDraftAnswersTheLastIncomingMessage(t *testing.T) {
	onEachBackend(t, func(t *testing.T, b backend, h *testkit.Harness) {
		answer := seedExchange(t, h)
		id := threadIDOf(t, h, "Project plan")

		got := saveReply(t, h, map[string]any{"thread_id": id, "body": "Thanks, all clear.\n"})

		if got.DraftID == "" || got.Kind != "reply" || !got.Unsent {
			t.Errorf("result = %+v, want a draft_id, kind reply, unsent", got)
		}
		if got.From != testkit.PrimaryAddress || !slices.Equal(got.To, []string{"ann@sender.test"}) ||
			len(got.Cc) != 0 || len(got.Bcc) != 0 || got.Subject != "Re: Project plan" {
			t.Errorf("result fields = %+v", got)
		}

		saved := savedDrafts(t, h)
		if len(saved) != 1 {
			t.Fatalf("%d drafts saved, want 1", len(saved))
		}
		d := saved[0]
		if !d.unsent {
			t.Error("saved draft is not an unsent draft")
		}
		if !slices.Equal(d.from, []string{testkit.PrimaryAddress}) || !slices.Equal(d.to, []string{"ann@sender.test"}) ||
			d.subject != "Re: Project plan" || d.body != "Thanks, all clear.\n" {
			t.Errorf("saved draft = %+v", d)
		}
		if !strings.HasPrefix(d.messageID, got.DraftID+".") {
			t.Errorf("draft Message-ID %q does not carry the draft_id %q", d.messageID, got.DraftID)
		}
		if h.Proton != nil {
			// Proton places a reply by its parent and action, so it opens in the Thread.
			if d.parentID != answer.protonID || d.action != proton.Reply {
				t.Errorf("draft parent %q action %v, want %q and reply", d.parentID, d.action, answer.protonID)
			}
			if d.conversationID != id {
				t.Errorf("draft conversation = %q, want the Thread %q", d.conversationID, id)
			}
		} else {
			raw := h.IMAP.Messages(t, "Drafts")[0]
			if v := raw.Header(t, "In-Reply-To"); v != "<answer-3@sender.test>" {
				t.Errorf("In-Reply-To = %q", v)
			}
			if v := raw.Header(t, "References"); v != "<plan-1@sender.test> <reply-2@example.test> <answer-3@sender.test>" {
				t.Errorf("References = %q", v)
			}
		}
		if n := sentCount(t, h); n != 1 {
			t.Errorf("%d messages in Sent, want the 1 seeded: a reply draft write changed Sent", n)
		}
	})
}

func TestReplyDraftTargetsReplyToFromTheAliasThatReceivedIt(t *testing.T) {
	h := testkit.Start(t)
	h.IMAP.Append("INBOX", withHeaders(msg{
		id: "<list-1@lists.test>", from: "Dan <dan@sender.test>", to: "team@lists.test",
		subject: "RE: re:Offsite", date: rfcDate(1), body: "Who is coming?\n",
	}.raw(), "Reply-To: Team <team@lists.test>", "Cc: Alias <Alias@Example.test>"), seen(), day(1))

	got := saveReply(t, h, map[string]any{"thread_id": threadIDOf(t, h, "RE: re:Offsite"), "body": "Me.\n"})

	if got.From != testkit.AliasAddress {
		t.Errorf("from = %q, want the alias that received the message", got.From)
	}
	if !slices.Equal(got.To, []string{"team@lists.test"}) || len(got.Cc) != 0 {
		t.Errorf("to = %v cc = %v, want only the Reply-To address", got.To, got.Cc)
	}
	if got.Subject != "Re: Offsite" {
		t.Errorf("subject = %q, want one Re: prefix", got.Subject)
	}
	d := h.IMAP.Messages(t, "Drafts")[0]
	if v := d.Addresses(t, "From"); !slices.Equal(v, []string{testkit.AliasAddress}) {
		t.Errorf("saved From = %v", v)
	}
	if v := d.Header(t, "References"); v != "<list-1@lists.test>" {
		t.Errorf("References = %q", v)
	}
}

func TestReplyAllCopiesTheOtherParticipantsButNeverTheOwner(t *testing.T) {
	h := testkit.Start(t)
	h.IMAP.Append("INBOX", withHeaders(msg{
		id: "<kick-1@sender.test>", from: "Ann <ann@sender.test>", to: testkit.PrimaryAddress + ", Ben <ben@other.test>",
		subject: "Kickoff", date: rfcDate(1), body: "Kickoff on Monday.\n",
	}.raw(), "Cc: carl@other.test, "+testkit.AliasAddress), seen(), day(1))
	h.IMAP.Append("Sent", withHeaders(msg{
		id: "<kick-2@example.test>", from: testkit.PrimaryAddress, to: "ann@sender.test",
		subject: "Re: Kickoff", date: rfcDate(2), inReplyTo: "<kick-1@sender.test>", references: "<kick-1@sender.test>",
		body: "Adding Dora.\n",
	}.raw(), "Cc: dora@other.test, BEN@other.test"), seen(), day(2))
	h.IMAP.Append("INBOX", withHeaders(msg{
		id: "<kick-3@sender.test>", from: "Ann <ann@sender.test>", to: testkit.PrimaryAddress,
		subject: "Re: Kickoff", date: rfcDate(3), inReplyTo: "<kick-2@example.test>",
		references: "<kick-1@sender.test> <kick-2@example.test>", body: "Great.\n",
	}.raw(), "Cc: Ann@sender.test, carl@other.test"), seen(), day(3))
	id := threadIDOf(t, h, "Kickoff")

	plain := saveReply(t, h, map[string]any{"thread_id": id, "body": "Noted.\n"})
	if len(plain.Cc) != 0 {
		t.Errorf("reply without reply_all has cc %v", plain.Cc)
	}

	all := saveReply(t, h, map[string]any{"thread_id": id, "body": "Noted.\n", "reply_all": true})
	if !slices.Equal(all.To, []string{"ann@sender.test"}) {
		t.Errorf("to = %v", all.To)
	}
	want := []string{"ben@other.test", "carl@other.test", "dora@other.test"}
	got := slices.Clone(all.Cc)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("cc = %v, want %v", all.Cc, want)
	}
	drafts := h.IMAP.Messages(t, "Drafts")
	if len(drafts) != 2 {
		t.Fatalf("%d drafts, want 2", len(drafts))
	}
	for _, d := range drafts {
		for _, field := range []string{"To", "Cc", "Bcc"} {
			for _, a := range d.Addresses(t, field) {
				if a == testkit.PrimaryAddress || a == testkit.AliasAddress {
					t.Errorf("%s holds the owner's address %s", field, a)
				}
			}
		}
		if v := d.Header(t, "In-Reply-To"); v != "<kick-3@sender.test>" {
			t.Errorf("In-Reply-To = %q", v)
		}
	}
}

func TestReplyDraftNeedsAnIncomingParentAndATrustedReceiver(t *testing.T) {
	h := testkit.Start(t)
	// The owner started this Thread and nobody answered: nothing to reply to.
	h.IMAP.Append("Sent", msg{
		id: "<out-1@example.test>", from: testkit.PrimaryAddress, to: "ann@sender.test",
		subject: "Only sent", date: rfcDate(1), body: "Ping.\n",
	}.raw(), seen(), day(1))
	// The owner got this as Bcc: no owner address is in To or Cc.
	h.IMAP.Append("INBOX", msg{
		id: "<bcc-1@sender.test>", from: "ann@sender.test", to: "someone@else.test",
		subject: "Blind copy", date: rfcDate(2), body: "FYI.\n",
	}.raw(), seen(), day(2))
	// The owner's address only looks like the real one.
	h.IMAP.Append("INBOX", msg{
		id: "<fake-1@sender.test>", from: "ann@sender.test", to: "owner@example.test.evil.org",
		subject: "Lookalike", date: rfcDate(3), body: "Hi.\n",
	}.raw(), seen(), day(3))

	cases := map[string]struct{ subject, outcome, text string }{
		"no incoming parent": {"Only sent", "invalid_input", "no incoming message"},
		"bcc received":       {"Blind copy", "forbidden", "allowed addresses received"},
		"lookalike receiver": {"Lookalike", "forbidden", "allowed addresses received"},
	}
	cs := h.Connect(t)
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			res := h.Call(t, cs, "save_reply_draft", map[string]any{"thread_id": threadIDOf(t, h, c.subject), "body": "Hi.\n"})
			if !res.IsError || !strings.Contains(testkit.Text(res), c.text) {
				t.Errorf("result = %v %q, want an error naming %q", res.IsError, testkit.Text(res), c.text)
			}
		})
	}
	for _, bad := range []string{"t1.bW5vYm9keUBub3doZXJlLnRlc3Q", "garbage"} {
		if res := h.Call(t, cs, "save_reply_draft", map[string]any{"thread_id": bad, "body": "Hi.\n"}); !res.IsError {
			t.Errorf("thread_id %q accepted", bad)
		}
	}
	if res := h.Call(t, cs, "save_reply_draft", map[string]any{"thread_id": threadIDOf(t, h, "Lookalike")}); !res.IsError {
		t.Error("empty body accepted")
	}
	if n := len(h.IMAP.Messages(t, "Drafts")); n != 0 {
		t.Errorf("%d drafts saved, want none", n)
	}
	var outcomes []string
	for _, r := range toolCalls(t, h) {
		if r["tool"] == "save_reply_draft" {
			outcomes = append(outcomes, r["outcome"].(string))
		}
	}
	slices.Sort(outcomes)
	want := []string{"forbidden", "forbidden", "invalid_input", "invalid_input", "invalid_input", "not_found"}
	if !slices.Equal(outcomes, want) {
		t.Errorf("audit outcomes = %v, want %v", outcomes, want)
	}
}

func TestReplyAndNewDraftsShareTheHourlyDraftBudget(t *testing.T) {
	h := testkit.Start(t, func(c *config.Config) { c.Limits.DraftWritesPerHour = 2 })
	seedExchange(t, h)
	id := threadIDOf(t, h, "Project plan")
	cs := h.Connect(t)

	if res := h.Call(t, cs, "create_draft", newDraftArgs()); res.IsError {
		t.Fatalf("create_draft: %s", testkit.Text(res))
	}
	if res := h.Call(t, h.Connect(t), "save_reply_draft", map[string]any{"thread_id": id, "body": "One.\n"}); res.IsError {
		t.Fatalf("first reply: %s", testkit.Text(res))
	}
	res := h.Call(t, h.Connect(t), "save_reply_draft", map[string]any{"thread_id": id, "body": "Two.\n"})
	if !res.IsError || !strings.Contains(testkit.Text(res), "limit") {
		t.Errorf("third draft write = %v %q, want the limit error", res.IsError, testkit.Text(res))
	}
	if n := len(h.IMAP.Messages(t, "Drafts")); n != 2 {
		t.Errorf("%d drafts, want 2", n)
	}
	recs := toolCalls(t, h)
	if last := recs[len(recs)-1]; last["tool"] != "save_reply_draft" || last["outcome"] != "limit_exceeded" {
		t.Errorf("last audit record = %v", last)
	}
}

func TestReplyDraftFailsWhenBridgeChangesTheSender(t *testing.T) {
	h := testkit.Start(t)
	h.IMAP.RewriteDraftSender(testkit.PrimaryAddress)
	h.IMAP.Append("INBOX", msg{
		id: "<a-1@sender.test>", from: "ann@sender.test", to: testkit.AliasAddress,
		subject: "To the alias", date: rfcDate(1), body: "Hi.\n",
	}.raw(), seen(), day(1))

	res := h.Call(t, h.Connect(t), "save_reply_draft", map[string]any{"thread_id": threadIDOf(t, h, "To the alias"), "body": "Hi.\n"})
	if !res.IsError {
		t.Fatal("save_reply_draft reported success for a draft saved with another sender")
	}
	if id := draftIDIn(testkit.Text(res)); id == "" {
		t.Errorf("error %q does not name the saved draft's draft_id", testkit.Text(res))
	}
}

func TestReplyDraftAuditRecordsCarryTheThreadIDButNoContent(t *testing.T) {
	h := testkit.Start(t)
	seedExchange(t, h)
	id := threadIDOf(t, h, "Project plan")

	got := saveReply(t, h, map[string]any{"thread_id": id, "body": "body-canary\n", "reply_all": true})
	h.IMAP.Down()
	h.Call(t, h.Connect(t), "save_reply_draft", map[string]any{"thread_id": id, "body": "body-canary\n"})

	var replies []map[string]any
	for _, r := range toolCalls(t, h) {
		if r["tool"] == "save_reply_draft" {
			replies = append(replies, r)
		}
		for k := range r {
			if !allowedAuditKeys[k] {
				t.Errorf("audit record has unexpected key %q", k)
			}
		}
	}
	if len(replies) != 2 || replies[0]["outcome"] != "ok" || replies[0]["thread_id"] == nil ||
		replies[1]["outcome"] != "backend_unavailable" {
		t.Errorf("save_reply_draft records = %v", replies)
	}
	log := h.AuditLog()
	for _, leak := range []string{
		"body-canary", "Project plan", "ann@sender.test", "answer-3@sender.test", testkit.PrimaryAddress,
		testkit.DraftSecret, got.DraftID,
	} {
		if strings.Contains(log, leak) {
			t.Errorf("audit log contains %q", leak)
		}
	}
}
