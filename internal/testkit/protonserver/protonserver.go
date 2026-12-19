// Package protonserver runs go-proton-api's fake Proton server for tests of the real Proton
// account adapter (internal/protonapi) and of the app wired to it.
//
// The fake models sign-in, keys and decryption, labels, events, drafts with a parent, auth
// expiry, revocation and rate limits. It does not model ConversationID: the Proton API sends
// it on every message, but the fake leaves it out. SetConversation adds it to the fake's
// responses, in the shape the live API uses (recorded by the Proton API probe, #15).
//
// Nor does the fake model the sign-in steps the live API takes: the guest session a login
// needs, human verification, a TOTP second factor and two-password mode. Transport adds them
// (auth.go); RequireHumanVerification, RequireTOTP and TwoPassword turn on the optional ones.
package protonserver

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"testing"

	"github.com/ProtonMail/gluon/async"
	"github.com/ProtonMail/go-proton-api"
	"github.com/ProtonMail/go-proton-api/server"
	"github.com/ProtonMail/gopenpgp/v2/crypto"
	"github.com/bradenaw/juniper/stream"

	"github.com/italolelis/proton-mail-mcp/internal/protonapi"
)

// Owner's credentials on the fake server.
const (
	Username = "owner"
	Password = "owner-password"
)

// AppVersion is the app version tests identify the Mail server with.
const AppVersion = "linux-mail-mcp@0.0.0-test"

// Server is a running fake Proton server with one account, the owner's.
type Server struct {
	*server.Server
	t testing.TB

	// UserID and AddressID are the owner's account and its only address.
	UserID    string
	AddressID string
	// Email is the owner's address.
	Email string

	// DataDir and Key are where the owner's session is stored and the key sealing it.
	DataDir string
	Key     []byte

	conv   *conversations
	signIn *signInModel
}

// Start runs a fake Proton server with the owner's account. Options configure the fake
// server, for example server.WithRateLimit.
func Start(t testing.TB, opts ...server.Option) *Server {
	t.Helper()
	s := server.New(opts...)
	t.Cleanup(s.Close)
	userID, addrID, err := s.CreateUser(Username, []byte(Password))
	if err != nil {
		t.Fatalf("protonserver: create user: %v", err)
	}
	key := make([]byte, protonapi.KeySize)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	return &Server{
		Server:    s,
		t:         t,
		UserID:    userID,
		AddressID: addrID,
		Email:     Username + "@" + s.GetDomain(),
		DataDir:   t.TempDir(),
		Key:       key,
		conv:      &conversations{byID: map[string]string{}},
		signIn:    newSignInModel(),
	}
}

// Store is the owner's session store on the server's data directory.
func (s *Server) Store() *protonapi.SessionStore {
	return protonapi.NewSessionStore(s.DataDir, s.Key)
}

// Transport reaches the fake server, adding the ConversationIDs SetConversation chose and
// the sign-in steps the live API takes (see signInModel).
func (s *Server) Transport() http.RoundTripper {
	return &signInTransport{
		base:  &injectConversations{base: proton.InsecureTransport(), conv: s.conv},
		model: s.signIn,
	}
}

// SignIn signs the owner in as the sign-in command does, and stores the session: its UID,
// refresh token and derived key passphrase.
func (s *Server) SignIn() {
	s.t.Helper()
	ctx := context.Background()
	m := s.manager()
	defer m.Close()
	c, auth, err := m.NewClientWithLogin(ctx, Username, []byte(Password))
	if err != nil {
		s.t.Fatalf("protonserver: login: %v", err)
	}
	// Closing the client would not end the session; it just stops using it.
	defer c.Close()
	pass := s.keyPass(ctx, c)
	if err := s.Store().Save(protonapi.Session{UID: auth.UID, RefreshToken: auth.RefreshToken, KeyPassphrase: pass}); err != nil {
		s.t.Fatalf("protonserver: save session: %v", err)
	}
}

// Account returns the real adapter over the owner's stored session. Options adjust it
// after the defaults the tests need.
func (s *Server) Account(adjust ...func(*protonapi.Options)) *protonapi.Account {
	o := protonapi.Options{
		HostURL:    s.GetHostURL(),
		AppVersion: AppVersion,
		Store:      s.Store(),
		Transport:  s.Transport(),
	}
	for _, f := range adjust {
		f(&o)
	}
	return protonapi.New(o)
}

// Owner is a separate signed-in client for the owner: what Proton Mail would do, used to set
// up and inspect the account behind the adapter's back.
type Owner struct {
	*proton.Client
	AddrKR *crypto.KeyRing
	s      *Server
}

