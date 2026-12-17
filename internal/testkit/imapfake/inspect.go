package imapfake

import (
	"crypto/tls"
	"slices"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// Flags returns the flags of the message with uid in mailbox, read over IMAP with a read-only
// session so the check itself cannot change them.
func (f *Fake) Flags(mailbox string, uid imap.UID) []imap.Flag {
	f.t.Helper()
	c, err := imapclient.DialStartTLS(f.Addr(), &imapclient.Options{TLSConfig: &tls.Config{InsecureSkipVerify: true}}) //nolint:gosec // test fake
	if err != nil {
		f.t.Fatalf("imapfake: dial: %v", err)
	}
	defer c.Close()
	if err := c.Login(f.username, f.password).Wait(); err != nil {
		f.t.Fatalf("imapfake: login: %v", err)
	}
	if _, err := c.Select(mailbox, &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		f.t.Fatalf("imapfake: examine %s: %v", mailbox, err)
	}
	msgs, err := c.Fetch(imap.UIDSetNum(uid), &imap.FetchOptions{UID: true, Flags: true}).Collect()
	if err != nil || len(msgs) != 1 {
		f.t.Fatalf("imapfake: fetch flags of %s/%d: %v (%d messages)", mailbox, uid, err, len(msgs))
	}
	return msgs[0].Flags
}

// Seen reports whether the message with uid in mailbox has the \Seen flag.
func (f *Fake) Seen(mailbox string, uid imap.UID) bool {
	f.t.Helper()
	return slices.Contains(f.Flags(mailbox, uid), imap.FlagSeen)
}
