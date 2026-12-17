package imapfake

import "github.com/emersion/go-imap/v2"

// Seen reports whether the message with uid in mailbox has the \Seen flag. The check itself
// cannot change flags.
func (f *Fake) Seen(mailbox string, uid imap.UID) bool {
	f.t.Helper()
	for _, m := range f.Messages(f.t, mailbox) {
		if m.UID == uid {
			return m.HasFlag(imap.FlagSeen)
		}
	}
	f.t.Fatalf("imapfake: no message %d in %s", uid, mailbox)
	return false
}
