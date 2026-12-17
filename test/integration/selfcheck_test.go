//go:build integration

package integration

import (
	"os"
	"testing"

	"github.com/italolelis/proton-mail-mcp/internal/testkit/imapfake"
)

// TestSuiteSelfCheckAgainstTheIMAPFake runs the live scenarios against the Bridge-like IMAP fake
// when no live Bridge is configured, so a routine `go test -tags integration` proves the suite
// itself works. It says nothing about Bridge; the live run does.
func TestSuiteSelfCheckAgainstTheIMAPFake(t *testing.T) {
	if os.Getenv("MAIL_MCP_BRIDGE_IT") == "1" {
		t.Skip("a live Bridge is configured; the scenarios run against it")
	}
	f := imapfake.Start(t)
	t.Setenv("MAIL_MCP_BRIDGE_IT", "1")
	t.Setenv("MAIL_MCP_TOKEN", "test-bearer-token-0123456789abcdef")
	t.Setenv("MAIL_MCP_BRIDGE_ADDR", f.Addr())
	t.Setenv("MAIL_MCP_BRIDGE_USERNAME", f.Username())
	t.Setenv("MAIL_MCP_BRIDGE_PASSWORD", f.Password())
	t.Setenv("MAIL_MCP_PRIMARY_ADDRESS", "owner@example.test")
	t.Setenv("MAIL_MCP_ALLOWED_ADDRESSES", "alias@example.test")
	t.Setenv("MAIL_MCP_DRAFT_SECRET", "test-draft-secret-0123456789abcdef")
	t.Run("status", TestBridgeStatusHealthAndAuthentication)
	t.Run("threads", TestBridgeThreadsAcrossFoldersFilteringSafeReadsAndLabels)
	t.Run("new", TestBridgeNewDraftOwnershipAfterRestartAndReplacement)
	t.Run("reply", TestBridgeReplyDraftRoundTripAfterRestart)
}
