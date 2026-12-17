package imapfake

import (
	"sync"

	"github.com/emersion/go-imap/v2"
)

// copyFailures holds each fake's COPY failure plan. It lives here rather than in Fake so copy
// behaviour stays in this file.
var copyFailures sync.Map // *Fake -> *copyPlan

type copyPlan struct {
	mu    sync.Mutex
	allow int
}

// FailCopiesAfter lets the next n COPY commands succeed and refuses every later one with NO,
// as Bridge does when Proton rejects or cannot be reached for a label change. ClearCopyFailures
// undoes it.
func (f *Fake) FailCopiesAfter(n int) { copyFailures.Store(f, &copyPlan{allow: n}) }

// ClearCopyFailures lets every COPY succeed again.
func (f *Fake) ClearCopyFailures() { copyFailures.Delete(f) }

// Copy applies FailCopiesAfter.
func (s *session) Copy(numSet imap.NumSet, dest string) (*imap.CopyData, error) {
	if v, ok := copyFailures.Load(s.fake); ok {
		p := v.(*copyPlan)
		p.mu.Lock()
		refuse := p.allow <= 0
		p.allow--
		p.mu.Unlock()
		if refuse {
			return nil, &imap.Error{Type: imap.StatusResponseTypeNo, Text: "label change failed"}
		}
	}
	return s.UserSession.Copy(numSet, dest)
}
