//go:build integration

package integration

import (
	"context"
	"crypto/tls"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/imapbridge"
	"github.com/italolelis/proton-mail-mcp/internal/labels"
	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
	"github.com/italolelis/proton-mail-mcp/internal/quota"
	"github.com/italolelis/proton-mail-mcp/internal/threads"
)

func bridgeClient(t *testing.T, cfg config.Config) *imapbridge.Client {
	t.Helper()
	c := imapbridge.New(imapbridge.Options{
		Addr: cfg.Bridge.Addr, Username: cfg.Bridge.Username, Password: cfg.Bridge.Password,
		TLSConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // loopback Bridge
		Timeout:   time.Minute,
	})
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// TestBridgeLabellingKeepsFoldersAndExistingLabels is the disposable-mailbox check ticket #5
// asks for: a message in INBOX that already carries a custom label gets a Triage label through
// the label service; it must stay in INBOX, keep its custom label, appear once in the Triage
// label mailbox, and a repeated call must change nothing. Everything it creates is removed at
// the end: the Triage label is taken off, the custom label deleted and the message trashed.
func TestBridgeLabellingKeepsFoldersAndExistingLabels(t *testing.T) {
	cfg := liveConfig(t)
	ctx := context.Background()
	bc := bridgeClient(t, cfg)

	if err := labels.EnsureTriage(ctx, bc); err != nil {
		t.Fatalf("EnsureTriage: %v", err)
	}
	if err := labels.EnsureTriage(ctx, bc); err != nil {
		t.Fatalf("second EnsureTriage: %v", err)
	}

	stamp := time.Now().UnixNano()
	mid := fmt.Sprintf("mail-mcp-it-label-%d@example.test", stamp)
	custom := fmt.Sprintf("Labels/mail-mcp-it-%d", stamp)
	triage := mailbox.LabelMailbox("Triage: FYI")
	c := raw(t, cfg)

	msg := strings.Join([]string{
		"Message-ID: <" + mid + ">",
		"From: " + cfg.PrimaryAddress,
		"To: " + cfg.PrimaryAddress,
		"Subject: mail-mcp integration label check",
		"Date: " + time.Now().Format(time.RFC1123Z),
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"Disposable message.",
		"",
	}, "\r\n")
	appendRaw(t, c, "INBOX", msg)
	if err := c.Create(custom, nil).Wait(); err != nil {
		t.Fatalf("create %s: %v", custom, err)
	}
	t.Cleanup(func() { cleanupLabelCheck(t, c, mid, custom, triage) })
	inbox := fetchByMessageID(t, c, "INBOX", mid)
	if len(inbox) != 1 {
		t.Fatalf("%d INBOX copies after append, want 1", len(inbox))
	}
	if _, err := c.Copy(imap.UIDSetNum(inbox[0].UID), custom).Wait(); err != nil {
		t.Fatalf("copy to %s: %v", custom, err)
	}

	svc := labels.New(threads.New(bc, cfg.AllowedAddresses), bc,
		labels.NewBudget(quota.New(time.Now), cfg.Bridge.Username, 100))
	id := threads.EncodeID(threads.Ref{Kind: threads.RootMessageID, Value: mid})
	first, err := svc.Apply(ctx, id, "Triage: FYI")
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	again, err := svc.Apply(ctx, id, "Triage: FYI")
	if err != nil {
		t.Fatalf("repeated Apply: %v", err)
	}
	t.Logf("observed: first=%+v again=%+v", first, again)
	if first.NewlyLabeled != 1 || again.NewlyLabeled != 0 {
		t.Errorf("first=%+v again=%+v, want one message labelled once", first, again)
	}
	for mb, want := range map[string]int{"INBOX": 1, custom: 1, triage: 1} {
		if n := len(fetchByMessageID(t, c, mb, mid)); n != want {
			t.Errorf("%s holds %d copies, want %d", mb, n, want)
		}
	}
}

// appendRaw stores msg in mailbox.
func appendRaw(t *testing.T, c *imapclient.Client, mb, msg string) {
	t.Helper()
	cmd := c.Append(mb, int64(len(msg)), nil)
	if _, err := cmd.Write([]byte(msg)); err != nil {
		t.Fatalf("append write: %v", err)
	}
	if err := cmd.Close(); err != nil {
		t.Fatalf("append close: %v", err)
	}
	if _, err := cmd.Wait(); err != nil {
		t.Fatalf("append to %s: %v", mb, err)
	}
}

// cleanupLabelCheck takes the Triage label off, deletes the custom label and trashes the
// message. Expunging in a label mailbox removes only that label in Bridge.
func cleanupLabelCheck(t *testing.T, c *imapclient.Client, mid, custom, triage string) {
	for _, m := range fetchByMessageID(t, c, triage, mid) {
		if err := c.Store(imap.UIDSetNum(m.UID), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Flags: []imap.Flag{imap.FlagDeleted}, Silent: true}, nil).Close(); err != nil {
			t.Logf("cleanup: flag in %s: %v", triage, err)
		}
		if err := c.Expunge().Close(); err != nil {
			t.Logf("cleanup: expunge %s: %v", triage, err)
		}
	}
	if err := c.Delete(custom).Wait(); err != nil {
		t.Logf("cleanup: delete %s: %v", custom, err)
	}
	for _, m := range fetchByMessageID(t, c, "INBOX", mid) {
		if _, err := c.Move(imap.UIDSetNum(m.UID), "Trash").Wait(); err != nil {
			t.Logf("cleanup: trash message: %v", err)
		}
	}
}
