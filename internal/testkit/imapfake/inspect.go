package imapfake

import (
	"bytes"
	"crypto/tls"
	"io"
	"slices"
	"testing"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message/mail"
)

// Stored is one message as the fake holds it.
type Stored struct {
	UID   imap.UID
	Flags []imap.Flag
	Raw   []byte
}

// HasFlag reports whether the message carries flag.
func (s Stored) HasFlag(flag imap.Flag) bool { return slices.Contains(s.Flags, flag) }

func (s Stored) reader(t testing.TB) *mail.Reader {
	t.Helper()
	r, err := mail.CreateReader(bytes.NewReader(s.Raw))
	if err != nil {
		t.Fatalf("imapfake: parse message %d: %v", s.UID, err)
	}
	return r
}

// Header is the raw value of a header field.
func (s Stored) Header(t testing.TB, field string) string {
	t.Helper()
	return s.reader(t).Header.Get(field)
}

// Subject is the decoded Subject.
func (s Stored) Subject(t testing.TB) string {
	t.Helper()
	v, err := s.reader(t).Header.Subject()
	if err != nil {
		t.Fatalf("imapfake: subject: %v", err)
	}
	return v
}

// Addresses are the bare addresses of an address-list header field.
func (s Stored) Addresses(t testing.TB, field string) []string {
	t.Helper()
	list, err := s.reader(t).Header.AddressList(field)
	if err != nil {
		t.Fatalf("imapfake: %s: %v", field, err)
	}
	out := []string{}
	for _, a := range list {
		out = append(out, a.Address)
	}
	return out
}

// Body is the decoded text of the first part.
func (s Stored) Body(t testing.TB) string {
	t.Helper()
	r := s.reader(t)
	p, err := r.NextPart()
	if err != nil {
		t.Fatalf("imapfake: body: %v", err)
	}
	b, err := io.ReadAll(p.Body)
	if err != nil {
		t.Fatalf("imapfake: body: %v", err)
	}
	return string(b)
}

// Messages returns every message in a mailbox, in UID order, without changing flags.
func (f *Fake) Messages(t testing.TB, mailbox string) []Stored {
	t.Helper()
	c, err := imapclient.DialStartTLS(f.Addr(), &imapclient.Options{TLSConfig: insecureTLS()})
	if err != nil {
		t.Fatalf("imapfake: inspect dial: %v", err)
	}
	defer c.Close()
	if err := c.Login(f.username, f.password).Wait(); err != nil {
		t.Fatalf("imapfake: inspect login: %v", err)
	}
	sel, err := c.Select(mailbox, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		t.Fatalf("imapfake: inspect select %s: %v", mailbox, err)
	}
	if sel.NumMessages == 0 {
		return nil
	}
	section := &imap.FetchItemBodySection{Peek: true}
	var all imap.SeqSet
	all.AddRange(1, 0)
	msgs, err := c.Fetch(all, &imap.FetchOptions{
		UID: true, Flags: true, BodySection: []*imap.FetchItemBodySection{section},
	}).Collect()
	if err != nil {
		t.Fatalf("imapfake: inspect fetch %s: %v", mailbox, err)
	}
	out := make([]Stored, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, Stored{UID: m.UID, Flags: m.Flags, Raw: m.FindBodySection(section)})
	}
	slices.SortFunc(out, func(a, b Stored) int { return int(a.UID) - int(b.UID) })
	return out
}

func insecureTLS() *tls.Config {
	return &tls.Config{InsecureSkipVerify: true} //nolint:gosec // test-only loopback inspection
}
