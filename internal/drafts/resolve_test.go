package drafts_test

import (
	"context"
	"crypto/tls"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"

	"github.com/italolelis/proton-mail-mcp/internal/drafts"
	"github.com/italolelis/proton-mail-mcp/internal/imapbridge"
	"github.com/italolelis/proton-mail-mcp/internal/quota"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

// restarted is a draft service built from scratch against the harness's mailbox, as a Mail
// server process would after a restart: nothing survives but the configured secret.
func restarted(t *testing.T, h *testkit.Harness, secret string) *drafts.Service {
	t.Helper()
	c := imapbridge.New(imapbridge.Options{
		Addr: h.IMAP.Addr(), Username: h.IMAP.Username(), Password: h.IMAP.Password(),
		TLSConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // loopback fake
	})
	t.Cleanup(func() { _ = c.Close() })
	return drafts.NewService(c, drafts.NewCodec(secret),
		quota.NewBudget(quota.New(time.Now), quota.DraftWrites, h.Config.Bridge.Username, 10),
		drafts.Identities{Primary: testkit.PrimaryAddress, Allowed: h.Config.AllowedAddresses})
}

func createNewDraft(t *testing.T, h *testkit.Harness) string {
	t.Helper()
	res := h.Call(t, h.Connect(t), "create_draft", map[string]any{
		"to": []string{"ana@example.org"}, "subject": "Plans", "body": "Hello",
	})
	if res.IsError {
		t.Fatalf("create_draft: %s", testkit.Text(res))
	}
	var out struct {
		DraftID string `json:"draft_id"`
	}
	testkit.Structured(t, res, &out)
	return out.DraftID
}

func draftWithMessageID(id string) string {
	return "From: <" + testkit.PrimaryAddress + ">\r\nTo: <ana@example.org>\r\nSubject: Mine\r\n" +
		"Message-Id: <" + id + ">\r\nContent-Type: text/plain\r\n\r\nWritten by the owner\r\n"
}

func TestAfterRestartTheServerResolvesAndRecognisesItsNewDraft(t *testing.T) {
	h := testkit.Start(t)
	id := createNewDraft(t, h)

	d, err := restarted(t, h, testkit.DraftSecret).Resolve(context.Background(), id)
	if err != nil {
		t.Fatalf("Resolve after restart: %v", err)
	}
	if d.ID != id || d.Kind != drafts.New || !d.Unsent || d.Subject != "Plans" || d.From != testkit.PrimaryAddress {
		t.Errorf("resolved %+v", d)
	}
}

func TestAfterRestartTheServerRecognisesAReplyDraft(t *testing.T) {
	h := testkit.Start(t)
	m := drafts.NewCodec(testkit.DraftSecret).Mint(drafts.Reply)
	h.IMAP.Append("Drafts", draftWithMessageID(m.MessageID("example.test")), []imap.Flag{imap.FlagDraft}, time.Now())

	d, err := restarted(t, h, testkit.DraftSecret).Resolve(context.Background(), m.ID)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if d.Kind != drafts.Reply {
		t.Errorf("kind = %q, want reply", d.Kind)
	}
}

func TestOwnershipNeedsTheServerSecretNotJustTheMarkerShape(t *testing.T) {
	h := testkit.Start(t)
	genuine := createNewDraft(t, h)
	parts := strings.Split(genuine, ".")
	forged := strings.Join([]string{parts[0], "n", "aaaaaaaaaaaaaaaaaaaaaaaaaa", parts[3]}, ".")
	kindSwapped := strings.Join([]string{parts[0], "r", parts[2], parts[3]}, ".")
	for _, id := range []string{forged, kindSwapped} {
		h.IMAP.Append("Drafts", draftWithMessageID(id+"@example.test"), []imap.Flag{imap.FlagDraft}, time.Now())
	}
	h.IMAP.Append("Drafts", draftWithMessageID("user-draft-1@example.test"), []imap.Flag{imap.FlagDraft}, time.Now())
	svc := restarted(t, h, testkit.DraftSecret)

	for _, id := range []string{forged, kindSwapped, "user-draft-1@example.test", "user-draft-1", ""} {
		if _, err := svc.Resolve(context.Background(), id); !errors.Is(err, drafts.ErrNotServerDraft) {
			t.Errorf("Resolve(%q) = %v, want ErrNotServerDraft", id, err)
		}
	}
	if _, err := restarted(t, h, "another-secret-0123456789abcdefgh").Resolve(context.Background(), genuine); !errors.Is(err, drafts.ErrNotServerDraft) {
		t.Errorf("a server with another secret claimed the draft: %v", err)
	}
}

func TestAValidMarkerWithoutAnItemInDraftsIsNotFound(t *testing.T) {
	h := testkit.Start(t)
	m := drafts.NewCodec(testkit.DraftSecret).Mint(drafts.New)
	// The same marker outside Drafts does not count.
	h.IMAP.Append("INBOX", draftWithMessageID(m.MessageID("example.test")), nil, time.Now())

	if _, err := restarted(t, h, testkit.DraftSecret).Resolve(context.Background(), m.ID); !errors.Is(err, drafts.ErrNotFound) {
		t.Errorf("Resolve = %v, want ErrNotFound", err)
	}
}

func TestAnItemWhoseOwnMessageIDDiffersIsNotTheDraft(t *testing.T) {
	h := testkit.Start(t)
	m := drafts.NewCodec(testkit.DraftSecret).Mint(drafts.New)
	// A user draft that quotes the marker in its Message-ID without being it.
	h.IMAP.Append("Drafts", draftWithMessageID("x"+m.ID+"@example.test"), []imap.Flag{imap.FlagDraft}, time.Now())

	if _, err := restarted(t, h, testkit.DraftSecret).Resolve(context.Background(), m.ID); !errors.Is(err, drafts.ErrNotFound) {
		t.Errorf("Resolve = %v, want ErrNotFound", err)
	}
}

func TestAfterRestartAReplyDraftIsRecognisedWithoutItsReplyHeaders(t *testing.T) {
	h := testkit.Start(t)
	// Stock Bridge drops In-Reply-To and References when it stores a draft.
	h.IMAP.DropDraftReplyHeaders()
	h.IMAP.Append("INBOX", "Message-ID: <q-1@sender.test>\r\nFrom: ann@sender.test\r\nTo: "+testkit.PrimaryAddress+
		"\r\nSubject: Question\r\nContent-Type: text/plain\r\n\r\nWell?\r\n", nil, time.Now())
	cs := h.Connect(t)
	var list struct {
		Threads []struct {
			ThreadID string `json:"thread_id"`
		} `json:"threads"`
	}
	testkit.Structured(t, h.Call(t, cs, "list_threads", nil), &list)
	res := h.Call(t, cs, "save_reply_draft", map[string]any{"thread_id": list.Threads[0].ThreadID, "body": "Yes."})
	if res.IsError {
		t.Fatalf("save_reply_draft: %s", testkit.Text(res))
	}
	var out struct {
		DraftID string `json:"draft_id"`
	}
	testkit.Structured(t, res, &out)
	stored := h.IMAP.Messages(t, "Drafts")
	if len(stored) != 1 || stored[0].Header(t, "In-Reply-To") != "" || stored[0].Header(t, "References") != "" {
		t.Fatalf("fake did not drop the reply headers")
	}

	d, err := restarted(t, h, testkit.DraftSecret).Resolve(context.Background(), out.DraftID)
	if err != nil {
		t.Fatalf("Resolve after restart: %v", err)
	}
	if d.Kind != drafts.Reply || !d.Unsent || d.Subject != "Re: Question" {
		t.Errorf("resolved %+v", d)
	}
}
