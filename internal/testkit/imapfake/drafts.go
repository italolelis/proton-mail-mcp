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

// draftReplyHeadersDropped holds the fakes that drop reply headers from drafts.
var draftReplyHeadersDropped sync.Map // *Fake -> bool

// DropDraftReplyHeaders makes every later APPEND to Drafts store the draft without In-Reply-To
// and References, as stock Bridge does: it forwards neither to Proton.
func (f *Fake) DropDraftReplyHeaders() { draftReplyHeadersDropped.Store(f, true) }

// Append stores a message, applying RefuseDraftAppends, RewriteDraftSender and
// DropDraftReplyHeaders to Drafts.
func (s *session) Append(mailbox string, r imap.LiteralReader, options *imap.AppendOptions) (*imap.AppendData, error) {
	if mailbox == "Drafts" && s.fake.refuses("append-drafts") {
		return nil, errRefused
	}
	addr, rewrite := draftSenders.Load(s.fake)
	_, drop := draftReplyHeadersDropped.Load(s.fake)
	if (!rewrite && !drop) || mailbox != "Drafts" {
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
	if rewrite {
		h.SetAddressList("From", []*mail.Address{{Address: addr.(string)}})
	}
	if drop {
		h.Del("In-Reply-To")
		h.Del("References")
	}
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
