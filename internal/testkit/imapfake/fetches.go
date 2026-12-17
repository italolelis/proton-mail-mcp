package imapfake

import (
	"sync"
	"sync/atomic"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
)

// bodyFetches counts, per fake, FETCH commands that asked for more than header fields.
var bodyFetches sync.Map // *Fake -> *atomic.Int64

func (f *Fake) bodyCounter() *atomic.Int64 {
	c, _ := bodyFetches.LoadOrStore(f, new(atomic.Int64))
	return c.(*atomic.Int64)
}

// BodyFetches is how many FETCH commands so far asked for message content beyond header
// fields: a whole message, a body part, its text or a binary section. The fake's own
// inspection helpers count too.
func (f *Fake) BodyFetches() int64 { return f.bodyCounter().Load() }

// Fetch records content fetches before serving the command.
func (s *session) Fetch(w *imapserver.FetchWriter, numSet imap.NumSet, options *imap.FetchOptions) error {
	if fetchesContent(options) {
		s.fake.bodyCounter().Add(1)
	}
	return s.UserSession.Fetch(w, numSet, options)
}

func fetchesContent(o *imap.FetchOptions) bool {
	if len(o.BinarySection) > 0 || len(o.BinarySectionSize) > 0 || o.BodyStructure != nil {
		return true
	}
	for _, b := range o.BodySection {
		if b.Specifier != imap.PartSpecifierHeader || len(b.Part) > 0 {
			return true
		}
	}
	return false
}
