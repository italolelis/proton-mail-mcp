package imapfake

import (
	"bytes"
	"io"
	"sync"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-message/mail"
)

// draftSenders holds each fake's forced draft sender. It lives here rather than in Fake so
// draft behaviour stays in this file.
var draftSenders sync.Map // *Fake -> string

// RewriteDraftSender makes every later APPEND to Drafts store addr as the From address, as Bridge
// does when it cannot send as the requested address.
func (f *Fake) RewriteDraftSender(addr string) { draftSenders.Store(f, addr) }

// Append stores a message, applying RewriteDraftSender to Drafts.
func (s *session) Append(mailbox string, r imap.LiteralReader, options *imap.AppendOptions) (*imap.AppendData, error) {
	addr, ok := draftSenders.Load(s.fake)
	if !ok || mailbox != "Drafts" {
		return s.UserSession.Append(mailbox, r, options)
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	mr, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	h := mr.Header
	h.SetAddressList("From", []*mail.Address{{Address: addr.(string)}})
	var buf bytes.Buffer
	w, err := mail.CreateSingleInlineWriter(&buf, h)
	if err != nil {
		return nil, err
	}
	p, err := mr.NextPart()
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(w, p.Body); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return s.UserSession.Append(mailbox, bytesLiteral{bytes.NewReader(buf.Bytes())}, options)
}

type bytesLiteral struct{ *bytes.Reader }

func (l bytesLiteral) Size() int64 { return l.Reader.Size() }
