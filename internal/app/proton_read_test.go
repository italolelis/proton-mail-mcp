package app_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

// threadIDOfSubject lists Threads and returns the ID of the one with subject.
func threadIDOfSubject(t *testing.T, h *testkit.Harness, subject string) string {
	t.Helper()
	th, ok := summaries(listThreads(t, h, nil))[subject]
	if !ok {
		t.Fatalf("no Thread %q listed", subject)
	}
	return th.ThreadID
}

func TestProtonThreadIDIsTheConversationAndSurvivesARestart(t *testing.T) {
	h := start(t)
	seedExchange(t, h)
	id := threadIDOfSubject(t, h, "Project plan")
	if id != "conversation:plan-1@sender.test" {
		t.Errorf("thread_id = %q, want Proton's ConversationID passed through", id)
	}

	// A second server on the same account has never seen the ID.
	restarted := testkit.StartOn(t, h.Proton)
	if err := restarted.WaitStartup(t); err != nil {
		t.Fatalf("startup after restart: %v", err)
	}
	got := readThread(t, restarted, id)
	if got.ThreadID != id || len(got.Messages) != 3 {
		t.Fatalf("after a restart read_thread = %+v, want the 3 messages of %s", got, id)
	}
	if !strings.Contains(got.Messages[1].Body, "Looks good, one question.") || got.Messages[1].Direction != "sent" {
		t.Errorf("second message = %+v, want the owner's reply", got.Messages[1])
	}
}

func TestProtonReadThreadFetchesOnlyTheThreadsBodies(t *testing.T) {
	h := start(t)
	seedExchange(t, h)
	id := threadIDOfSubject(t, h, "Project plan")

	before := h.Proton.BodyFetches()
	readThread(t, h, id)
	if n := h.Proton.BodyFetches() - before; n != 3 {
		t.Errorf("read_thread fetched %d bodies, want the Thread's 3", n)
	}
}

func TestProtonReadThreadSeesMailChangedSinceListing(t *testing.T) {
	h := start(t)
	answer := seedExchange(t, h)
	id := threadIDOfSubject(t, h, "Project plan")

	// After listing, the owner deletes the answer, a draft and a trashed message join the
	// conversation, and a new reply arrives.
	h.Proton.Delete(answer.protonID)
	conv := proton.Message{ConversationID: id, From: address(t, testkit.PrimaryAddress), Subject: "Re: Project plan"}
	draft := conv
	draft.Draft, draft.LabelIDs, draft.Time = true, []string{proton.DraftsLabel, proton.AllDraftsLabel}, day(4)
	h.Proton.AddMessage(proton.FullMessage{Message: draft, MIMEType: "text/plain", Body: "DRAFT-CANARY"})
	trashed := conv
	trashed.LabelIDs, trashed.Time = []string{proton.TrashLabel, proton.AllMailLabel}, day(4)
	h.Proton.AddMessage(proton.FullMessage{Message: trashed, MIMEType: "text/plain", Body: "TRASH-CANARY"})
	late := proton.Message{
		ConversationID: id, ExternalID: "late-5@sender.test", From: address(t, "ann@sender.test"),
		Subject: "Re: Project plan", LabelIDs: []string{proton.InboxLabel, proton.AllMailLabel}, Time: day(5),
	}
	h.Proton.AddMessage(proton.FullMessage{Message: late, MIMEType: "text/plain", Body: "One more thing.\n"})

	got := readThread(t, h, id)
	var ids []string
	for _, m := range got.Messages {
		ids = append(ids, m.MessageID)
		if strings.Contains(m.Body, "CANARY") {
			t.Errorf("read_thread returned a draft or trashed message: %+v", m)
		}
	}
	if want := "plan-1@sender.test reply-2@example.test late-5@sender.test"; strings.Join(ids, " ") != want {
		t.Errorf("message ids = %v, want %s", ids, want)
	}
}

