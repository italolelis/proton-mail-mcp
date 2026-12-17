package imapbridge

import (
	"context"

	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
)

// Folders lists every mailbox Bridge exposes.
func (c *Client) Folders(ctx context.Context) ([]mailbox.Folder, error) {
	var out []mailbox.Folder
	err := c.do(ctx, func(conn *imapclient.Client) error {
		lists, err := conn.List("", "*", nil).Collect()
		if err != nil {
			return err
		}
		out = make([]mailbox.Folder, 0, len(lists))
		for _, l := range lists {
			f := mailbox.Folder{Name: l.Mailbox}
			for _, a := range l.Attrs {
				f.Attrs = append(f.Attrs, string(a))
			}
			out = append(out, f)
		}
		return nil
	})
	return out, err
}
