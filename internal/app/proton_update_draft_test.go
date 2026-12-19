package app_test

import (
	"net/mail"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ProtonMail/gluon/rfc822"
	gpa "github.com/ProtonMail/go-proton-api"

	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/drafts"
	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/protonserver"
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

// protonDrafts are the drafts in h's Proton account, with their bodies, oldest first.
func protonDrafts(h *testkit.Harness) []proton.FullMessage { return h.Proton.Drafts() }

// trashed is how many messages of h's Proton account are in Trash.
func trashed(t *testing.T, h *testkit.Harness) int {
	t.Helper()
	n := 0
	for _, m := range protonMessages(t, h) {
		if slices.Contains(m.LabelIDs, proton.TrashLabel) {
			n++
		}
	}
	return n
}

func TestProtonUpdateDraftChangesANewDraftInPlace(t *testing.T) {
	h := start(t)
	old := createDraft(t, h)
	before := protonDrafts(h)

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
	after := protonDrafts(h)
	if len(after) != 1 || after[0].ID != before[0].ID {
		t.Fatalf("drafts after the update = %d, want the one draft changed in place", len(after))
	}
	d := savedDrafts(t, h)[0]
	if d.body != "Hi Dora,\nrevised.\n" || d.subject != "Revised numbers" || !d.unsent ||
		!slices.Equal(d.to, []string{"dora@example.org"}) || len(d.cc) != 0 || !slices.Equal(d.bcc, []string{"cleo@example.org"}) {
		t.Errorf("saved draft = %+v", d)
	}
	if serverDraftID(t, h, d) != old.DraftID {
		t.Errorf("updated draft's ExternalID %q is not the marker of %q", d.messageID, old.DraftID)
	}
	if d.messageID == before[0].ExternalID {
		t.Error("updated draft kept the old stamp; want a fresh one for the new content")
	}
	if n := trashed(t, h); n != 0 {
		t.Errorf("%d messages in Trash, want none", n)
	}
}

func TestProtonUpdateReplyDraftChangesTheBodyAndKeepsItInTheThread(t *testing.T) {
	h := start(t)
	seedExchange(t, h)
	old := saveReply(t, h, map[string]any{"thread_id": threadIDOf(t, h, "Project plan"), "body": "First try.\n"})
	before := savedDrafts(t, h)[0]

	got := updateDraft(t, h, map[string]any{"draft_id": old.DraftID, "body": "Second try.\n"})

	if got.DraftID != old.DraftID || got.Kind != "reply" || got.From != old.From ||
		!slices.Equal(got.To, old.To) || got.Subject != "Re: Project plan" {
		t.Errorf("result = %+v, want the reply's context unchanged", got)
	}
	after := savedDrafts(t, h)
	if len(after) != 1 {
		t.Fatalf("%d drafts, want the one reply changed in place", len(after))
	}
	d := after[0]
	if d.body != "Second try.\n" || serverDraftID(t, h, d) != old.DraftID {
		t.Errorf("saved reply = %+v", d)
	}
	if d.conversationID != before.conversationID || d.parentID != before.parentID || d.action != before.action {
		t.Errorf("reply moved: conversation %q parent %q action %v, want %q %q %v",
			d.conversationID, d.parentID, d.action, before.conversationID, before.parentID, before.action)
	}
	if !slices.Equal(d.to, before.to) || !slices.Equal(d.from, before.from) || d.subject != before.subject {
		t.Errorf("reply envelope = %+v, want %+v", d, before)
	}
	if n := trashed(t, h); n != 0 {
		t.Errorf("%d messages in Trash, want none", n)
	}
}

func TestProtonUpdateDraftRefusesTheOwnersDraftsAndForbiddenChanges(t *testing.T) {
	h := start(t)
	seedExchange(t, h)
	reply := saveReply(t, h, map[string]any{"thread_id": threadIDOf(t, h, "Project plan"), "body": "Reply.\n"})
	created := createDraft(t, h)
	trashedDraft := createDraft(t, h)
	// The owner's own draft, one copying the marker shape without the server's secret, and a
	// Server draft the owner moved to Trash.
	ownerDraft := func(externalID, subject string) {
		h.Proton.AddMessage(proton.FullMessage{
			Message: proton.Message{
				LabelIDs:   []string{proton.AllDraftsLabel, proton.DraftsLabel, proton.AllMailLabel},
				ExternalID: externalID, Subject: subject, Draft: true, Time: day(4),
				From: address(t, testkit.PrimaryAddress), To: addresses(t, "ana@example.org"),
			},
			MIMEType: "text/plain", Body: subject,
		})
	}
	ownerDraft("owner-draft-1@example.test", "Mine")
	forged := "mcp1.n.aaaaaaaaaaaaaaaaaaaaaaaaaa.bbbbbbbbbbbbbbbbbbbbbbbbbb"
	ownerDraft(forged+"@example.test", "Forged")
	for _, d := range protonDrafts(h) {
		if serverDraftID(t, h, savedDraft{messageID: d.ExternalID}) == trashedDraft.DraftID {
			h.Proton.Move(d.ID, proton.TrashLabel)
		}
	}
	gone := drafts.NewCodec(testkit.DraftSecret).Mint(drafts.New).ID
	before := protonDrafts(h)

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
		"owner draft id":    {map[string]any{"draft_id": "owner-draft-1@example.test", "body": "B.\n"}, "forbidden", "not a draft this server created"},
		"forged marker":     {map[string]any{"draft_id": forged, "body": "B.\n"}, "forbidden", "not a draft this server created"},
		"missing draft":     {map[string]any{"draft_id": gone, "body": "B.\n"}, "not_found", "not found"},
		"draft in Trash":    {map[string]any{"draft_id": trashedDraft.DraftID, "body": "B.\n"}, "not_found", "not found"},
	}
	cs := h.Connect(t)
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			n := len(toolCalls(t, h))
			res := h.Call(t, cs, "update_draft", c.args)
			if !res.IsError || !strings.Contains(testkit.Text(res), c.text) {
				t.Errorf("result = %v %q, want an error naming %q", res.IsError, testkit.Text(res), c.text)
			}
			recs := toolCalls(t, h)
			if len(recs) != n+1 || recs[len(recs)-1]["outcome"] != c.outcome {
				t.Errorf("audit = %v, want outcome %s", recs[len(recs)-1], c.outcome)
			}
		})
	}
	if after := protonDrafts(h); !reflect.DeepEqual(after, before) {
		t.Errorf("drafts changed by refused updates:\n got %+v\nwant %+v", after, before)
	}
}