// Owner signs the owner in on a session of its own.
func (s *Server) Owner() *Owner {
	s.t.Helper()
	ctx := context.Background()
	m := s.manager()
	s.t.Cleanup(m.Close)
	c, _, err := m.NewClientWithLogin(ctx, Username, []byte(Password))
	if err != nil {
		s.t.Fatalf("protonserver: owner login: %v", err)
	}
	s.t.Cleanup(c.Close)
	pass := s.keyPass(ctx, c)
	user, err := c.GetUser(ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	addrs, err := c.GetAddresses(ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	_, addrKRs, err := proton.Unlock(user, addrs, pass, async.NoopPanicHandler{})
	if err != nil {
		s.t.Fatal(err)
	}
	return &Owner{Client: c, AddrKR: addrKRs[s.AddressID], s: s}
}

// Import adds a message to the owner's account from an RFC 822 literal and returns its ID.
func (o *Owner) Import(literal string, unread bool, labelIDs ...string) string {
	o.s.t.Helper()
	ctx := context.Background()
	str, err := o.ImportMessages(ctx, o.AddrKR, 1, 1, proton.ImportReq{
		Metadata: proton.ImportMetadata{
			AddressID: o.s.AddressID,
			LabelIDs:  labelIDs,
			Unread:    proton.Bool(unread),
			Flags:     proton.MessageFlagReceived,
		},
		Message: []byte(literal),
	})
	if err != nil {
		o.s.t.Fatalf("protonserver: import: %v", err)
	}
	res, err := stream.Collect(ctx, str)
	if err != nil || len(res) != 1 || res[0].Code != proton.SuccessCode {
		o.s.t.Fatalf("protonserver: import: %v %+v", err, res)
	}
	return res[0].MessageID
}

// Literal is a plain-text RFC 822 message.
func Literal(from, to, subject, body string) string {
	return fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: Mon, 02 Jan 2026 15:04:05 +0000\r\n"+
		"Content-Type: text/plain; charset=utf-8\r\n\r\n%s", from, to, subject, body)
}

// SetConversation makes the fake's responses give each of messageIDs the ConversationID id.
func (s *Server) SetConversation(id string, messageIDs ...string) {
	s.conv.mu.Lock()
	defer s.conv.mu.Unlock()
	for _, m := range messageIDs {
		s.conv.byID[m] = id
	}
}

// Calls records the requests the fake server answers from now on.
func (s *Server) Calls() *Calls {
	c := &Calls{}
	s.AddCallWatcher(func(call server.Call) {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.calls = append(c.calls, call)
	})
	return c
}

// Calls is a record of requests the fake server answered.
type Calls struct {
	mu    sync.Mutex
	calls []server.Call
}

// All returns the calls so far.
func (c *Calls) All() []server.Call {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]server.Call(nil), c.calls...)
}

func (s *Server) manager() *proton.Manager {
	return proton.New(
		proton.WithHostURL(s.GetHostURL()),
		proton.WithAppVersion(AppVersion),
		proton.WithTransport(proton.InsecureTransport()),
		proton.WithRetryCount(0),
	)
}

func (s *Server) keyPass(ctx context.Context, c *proton.Client) []byte {
	s.t.Helper()
	user, err := c.GetUser(ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	salts, err := c.GetSalts(ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	pass, err := salts.SaltForKey([]byte(Password), user.Keys.Primary().ID)
	if err != nil {
		s.t.Fatal(err)
	}
	return pass
}

type conversations struct {
	mu   sync.Mutex
	byID map[string]string
}

// injectConversations adds "ConversationID" to every JSON object in a response whose "ID" is
// a message SetConversation named, as the live API includes it in message lists, message
// reads, draft writes and events.
type injectConversations struct {
	base http.RoundTripper
	conv *conversations
}

func (t *injectConversations) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.base.RoundTrip(req)
	if err != nil || res.Header.Get("Content-Type") == "" {
		return res, err
	}
	body, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil {
		return nil, err
	}
	var doc any
	if json.Unmarshal(body, &doc) == nil {
		t.conv.mu.Lock()
		changed := t.add(doc)
		t.conv.mu.Unlock()
		if changed {
			body, _ = json.Marshal(doc)
		}
	}
	res.Body = io.NopCloser(bytes.NewReader(body))
	res.ContentLength = int64(len(body))
	res.Header.Set("Content-Length", strconv.Itoa(len(body)))
	return res, nil
}

func (t *injectConversations) add(v any) bool {
	changed := false
	switch v := v.(type) {
	case map[string]any:
		if id, ok := v["ID"].(string); ok {
			if conv, ok := t.conv.byID[id]; ok {
				v["ConversationID"] = conv
				changed = true
			}
		}
		for _, child := range v {
			changed = t.add(child) || changed
		}
	case []any:
		for _, child := range v {
			changed = t.add(child) || changed
		}
	}
	return changed
}
