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

// FindDrafts searches Drafts by Message-ID header and fetches the matches' flags and messages,
// up to mailbox.MaxStoredDraftBytes, with BODY.PEEK, so read state is untouched.
func (c *Client) FindDrafts(ctx context.Context, fragment string) ([]mailbox.StoredDraft, error) {
	var out []mailbox.StoredDraft
	err := c.do(ctx, func(conn *imapclient.Client) error {
		sel, err := conn.Select(mailbox.DraftsMailbox, &imap.SelectOptions{ReadOnly: true}).Wait()
		if err != nil {
			return err
		}
		uids, err := searchMessageID(conn, fragment, nil)
		if err != nil {
			return err
		}
		if len(uids) == 0 {
			return nil
		}
		section := &imap.FetchItemBodySection{Peek: true, Partial: &imap.SectionPartial{Size: mailbox.MaxStoredDraftBytes}}
		msgs, err := conn.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{
			UID: true, Flags: true, BodySection: []*imap.FetchItemBodySection{section},
		}).Collect()
		if err != nil {
			return err
		}
		for _, m := range msgs {
			d := mailbox.StoredDraft{UID: uint32(m.UID), UIDValidity: sel.UIDValidity, Message: m.FindBodySection(section)}
			for _, f := range m.Flags {
				d.Flags = append(d.Flags, string(f))
			}
			out = append(out, d)
		}
		return nil
	})
	return out, err
}

// TrashDrafts moves the selected items from Drafts to Trash with MOVE, which Bridge turns into a
// Proton move to Trash; nothing is expunged or deleted for good. On the same connection as the
// MOVE it checks Drafts' UIDVALIDITY and searches the selected UIDs for sel.Fragment again, so a
// UID read earlier can never move an item that does not carry the fragment.
func (c *Client) TrashDrafts(ctx context.Context, sel mailbox.DraftSelection) error {
	if len(sel.UIDs) == 0 {
		return nil
	}
	return c.do(ctx, func(conn *imapclient.Client) error {
		data, err := conn.Select(mailbox.DraftsMailbox, nil).Wait()
		if err != nil {
			return err
		}
		if data.UIDValidity != sel.UIDValidity {
			return mailbox.ErrRenumbered
		}
		owned, err := searchMessageID(conn, sel.Fragment, sel.UIDs)
		if err != nil || len(owned) == 0 {
			return err
		}
		_, err = conn.Move(imap.UIDSetNum(owned...), mailbox.TrashMailbox).Wait()
		return err
	})
}

// searchMessageID runs UID SEARCH in the selected mailbox for messages whose Message-ID contains
// fragment, limited to within when it is not nil.
func searchMessageID(conn *imapclient.Client, fragment string, within []uint32) ([]imap.UID, error) {
	crit := &imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: "Message-Id", Value: fragment}}}
	if within != nil {
		crit.UID = []imap.UIDSet{uidSet(within)}
	}
	found, err := conn.UIDSearch(crit, nil).Wait()
	if err != nil {
		return nil, err
	}
	return found.AllUIDs(), nil
}
