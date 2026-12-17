package imapfake

import (
	"sync"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
)

// refused holds each fake's refused write commands, by name ("append-drafts", "move").
var refused sync.Map // refusal -> bool

type refusal struct {
	fake *Fake
	cmd  string
}

func (f *Fake) refuse(cmd string, on bool) {
	if on {
		refused.Store(refusal{f, cmd}, true)
	} else {
		refused.Delete(refusal{f, cmd})
	}
}

func (f *Fake) refuses(cmd string) bool {
	_, ok := refused.Load(refusal{f, cmd})
	return ok
}

// errRefused is the NO Bridge answers when Proton refuses or cannot take a write.
var errRefused = &imap.Error{Type: imap.StatusResponseTypeNo, Text: "upstream refused the write"}

// RefuseDraftAppends makes every APPEND to Drafts fail with NO while on, as Bridge does when
// Proton refuses or cannot be reached.
func (f *Fake) RefuseDraftAppends(on bool) { f.refuse("append-drafts", on) }

// RefuseMoves makes every MOVE fail with NO while on.
func (f *Fake) RefuseMoves(on bool) { f.refuse("move", on) }

// StopRewritingDraftSender undoes RewriteDraftSender.
func (f *Fake) StopRewritingDraftSender() { draftSenders.Delete(f) }

// Move moves messages unless RefuseMoves is on.
func (s *session) Move(w *imapserver.MoveWriter, numSet imap.NumSet, dest string) error {
	if s.fake.refuses("move") {
		return errRefused
	}
	return s.UserSession.Move(w, numSet, dest)
}
