//go:build live

// Package live is the opt-in suite that runs the Mail server on the Proton backend against the
// owner's real Proton test account. It checks what the in-memory and fake-server tests cannot
// model: a session the owner stored with the sign-in command restoring across a restart,
// Proton's own conversation grouping, a Reply draft landing in its parent's conversation, the
// Server draft marker surviving Proton, and how Proton stores draft bodies.
//
// It drives the server only through its MCP tools, as an agent would, wired as deployed (the
// real adapter against Proton). It never signs in: the owner runs the sign-in command first,
// human verification included, and passes the same data directory and session key. A direct
// Proton session, opened from the same store only while no server process runs, is used
// solely to inspect what Proton stored and to clean up: it deletes the drafts the suite made
// and takes off the Triage label it added.
//
// It runs only with the live build tag and MAIL_MCP_LIVE=1; docs/setup.md ("Live suite
// against Proton") lists the variables and the manual steps. Each test logs what it observed
// as "observed: ..." lines and the manual steps as "MANUAL: ..." lines.
package live

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	gpa "github.com/ProtonMail/go-proton-api"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/drafts"
	"github.com/italolelis/proton-mail-mcp/internal/mcpserver"
	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/protonapi"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

// triage is the Triage label the suite adds to the test conversation and takes off again.
const triage = "Triage: FYI"

// Waits for a real mailbox: the first index build pages through all its metadata.
const (
	startupWait = 10 * time.Minute
	callTimeout = 2 * time.Minute
)

// env is the live configuration.
type env struct {
	cfg config.Config
	// subject is text unique to the owner's test conversation's subject.
	subject string
	// messages is how many messages Proton Mail shows in that conversation; 0 if not given.
	messages int
	// keep leaves the drafts in place for the owner to look at or edit in Proton Mail.
	keep  bool
	codec drafts.Codec
}

// liveEnv loads the live configuration from the environment, or skips the test.
func liveEnv(t *testing.T) env {
	t.Helper()
	if os.Getenv("MAIL_MCP_LIVE") != "1" {
		t.Skip("set MAIL_MCP_LIVE=1 and the variables in docs/setup.md (Live suite against Proton)")
	}
	getenv := func(k string) string {
		switch k {
		case "MAIL_MCP_BACKEND":
			return string(config.BackendProton)
		case "MAIL_MCP_TOKEN":
			// Only the suite's own client presents it, to an in-process server.
			if v := os.Getenv(k); v != "" {
				return v
			}
			return testkit.Token
		}
		return os.Getenv(k)
	}
	cfg, err := config.Load(getenv)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	e := env{cfg: cfg, subject: strings.TrimSpace(os.Getenv("MAIL_MCP_LIVE_SUBJECT")),
		keep: os.Getenv("MAIL_MCP_LIVE_KEEP_DRAFTS") == "1", codec: drafts.NewCodec(cfg.DraftSecret)}
	if v := os.Getenv("MAIL_MCP_LIVE_MESSAGES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			t.Fatalf("MAIL_MCP_LIVE_MESSAGES must be a positive number")
		}
		e.messages = n
	}
	if _, err := store(t, cfg).Load(); err != nil {
		t.Fatalf("no usable stored session (%v): run `mail-mcp sign-in` with the same MAIL_MCP_DATA_DIR and "+
			"MAIL_MCP_SESSION_KEY_FILE first", err)
	}
	return e
}

// store is the session store the server processes restore from.
func store(t *testing.T, cfg config.Config) *protonapi.SessionStore {
	t.Helper()
	key, err := protonapi.ReadKey(cfg.SessionKeyFile)
	if err != nil {
		t.Fatalf("session key: %v", err)
	}
	return protonapi.NewSessionStore(cfg.DataDir, key)
}

// refreshToken is the refresh token stored now, to tell whether a process rotated and saved it.
func refreshToken(t *testing.T, cfg config.Config) string {
	t.Helper()
	s, err := store(t, cfg).Load()
	if err != nil {
		t.Fatalf("load the stored session: %v", err)
	}
	clear(s.KeyPassphrase)
	return s.RefreshToken
}

