package mcpserver

import (
	"context"
	"errors"

	"github.com/italolelis/proton-mail-mcp/internal/audit"
	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/threadindex"
)

// mailboxError ends a call with the errors every tool shares: an unknown Thread ID, an
// unusable mailbox, or any other backend failure. It never exposes the error's own text.
func mailboxError(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, threadindex.ErrNotFound):
		return toolError(ctx, audit.NotFound, threadindex.ErrNotFound.Error())
	case errors.Is(err, proton.ErrSignInNeeded):
		return toolError(ctx, audit.BackendUnavailable, "Proton sign-in needed; check mailbox_status")
	case errors.Is(err, threadindex.ErrBuilding):
		return toolError(ctx, audit.BackendUnavailable, "the mailbox index is still being built; check mailbox_status")
	case errors.Is(err, proton.ErrUnavailable):
		return toolError(ctx, audit.BackendUnavailable, "mailbox unavailable; check mailbox_status")
	default:
		return toolError(ctx, audit.BackendError, "mailbox operation failed")
	}
}