func TestProtonReadThreadRefusesUnknownAndOldFormatIDsAsNotFound(t *testing.T) {
	h := start(t)
	seedExchange(t, h)
	gone := threadIDOfSubject(t, h, "Unrelated")
	for _, id := range protonIDs(t, h, gone) {
		h.Proton.Move(id, proton.TrashLabel)
	}
	cs := h.Connect(t)

	ids := []string{
		"t1.cGxhbi0xQHNlbmRlci50ZXN0", // the header-based design's ID of the Project plan Thread
		"conversation-unknown-canary",
		"not a thread id at all !!!",
		gone, // every message moved to Trash
	}
	for _, id := range ids {
		res := h.Call(t, cs, "read_thread", map[string]any{"thread_id": id})
		if text := testkit.Text(res); !res.IsError || text != "thread not found" {
			t.Errorf("read_thread(%q) = %v %q, want the error \"thread not found\"", id, res.IsError, text)
		}
	}
	var recs []map[string]any
	for _, r := range toolCalls(t, h) {
		if r["tool"] == "read_thread" {
			recs = append(recs, r)
		}
	}
	if len(recs) != len(ids) {
		t.Fatalf("%d tool_call records, want %d", len(recs), len(ids))
	}
	for i, r := range recs {
		if r["outcome"] != "not_found" {
			t.Errorf("read_thread(%q) audited as %v, want not_found", ids[i], r)
		}
		if _, ok := r["thread_id"]; ok {
			t.Errorf("audit record for an unresolved ID carries a thread_id: %v", r)
		}
	}
}

func TestProtonReadThreadReportsALostSessionAndAnUnreachableProton(t *testing.T) {
	h := start(t)
	seedExchange(t, h)
	id := threadIDOfSubject(t, h, "Project plan")
	cs := h.Connect(t)

	h.Proton.SignOut()
	res := h.Call(t, cs, "read_thread", map[string]any{"thread_id": id})
	if !res.IsError || !strings.Contains(testkit.Text(res), "sign-in needed") {
		t.Errorf("signed out: read_thread = %v %q, want a sign-in needed error", res.IsError, testkit.Text(res))
	}
	h.Proton.SignIn()
	h.Proton.Down()
	res = h.Call(t, cs, "read_thread", map[string]any{"thread_id": id})
	if !res.IsError || !strings.Contains(testkit.Text(res), "mailbox unavailable") {
		t.Errorf("Proton down: read_thread = %v %q, want mailbox unavailable", res.IsError, testkit.Text(res))
	}
	for _, r := range toolCalls(t, h) {
		if r["tool"] == "read_thread" && r["outcome"] != "backend_unavailable" {
			t.Errorf("record %v, want backend_unavailable", r)
		}
	}
}

func TestProtonReadThreadListsAttachmentsAsMetadataAndOmitsInlineImages(t *testing.T) {
	h := start(t)
	h.Proton.AddMessage(proton.FullMessage{
		Message: proton.Message{
			ConversationID: "conversation-report", ExternalID: "report-1@sender.test",
			From: address(t, "ann@sender.test"), To: addresses(t, testkit.PrimaryAddress), Subject: "Report",
			LabelIDs: []string{proton.InboxLabel, proton.AllMailLabel}, Time: day(1),
		},
		MIMEType: "text/html",
		Body:     `<p>See the report.</p><img src="cid:logo">`,
		Attachments: []proton.Attachment{
			{Name: "report.pdf", MIMEType: "application/pdf", Size: 48213},
			{Name: "logo.png", MIMEType: "image/png", Size: 812, Inline: true},
			{Name: "notes\r\n.txt", MIMEType: "text/plain", Size: 12, Inline: true},
		},
	})

	got := readThread(t, h, "conversation-report")

	if len(got.Messages) != 1 {
		t.Fatalf("messages = %+v, want the one message", got.Messages)
	}
	m := got.Messages[0]
	want := []attachmentOut{
		{Filename: "report.pdf", ContentType: "application/pdf", Size: 48213},
		{Filename: "notes .txt", ContentType: "text/plain", Size: 12},
	}
	if !slices.Equal(m.Attachments, want) {
		t.Errorf("attachments = %+v, want %+v (inline image omitted, names on one line)", m.Attachments, want)
	}
	if m.AttachmentsTruncated == nil || *m.AttachmentsTruncated {
		t.Errorf("attachments_truncated = %v, want false: Proton lists every attachment", m.AttachmentsTruncated)
	}
}