// process runs one Mail server process for the length of a subtest: it starts the server as
// deployed, waits for its startup (index build included), hands it to fn and stops it when the
// subtest ends. Server processes and the inspector never overlap, so only one holder of the
// session refreshes it at a time. A failed step stops the test; the cleanup still runs.
func process(t *testing.T, e env, name string, fn func(t *testing.T, h *testkit.Harness, cs *mcp.ClientSession)) {
	t.Helper()
	step(t, name, func(t *testing.T) {
		h := testkit.ServeProton(t, e.cfg)
		if err := h.WaitStartupWithin(t, startupWait); err != nil {
			t.Fatalf("startup: %v", err)
		}
		t.Cleanup(func() {
			for _, s := range []string{e.cfg.PrimaryAddress, e.cfg.DraftSecret, e.subject} {
				if s != "" && strings.Contains(h.AuditLog(), s) {
					t.Errorf("audit stream contains a redacted value (%d characters)", len(s))
				}
			}
		})
		fn(t, h, h.Connect(t))
	})
}

// inspect opens a direct Proton session from the store for the length of a subtest and hands
// it to fn. It restores (and so rotates) the stored session like a server process does.
func inspect(t *testing.T, e env, name string, fn func(t *testing.T, ctx context.Context, a *protonapi.Account)) {
	t.Helper()
	step(t, name, func(t *testing.T) {
		a := inspector(t, e)
		defer a.Close()
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		defer cancel()
		fn(t, ctx, a)
	})
}

func inspector(t *testing.T, e env) *protonapi.Account {
	return protonapi.New(protonapi.Options{AppVersion: protonapi.AppVersion(mcpserver.Version), Store: store(t, e.cfg)})
}

// step runs fn as a subtest and stops the test if it failed: later steps build on it.
func step(t *testing.T, name string, fn func(t *testing.T)) {
	t.Helper()
	if !t.Run(name, fn) {
		t.FailNow()
	}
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

// ready waits until mailbox_status reports access ok.
func ready(t *testing.T, h *testkit.Harness, cs *mcp.ClientSession) status {
	t.Helper()
	var st status
	deadline := time.Now().Add(callTimeout)
	for {
		call(t, h, cs, "mailbox_status", nil, &st)
		if st.Access == "ok" {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("mailbox_status access = %q, want ok", st.Access)
		}
		time.Sleep(2 * time.Second)
	}
}

// ourDrafts returns the drafts in Proton, Trash left out, whose ExternalID verifies as the
// marker of one of ids, keyed by draft ID.
func ourDrafts(t *testing.T, ctx context.Context, e env, a *protonapi.Account, ids []string) map[string][]proton.Message {
	t.Helper()
	ms, err := a.Find(ctx, gpa.MessageFilter{LabelID: proton.AllDraftsLabel})
	if err != nil {
		t.Fatalf("list drafts: %v", err)
	}
	out := map[string][]proton.Message{}
	for _, m := range ms {
		mk, err := e.codec.Verify(m.ExternalID)
		if err != nil || !slices.Contains(ids, mk.ID) || slices.Contains(m.LabelIDs, proton.TrashLabel) {
			continue
		}
		out[mk.ID] = append(out[mk.ID], m)
	}
	return out
}

// one returns the single draft of id, failing unless exactly one carries its marker.
func one(t *testing.T, found map[string][]proton.Message, id, what string) proton.Message {
	t.Helper()
	if n := len(found[id]); n != 1 {
		t.Fatalf("%d drafts in Proton carry the %s's marker, want 1", n, what)
	}
	return found[id][0]
}

// runID makes test content unique to this run.
func runID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

// lf is s with CRLF line endings turned into LF and trailing space and newlines dropped.
func lf(s string) string {
	return strings.TrimRight(strings.ReplaceAll(s, "\r\n", "\n"), " \t\n")
}

type threadSummary struct {
	ThreadID     string `json:"thread_id"`
	Subject      string `json:"subject"`
	MessageCount int    `json:"message_count"`
}

type threadList struct {
	Threads []threadSummary `json:"threads"`
}

type threadMessage struct {
	MessageID   string `json:"message_id"`
	Direction   string `json:"direction"`
	Unread      bool   `json:"unread"`
	Attachments []any  `json:"attachments"`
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
	Access       string   `json:"access"`
	TriageLabels []string `json:"triage_labels"`
}
