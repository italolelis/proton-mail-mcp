package app_test

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/emersion/go-imap/v2"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/drafts"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

func createDraft(t *testing.T, h *testkit.Harness) createdDraft {
	t.Helper()
	res := h.Call(t, h.Connect(t), "create_draft", newDraftArgs())
	if res.IsError {
		t.Fatalf("create_draft: %s", testkit.Text(res))
	}
	var got createdDraft
	testkit.Structured(t, res, &got)
	return got
}

func updateDraft(t *testing.T, h *testkit.Harness, args map[string]any) createdDraft {
	t.Helper()
	res := h.Call(t, h.Connect(t), "update_draft", args)
	if res.IsError {
		t.Fatalf("update_draft failed: %s", testkit.Text(res))
	}
	var got createdDraft
	testkit.Structured(t, res, &got)
	return got
}

func TestUpdateNewDraftReplacesItAndMovesTheOldVersionToTrash(t *testing.T) {
	h := testkit.Start(t)
	old := createDraft(t, h)

	got := updateDraft(t, h, map[string]any{
		"draft_id": old.DraftID,
		"to":       []string{"dora@example.org"},
		"cc":       []string{},
		"subject":  "Revised numbers",
		"body":     "Hi Dora,\nrevised.\n",
	})

	if got.DraftID != old.DraftID || got.Kind != "new" || !got.Unsent || got.From != testkit.PrimaryAddress {
		t.Errorf("result = %+v, want the same draft_id, kind new, unsent, primary sender", got)
	}
	if !slices.Equal(got.To, []string{"dora@example.org"}) || len(got.Cc) != 0 ||
		!slices.Equal(got.Bcc, []string{"cleo@example.org"}) || got.Subject != "Revised numbers" {
		t.Errorf("result fields = %+v, want new to and subject, cleared cc, kept bcc", got)
	}
	drafts := h.IMAP.Messages(t, "Drafts")
	if len(drafts) != 1 {
		t.Fatalf("%d items in Drafts, want 1", len(drafts))
	}
	d := drafts[0]
	if d.Body(t) != "Hi Dora,\r\nrevised.\r\n" || d.Subject(t) != "Revised numbers" || !d.HasFlag(`\Draft`) {
		t.Errorf("saved draft = %q %q %v", d.Subject(t), d.Body(t), d.Flags)
	}
	trash := h.IMAP.Messages(t, "Trash")
	if len(trash) != 1 || trash[0].Subject(t) != "Quarterly numbers" {
		t.Errorf("Trash holds %d items, want the old version", len(trash))
	}
}

func TestUpdateReplyDraftChangesTheBodyAndKeepsTheReplyContext(t *testing.T) {
	h := testkit.Start(t)
	seedExchange(t, h)
	old := saveReply(t, h, map[string]any{"thread_id": threadIDOf(t, h, "Project plan"), "body": "First try.\n"})

	got := updateDraft(t, h, map[string]any{"draft_id": old.DraftID, "body": "Second try.\n"})

	if got.DraftID != old.DraftID || got.Kind != "reply" || got.From != old.From ||
		!slices.Equal(got.To, old.To) || got.Subject != "Re: Project plan" {
		t.Errorf("result = %+v, want the reply's context unchanged", got)
	}
	drafts := h.IMAP.Messages(t, "Drafts")
	if len(drafts) != 1 {
		t.Fatalf("%d items in Drafts, want 1", len(drafts))
	}
	d := drafts[0]
	if d.Body(t) != "Second try.\r\n" {
		t.Errorf("body = %q", d.Body(t))
	}
	if v := d.Header(t, "In-Reply-To"); v != "<answer-3@sender.test>" {
		t.Errorf("In-Reply-To = %q", v)
	}
	if v := d.Header(t, "References"); v != "<plan-1@sender.test> <reply-2@example.test> <answer-3@sender.test>" {
		t.Errorf("References = %q", v)
	}
	if n := len(h.IMAP.Messages(t, "Trash")); n != 1 {
		t.Errorf("%d items in Trash, want the old version", n)
	}
}

