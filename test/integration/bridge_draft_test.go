//go:build integration

// Package integration checks the Mail server's assumptions against a live Bridge. It needs a
// disposable Proton mailbox signed in to Bridge and runs only with the integration build tag
// and MAIL_MCP_BRIDGE_IT=1, using the same MAIL_MCP_* variables as the server:
//
//	MAIL_MCP_BRIDGE_IT=1 MAIL_MCP_TOKEN=... MAIL_MCP_BRIDGE_USERNAME=... MAIL_MCP_BRIDGE_PASSWORD=... \
//	MAIL_MCP_PRIMARY_ADDRESS=... MAIL_MCP_DRAFT_SECRET=... go test -tags integration ./test/integration/ -v
//
// It moves every draft it creates to Trash when it ends.
package integration

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message/mail"

	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/drafts"
	"github.com/italolelis/proton-mail-mcp/internal/imapbridge"
	"github.com/italolelis/proton-mail-mcp/internal/quota"
	"github.com/italolelis/proton-mail-mcp/internal/threads"
)

func liveConfig(t *testing.T) config.Config {
	t.Helper()
	if os.Getenv("MAIL_MCP_BRIDGE_IT") != "1" {
		t.Skip("set MAIL_MCP_BRIDGE_IT=1 and the MAIL_MCP_* variables of a disposable mailbox")
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	return cfg
}

func service(t *testing.T, cfg config.Config) *drafts.Service {
	t.Helper()
	c := bridgeClient(t, cfg)
	return drafts.NewService(c, drafts.NewCodec(cfg.DraftSecret),
		drafts.NewBudget(quota.New(time.Now), cfg.Bridge.Username, 100),
		drafts.Identities{Primary: cfg.PrimaryAddress, Allowed: cfg.AllowedAddresses})
}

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

// raw is a direct IMAP session for inspection and cleanup only.
func raw(t *testing.T, cfg config.Config) *imapclient.Client {
	t.Helper()
	c, err := imapclient.DialStartTLS(cfg.Bridge.Addr, &imapclient.Options{TLSConfig: &tls.Config{InsecureSkipVerify: true}}) //nolint:gosec
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Login(cfg.Bridge.Username, cfg.Bridge.Password).Wait(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func fetchByMessageID(t *testing.T, c *imapclient.Client, mailbox, id string) []*imapclient.FetchMessageBuffer {
	t.Helper()
	if _, err := c.Select(mailbox, nil).Wait(); err != nil {
		t.Fatalf("select %s: %v", mailbox, err)
	}
	found, err := c.UIDSearch(&imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: "Message-Id", Value: id}}}, nil).Wait()
	if err != nil {
		t.Fatalf("search %s: %v", mailbox, err)
	}
	if len(found.AllUIDs()) == 0 {
		return nil
	}
	msgs, err := c.Fetch(imap.UIDSetNum(found.AllUIDs()...), &imap.FetchOptions{
		UID: true, Flags: true, BodySection: []*imap.FetchItemBodySection{{Peek: true}},
	}).Collect()
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	return msgs
}

func trash(t *testing.T, c *imapclient.Client, uid imap.UID) {
	if _, err := c.Select("Drafts", nil).Wait(); err != nil {
		t.Logf("cleanup select: %v", err)
		return
	}
	if _, err := c.Move(imap.UIDSetNum(uid), "Trash").Wait(); err != nil {
		t.Logf("cleanup: could not move draft %d to Trash: %v", uid, err)
	}
}

