package protonapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"time"

	gpa "github.com/ProtonMail/go-proton-api"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
)

// MessagePage implements proton.Account.
func (a *Account) MessagePage(ctx context.Context, page, size int) ([]proton.Message, error) {
	ctx, conv := withConversations(ctx)
	var out []proton.Message
	err := a.do(ctx, func(ctx context.Context, l *live) error {
		ms, err := l.client.GetMessageMetadataPage(ctx, page, size, gpa.MessageFilter{Desc: true})
		for _, m := range ms {
			out = append(out, toMessage(m, conv))
		}
		return err
	})
	return out, err
}

// Message implements proton.Account.
func (a *Account) Message(ctx context.Context, id string) (proton.Message, error) {
	ctx, conv := withConversations(ctx)
	var out proton.Message
	err := a.do(ctx, func(ctx context.Context, l *live) error {
		m, err := l.client.GetMessage(ctx, id)
		out = toMessage(m.MessageMetadata, conv)
		return missing(err)
	})
	return out, err
}

// FetchMessage implements proton.Account.
func (a *Account) FetchMessage(ctx context.Context, id string) (proton.FullMessage, error) {
	ctx, conv := withConversations(ctx)
	var out proton.FullMessage
	err := a.do(ctx, func(ctx context.Context, l *live) error {
		m, err := l.client.GetMessage(ctx, id)
		if err != nil {
			return missing(err)
		}
		kr, ok := l.addrKRs[m.AddressID]
		if !ok {
			return fmt.Errorf("no unlocked key for the address of message %s", id)
		}
		body, err := m.Decrypt(kr)
		if err != nil {
			return fmt.Errorf("decrypt message %s: %w", id, err)
		}
		mimeType, text, err := textBody(string(m.MIMEType), body)
		if err != nil {
			return fmt.Errorf("read the body of message %s: %w", id, err)
		}
		out = proton.FullMessage{
			Message: toMessage(m.MessageMetadata, conv), MIMEType: mimeType, Body: text,
			Attachments: attachments(m.Attachments),
		}
		return nil
	})
	return out, err
}

// missing turns Proton's answer to a request for a message it does not have into
// proton.ErrNotFound.
func missing(err error) error {
	var apiErr *gpa.APIError
	if errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusUnprocessableEntity) {
		return fmt.Errorf("%w: %w", proton.ErrNotFound, err)
	}
	return err
}

func toMessage(m gpa.MessageMetadata, conv *conversations) proton.Message {
	return proton.Message{
		ID:             m.ID,
		ConversationID: conv.of(m.ID),
		AddressID:      m.AddressID,
		LabelIDs:       m.LabelIDs,
		ExternalID:     m.ExternalID,
		Subject:        m.Subject,
		From:           deref(m.Sender),
		To:             addresses(m.ToList),
		CC:             addresses(m.CCList),
		BCC:            addresses(m.BCCList),
		ReplyTo:        addresses(m.ReplyTos),
		Time:           time.Unix(m.Time, 0).UTC(),
		Unread:         bool(m.Unread),
		Draft:          m.IsDraft(),
		Sent:           m.Flags.Has(gpa.MessageFlagSent),
	}
}

func deref(a *mail.Address) mail.Address {
	if a == nil {
		return mail.Address{}
	}
	return *a
}

func addresses(as []*mail.Address) []mail.Address {
	var out []mail.Address
	for _, a := range as {
		if a != nil {
			out = append(out, *a)
		}
	}
	return out
}

// attachments is the metadata of a message's attachments as Proton lists them.
func attachments(as []gpa.Attachment) []proton.Attachment {
	out := make([]proton.Attachment, 0, len(as))
	for _, a := range as {
		out = append(out, proton.Attachment{
			Name: a.Name, MIMEType: string(a.MIMEType), Size: a.Size, Inline: a.Disposition == gpa.InlineDisposition,
		})
	}
	return out
}
