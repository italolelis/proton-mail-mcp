package mcpserver

import (
	"context"
	"errors"

	"github.com/italolelis/proton-mail-mcp/internal/audit"
	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
	"github.com/italolelis/proton-mail-mcp/internal/threads"
)

// mailboxError ends a call with the errors every tool shares: a bad or unknown Thread ID, an
// unusable mailbox, or any other backend failure. It never exposes the error's own text.
func mailboxError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, threads.ErrInvalidID):
		return toolError(ctx, audit.InvalidInput, threads.ErrInvalidID.Error())
	case errors.Is(err, threads.ErrNotFound):
		return toolError(ctx, audit.NotFound, threads.ErrNotFound.Error())
	case errors.Is(err, mailbox.ErrUnavailable), errors.Is(err, mailbox.ErrAuth):
		return toolError(ctx, audit.BackendUnavailable, "mailbox unavailable; check mailbox_status")
	default:
		return toolError(ctx, audit.BackendError, "mailbox operation failed")
	}
}