// TestBridgeKeepsTheDraftMarkerAndTheDraftStaysUnsent is the round trip ticket #6 asks for:
// append a New draft, fetch it back, check the Message-ID survives byte for byte, the draft is
// unsent, and a fresh server process recognises it.
func TestBridgeKeepsTheDraftMarkerAndTheDraftStaysUnsent(t *testing.T) {
	cfg := liveConfig(t)
	ctx := context.Background()

	d, err := service(t, cfg).CreateNew(ctx, drafts.NewDraft{
		To: []string{cfg.PrimaryAddress}, Cc: []string{cfg.PrimaryAddress}, Bcc: []string{cfg.PrimaryAddress},
		Subject: "mail-mcp integration draft " + time.Now().Format(time.RFC3339), Body: "Disposable draft.\nLine two.",
	})
	if err != nil {
		t.Fatalf("CreateNew: %v", err)
	}
	c := raw(t, cfg)
	msgs := fetchByMessageID(t, c, "Drafts", d.ID)
	if len(msgs) != 1 {
		t.Fatalf("%d Drafts items carry the marker, want 1", len(msgs))
	}
	t.Cleanup(func() { trash(t, c, msgs[0].UID) })

	body := msgs[0].FindBodySection(&imap.FetchItemBodySection{Peek: true})
	mr, err := mail.CreateReader(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	mid, _ := mr.Header.MessageID()
	t.Logf("observed: Message-Id=%q, flags=%v", mid, msgs[0].Flags)
	for _, f := range []string{"From", "To", "Cc", "Bcc", "Subject", "Date", "X-Pm-Internal-Id", "X-Pm-External-Id", "References"} {
		t.Logf("observed header %s present=%v", f, mr.Header.Has(f))
	}
	if !strings.HasPrefix(mid, d.ID+"@") {
		t.Errorf("Message-Id %q does not carry marker %q verbatim", mid, d.ID)
	}
	if !slices.Contains(msgs[0].Flags, imap.FlagDraft) {
		t.Errorf("draft lacks \\Draft: %v", msgs[0].Flags)
	}
	if sent := fetchByMessageID(t, c, "Sent", d.ID); len(sent) != 0 {
		t.Errorf("draft appeared in Sent")
	}

	again, err := service(t, cfg).Resolve(ctx, d.ID)
	if err != nil {
		t.Fatalf("Resolve from a fresh process: %v", err)
	}
	if again.Kind != drafts.New || !again.Unsent || again.From != cfg.PrimaryAddress {
		t.Errorf("resolved %+v", again)
	}
}

// TestBridgeKeepsAReplyDraftRecognisableAfterRestart is the round trip ticket #7 asks for: save a
// Reply draft to the newest Thread with an incoming message, fetch it back, record which reply
// headers Bridge kept, and check a fresh server process still sees a Reply draft. The mailbox
// needs at least one received message addressed to a configured owner address.
//
// Manual follow-up, recorded in docs/setup.md: with MAIL_MCP_IT_KEEP_REPLY_DRAFT=1 the draft stays
// in Drafts; open it in Proton Mail, note whether it opens inside the original conversation or on
// its own, then delete it.
func TestBridgeKeepsAReplyDraftRecognisableAfterRestart(t *testing.T) {
	cfg := liveConfig(t)
	ctx := context.Background()

	list, err := threads.New(bridgeClient(t, cfg), cfg.AllowedAddresses).List(ctx, 50)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var d drafts.Draft
	for _, th := range list {
		found, err := threads.New(bridgeClient(t, cfg), cfg.AllowedAddresses).Find(ctx, th.ID)
		if err != nil {
			continue
		}
		d, err = service(t, cfg).CreateReply(ctx, found, "Disposable reply draft.", false)
		if errors.Is(err, drafts.ErrNoParent) || errors.Is(err, drafts.ErrNoSender) {
			continue
		}
		if err != nil {
			t.Fatalf("CreateReply: %v", err)
		}
		break
	}
	if d.ID == "" {
		t.Skip("no Thread with an incoming message addressed to an owner address")
	}

	c := raw(t, cfg)
	msgs := fetchByMessageID(t, c, "Drafts", d.ID)
	if len(msgs) != 1 {
		t.Fatalf("%d Drafts items carry the marker, want 1", len(msgs))
	}
	if os.Getenv("MAIL_MCP_IT_KEEP_REPLY_DRAFT") != "1" {
		t.Cleanup(func() { trash(t, c, msgs[0].UID) })
	}
	body := msgs[0].FindBodySection(&imap.FetchItemBodySection{Peek: true})
	mr, err := mail.CreateReader(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"In-Reply-To", "References"} {
		t.Logf("observed reply header %s=%q", f, mr.Header.Get(f))
	}

	again, err := service(t, cfg).Resolve(ctx, d.ID)
	if err != nil {
		t.Fatalf("Resolve from a fresh process: %v", err)
	}
	if again.Kind != drafts.Reply || !again.Unsent || again.From != d.From || again.Subject != d.Subject {
		t.Errorf("resolved %+v, created %+v", again, d)
	}
	t.Logf("open the draft %q in Proton Mail and record where it appears in docs/setup.md", d.Subject)
}
