package app_test

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

func TestClientWithoutValidTokenCannotInitialize(t *testing.T) {
	h := testkit.Start(t)
	for name, token := range map[string]string{
		"missing token": "",
		"wrong token":   "not-the-token",
		"token prefix":  testkit.Token[:10],
	} {
		t.Run(name, func(t *testing.T) {
			cs, err := h.ConnectWithToken(token)
			if err == nil {
				_ = cs.Close()
				t.Fatal("session initialized without a valid bearer token")
			}
		})
	}
}

func TestRawRequestsWithoutValidTokenAreRejected(t *testing.T) {
	h := testkit.Start(t)
	bodies := map[string]string{
		"initialize": `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`,
		"tools/list": `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		"tools/call": `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"mailbox_status","arguments":{}}}`,
	}
	for method, body := range bodies {
		for _, header := range []string{"", "Bearer wrong", "Basic " + testkit.Token, testkit.Token} {
			req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, h.URL+"/mcp", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			if header != "" {
				req.Header.Set("Authorization", header)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("%s with Authorization %q: status %d, want 401", method, header, resp.StatusCode)
			}
		}
	}
}

func TestAuthenticatedClientDiscoversOnlyTheMailboxTools(t *testing.T) {
	h := testkit.Start(t)
	cs := h.Connect(t)

	res, err := cs.ListTools(context.Background(), &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	if !slices.Contains(names, "mailbox_status") {
		t.Fatalf("tools %v do not include mailbox_status", names)
	}
	for _, forbidden := range []string{"send", "delete", "move", "send_message", "delete_message"} {
		if slices.Contains(names, forbidden) {
			t.Errorf("tool registry exposes %q", forbidden)
		}
	}
}
