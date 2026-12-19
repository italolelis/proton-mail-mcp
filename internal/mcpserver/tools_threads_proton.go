package mcpserver

import (
	"context"
	"errors"
	"net/mail"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/audit"
	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/sanitize"
	"github.com/italolelis/proton-mail-mcp/internal/threadindex"
)

// readIndexThread is read_thread on the Proton backend: the index finds the conversation, and
// each body is fetched and decrypted only now. Any ID the index does not know, an ID of the
// header-based design included, is "thread not found".
func readIndexThread(ctx context.Context, x *threadindex.Index, id string) (*mcp.CallToolResult, readThreadOut, error) {
	t, err := x.Find(ctx, id)
	if err != nil {
		return nil, readThreadOut{}, mailboxError(ctx, err)
	}
	audit.SetThreadID(ctx, t.ID)

	out := readThreadOut{ThreadID: t.ID, Subject: untrustedLine(t.Subject()), Note: threadUntrustedNote}
	for _, m := range t.Messages {
		body := sanitize.Rendered{Text: "[message no longer in the mailbox]"}
		full, err := x.FetchMessage(ctx, m.ID)
		switch {
		case errors.Is(err, proton.ErrNotFound):
		case err != nil:
			return nil, readThreadOut{}, mailboxError(ctx, err)
		default:
			body = sanitize.RenderText(full.MIMEType, full.Body)
		}
		out.Messages = append(out.Messages, indexMessageOut(m, body))
	}
	return nil, out, nil
}

// indexMessageOut describes one message of an index Thread. Its metadata comes from the index,
// so its unread state is the one listing showed.
func indexMessageOut(m threadindex.Message, body sanitize.Rendered) threadMessageOut {
	o := threadMessageOut{
		MessageID:     untrustedLine(m.ExternalID),
		Direction:     "received",
		From:          untrustedLine(m.From.Address),
		FromName:      untrustedLine(m.From.Name),
		ReplyTo:       mailAddressList(m.ReplyTo),
		To:            mailAddressList(m.To),
		Cc:            mailAddressList(m.CC),
		Subject:       untrustedLine(m.Subject),
		Date:          m.Time.UTC(),
		Unread:        m.Unread,
		Body:          body.Text,
		BodyTruncated: body.Truncated,
		Attachments:   []threadAttachmentOut{},
	}
	if m.Sent {
		o.Direction = "sent"
	}
	return o
}

func mailAddressList(list []mail.Address) []string {
	out := []string{}
	for _, a := range list {
		out = append(out, untrustedLine(a.Address))
	}
	return out
}
