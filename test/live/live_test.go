//go:build live

package live

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	gpa "github.com/ProtonMail/go-proton-api"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/protonapi"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

// TestLiveProton runs the Mail server twice against the owner's Proton test account, as a
// deploy and a restart would, with a direct inspection of Proton after each:
//
//  1. First process: the stored session restores; mailbox_status is ok with the Triage
//     labels; list_threads finds the test conversation and read_thread returns it as one
//     Thread; label_thread adds the Triage label once; save_reply_draft and create_draft make
//     one draft each. The refresh token rotated and was saved.
//  2. Inspection: each message read_thread returned carries the Thread's ConversationID in
//     Proton and is as unread as before; the Reply draft carries the parent's
//     ConversationID; both drafts keep their marker; draft bodies round-trip, whatever line
//     endings Proton stores.
//  3. Restart: a second process restores the rotated session and lists the same Thread;
//     update_draft revises both drafts, the New one twice, so the marker survives Proton
//     across create, update and restart.
//  4. Inspection: each draft is still one draft, carrying its marker with a fresh stamp; the
//     Reply draft is still in the conversation.
//
// At the end it takes the Triage label off the conversation and deletes both drafts, unless
// MAIL_MCP_LIVE_KEEP_DRAFTS=1 keeps the drafts for TestLiveOwnerTouchedDrafts.
func TestLiveProton(t *testing.T) {
	e := liveEnv(t)
	if e.subject == "" {
		t.Fatal("set MAIL_MCP_LIVE_SUBJECT to text unique to the test conversation's subject")
	}
	manual(t, "before this run you signed in with `mail-mcp sign-in` and completed Proton's human verification "+
		"in a browser if asked: that is the only check of sign-in with human verification")

	id := runID()
	var (
		threadID      string
		msgs          []threadMessage
		labelled      bool
		reply, fresh  draft
		replyExt      string
		freshExt      string
		replySubject  string
		freshSubject  = "mail-mcp live draft " + id
		replyBody     = "mail-mcp live reply " + id + ".\nSecond line."
		freshBody     = "Line one.\r\nLine two.\nLine three."
		revisedReply  = "Revised reply " + id + ".\r\nSecond line."
		revisedFresh  = "Version three.\nEnd."
		createdDrafts = func() []string {
			var ids []string
			for _, d := range []draft{reply, fresh} {
				if d.DraftID != "" {
					ids = append(ids, d.DraftID)
				}
			}
			return ids
		}
	)
	// Registered first, so it runs after every server process has stopped.
	t.Cleanup(func() {
		cleanUp(t, e, threadID, labelled, createdDrafts())
		manual(t, "in Proton Mail, open the conversation whose subject contains the test subject: the Reply draft "+
			"must have shown inside it, not as a conversation of its own (rerun with MAIL_MCP_LIVE_PAUSE=3m to look "+
			"while the drafts exist, or MAIL_MCP_LIVE_KEEP_DRAFTS=1 to keep them)")
		manual(t, "optionally: rerun with MAIL_MCP_LIVE_KEEP_DRAFTS=1, edit one kept draft and delete the other in "+
			"Proton Mail, then run TestLiveOwnerTouchedDrafts with MAIL_MCP_LIVE_DRAFT_IDS set to the logged IDs")
		manual(t, "the wrong- and unfinished-TOTP checks are manual; see docs/setup.md (Live suite against Proton)")
	})

	rotated := refreshToken(t, e.cfg)
	process(t, e, "first process", func(t *testing.T, h *testkit.Harness, cs *mcp.ClientSession) {
		st := ready(t, h, cs)
		if !slices.Contains(st.TriageLabels, triage) {
			t.Errorf("triage_labels = %v after startup, want %q among them", st.TriageLabels, triage)
		}

		var l threadList
		call(t, h, cs, "list_threads", map[string]any{"subject": e.subject, "limit": 5}, &l)
		if len(l.Threads) != 1 {
			t.Fatalf("list_threads found %d Threads for the test subject, want 1: make MAIL_MCP_LIVE_SUBJECT unique",
				len(l.Threads))
		}
		threadID = l.Threads[0].ThreadID
		var th thread
		call(t, h, cs, "read_thread", map[string]any{"thread_id": threadID}, &th)
		msgs = th.Messages
		attachments := 0
		for _, m := range msgs {
			attachments += len(m.Attachments)
		}
		t.Logf("observed: list_threads counted %d messages, read_thread returned %d with %d attachments listed "+
			"(the Proton backend lists none yet: gap from #20)", l.Threads[0].MessageCount, len(msgs), attachments)
		if th.ThreadID != threadID || len(msgs) != l.Threads[0].MessageCount {
			t.Errorf("read_thread = %s with %d messages, want %s with %d", th.ThreadID, len(msgs), threadID, l.Threads[0].MessageCount)
		}
		if e.messages > 0 && len(msgs) != e.messages {
			t.Errorf("the Thread holds %d messages, Proton Mail shows %d (MAIL_MCP_LIVE_MESSAGES): grouping differs",
				len(msgs), e.messages)
		}
		if !slices.ContainsFunc(msgs, func(m threadMessage) bool { return m.Direction == "received" }) {
			t.Fatal("the test conversation has no received message to reply to")
		}

		var pre threadList
		call(t, h, cs, "list_threads", map[string]any{"subject": e.subject, "label": triage}, &pre)
		if len(pre.Threads) != 0 {
			t.Fatalf("the test conversation already carries %q; take it off in Proton Mail and rerun", triage)
		}
		var first, again labelResult
		call(t, h, cs, "label_thread", map[string]any{"thread_id": threadID, "label": triage}, &first)
		labelled = first.NewlyLabeled > 0
		call(t, h, cs, "label_thread", map[string]any{"thread_id": threadID, "label": triage}, &again)
		t.Logf("observed: label first=%+v again=%+v", first, again)
		if first.NewlyLabeled != first.Messages || again.NewlyLabeled != 0 || again.AlreadyLabeled != again.Messages {
			t.Errorf("label first=%+v again=%+v, want every message labelled once, then none", first, again)
		}
		var withLabel threadList
		call(t, h, cs, "list_threads", map[string]any{"subject": e.subject, "label": triage}, &withLabel)
		if len(withLabel.Threads) != 1 || withLabel.Threads[0].ThreadID != threadID {
			t.Errorf("label filter listed %+v, want the test Thread", withLabel.Threads)
		}

		call(t, h, cs, "save_reply_draft", map[string]any{"thread_id": threadID, "body": replyBody}, &reply)
		if reply.Kind != "reply" || !reply.Unsent {
			t.Errorf("save_reply_draft = %+v, want an unsent Reply draft", reply)
		}
		replySubject = reply.Subject
		call(t, h, cs, "create_draft", map[string]any{
			"to": []string{e.cfg.PrimaryAddress}, "subject": freshSubject, "body": freshBody,
		}, &fresh)
		if fresh.Kind != "new" || !fresh.Unsent {
			t.Errorf("create_draft = %+v, want an unsent New draft", fresh)
		}
		t.Logf("observed: Reply draft %q (draft_id %s), New draft %q (draft_id %s)",
			replySubject, reply.DraftID, freshSubject, fresh.DraftID)

		var after threadList
		call(t, h, cs, "list_threads", map[string]any{"subject": e.subject, "limit": 5}, &after)
		if len(after.Threads) != 1 || after.Threads[0].MessageCount != len(msgs) {
			t.Errorf("after the drafts, list_threads = %+v, want the Thread unchanged: drafts stay out of Threads", after.Threads)
		}
	})
	if now := refreshToken(t, e.cfg); now == rotated {
		t.Error("the first process did not save a rotated refresh token")
	} else {
		rotated = now
		t.Log("observed: the first process rotated the refresh token and saved it")
	}

	inspect(t, e, "inspect after create", func(t *testing.T, ctx context.Context, a *protonapi.Account) {
		for i, m := range msgs {
			if m.MessageID == "" {
				t.Logf("observed: message %d has no Message-ID; its ConversationID is not checked", i)
				continue
			}
			found, err := a.Find(ctx, gpa.MessageFilter{ExternalID: m.MessageID})
			if err != nil {
				t.Fatalf("find message %d by Message-ID: %v", i, err)
			}
			found = slices.DeleteFunc(found, func(p proton.Message) bool { return p.Draft })
			if len(found) == 0 {
				t.Logf("observed: message %d not found by its Message-ID; its ConversationID is not checked", i)
				continue
			}
			for _, p := range found {
				if p.ConversationID != threadID {
					t.Errorf("message %d has ConversationID %s in Proton, want the Thread's %s", i, p.ConversationID, threadID)
				}
				if m.Unread && !p.Unread {
					t.Errorf("message %d was unread and is now read: read_thread changed the read state", i)
				}
			}
		}

		found := ourDrafts(t, ctx, e, a, createdDrafts())
		r := one(t, found, reply.DraftID, "Reply draft")
		t.Logf("observed: Reply draft ConversationID matches the parent's=%v", r.ConversationID == threadID)
		if r.ConversationID != threadID || !r.Draft || r.Sent {
			t.Errorf("Reply draft in Proton: conversation %s draft=%v sent=%v, want an unsent draft in %s",
				r.ConversationID, r.Draft, r.Sent, threadID)
		}
		n := one(t, found, fresh.DraftID, "New draft")
		if n.ConversationID == threadID || !n.Draft || n.Sent || n.Subject != freshSubject {
			t.Errorf("New draft in Proton: conversation %s draft=%v sent=%v subject %q", n.ConversationID, n.Draft, n.Sent, n.Subject)
		}
		replyExt, freshExt = r.ExternalID, n.ExternalID
		checkBody(t, ctx, a, r.ID, "Reply draft", replyBody)
		checkBody(t, ctx, a, n.ID, "New draft", freshBody)

		if os.Getenv("MAIL_MCP_LIVE_PAUSE") != "" {
			pause, err := time.ParseDuration(os.Getenv("MAIL_MCP_LIVE_PAUSE"))
			if err != nil {
				t.Fatalf("MAIL_MCP_LIVE_PAUSE: %v", err)
			}
			manual(t, "now, within "+pause.String()+": open the test conversation in Proton Mail and check the "+
				"Reply draft \""+replySubject+"\" shows inside it")
			time.Sleep(pause)
		}
	})

	process(t, e, "restart", func(t *testing.T, h *testkit.Harness, cs *mcp.ClientSession) {
		ready(t, h, cs)
		var l threadList
		call(t, h, cs, "list_threads", map[string]any{"subject": e.subject, "limit": 5}, &l)
		if len(l.Threads) != 1 || l.Threads[0].ThreadID != threadID {
			t.Fatalf("after the restart list_threads = %+v, want the Thread %s", l.Threads, threadID)
		}
		for _, u := range []struct {
			d    draft
			args map[string]any
		}{
			{reply, map[string]any{"draft_id": reply.DraftID, "body": revisedReply}},
			{fresh, map[string]any{"draft_id": fresh.DraftID, "subject": freshSubject + " v2", "body": "Version two."}},
			// A second update finds the draft by the marker the first one rewrote.
			{fresh, map[string]any{"draft_id": fresh.DraftID, "body": revisedFresh}},
		} {
			var got draft
			call(t, h, cs, "update_draft", u.args, &got)
			if got.DraftID != u.d.DraftID || got.Kind != u.d.Kind || !got.Unsent {
				t.Errorf("update_draft after the restart = %+v, want the unsent %s draft %s", got, u.d.Kind, u.d.DraftID)
			}
		}
	})
	if refreshToken(t, e.cfg) == rotated {
		t.Error("the restarted process did not save a rotated refresh token")
	}

	inspect(t, e, "inspect after update", func(t *testing.T, ctx context.Context, a *protonapi.Account) {
		found := ourDrafts(t, ctx, e, a, createdDrafts())
		r := one(t, found, reply.DraftID, "Reply draft")
		n := one(t, found, fresh.DraftID, "New draft")
		t.Logf("observed: update rewrote the ExternalID: reply=%v new=%v", r.ExternalID != replyExt, n.ExternalID != freshExt)
		if r.ExternalID == replyExt || n.ExternalID == freshExt {
			t.Error("a draft kept its old ExternalID after update_draft: Proton did not keep the rewritten marker")
		}
		if r.ConversationID != threadID {
			t.Errorf("the updated Reply draft moved to conversation %s, want %s", r.ConversationID, threadID)
		}
		if n.Subject != freshSubject+" v2" {
			t.Errorf("updated New draft subject = %q, want the v2 subject", n.Subject)
		}
		checkBody(t, ctx, a, r.ID, "updated Reply draft", revisedReply)
		checkBody(t, ctx, a, n.ID, "updated New draft", revisedFresh)
	})
}

