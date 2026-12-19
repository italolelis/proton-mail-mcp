//go:build live

package protonapi

import (
	"context"
	"fmt"

	gpa "github.com/ProtonMail/go-proton-api"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
)

// This file is compiled only with the live build tag, into the opt-in live suite (test/live).
// It gives that suite what the Mail server itself must never do: look messages up by filter,
// take a label off and delete drafts, so the suite can inspect Proton and clean up after
// itself. The server binary never carries it.

// liveMaxPages bounds Find, so a broad filter cannot page through a whole mailbox.
const liveMaxPages = 20

// Find returns the messages matching f, newest first: at most liveMaxPages pages.
func (a *Account) Find(ctx context.Context, f gpa.MessageFilter) ([]proton.Message, error) {
	const size = 150
	f.Desc = true
	ctx, conv := withConversations(ctx)
	var out []proton.Message
	err := a.do(ctx, func(ctx context.Context, l *live) error {
		for page := 0; page < liveMaxPages; page++ {
			ms, err := l.client.GetMessageMetadataPage(ctx, page, size, f)
			if err != nil {
				return err
			}
			for _, m := range ms {
				out = append(out, toMessage(m, conv))
			}
			if len(ms) < size {
				return nil
			}
		}
		return nil
	})
	return out, err
}

// Unlabel takes the label labelID off every message in messageIDs.
func (a *Account) Unlabel(ctx context.Context, labelID string, messageIDs []string) error {
	return a.do(ctx, func(ctx context.Context, l *live) error {
		return l.client.UnlabelMessages(ctx, messageIDs, labelID)
	})
}

// DeleteDrafts deletes the drafts ids for good. It reads each first and deletes none if any
// is not a draft.
func (a *Account) DeleteDrafts(ctx context.Context, ids ...string) error {
	return a.do(ctx, func(ctx context.Context, l *live) error {
		for _, id := range ids {
			m, err := l.client.GetMessage(ctx, id)
			if err != nil {
				return missing(err)
			}
			if !m.IsDraft() {
				return fmt.Errorf("message %s is not a draft; nothing deleted", id)
			}
		}
		return l.client.DeleteMessage(ctx, ids...)
	})
}
