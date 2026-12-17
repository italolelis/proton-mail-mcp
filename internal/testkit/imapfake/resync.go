package imapfake

import (
	"bytes"
	"slices"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
)

// resyncPlans holds each fake's pending resyncs, by mailbox. It lives here rather than in Fake
// so resync behaviour stays in this file.
var resyncPlans sync.Map // resyncKey -> bool

type resyncKey struct {
	fake    *Fake
	mailbox string
}

// Resync renumbers a mailbox as Bridge does after a resync: the mailbox gets a new UIDVALIDITY
// and its messages new UIDs, assigned in reverse of their old order, so an old UID names a
// different message or none. Contents and flags are kept.
func (f *Fake) Resync(mailbox string) {
	f.t.Helper()
	msgs := f.Messages(f.t, mailbox)
	if err := f.user.Delete(mailbox); err != nil {
		f.t.Errorf("imapfake: resync delete %s: %v", mailbox, err)
		return
	}
	if err := f.user.Create(mailbox, nil); err != nil {
		f.t.Errorf("imapfake: resync create %s: %v", mailbox, err)
		return
	}
	for _, m := range slices.Backward(msgs) {
		flags := slices.DeleteFunc(slices.Clone(m.Flags), func(fl imap.Flag) bool { return fl == `\Recent` })
		if _, err := f.user.Append(mailbox, bytesLiteral{bytes.NewReader(m.Raw)}, &imap.AppendOptions{Flags: flags, Time: time.Now()}); err != nil {
			f.t.Errorf("imapfake: resync append to %s: %v", mailbox, err)
		}
	}
}

// ResyncBeforeNextWrite makes the next read-write SELECT of mailbox resync it first (see
// Resync), as if Bridge resynced between the Mail server's read and its write.
func (f *Fake) ResyncBeforeNextWrite(mailbox string) { resyncPlans.Store(resyncKey{f, mailbox}, true) }

// Select applies ResyncBeforeNextWrite.
func (s *session) Select(name string, options *imap.SelectOptions) (*imap.SelectData, error) {
	if options == nil || !options.ReadOnly {
		if _, ok := resyncPlans.LoadAndDelete(resyncKey{s.fake, name}); ok {
			s.fake.Resync(name)
		}
	}
	return s.UserSession.Select(name, options)
}
