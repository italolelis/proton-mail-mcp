//go:build integration

// Package integration is the opt-in suite that runs the packaged Mail server against a live
// Bridge. It drives the server only through its public endpoints, MCP at /mcp and /healthz, as
// an agent and a monitor would, and uses a direct IMAP session solely to seed disposable
// messages, inspect what Bridge stored, and clean up.
//
// It needs a disposable Proton mailbox signed in to Bridge and runs only with the integration
// build tag and MAIL_MCP_BRIDGE_IT=1, using the same MAIL_MCP_* variables as the server:
//
//	MAIL_MCP_BRIDGE_IT=1 MAIL_MCP_TOKEN=... MAIL_MCP_BRIDGE_USERNAME=... MAIL_MCP_BRIDGE_PASSWORD=... \
//	MAIL_MCP_PRIMARY_ADDRESS=... MAIL_MCP_DRAFT_SECRET=... go test -tags integration ./test/integration/ -v
//
// Without MAIL_MCP_BRIDGE_IT=1 every test skips, so routine runs need no credentials. Each test
// logs what it observed as "observed: ..." lines; docs/setup.md says which observations are
// still pending and how to record them. Everything a test creates goes to Trash when it ends.
package integration

import (
	"bytes"
	"crypto/tls"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message/mail"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

// liveConfig loads the server configuration from the environment, or skips the test.
func liveConfig(t *testing.T) config.Config {
	t.Helper()
	if os.Getenv("MAIL_MCP_BRIDGE_IT") != "1" {
		t.Skip("set MAIL_MCP_BRIDGE_IT=1 and the MAIL_MCP_* variables of a disposable mailbox")
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	// The suite is what verifies the Bridge round trip, so it runs with replacement on.
	cfg.DraftReplacement = true
	return cfg
}

// server starts one Mail server process against the live Bridge, as main does, and checks at
// the end that its audit stream carried no addresses or test content.
func server(t *testing.T, cfg config.Config, secrets ...string) *testkit.Harness {
	t.Helper()
	h := testkit.Serve(t, cfg)
	if err := h.RunStartup(t); err != nil {
		t.Logf("observed: startup could not ensure Triage labels: %v", err)
	}
	t.Cleanup(func() {
		log := h.AuditLog()
		for _, s := range append([]string{cfg.PrimaryAddress, cfg.Bridge.Password, cfg.Token}, secrets...) {
			if s != "" && strings.Contains(log, s) {
				t.Errorf("audit stream contains a redacted value (%d characters)", len(s))
			}
		}
	})
	return h
}

// call calls a tool and fails the test on a tool error.
func call(t *testing.T, h *testkit.Harness, cs *mcp.ClientSession, tool string, args map[string]any, out any) {
	t.Helper()
	res := h.Call(t, cs, tool, args)
	if res.IsError {
		t.Fatalf("%s: tool error: %s", tool, testkit.Text(res))
	}
	if out != nil {
		testkit.Structured(t, res, out)
	}
}

// eventually retries check for up to a minute: Bridge indexes appended mail asynchronously.
func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Second)
	}
}

// stamp makes test content unique to this run.
func stamp() string { return fmt.Sprintf("%d", time.Now().UnixNano()) }

type threadSummary struct {
	ThreadID     string   `json:"thread_id"`
	Subject      string   `json:"subject"`
	Participants []string `json:"participants"`
	MessageCount int      `json:"message_count"`
	Unread       bool     `json:"unread"`
}

type threadList struct {
	Threads []threadSummary `json:"threads"`
}

type threadMessage struct {
	MessageID string `json:"message_id"`
	Direction string `json:"direction"`
	Subject   string `json:"subject"`
	Unread    bool   `json:"unread"`
	Body      string `json:"body"`
}

type thread struct {
	ThreadID string          `json:"thread_id"`
	Messages []threadMessage `json:"messages"`
}

type labelResult struct {
	Messages       int `json:"messages"`
	NewlyLabeled   int `json:"newly_labeled"`
	AlreadyLabeled int `json:"already_labeled"`
}