func TestUpdateDraftRejectsForbiddenChangesBeforeTouchingDrafts(t *testing.T) {
	h := testkit.Start(t)
	seedExchange(t, h)
	reply := saveReply(t, h, map[string]any{"thread_id": threadIDOf(t, h, "Project plan"), "body": "Reply.\n"})
	created := createDraft(t, h)
	// The owner's own draft, and one copying the marker shape without the server's secret.
	h.IMAP.Append("Drafts", "From: <"+testkit.PrimaryAddress+">\r\nTo: <ana@example.org>\r\nSubject: Mine\r\n"+
		"Message-Id: <owner-draft-1@example.test>\r\nContent-Type: text/plain\r\n\r\nMine\r\n", []imap.Flag{imap.FlagDraft}, day(4))
	forged := "mcp1.n.aaaaaaaaaaaaaaaaaaaaaaaaaa.bbbbbbbbbbbbbbbbbbbbbbbbbb"
	h.IMAP.Append("Drafts", "From: <"+testkit.PrimaryAddress+">\r\nTo: <ana@example.org>\r\nSubject: Forged\r\n"+
		"Message-Id: <"+forged+"@example.test>\r\nContent-Type: text/plain\r\n\r\nForged\r\n", []imap.Flag{imap.FlagDraft}, day(4))
	// A genuine marker whose draft is not in Drafts.
	gone := drafts.NewCodec(testkit.DraftSecret).Mint(drafts.New).ID
	before := len(h.IMAP.Messages(t, "Drafts"))

	cases := map[string]struct {
		args    map[string]any
		outcome string
		text    string
	}{
		"reply subject":     {map[string]any{"draft_id": reply.DraftID, "body": "B.\n", "subject": "Other"}, "invalid_input", "body"},
		"reply recipients":  {map[string]any{"draft_id": reply.DraftID, "body": "B.\n", "to": []string{"x@example.org"}}, "invalid_input", "body"},
		"reply cc":          {map[string]any{"draft_id": reply.DraftID, "body": "B.\n", "cc": []string{}}, "invalid_input", "body"},
		"new empty body":    {map[string]any{"draft_id": created.DraftID, "body": " "}, "invalid_input", "body"},
		"new bad to":        {map[string]any{"draft_id": created.DraftID, "body": "B.\n", "to": []string{"nope"}}, "invalid_input", "to"},
		"new no recipients": {map[string]any{"draft_id": created.DraftID, "body": "B.\n", "to": []string{}}, "invalid_input", "to"},
		"owner draft":       {map[string]any{"draft_id": "owner-draft-1", "body": "B.\n"}, "forbidden", "not a draft this server created"},
		"forged marker":     {map[string]any{"draft_id": forged, "body": "B.\n"}, "forbidden", "not a draft this server created"},
		"missing draft":     {map[string]any{"draft_id": gone, "body": "B.\n"}, "not_found", "not found"},
	}
	cs := h.Connect(t)
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			before := len(toolCalls(t, h))
			res := h.Call(t, cs, "update_draft", c.args)
			if !res.IsError || !strings.Contains(testkit.Text(res), c.text) {
				t.Errorf("result = %v %q, want an error naming %q", res.IsError, testkit.Text(res), c.text)
			}
			recs := toolCalls(t, h)
			if len(recs) != before+1 || recs[len(recs)-1]["outcome"] != c.outcome {
				t.Errorf("audit = %v, want outcome %s", recs[len(recs)-1], c.outcome)
			}
		})
	}
	if n := len(h.IMAP.Messages(t, "Drafts")); n != before {
		t.Errorf("%d items in Drafts, want %d untouched", n, before)
	}
	if n := len(h.IMAP.Messages(t, "Trash")); n != 0 {
		t.Errorf("%d items in Trash, want none", n)
	}
}

func TestUpdateDraftKeepsTheOldVersionWhenTheAppendFails(t *testing.T) {
	h := testkit.Start(t)
	old := createDraft(t, h)
	h.IMAP.RefuseDraftAppends(true)

	res := h.Call(t, h.Connect(t), "update_draft", map[string]any{"draft_id": old.DraftID, "body": "Revised.\n"})
	if !res.IsError {
		t.Fatal("update_draft reported success although the append failed")
	}
	drafts := h.IMAP.Messages(t, "Drafts")
	if len(drafts) != 1 || drafts[0].Body(t) != "Hi Ana,\r\nthe numbers are attached.\r\n" {
		t.Errorf("Drafts = %d items, want the untouched old version", len(drafts))
	}
	if n := len(h.IMAP.Messages(t, "Trash")); n != 0 {
		t.Errorf("%d items in Trash, want none", n)
	}
	if recs := toolCalls(t, h); recs[len(recs)-1]["outcome"] != "backend_error" {
		t.Errorf("audit = %v, want backend_error", recs[len(recs)-1])
	}

	h.IMAP.RefuseDraftAppends(false)
	updateDraft(t, h, map[string]any{"draft_id": old.DraftID, "body": "Revised.\n"})
	if drafts := h.IMAP.Messages(t, "Drafts"); len(drafts) != 1 || drafts[0].Body(t) != "Revised.\r\n" {
		t.Errorf("retry left %d drafts, want the revision only", len(drafts))
	}
}