// TestLiveOwnerTouchedDrafts records what happens to Server drafts the owner changed in Proton
// Mail. Keep drafts with a TestLiveProton run with MAIL_MCP_LIVE_KEEP_DRAFTS=1, edit or delete
// them in Proton Mail, then run this with MAIL_MCP_LIVE_DRAFT_IDS set to the logged draft IDs,
// comma-separated. It logs, per draft, whether its marker survived the owner's change and what
// update_draft answers, then deletes the drafts that still carry their marker.
func TestLiveOwnerTouchedDrafts(t *testing.T) {
	e := liveEnv(t)
	var ids []string
	for _, id := range strings.Split(os.Getenv("MAIL_MCP_LIVE_DRAFT_IDS"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		t.Skip("set MAIL_MCP_LIVE_DRAFT_IDS to the draft IDs a TestLiveProton run kept")
	}
	e.keep = false
	t.Cleanup(func() { cleanUp(t, e, "", false, ids) })

	inspect(t, e, "inspect", func(t *testing.T, ctx context.Context, a *protonapi.Account) {
		found := ourDrafts(t, ctx, e, a, ids)
		for i, id := range ids {
			t.Logf("observed: draft %d: %d drafts in Proton carry its marker", i+1, len(found[id]))
		}
	})
	process(t, e, "update", func(t *testing.T, h *testkit.Harness, cs *mcp.ClientSession) {
		ready(t, h, cs)
		for i, id := range ids {
			res := h.Call(t, cs, "update_draft", map[string]any{"draft_id": id, "body": "Rewritten after the owner's change."})
			t.Logf("observed: draft %d: update_draft error=%v %q", i+1, res.IsError, testkit.Text(res))
		}
	})
	manual(t, "a draft that no longer carries its marker is not deleted here: delete any draft whose subject "+
		"starts with \"mail-mcp live\" (or \"Re:\" of the test subject) by hand in Proton Mail")
}

// checkBody fetches draft id and compares its body with want, line endings aside, logging
// the line endings Proton stored.
func checkBody(t *testing.T, ctx context.Context, a *protonapi.Account, id, what, want string) {
	t.Helper()
	full, err := a.FetchMessage(ctx, id)
	if err != nil {
		t.Fatalf("fetch the %s: %v", what, err)
	}
	t.Logf("observed: %s body %s with CRLF=%v", what, full.MIMEType, strings.Contains(full.Body, "\r\n"))
	if lf(full.Body) != lf(want) {
		t.Errorf("%s body = %q, want %q line endings aside", what, full.Body, want)
	}
}

// cleanUp takes the Triage label off the test conversation if the suite added it, and deletes
// the drafts carrying the markers of ids unless e.keep. It opens its own Proton session, so it
// must run after every server process has stopped.
func cleanUp(t *testing.T, e env, threadID string, labelled bool, ids []string) {
	t.Helper()
	if threadID == "" && len(ids) == 0 {
		return
	}
	a := inspector(t, e)
	defer a.Close()
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()

	if labelled && threadID != "" {
		unlabel(t, ctx, a, threadID)
	}
	if len(ids) == 0 {
		return
	}
	if e.keep {
		manual(t, "kept drafts "+strings.Join(ids, ",")+": look at them in Proton Mail, then run "+
			"TestLiveOwnerTouchedDrafts with MAIL_MCP_LIVE_DRAFT_IDS="+strings.Join(ids, ",")+" to record and delete them")
		return
	}
	var protonIDs []string
	for _, ms := range ourDrafts(t, ctx, e, a, ids) {
		for _, m := range ms {
			protonIDs = append(protonIDs, m.ID)
		}
	}
	if len(protonIDs) > 0 {
		if err := a.DeleteDrafts(ctx, protonIDs...); err != nil {
			t.Errorf("cleanup: delete %d drafts: %v; delete the drafts whose subject starts with \"mail-mcp live\" by hand",
				len(protonIDs), err)
			return
		}
	}
	if left := ourDrafts(t, ctx, e, a, ids); len(left) != 0 {
		t.Errorf("cleanup: %d drafts still carry the suite's markers", len(left))
		return
	}
	t.Logf("cleanup: deleted %d drafts", len(protonIDs))
}

// unlabel takes the Triage label off every message of the conversation threadID.
func unlabel(t *testing.T, ctx context.Context, a *protonapi.Account, threadID string) {
	t.Helper()
	ls, err := a.Labels(ctx)
	if err != nil {
		t.Errorf("cleanup: list labels: %v; take %q off the test conversation by hand", err, triage)
		return
	}
	i := slices.IndexFunc(ls, func(l proton.Label) bool { return l.Kind == proton.KindLabel && l.Name == triage })
	if i < 0 {
		t.Errorf("cleanup: no %q label found", triage)
		return
	}
	ms, err := a.Find(ctx, gpa.MessageFilter{LabelID: ls[i].ID})
	if err != nil {
		t.Errorf("cleanup: list labelled messages: %v; take %q off the test conversation by hand", err, triage)
		return
	}
	var ids []string
	for _, m := range ms {
		if m.ConversationID == threadID {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		t.Errorf("cleanup: no message of the test conversation carries %q", triage)
		return
	}
	if err := a.Unlabel(ctx, ls[i].ID, ids); err != nil {
		t.Errorf("cleanup: take %q off %d messages: %v; do it by hand", triage, len(ids), err)
		return
	}
	t.Logf("cleanup: took %q off %d messages", triage, len(ids))
}

// manual logs a step the owner does by hand.
func manual(t *testing.T, step string) {
	t.Helper()
	t.Log("MANUAL: " + step)
}