type draft struct {
	DraftID string   `json:"draft_id"`
	Kind    string   `json:"kind"`
	From    string   `json:"from"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	Unsent  bool     `json:"unsent"`
}

type status struct {
	Access           string   `json:"access"`
	PrimaryAddress   string   `json:"primary_address"`
	AllowedAddresses []string `json:"allowed_addresses"`
	TriageLabels     []string `json:"triage_labels"`
}

// raw is a direct IMAP session for seeding, inspection and cleanup only.
func raw(t *testing.T, cfg config.Config) *imapclient.Client {
	t.Helper()
	c, err := imapclient.DialStartTLS(cfg.Bridge.Addr, &imapclient.Options{TLSConfig: &tls.Config{InsecureSkipVerify: true}}) //nolint:gosec // loopback Bridge
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Login(cfg.Bridge.Username, cfg.Bridge.Password).Wait(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// fetchByMessageID returns the copies in mb whose Message-ID contains id.
func fetchByMessageID(t *testing.T, c *imapclient.Client, mb, id string) []*imapclient.FetchMessageBuffer {
	t.Helper()
	if _, err := c.Select(mb, nil).Wait(); err != nil {
		t.Fatalf("select %s: %v", mb, err)
	}
	found, err := c.UIDSearch(&imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: "Message-Id", Value: id}}}, nil).Wait()
	if err != nil {
		t.Fatalf("search %s: %v", mb, err)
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

// header parses the stored message's header.
func header(t *testing.T, m *imapclient.FetchMessageBuffer) mail.Header {
	t.Helper()
	mr, err := mail.CreateReader(bytes.NewReader(m.FindBodySection(&imap.FetchItemBodySection{Peek: true})))
	if err != nil {
		t.Fatal(err)
	}
	return mr.Header
}

// bodyText returns the stored message's subject and first part.
func bodyText(t *testing.T, m *imapclient.FetchMessageBuffer) (subject, body string) {
	t.Helper()
	mr, err := mail.CreateReader(bytes.NewReader(m.FindBodySection(&imap.FetchItemBodySection{Peek: true})))
	if err != nil {
		t.Fatal(err)
	}
	subject, _ = mr.Header.Subject()
	p, err := mr.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(p.Body)
	return subject, string(b)
}

func hasFlag(m *imapclient.FetchMessageBuffer, f imap.Flag) bool {
	for _, g := range m.Flags {
		if g == f {
			return true
		}
	}
	return false
}

// appendRaw stores msg in mb.
func appendRaw(t *testing.T, c *imapclient.Client, mb, msg string) {
	t.Helper()
	appendWith(t, c, mb, msg, nil)
}

// appendDraft stores msg in Drafts as an unsent draft, as the owner's mail client would.
func appendDraft(t *testing.T, c *imapclient.Client, msg string) {
	t.Helper()
	appendWith(t, c, "Drafts", msg, &imap.AppendOptions{Flags: []imap.Flag{imap.FlagDraft, imap.FlagSeen}})
}

func appendWith(t *testing.T, c *imapclient.Client, mb, msg string, opts *imap.AppendOptions) {
	t.Helper()
	cmd := c.Append(mb, int64(len(msg)), opts)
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

// message builds an RFC 5322 message with CRLF line endings.
func message(headers []string, contentType, body string) string {
	lines := append(headers, "Date: "+time.Now().Format(time.RFC1123Z), "MIME-Version: 1.0",
		"Content-Type: "+contentType+"; charset=utf-8", "", body, "")
	return strings.Join(lines, "\r\n")
}

// trashAll moves every copy in mb whose Message-ID contains id to Trash.
func trashAll(t *testing.T, c *imapclient.Client, mb, id string) {
	for _, m := range fetchByMessageID(t, c, mb, id) {
		if _, err := c.Move(imap.UIDSetNum(m.UID), "Trash").Wait(); err != nil {
			t.Logf("cleanup: could not move %s item %d to Trash: %v", mb, m.UID, err)
		}
	}
}

// unlabel removes the label mailbox's copies of id. Expunging in a label mailbox removes only
// that label in Bridge.
func unlabel(t *testing.T, c *imapclient.Client, labelMailbox, id string) {
	for _, m := range fetchByMessageID(t, c, labelMailbox, id) {
		if err := c.Store(imap.UIDSetNum(m.UID), &imap.StoreFlags{Op: imap.StoreFlagsAdd, Flags: []imap.Flag{imap.FlagDeleted}, Silent: true}, nil).Close(); err != nil {
			t.Logf("cleanup: flag in %s: %v", labelMailbox, err)
		}
		if err := c.Expunge().Close(); err != nil {
			t.Logf("cleanup: expunge %s: %v", labelMailbox, err)
		}
	}
}
