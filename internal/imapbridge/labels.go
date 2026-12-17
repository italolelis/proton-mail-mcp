package imapbridge

import (
	"context"
	"errors"
	"fmt"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
)

var _ mailbox.LabelWriter = (*Client)(nil)

// AddLabel runs UID COPY from loc's folder, opened read-only, into the label mailbox. Bridge
// turns a COPY into a Labels/ mailbox into "add label"; it never MOVEs, which would remove the
// message from its folder. Before copying, on the same connection, it checks the folder's
// UIDVALIDITY and searches loc.UID for messageID, so a UID read earlier cannot label another
// message.
func (c *Client) AddLabel(ctx context.Context, loc mailbox.Location, messageID, label string) error {
	gone := false
	err := c.do(ctx, func(conn *imapclient.Client) error {
		sel, err := conn.Select(loc.Folder, &imap.SelectOptions{ReadOnly: true}).Wait()
		if err != nil {
			return err
		}
		if loc.UIDValidity != 0 && sel.UIDValidity != loc.UIDValidity {
			gone = true
			return nil
		}
		if messageID != "" {
			found, err := searchMessageID(conn, messageID, []uint32{loc.UID})
			if err != nil {
				return err
			}
			if len(found) == 0 {
				gone = true
				return nil
			}
		}
		data, err := conn.Copy(uidSet([]uint32{loc.UID}), mailbox.LabelMailbox(label)).Wait()
		if err != nil {
			return err
		}
		gone = data != nil && len(data.SourceUIDs) == 0
		return nil
	})
	var imapErr *imap.Error
	switch {
	case err == nil && gone:
		return mailbox.ErrMessageGone
	case errors.As(err, &imapErr) && imapErr.Code == imap.ResponseCodeTryCreate:
		return fmt.Errorf("%w: %w", mailbox.ErrNoLabel, err)
	}
	return err
}

// CreateLabel runs CREATE for the label mailbox, which Bridge turns into a new Proton label.
// Bridge and the IMAP spec answer NO [ALREADYEXISTS] for an existing mailbox; that is success.
func (c *Client) CreateLabel(ctx context.Context, label string) error {
	err := c.do(ctx, func(conn *imapclient.Client) error {
		return conn.Create(mailbox.LabelMailbox(label), nil).Wait()
	})
	var imapErr *imap.Error
	if errors.As(err, &imapErr) && imapErr.Code == imap.ResponseCodeAlreadyExists {
		return nil
	}
	return err
}