func TestUpdateDraftDiscardsAnUnverifiedReplacementAndKeepsTheOldVersion(t *testing.T) {
	h := testkit.Start(t)
	args := newDraftArgs()
	args["from"] = testkit.AliasAddress
	res := h.Call(t, h.Connect(t), "create_draft", args)
	var old createdDraft
	testkit.Structured(t, res, &old)
	// Bridge saves the replacement from another sender, so it cannot be verified.
	h.IMAP.RewriteDraftSender(testkit.PrimaryAddress)

	res = h.Call(t, h.Connect(t), "update_draft", map[string]any{"draft_id": old.DraftID, "body": "Revised.\n"})
	if !res.IsError || !strings.Contains(testkit.Text(res), "previous version is kept") {
		t.Fatalf("result = %v %q, want an error saying the previous version is kept", res.IsError, testkit.Text(res))
	}
	drafts := h.IMAP.Messages(t, "Drafts")
	if len(drafts) != 1 || drafts[0].Body(t) != "Hi Ana,\r\nthe numbers are attached.\r\n" ||
		!slices.Equal(drafts[0].Addresses(t, "From"), []string{testkit.AliasAddress}) {
		t.Fatalf("Drafts holds %d items, want only the old version", len(drafts))
	}
	if recs := toolCalls(t, h); recs[len(recs)-1]["outcome"] != "backend_error" {
		t.Errorf("audit = %v, want backend_error", recs[len(recs)-1])
	}

	h.IMAP.StopRewritingDraftSender()
	got := updateDraft(t, h, map[string]any{"draft_id": old.DraftID, "body": "Revised.\n"})
	if got.From != testkit.AliasAddress {
		t.Errorf("retry saved from %q, want the original sender", got.From)
	}
	if drafts := h.IMAP.Messages(t, "Drafts"); len(drafts) != 1 || drafts[0].Body(t) != "Revised.\r\n" {
		t.Errorf("retry left %d drafts, want the revision only", len(drafts))
	}
}

func TestUpdateDraftReportsAFailedCleanupAndARepeatFinishesIt(t *testing.T) {
	h := testkit.Start(t)
	old := createDraft(t, h)
	h.IMAP.RefuseMoves(true)

	res := h.Call(t, h.Connect(t), "update_draft", map[string]any{"draft_id": old.DraftID, "body": "Revised.\n"})
	if !res.IsError || !strings.Contains(testkit.Text(res), "could not be moved to Trash") {
		t.Fatalf("result = %v %q, want an error naming the failed cleanup", res.IsError, testkit.Text(res))
	}
	drafts := h.IMAP.Messages(t, "Drafts")
	if len(drafts) != 2 || drafts[1].Body(t) != "Revised.\r\n" {
		t.Fatalf("Drafts holds %d items, want the old version and the verified revision", len(drafts))
	}
	if recs := toolCalls(t, h); recs[len(recs)-1]["outcome"] != "backend_error" {
		t.Errorf("audit = %v, want backend_error", recs[len(recs)-1])
	}

	h.IMAP.RefuseMoves(false)
	got := updateDraft(t, h, map[string]any{"draft_id": old.DraftID, "body": "Revised again.\n"})
	if got.DraftID != old.DraftID {
		t.Errorf("draft_id changed to %q", got.DraftID)
	}
	if drafts := h.IMAP.Messages(t, "Drafts"); len(drafts) != 1 || drafts[0].Body(t) != "Revised again.\r\n" {
		t.Errorf("repeat left %d drafts, want only the newest revision", len(drafts))
	}
	if n := len(h.IMAP.Messages(t, "Trash")); n != 2 {
		t.Errorf("%d items in Trash, want both older versions", n)
	}
}

