package imapbridge

import (
	"context"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
)

// fetchChunk bounds the UIDs fetched by one FETCH command.
const fetchChunk = 200

var _ mailbox.MessageReader = (*Client)(nil)

// Search runs UID SEARCH in folder, opened read-only. Bridge has no ESEARCH, so no search
// options are sent.
func (c *Client) Search(ctx context.Context, folder string, crit mailbox.Criteria) ([]uint32, error) {
	var out []uint32
	err := c.do(ctx, func(conn *imapclient.Client) error {
		if err := examine(conn, folder); err != nil {
			return err
		}
		sd, err := conn.UIDSearch(searchCriteria(crit), nil).Wait()
		if err != nil {
			return err
		}
		for _, u := range sd.AllUIDs() {
			out = append(out, uint32(u))
		}
		return nil
	})
	return out, err
}

// FetchMeta fetches flags, INTERNALDATE and BODY.PEEK[HEADER.FIELDS (...)], so no flag changes.
func (c *Client) FetchMeta(ctx context.Context, folder string, uids []uint32, headerFields []string) ([]mailbox.MessageMeta, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	section := &imap.FetchItemBodySection{
		Specifier:    imap.PartSpecifierHeader,
		HeaderFields: headerFields,
		Peek:         true,
	}
	var out []mailbox.MessageMeta
	err := c.do(ctx, func(conn *imapclient.Client) error {
		sel, err := conn.Select(folder, &imap.SelectOptions{ReadOnly: true}).Wait()
		if err != nil {
			return err
		}
		out = out[:0]
		for start := 0; start < len(uids); start += fetchChunk {
			end := min(start+fetchChunk, len(uids))
			msgs, err := conn.Fetch(uidSet(uids[start:end]), &imap.FetchOptions{
				UID:          true,
				Flags:        true,
				InternalDate: true,
				BodySection:  []*imap.FetchItemBodySection{section},
			}).Collect()
			if err != nil {
				return err
			}
			for _, m := range msgs {
				meta := mailbox.MessageMeta{
					Location:     mailbox.Location{Folder: folder, UID: uint32(m.UID), UIDValidity: sel.UIDValidity},
					InternalDate: m.InternalDate,
					Header:       m.FindBodySection(section),
				}
				for _, f := range m.Flags {
					meta.Flags = append(meta.Flags, string(f))
				}
				out = append(out, meta)
			}
		}
		return nil
	})
	return out, err
}

// FetchRaw fetches BODY.PEEK[]<0.maxBytes>, so the message stays unread if it was.
func (c *Client) FetchRaw(ctx context.Context, loc mailbox.Location, maxBytes int64) ([]byte, error) {
	section := &imap.FetchItemBodySection{Peek: true, Partial: &imap.SectionPartial{Offset: 0, Size: maxBytes}}
	var out []byte
	gone := false
	err := c.do(ctx, func(conn *imapclient.Client) error {
		if err := examine(conn, loc.Folder); err != nil {
			return err
		}
		msgs, err := conn.Fetch(uidSet([]uint32{loc.UID}), &imap.FetchOptions{
			UID:         true,
			BodySection: []*imap.FetchItemBodySection{section},
		}).Collect()
		if err != nil {
			return err
		}
		if len(msgs) == 0 {
			gone = true
			return nil
		}
		out = msgs[0].FindBodySection(section)
		return nil
	})
	if err == nil && gone {
		return nil, mailbox.ErrMessageGone
	}
	return out, err
}

// examine selects folder read-only.
func examine(conn *imapclient.Client, folder string) error {
	_, err := conn.Select(folder, &imap.SelectOptions{ReadOnly: true}).Wait()
	return err
}

func uidSet(uids []uint32) imap.UIDSet {
	set := make([]imap.UID, len(uids))
	for i, u := range uids {
		set[i] = imap.UID(u)
	}
	return imap.UIDSetNum(set...)
}

func searchCriteria(c mailbox.Criteria) *imap.SearchCriteria {
	crit := &imap.SearchCriteria{}
	if len(c.AnyHeader) > 0 {
		alts := make([]imap.SearchCriteria, len(c.AnyHeader))
		for i, h := range c.AnyHeader {
			alts[i] = imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: h.Key, Value: h.Value}}}
		}
		crit.And(orAll(alts))
	}
	addHeaderCriteria(crit, c)
	return crit
}

// orAll folds alternatives into nested IMAP ORs.
func orAll(alts []imap.SearchCriteria) *imap.SearchCriteria {
	if len(alts) == 1 {
		return &alts[0]
	}
	mid := len(alts) / 2
	return &imap.SearchCriteria{Or: [][2]imap.SearchCriteria{{*orAll(alts[:mid]), *orAll(alts[mid:])}}}
}
