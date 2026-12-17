//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
)

const sender = "mail-mcp-it-sender@example.test"

// TestBridgeStatusHealthAndAuthentication checks the operator-facing surface: /healthz reports
// ok without mailbox details, /mcp refuses a request without the bearer token, and
// mailbox_status reports the configured identities and the four Triage labels startup ensured.
// It also records the address mode: which configured addresses have mail visible to this login.
func TestBridgeStatusHealthAndAuthentication(t *testing.T) {
	cfg := liveConfig(t)
	h := server(t, cfg)

	code, body := h.Get(t, "/healthz")
	if code != http.StatusOK || strings.TrimSpace(string(body)) != `{"access":"ok"}` {
		t.Errorf("/healthz = %d %s, want 200 {\"access\":\"ok\"}", code, body)
	}
	resp, err := http.Post(h.URL+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated /mcp = %d, want 401", resp.StatusCode)
	}

	cs := h.Connect(t)
	var st status
	call(t, h, cs, "mailbox_status", nil, &st)
	if st.Access != "ok" || st.PrimaryAddress != cfg.PrimaryAddress {
		t.Errorf("mailbox_status = %+v", st)
	}
	want := []string{"Triage: Reply", "Triage: Waiting", "Triage: FYI", "Triage: Seen"}
	if !slices.Equal(st.TriageLabels, want) {
		t.Errorf("triage_labels = %v, want %v after startup", st.TriageLabels, want)
	}

	// Address mode: in combined mode one login sees mail for every address of the account; in
	// split mode only the login address's. An address with no mail at all reads as not visible.
	for _, addr := range cfg.AllowedAddresses {
		var l threadList
		call(t, h, cs, "list_threads", map[string]any{"to": addr, "limit": 1}, &l)
		t.Logf("observed: address mode: mail to the address at position %d of the allowed set visible=%v",
			slices.Index(cfg.AllowedAddresses, addr), len(l.Threads) > 0)
	}
}

// TestBridgeThreadsAcrossFoldersFilteringSafeReadsAndLabels seeds a disposable Thread: an
// unread HTML message in INBOX and the owner's reply in Sent. Through MCP it lists the Thread
// with filters that match and one that does not, reads it as one cross-folder Thread with the
// link reduced to its domain and the unread state untouched, and labels it twice: the second
// call changes nothing and the message keeps its folder.
func TestBridgeThreadsAcrossFoldersFilteringSafeReadsAndLabels(t *testing.T) {
	cfg := liveConfig(t)
	id := stamp()
	subject := "mail-mcp it thread " + id
	rootID := "mail-mcp-it-root-" + id + "@example.test"
	replyID := "mail-mcp-it-reply-" + id + "@example.test"
	c := raw(t, cfg)

	appendRaw(t, c, "INBOX", message([]string{
		"Message-ID: <" + rootID + ">", "From: IT Sender <" + sender + ">", "To: " + cfg.PrimaryAddress,
		"Subject: " + subject,
	}, "text/html", `<p>Disposable message. See <a href="https://example.com/secret/path?q=1">this</a>.</p>`))
	appendRaw(t, c, "Sent", message([]string{
		"Message-ID: <" + replyID + ">", "From: " + cfg.PrimaryAddress, "To: " + sender,
		"Subject: Re: " + subject, "In-Reply-To: <" + rootID + ">", "References: <" + rootID + ">",
	}, "text/plain", "Disposable reply."))
	triage := mailbox.LabelMailbox("Triage: FYI")
	t.Cleanup(func() {
		unlabel(t, c, triage, id)
		trashAll(t, c, "INBOX", id)
		trashAll(t, c, "Sent", id)
	})

	h := server(t, cfg, subject, sender)
	cs := h.Connect(t)

	var l threadList
	eventually(t, "the seeded Thread to be listed", func() bool {
		call(t, h, cs, "list_threads", map[string]any{"subject": id, "limit": 5}, &l)
		return len(l.Threads) == 1 && l.Threads[0].MessageCount == 2
	})
	th := l.Threads[0]
	t.Logf("observed: listing %+v", th)

	today := time.Now().UTC().Format("2006-01-02")
	for _, f := range []map[string]any{
		{"subject": id, "from": sender},
		{"subject": id, "to": cfg.PrimaryAddress},
		{"subject": id, "since": today},
	} {
		var got threadList
		call(t, h, cs, "list_threads", f, &got)
		if len(got.Threads) != 1 || got.Threads[0].ThreadID != th.ThreadID {
			t.Errorf("list_threads %v = %+v, want the seeded Thread", f, got.Threads)
		}
	}
	var none threadList
	call(t, h, cs, "list_threads", map[string]any{"subject": id, "from": "nobody-" + id}, &none)
	if len(none.Threads) != 0 {
		t.Errorf("non-matching filter listed %+v", none.Threads)
	}

	before := fetchByMessageID(t, c, "INBOX", rootID)
	if len(before) != 1 {
		t.Fatalf("%d INBOX copies of the seeded message, want 1", len(before))
	}
	seenBefore := hasFlag(before[0], imap.FlagSeen)
	var got thread
	call(t, h, cs, "read_thread", map[string]any{"thread_id": th.ThreadID}, &got)
	var received, sent []threadMessage
	for _, m := range got.Messages {
		switch m.Direction {
		case "received":
			received = append(received, m)
		case "sent":
			sent = append(sent, m)
		}
	}
	if len(received) != 1 || len(sent) != 1 {
		t.Fatalf("read_thread = %+v, want one received and one sent message", got.Messages)
	}
	if b := received[0].Body; !strings.Contains(b, "[link: example.com]") || strings.Contains(b, "secret/path") || strings.Contains(b, "<a") {
		t.Errorf("unsafe rendered body %q", b)
	}
	after := fetchByMessageID(t, c, "INBOX", rootID)
	t.Logf("observed: seen before read=%v after=%v", seenBefore, len(after) == 1 && hasFlag(after[0], imap.FlagSeen))
	if len(after) != 1 || hasFlag(after[0], imap.FlagSeen) != seenBefore {
		t.Errorf("read_thread changed the read state")
	}

	var first, again labelResult
	call(t, h, cs, "label_thread", map[string]any{"thread_id": th.ThreadID, "label": "Triage: FYI"}, &first)
	call(t, h, cs, "label_thread", map[string]any{"thread_id": th.ThreadID, "label": "Triage: FYI"}, &again)
	t.Logf("observed: label first=%+v again=%+v", first, again)
	if first.NewlyLabeled == 0 || again.NewlyLabeled != 0 || again.AlreadyLabeled != again.Messages {
		t.Errorf("label first=%+v again=%+v, want add-only and idempotent", first, again)
	}
	if n := len(fetchByMessageID(t, c, "INBOX", rootID)); n != 1 {
		t.Errorf("INBOX holds %d copies after labelling, want 1", n)
	}
	var labelled threadList
	call(t, h, cs, "list_threads", map[string]any{"subject": id, "label": "Triage: FYI"}, &labelled)
	if len(labelled.Threads) != 1 {
		t.Errorf("label filter listed %+v, want the labelled Thread", labelled.Threads)
	}
}