func TestConcurrentUpdatesLeaveExactlyOneCurrentDraft(t *testing.T) {
	h := testkit.Start(t)
	old := createDraft(t, h)
	const n = 6
	sessions := []*mcp.ClientSession{h.Connect(t), h.Connect(t), h.Connect(t)}

	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := h.Call(t, sessions[i%len(sessions)], "update_draft",
				map[string]any{"draft_id": old.DraftID, "body": fmt.Sprintf("Revision %d.\n", i)})
			if res.IsError {
				t.Errorf("update %d: %s", i, testkit.Text(res))
			}
		}()
	}
	wg.Wait()

	drafts := h.IMAP.Messages(t, "Drafts")
	if len(drafts) != 1 || !strings.HasPrefix(drafts[0].Body(t), "Revision ") {
		t.Fatalf("Drafts holds %d items, want exactly one revision", len(drafts))
	}
	if got := len(h.IMAP.Messages(t, "Trash")); got != n {
		t.Errorf("%d items in Trash, want %d older versions", got, n)
	}
}

func TestDraftReplacementsCountTowardTheSharedDraftBudget(t *testing.T) {
	h := testkit.Start(t, func(c *config.Config) { c.Limits.DraftWritesPerHour = 2 })
	old := createDraft(t, h)
	updateDraft(t, h, map[string]any{"draft_id": old.DraftID, "body": "One.\n"})

	res := h.Call(t, h.Connect(t), "update_draft", map[string]any{"draft_id": old.DraftID, "body": "Two.\n"})
	if !res.IsError || !strings.Contains(testkit.Text(res), "limit") {
		t.Fatalf("third draft write = %v %q, want the limit error", res.IsError, testkit.Text(res))
	}
	if drafts := h.IMAP.Messages(t, "Drafts"); len(drafts) != 1 || drafts[0].Body(t) != "One.\r\n" {
		t.Errorf("Drafts holds %d items, want the first revision only", len(drafts))
	}
	if recs := toolCalls(t, h); recs[len(recs)-1]["outcome"] != "limit_exceeded" {
		t.Errorf("audit = %v, want limit_exceeded", recs[len(recs)-1])
	}
	if res := h.Call(t, h.Connect(t), "create_draft", newDraftArgs()); !res.IsError {
		t.Error("create_draft succeeded after replacements spent the budget")
	}
}

func TestUpdateDraftAuditRecordsCarryNoDraftContent(t *testing.T) {
	h := testkit.Start(t)
	old := createDraft(t, h)
	cs := h.Connect(t)

	h.Call(t, cs, "update_draft", map[string]any{
		"draft_id": old.DraftID, "subject": "subject-canary", "body": "body-canary", "to": []string{"to-canary@example.org"},
	})
	h.Call(t, cs, "update_draft", map[string]any{"draft_id": "owner-canary-1", "body": "body-canary"})
	h.IMAP.RefuseMoves(true)
	h.Call(t, cs, "update_draft", map[string]any{"draft_id": old.DraftID, "body": "body-canary"})
	h.IMAP.Down()
	h.Call(t, cs, "update_draft", map[string]any{"draft_id": old.DraftID, "body": "body-canary"})

	var outcomes []string
	for _, r := range toolCalls(t, h) {
		if r["tool"] == "update_draft" {
			outcomes = append(outcomes, r["outcome"].(string))
		}
		for k := range r {
			if !allowedAuditKeys[k] {
				t.Errorf("audit record has unexpected key %q", k)
			}
		}
	}
	if want := []string{"ok", "forbidden", "backend_error", "backend_unavailable"}; !slices.Equal(outcomes, want) {
		t.Errorf("update_draft outcomes = %v, want %v", outcomes, want)
	}
	log := h.AuditLog()
	for _, leak := range []string{
		"subject-canary", "body-canary", "to-canary", "owner-canary", "ana@example.org", testkit.PrimaryAddress,
		testkit.DraftSecret, old.DraftID,
	} {
		if strings.Contains(log, leak) {
			t.Errorf("audit log contains %q", leak)
		}
	}
}