func TestProtonDraftUpdatesCountTowardTheSharedDraftBudget(t *testing.T) {
	h := testkit.Start(t, func(c *config.Config) { c.Limits.DraftWritesPerHour = 2 })
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup: %v", err)
	}
	old := createDraft(t, h)
	updateDraft(t, h, map[string]any{"draft_id": old.DraftID, "body": "One.\n"})

	res := h.Call(t, h.Connect(t), "update_draft", map[string]any{"draft_id": old.DraftID, "body": "Two.\n"})
	if !res.IsError || !strings.Contains(testkit.Text(res), "limit") {
		t.Fatalf("third draft write = %v %q, want the limit error", res.IsError, testkit.Text(res))
	}
	if ds := savedDrafts(t, h); len(ds) != 1 || ds[0].body != "One.\n" {
		t.Errorf("drafts = %+v, want the first revision only", ds)
	}
	if recs := toolCalls(t, h); recs[len(recs)-1]["outcome"] != "limit_exceeded" {
		t.Errorf("audit = %v, want limit_exceeded", recs[len(recs)-1])
	}
	if res := h.Call(t, h.Connect(t), "create_draft", newDraftArgs()); !res.IsError {
		t.Error("create_draft succeeded after updates spent the budget")
	}
}

func TestProtonUpdateDraftAuditRecordsCarryNoDraftContent(t *testing.T) {
	h := start(t)
	old := createDraft(t, h)
	cs := h.Connect(t)

	h.Call(t, cs, "update_draft", map[string]any{
		"draft_id": old.DraftID, "subject": "subject-canary", "body": "body-canary", "to": []string{"to-canary@example.org"},
	})
	h.Call(t, cs, "update_draft", map[string]any{"draft_id": "owner-canary-1", "body": "body-canary"})
	h.Proton.Down()
	h.Call(t, cs, "update_draft", map[string]any{"draft_id": old.DraftID, "body": "body-canary"})
	h.Proton.Up()
	h.Proton.SignOut()
	res := h.Call(t, cs, "update_draft", map[string]any{"draft_id": old.DraftID, "body": "body-canary"})
	if !strings.Contains(testkit.Text(res), "sign-in needed") {
		t.Errorf("signed-out update = %q, want sign-in needed", testkit.Text(res))
	}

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
	if want := []string{"ok", "forbidden", "backend_unavailable", "backend_unavailable"}; !slices.Equal(outcomes, want) {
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

func TestProtonUpdateDraftRoundTripsThroughTheRealAdapter(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	h := testkit.StartAPI(t, s)
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup: %v", err)
	}
	ctx := t.Context()
	owner := s.Owner()
	mine, err := owner.CreateDraft(ctx, owner.AddrKR, gpa.CreateDraftReq{Message: gpa.DraftTemplate{
		Subject: "Mine", Sender: &mail.Address{Address: s.Email}, ToList: []*mail.Address{{Address: "ana@example.org"}},
		Body: "My own words", MIMEType: rfc822.TextPlain, ExternalID: "owner-draft-1@example.test",
	}})
	if err != nil {
		t.Fatal(err)
	}
	// drafts are the account's drafts by ID, as the owner reads them in Proton Mail.
	type ownerDraft struct {
		gpa.Message
		body string
	}
	drafts := func() map[string]ownerDraft {
		t.Helper()
		ms, err := owner.GetMessageMetadataPage(ctx, 0, 100, gpa.MessageFilter{})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]ownerDraft{}
		for _, m := range ms {
			if slices.Contains(m.LabelIDs, proton.TrashLabel) {
				t.Errorf("message %q is in Trash", m.Subject)
			}
			if !m.IsDraft() {
				continue
			}
			full, err := owner.GetMessage(ctx, m.ID)
			if err != nil {
				t.Fatal(err)
			}
			body, err := full.Decrypt(owner.AddrKR)
			if err != nil {
				t.Fatal(err)
			}
			// The stored plain-text body comes back with CRLF line endings.
			out[m.ID] = ownerDraft{Message: full, body: strings.ReplaceAll(string(body), "\r\n", "\n")}
		}
		return out
	}
	created := createDraft(t, h)
	var draftID, stamped string
	for id, d := range drafts() {
		if serverDraftID(t, h, savedDraft{messageID: d.ExternalID}) == created.DraftID {
			draftID, stamped = id, d.ExternalID
		}
	}
	if draftID == "" {
		t.Fatal("create_draft saved no draft carrying its marker")
	}

	got := updateDraft(t, h, map[string]any{
		"draft_id": created.DraftID,
		"to":       []string{"dora@example.org"},
		"cc":       []string{},
		"subject":  "Revised numbers",
		"body":     "Hi Dora,\nrevised.\n",
	})
	res := h.Call(t, h.Connect(t), "update_draft", map[string]any{"draft_id": "owner-draft-1", "body": "Taken over"})

	if got.DraftID != created.DraftID || got.Subject != "Revised numbers" || !slices.Equal(got.To, []string{"dora@example.org"}) {
		t.Errorf("result = %+v", got)
	}
	if !res.IsError || !strings.Contains(testkit.Text(res), "not a draft this server created") {
		t.Errorf("update of the owner's draft = %v %q, want it refused", res.IsError, testkit.Text(res))
	}
	after := drafts()
	if len(after) != 2 {
		t.Fatalf("%d drafts, want the owner's and the one updated in place", len(after))
	}
	d, ok := after[draftID]
	if !ok {
		t.Fatalf("the Server draft %s is gone; want it updated in place", draftID)
	}
	if d.body != "Hi Dora,\nrevised.\n" || d.Subject != "Revised numbers" || len(d.ToList) != 1 ||
		d.ToList[0].Address != "dora@example.org" || len(d.CCList) != 0 || len(d.BCCList) != 1 ||
		d.BCCList[0].Address != "cleo@example.org" {
		t.Errorf("updated draft = %+v", d)
	}
	if serverDraftID(t, h, savedDraft{messageID: d.ExternalID}) != created.DraftID || d.ExternalID == stamped {
		t.Errorf("updated ExternalID %q, want the marker of %q with a fresh stamp (was %q)", d.ExternalID, created.DraftID, stamped)
	}
	if m := after[mine.ID]; m.body != "My own words" || m.Subject != "Mine" || m.ExternalID != "owner-draft-1@example.test" {
		t.Errorf("owner's draft = %+v, want it untouched", m)
	}
}