// TestBridgeNewDraftOwnershipAfterRestartAndReplacement saves a New draft through one server
// process, checks Bridge stored it unsent with the marker intact, then replaces it twice
// through a second process: ownership survives the restart, Drafts holds only the newest
// version and the older versions sit in Trash.
func TestBridgeNewDraftOwnershipAfterRestartAndReplacement(t *testing.T) {
	cfg := liveConfig(t)
	id := stamp()
	subject := "mail-mcp it draft " + id
	c := raw(t, cfg)

	first := server(t, cfg, subject)
	var d draft
	call(t, first, first.Connect(t), "create_draft", map[string]any{
		"to": []string{cfg.PrimaryAddress}, "subject": subject, "body": "Version one.",
	}, &d)
	t.Cleanup(func() { trashAll(t, c, "Drafts", d.DraftID) })
	if d.Kind != "new" || !d.Unsent || d.From != cfg.PrimaryAddress {
		t.Errorf("create_draft = %+v", d)
	}

	stored := fetchByMessageID(t, c, "Drafts", d.DraftID)
	if len(stored) != 1 {
		t.Fatalf("%d Drafts items carry the marker, want 1", len(stored))
	}
	hdr := header(t, stored[0])
	mid, _ := hdr.MessageID()
	t.Logf("observed: Message-Id kept marker=%v flags=%v", strings.HasPrefix(mid, d.DraftID+"@"), stored[0].Flags)
	if !strings.HasPrefix(mid, d.DraftID+"@") || !hasFlag(stored[0], imap.FlagDraft) {
		t.Errorf("stored draft Message-Id %q flags %v", mid, stored[0].Flags)
	}
	if len(fetchByMessageID(t, c, "Sent", d.DraftID)) != 0 {
		t.Error("draft appeared in Sent")
	}

	restarted := server(t, cfg, subject)
	cs := restarted.Connect(t)
	for i, args := range []map[string]any{
		{"draft_id": d.DraftID, "subject": subject + " v2", "body": "Version two."},
		{"draft_id": d.DraftID, "body": "Version three."},
	} {
		var u draft
		call(t, restarted, cs, "update_draft", args, &u)
		if u.DraftID != d.DraftID || u.Kind != "new" || !u.Unsent {
			t.Errorf("update %d after restart = %+v", i+2, u)
		}
	}

	current := fetchByMessageID(t, c, "Drafts", d.DraftID)
	if len(current) != 1 {
		t.Fatalf("%d Drafts items carry the marker, want 1", len(current))
	}
	s, b := bodyText(t, current[0])
	if s != subject+" v2" || !strings.Contains(b, "Version three.") {
		t.Errorf("current draft = %q / %q, want the v2 subject and the third body", s, b)
	}
	trashed := fetchByMessageID(t, c, "Trash", d.DraftID)
	t.Logf("observed: %d older versions in Trash", len(trashed))
	if len(trashed) != 2 {
		t.Errorf("%d versions in Trash, want the two older ones", len(trashed))
	}
}