func TestUpdateDraftTrashesNothingWhenDraftsWasRenumberedBeforeCleanup(t *testing.T) {
	h := testkit.Start(t)
	old := createDraft(t, h)
	h.IMAP.Append("Drafts", "From: <"+testkit.PrimaryAddress+">\r\nTo: <ana@example.org>\r\nSubject: Mine\r\n"+
		"Message-Id: <owner-draft-1@example.test>\r\nContent-Type: text/plain\r\n\r\nMine\r\n", []imap.Flag{imap.FlagDraft}, day(4))
	// Bridge resyncs Drafts between the server's read and its move to Trash, so the UIDs it read
	// now name other items: the old version's UID names the fresh replacement.
	h.IMAP.ResyncBeforeNextWrite("Drafts")

	res := h.Call(t, h.Connect(t), "update_draft", map[string]any{"draft_id": old.DraftID, "body": "Revised.\n"})
	if !res.IsError || !strings.Contains(testkit.Text(res), "could not be moved to Trash") {
		t.Fatalf("result = %v %q, want the failed-cleanup error", res.IsError, testkit.Text(res))
	}
	if n := len(h.IMAP.Messages(t, "Trash")); n != 0 {
		t.Fatalf("%d items moved to Trash by stale UIDs, want none", n)
	}
	if n := len(h.IMAP.Messages(t, "Drafts")); n != 3 {
		t.Fatalf("%d items in Drafts, want the old version, the revision and the owner's draft", n)
	}

	updateDraft(t, h, map[string]any{"draft_id": old.DraftID, "body": "Revised again.\n"})
	var bodies []string
	for _, d := range h.IMAP.Messages(t, "Drafts") {
		bodies = append(bodies, d.Body(t))
	}
	slices.Sort(bodies)
	if want := []string{"Mine\r\n", "Revised again.\r\n"}; !slices.Equal(bodies, want) {
		t.Errorf("Drafts bodies after the repeat = %q, want %q", bodies, want)
	}
}

func TestUpdateDraftRefusesWhenAnotherVersionWasEditedByTheOwner(t *testing.T) {
	h := testkit.Start(t)
	old := createDraft(t, h)
	h.IMAP.RefuseMoves(true)
	h.Call(t, h.Connect(t), "update_draft", map[string]any{"draft_id": old.DraftID, "body": "Revised.\n"})
	h.IMAP.RefuseMoves(false)
	// The failed cleanup left two versions. The owner then edits the older one in Proton Mail,
	// which saves the edit as an item that still carries the marker.
	first := h.IMAP.Messages(t, "Drafts")[0]
	edited := strings.Replace(string(first.Raw), "the numbers are attached.", "OWNER EDIT: numbers attached.", 1)
	if edited == string(first.Raw) {
		t.Fatal("test setup: could not edit the stored draft body")
	}
	h.IMAP.Append("Drafts", edited, []imap.Flag{imap.FlagDraft}, day(4))

	res := h.Call(t, h.Connect(t), "update_draft", map[string]any{"draft_id": old.DraftID, "body": "Agent revision.\n"})
	if !res.IsError || !strings.Contains(testkit.Text(res), "edited outside this server") {
		t.Fatalf("result = %v %q, want a conflict naming the outside edit", res.IsError, testkit.Text(res))
	}
	if recs := toolCalls(t, h); recs[len(recs)-1]["outcome"] != "conflict" {
		t.Errorf("audit = %v, want conflict", recs[len(recs)-1])
	}
	drafts := h.IMAP.Messages(t, "Drafts")
	if len(drafts) != 3 || !strings.Contains(drafts[2].Body(t), "OWNER EDIT") {
		t.Errorf("Drafts holds %d items, want both versions and the owner's edit untouched", len(drafts))
	}
	if n := len(h.IMAP.Messages(t, "Trash")); n != 0 {
		t.Errorf("%d items in Trash, want none", n)
	}
}

func TestUpdateDraftIsRefusedUntilTheOperatorEnablesReplacement(t *testing.T) {
	h := testkit.Start(t, func(c *config.Config) { c.DraftReplacement = false })
	old := createDraft(t, h)

	res := h.Call(t, h.Connect(t), "update_draft", map[string]any{"draft_id": old.DraftID, "body": "Revised.\n"})
	if !res.IsError || !strings.Contains(testkit.Text(res), "replacement disabled until the Bridge round trip is verified") {
		t.Fatalf("result = %v %q, want the replacement-disabled error", res.IsError, testkit.Text(res))
	}
	if recs := toolCalls(t, h); recs[len(recs)-1]["outcome"] != "forbidden" {
		t.Errorf("audit = %v, want forbidden", recs[len(recs)-1])
	}
	if drafts := h.IMAP.Messages(t, "Drafts"); len(drafts) != 1 || drafts[0].Body(t) != "Hi Ana,\r\nthe numbers are attached.\r\n" {
		t.Errorf("Drafts holds %d items, want the untouched draft", len(drafts))
	}
	if n := len(h.IMAP.Messages(t, "Trash")); n != 0 {
		t.Errorf("%d items in Trash, want none", n)
	}
}
