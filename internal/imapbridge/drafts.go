package imapbridge

import (
	"context"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
)

var _ mailbox.DraftStore = (*Client)(nil)

// AppendDraft appends raw to Bridge's Drafts mailbox with the \Draft flag. Bridge turns the
// APPEND into a Proton draft; it never sends.
func (c *Client) AppendDraft(ctx context.Context, raw []byte) error {
	return c.do(ctx, func(conn *imapclient.Client) error {
		cmd := conn.Append(mailbox.DraftsMailbox, int64(len(raw)), &imap.AppendOptions{
			Flags: []imap.Flag{imap.FlagDraft, imap.FlagSeen},
		})
		if _, err := cmd.Write(raw); err != nil {
			_ = cmd.Close()
			return err
		}
		if err := cmd.Close(); err != nil {
			return err
		}
		_, err := cmd.Wait()
		return err
	})
}

// FindDrafts searches Drafts by Message-ID header and fetches the matches' headers and flags
// with BODY.PEEK, so read state is untouched.
func (c *Client) FindDrafts(ctx context.Context, fragment string) ([]mailbox.StoredDraft, error) {
	var out []mailbox.StoredDraft
	err := c.do(ctx, func(conn *imapclient.Client) error {
		if _, err := conn.Select(mailbox.DraftsMailbox, &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
			return err
		}
		found, err := conn.UIDSearch(&imap.SearchCriteria{
			Header: []imap.SearchCriteriaHeaderField{{Key: "Message-Id", Value: fragment}},
		}, nil).Wait()
		if err != nil {
			return err
		}
		uids := found.AllUIDs()
		if len(uids) == 0 {
			return nil
		}
		section := &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, Peek: true}
		msgs, err := conn.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{
			UID: true, Flags: true, BodySection: []*imap.FetchItemBodySection{section},
		}).Collect()
		if err != nil {
			return err
		}
		for _, m := range msgs {
			d := mailbox.StoredDraft{UID: uint32(m.UID), Header: m.FindBodySection(section)}
			for _, f := range m.Flags {
				d.Flags = append(d.Flags, string(f))
			}
			out = append(out, d)
		}
		return nil
	})
	return out, err
}

// TrashDrafts moves items from Drafts to Trash with MOVE, which Bridge turns into a Proton
// move to Trash; nothing is expunged or deleted for good.
func (c *Client) TrashDrafts(ctx context.Context, uids []uint32) error {
	if len(uids) == 0 {
		return nil
	}
	set := make([]imap.UID, 0, len(uids))
	for _, u := range uids {
		set = append(set, imap.UID(u))
	}
	return c.do(ctx, func(conn *imapclient.Client) error {
		if _, err := conn.Select(mailbox.DraftsMailbox, nil).Wait(); err != nil {
			return err
		}
		_, err := conn.Move(imap.UIDSetNum(set...), mailbox.TrashMailbox).Wait()
		return err
	})
}
