// Package imapfake is an in-process IMAP server that stands in for Bridge in tests.
//
// It serves the go-imap in-memory backend over STARTTLS on a random loopback port, advertises the
// capabilities Bridge advertises (IMAP4rev1, UIDPLUS, MOVE), and can be switched between the
// states the Mail server must tell apart: up, down (connection refused), and signed out (port up,
// open sessions closed, LOGIN refused).
//
// It does not reproduce Bridge's label, draft or header rewriting; see the research notes. Later
// tickets add behaviour in new files (for example a session method override in failures.go)
// rather than editing this one.
package imapfake

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
)

// Default credentials of the fake mailbox.
const (
	DefaultUsername = "owner@example.test"
	DefaultPassword = "bridge-generated-password"
)

// Fake is a controllable Bridge-like IMAP server.
type Fake struct {
	t        testing.TB
	user     *imapmemserver.User
	username string
	password string
	cert     tls.Certificate

	mu   sync.Mutex
	addr string
	srv  *imapserver.Server

	signedOut atomic.Bool
}

// Start runs a fake with Bridge's system mailboxes (INBOX, Drafts, Sent, Trash, Archive, Spam)
// and the empty Folders and Labels parents. It stops when the test ends.
func Start(t testing.TB) *Fake {
	t.Helper()
	f := &Fake{
		t:        t,
		username: DefaultUsername,
		password: DefaultPassword,
		user:     imapmemserver.NewUser(DefaultUsername, DefaultPassword),
		cert:     selfSigned(t),
	}
	system := []struct {
		name string
		attr imap.MailboxAttr
	}{
		{"INBOX", ""},
		{"Drafts", imap.MailboxAttrDrafts},
		{"Sent", imap.MailboxAttrSent},
		{"Trash", imap.MailboxAttrTrash},
		{"Archive", imap.MailboxAttrArchive},
		{"Spam", imap.MailboxAttrJunk},
		{"Folders", ""},
		{"Labels", ""},
	}
	for _, m := range system {
		var opts *imap.CreateOptions
		if m.attr != "" {
			opts = &imap.CreateOptions{SpecialUse: []imap.MailboxAttr{m.attr}}
		}
		if err := f.user.Create(m.name, opts); err != nil {
			t.Fatalf("imapfake: create %s: %v", m.name, err)
		}
	}
	f.listen("127.0.0.1:0")
	t.Cleanup(f.Down)
	return f
}

// Addr is the loopback host:port the fake listens on. It stays the same across Down and Up.
func (f *Fake) Addr() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addr
}

// Username is the IMAP login the fake accepts.
func (f *Fake) Username() string { return f.username }

// Password is the IMAP password the fake accepts.
func (f *Fake) Password() string { return f.password }

// Down stops the server: open connections close and new connections are refused. Mailbox
// contents persist.
func (f *Fake) Down() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.srv != nil {
		_ = f.srv.Close()
		f.srv = nil
	}
}

// Up restarts a stopped server on the same address with the same mailbox contents.
func (f *Fake) Up() {
	f.t.Helper()
	f.mu.Lock()
	running := f.srv != nil
	addr := f.addr
	f.mu.Unlock()
	if running {
		return
	}
	f.listen(addr)
}

// SignOut mimics Bridge after the Proton session is lost: the port stays up, open sessions are
// closed, and every LOGIN is refused with NO.
func (f *Fake) SignOut() {
	f.signedOut.Store(true)
	f.Down()
	f.Up()
}

// SignIn undoes SignOut.
func (f *Fake) SignIn() { f.signedOut.Store(false) }

// CreateMailbox creates a mailbox, such as "Labels/Triage: Reply" or "Folders/Work".
func (f *Fake) CreateMailbox(name string) {
	f.t.Helper()
	if err := f.user.Create(name, nil); err != nil {
		f.t.Fatalf("imapfake: create %s: %v", name, err)
	}
}

// Append stores a raw RFC 5322 message (CRLF line endings) in a mailbox with the given flags
// and internal date, and returns its UID.
func (f *Fake) Append(mailbox, raw string, flags []imap.Flag, date time.Time) imap.UID {
	f.t.Helper()
	data, err := f.user.Append(mailbox, literal{strings.NewReader(raw)}, &imap.AppendOptions{Flags: flags, Time: date})
	if err != nil {
		f.t.Fatalf("imapfake: append to %s: %v", mailbox, err)
	}
	return data.UID
}

func (f *Fake) listen(addr string) {
	f.t.Helper()
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return &session{fake: f}, nil, nil
		},
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{f.cert}},
		Caps:      imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapUIDPlus: {}, imap.CapMove: {}},
	})
	var ln net.Listener
	var err error
	// The port of a just-closed listener can take a moment to free up.
	for range 50 {
		if ln, err = net.Listen("tcp", addr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		f.t.Fatalf("imapfake: listen %s: %v", addr, err)
	}
	f.mu.Lock()
	f.srv = srv
	f.addr = ln.Addr().String()
	f.mu.Unlock()
	go func() { _ = srv.Serve(ln) }()
}

// session is one IMAP connection. Embedding the concrete *UserSession keeps the optional
// interfaces (MOVE, IMAP4rev2) visible to the server.
type session struct {
	*imapmemserver.UserSession
	fake *Fake
}

func (s *session) Login(username, password string) error {
	if s.fake.signedOut.Load() {
		return imapserver.ErrAuthFailed
	}
	if err := s.fake.user.Login(username, password); err != nil {
		return err
	}
	s.UserSession = imapmemserver.NewUserSession(s.fake.user)
	return nil
}

func (s *session) Close() error {
	if s.UserSession == nil {
		return nil
	}
	return s.UserSession.Close()
}

type literal struct{ *strings.Reader }

func (l literal) Size() int64 { return l.Reader.Size() }

func selfSigned(t testing.TB) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("imapfake: key: %v", err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("imapfake: cert: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}