// TestBridgeReplyDraftRoundTripAfterRestart seeds a disposable incoming message, saves a Reply
// draft to its Thread through one server process and revises it through a second. It records
// which reply headers Bridge kept.
//
// Web placement is observed by hand, as docs/setup.md describes: with
// MAIL_MCP_IT_KEEP_REPLY_DRAFT=1 the draft and its Thread stay in place; open the draft in
// Proton Mail, note whether it opens inside the conversation or on its own, then delete both.
func TestBridgeReplyDraftRoundTripAfterRestart(t *testing.T) {
	cfg := liveConfig(t)
	id := stamp()
	subject := "mail-mcp it reply " + id
	rootID := "mail-mcp-it-root-" + id + "@example.test"
	c := raw(t, cfg)

	appendRaw(t, c, "INBOX", message([]string{
		"Message-ID: <" + rootID + ">", "From: IT Sender <" + sender + ">", "To: " + cfg.PrimaryAddress,
		"Subject: " + subject,
	}, "text/plain", "Disposable message to reply to."))
	keep := os.Getenv("MAIL_MCP_IT_KEEP_REPLY_DRAFT") == "1"
	var d draft
	t.Cleanup(func() {
		if keep {
			t.Logf("kept the Reply draft %q and its Thread for manual inspection", "Re: "+subject)
			return
		}
		if d.DraftID != "" {
			trashAll(t, c, "Drafts", d.DraftID)
		}
		trashAll(t, c, "INBOX", id)
	})

	first := server(t, cfg, subject, sender)
	cs := first.Connect(t)
	var l threadList
	eventually(t, "the seeded Thread to be listed", func() bool {
		call(t, first, cs, "list_threads", map[string]any{"subject": id, "limit": 5}, &l)
		return len(l.Threads) == 1
	})
	call(t, first, cs, "save_reply_draft", map[string]any{"thread_id": l.Threads[0].ThreadID, "body": "Disposable reply draft."}, &d)
	if d.Kind != "reply" || !d.Unsent || d.From != cfg.PrimaryAddress || !slices.Equal(d.To, []string{sender}) {
		t.Errorf("save_reply_draft = %+v", d)
	}

	stored := fetchByMessageID(t, c, "Drafts", d.DraftID)
	if len(stored) != 1 {
		t.Fatalf("%d Drafts items carry the marker, want 1", len(stored))
	}
	hdr := header(t, stored[0])
	t.Logf("observed: reply headers kept In-Reply-To=%v References=%v", hdr.Has("In-Reply-To"), hdr.Has("References"))

	restarted := server(t, cfg, subject, sender)
	var u draft
	call(t, restarted, restarted.Connect(t), "update_draft", map[string]any{"draft_id": d.DraftID, "body": "Revised reply draft."}, &u)
	if u.DraftID != d.DraftID || u.Kind != "reply" || !u.Unsent {
		t.Errorf("update_draft after restart = %+v", u)
	}
	if n := len(fetchByMessageID(t, c, "Drafts", d.DraftID)); n != 1 {
		t.Errorf("%d Drafts items after the revision, want 1", n)
	}
}

// TestBridgeHealthAcrossAnOutage records what /healthz reports while the operator disturbs
// Bridge and checks that it recovers. It runs only with MAIL_MCP_IT_OBSERVE_HEALTH set to a
// duration such as 3m; during that window stop and restart Bridge, or sign the account out of
// Bridge and back in, and read the logged transitions.
func TestBridgeHealthAcrossAnOutage(t *testing.T) {
	cfg := liveConfig(t)
	window, err := time.ParseDuration(os.Getenv("MAIL_MCP_IT_OBSERVE_HEALTH"))
	if err != nil || window <= 0 {
		t.Skip("set MAIL_MCP_IT_OBSERVE_HEALTH=3m and disturb Bridge during the window")
	}
	h := server(t, cfg)
	last, sawFailure := "", false
	for end := time.Now().Add(window); time.Now().Before(end); time.Sleep(2 * time.Second) {
		code, body := h.Get(t, "/healthz")
		var r struct{ Access string }
		_ = json.Unmarshal(body, &r)
		if r.Access != last {
			t.Logf("observed: %s /healthz %d access=%s", time.Now().Format(time.TimeOnly), code, r.Access)
			last = r.Access
		}
		sawFailure = sawFailure || code != http.StatusOK
	}
	if last != "ok" {
		t.Errorf("/healthz ended at %q, want recovery to ok", last)
	}
	if !sawFailure {
		t.Log("observed: no failure during the window")
	}
}
