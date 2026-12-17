package imapbridge_test

import (
	"context"
	"crypto/tls"
	"errors"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"

	"github.com/italolelis/proton-mail-mcp/internal/imapbridge"
	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/imapfake"
)

func message(id, subject string) string {
	return "From: <ann@sender.test>\r\nTo: <owner@example.test>\r\nSubject: " + subject + "\r\n" +
		"Message-Id: <" + id + ">\r\nContent-Type: text/plain\r\n\r\nHi\r\n"
}

// TestAddLabelLabelsNothingWhenTheFolderWasRenumbered pins that a Location read before Bridge
// renumbered its folder cannot label whichever message now holds its UID.
func TestAddLabelLabelsNothingWhenTheFolderWasRenumbered(t *testing.T) {
	fake := imapfake.Start(t)
	fake.CreateMailbox(mailbox.LabelMailbox("Triage: FYI"))
	fake.Append("INBOX", message("first@sender.test", "First"), nil, time.Now())
	fake.Append("INBOX", message("second@sender.test", "Second"), nil, time.Now())
	c := imapbridge.New(imapbridge.Options{
		Addr: fake.Addr(), Username: fake.Username(), Password: fake.Password(),
		TLSConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // loopback fake
	})
	t.Cleanup(func() { _ = c.Close() })
	ctx := context.Background()

	metas, err := c.FetchMeta(ctx, "INBOX", []uint32{1}, []string{"Message-Id"})
	if err != nil || len(metas) != 1 {
		t.Fatalf("FetchMeta = %v, %v", metas, err)
	}
	// After the resync UID 1 names the second message.
	fake.Resync("INBOX")

	err = c.AddLabel(ctx, metas[0].Location, "first@sender.test", "Triage: FYI")
	if !errors.Is(err, mailbox.ErrMessageGone) {
		t.Errorf("AddLabel = %v, want ErrMessageGone", err)
	}
	if got := fake.Messages(t, mailbox.LabelMailbox("Triage: FYI")); len(got) != 0 {
		t.Errorf("label mailbox holds %d messages, want none", len(got))
	}
}

// TestAddLabelLabelsTheMessageItWasGiven is the happy path of the same call.
func TestAddLabelLabelsTheMessageItWasGiven(t *testing.T) {
	fake := imapfake.Start(t)
	fake.CreateMailbox(mailbox.LabelMailbox("Triage: FYI"))
	fake.Append("INBOX", message("first@sender.test", "First"), []imap.Flag{imap.FlagSeen}, time.Now())
	c := imapbridge.New(imapbridge.Options{
		Addr: fake.Addr(), Username: fake.Username(), Password: fake.Password(),
		TLSConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // loopback fake
	})
	t.Cleanup(func() { _ = c.Close() })
	ctx := context.Background()

	metas, err := c.FetchMeta(ctx, "INBOX", []uint32{1}, []string{"Message-Id"})
	if err != nil || len(metas) != 1 {
		t.Fatalf("FetchMeta = %v, %v", metas, err)
	}
	if err := c.AddLabel(ctx, metas[0].Location, "first@sender.test", "Triage: FYI"); err != nil {
		t.Fatalf("AddLabel = %v", err)
	}
	got := fake.Messages(t, mailbox.LabelMailbox("Triage: FYI"))
	if len(got) != 1 || got[0].Subject(t) != "First" {
		t.Errorf("label mailbox holds %d messages, want the first one", len(got))
	}
}
