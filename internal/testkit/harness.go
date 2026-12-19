// Package testkit runs the Mail server end to end for tests: the real HTTP handler on an
// httptest server, a Bridge-like IMAP fake behind it, an MCP client with a bearer token, and a
// captured audit stream. Tests drive it only through the public MCP and HTTP surface.
package testkit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/app"
	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/imapfake"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/protonfake"
)

// Token is the bearer token the harness configures and its default client presents.
const Token = "test-bearer-token-0123456789abcdef"

// DraftSecret is the draft marker secret the harness configures.
const DraftSecret = "test-draft-secret-0123456789abcdef"

// Addresses the harness configures as the mailbox owner's trusted identities.
const (
	PrimaryAddress = "owner@example.test"
	AliasAddress   = "alias@example.test"
)

// Harness is one running Mail server wired to one IMAP fake, or on the Proton backend to one
// in-memory Proton account.
type Harness struct {
	// IMAP is the Bridge fake; nil on the Proton backend.
	IMAP *imapfake.Fake
	// Proton is the in-memory Proton account; nil on the Bridge backend.
	Proton *protonfake.Fake
	URL    string
	Config config.Config
	audit  *syncBuffer
	// startup reports the served app's background startup on the Proton backend.
	startup *startupRun
	// appOpts wire every app the harness starts, restarts included.
	appOpts []app.Option
}

// Start runs the Mail server against a fresh IMAP fake. Options adjust the configuration
// before the server starts.
func Start(t testing.TB, opts ...func(*config.Config)) *Harness {
	t.Helper()
	fake := imapfake.Start(t)
	cfg := config.Config{
		Token: Token,
		Bridge: config.Bridge{
			Addr:               fake.Addr(),
			Username:           fake.Username(),
			Password:           fake.Password(),
			InsecureSkipVerify: true,
		},
		PrimaryAddress:   PrimaryAddress,
		AllowedAddresses: []string{PrimaryAddress, AliasAddress},
		Limits:           config.DefaultLimits(),
		DraftSecret:      DraftSecret,
		DraftReplacement: true,
	}
	for _, o := range opts {
		o(&cfg)
	}
	h := Serve(t, cfg)
	h.IMAP = fake
	return h
}

// Serve runs the Mail server with cfg against whatever Bridge cfg names, such as a live Bridge
// in the opt-in integration suite. Each call is a separate server process with its own audit
// stream, so calling it again with the same cfg is a restart. IMAP is nil.
func Serve(t testing.TB, cfg config.Config) *Harness {
	t.Helper()
	h, _ := serve(t, cfg)
	return h
}

func serve(t testing.TB, cfg config.Config, opts ...app.Option) (*Harness, *app.App) {
	t.Helper()
	buf := &syncBuffer{}
	a, err := app.New(cfg, buf, opts...)
	if err != nil {
		t.Fatalf("testkit: app.New: %v", err)
	}
	ts := httptest.NewServer(a.Handler)
	t.Cleanup(func() {
		ts.CloseClientConnections()
		ts.Close()
		a.Close()
	})
	return &Harness{URL: ts.URL, Config: cfg, audit: buf, appOpts: opts}, a
}

// Connect opens an MCP session with the configured bearer token.
func (h *Harness) Connect(t testing.TB) *mcp.ClientSession {
	t.Helper()
	cs, err := h.ConnectWithToken(h.Config.Token)
	if err != nil {
		t.Fatalf("testkit: connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// ConnectWithToken tries to open an MCP session presenting token; an empty token sends no
// Authorization header.
func (h *Harness) ConnectWithToken(token string) (*mcp.ClientSession, error) {
	c := mcp.NewClient(&mcp.Implementation{Name: "testkit", Version: "1"}, nil)
	return c.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   h.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{token}},
		MaxRetries: -1,
	}, nil)
}

// Call calls a tool and fails the test on a protocol error. Tool errors come back as a result
// with IsError set.
func (h *Harness) Call(t testing.TB, cs *mcp.ClientSession, tool string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("testkit: call %s: %v", tool, err)
	}
	return res
}

// Structured decodes a tool result's structured content into out.
func Structured(t testing.TB, res *mcp.CallToolResult, out any) {
	t.Helper()
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("testkit: marshal structured content: %v", err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("testkit: decode structured content %s: %v", raw, err)
	}
}

// Text joins a tool result's text content.
func Text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

// Get performs an unauthenticated GET and returns the status code and body.
func (h *Harness) Get(t testing.TB, path string) (int, []byte) {
	t.Helper()
	resp, err := http.Get(h.URL + path)
	if err != nil {
		t.Fatalf("testkit: GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("testkit: read %s: %v", path, err)
	}
	return resp.StatusCode, body
}

// AuditLog is everything the server wrote to its audit stream so far.
func (h *Harness) AuditLog() string { return h.audit.String() }

// AuditRecords parses the audit stream as one JSON object per line.
func (h *Harness) AuditRecords(t testing.TB) []map[string]any {
	t.Helper()
	var out []map[string]any
	sc := bufio.NewScanner(strings.NewReader(h.audit.String()))
	for sc.Scan() {
		line := sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatalf("testkit: audit line is not JSON: %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b.token != "" {
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return http.DefaultTransport.RoundTrip(r)
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}
