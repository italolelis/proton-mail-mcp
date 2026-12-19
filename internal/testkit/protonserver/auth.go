package protonserver

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/ProtonMail/gopenpgp/v2/crypto"
)

// signInModel adds to the fake server what the live Proton API does at sign-in and the fake
// leaves out, as recorded by the Proton API probe (#15):
//
//   - a guest session: /auth/v4/info and /auth/v4 answer HTTP 401 unless the request carries
//     the UID and access token of a session started with POST /auth/v4/sessions;
//   - human verification, when RequireHumanVerification asks for it;
//   - a TOTP second factor, when RequireTOTP asks for it;
//   - two-password mode, when TwoPassword asks for it.
type signInModel struct {
	mu     sync.Mutex
	guests map[string]string // guest UID -> access token

	// totp is the code the second factor accepts; empty means none is required.
	totp string
	// pending holds the sessions still waiting for their second factor.
	pending map[string]bool
	// userKeys, set by TwoPassword, replaces each user key (by ID) in the account's
	// answers: the same key, locked with the mailbox password.
	userKeys map[string]string
	// hvToken is the human verification challenge a login must carry; empty means none.
	// hvSolved says whether the owner solves it in the browser.
	hvToken  string
	hvSolved bool
}

func newSignInModel() *signInModel {
	return &signInModel{guests: map[string]string{}, pending: map[string]bool{}}
}

// RequireTOTP makes the owner's account require a TOTP second factor that accepts code. Until
// a session passes it, Proton answers that session's other requests with HTTP 403.
func (s *Server) RequireTOTP(code string) {
	s.signIn.mu.Lock()
	defer s.signIn.mu.Unlock()
	s.signIn.totp = code
}

// RequireHumanVerification makes logins answer with Proton's human verification error (code
// 9001), whose details name a captcha challenge, until a login carries the challenge's token.
// If solved is false the owner never solves it, so a login with the token is challenged
// again. It returns the challenge's token.
func (s *Server) RequireHumanVerification(solved bool) string {
	s.signIn.mu.Lock()
	defer s.signIn.mu.Unlock()
	s.signIn.hvToken, s.signIn.hvSolved = randomID(), solved
	return s.signIn.hvToken
}

// TwoPassword puts the owner's account in two-password mode: Password still logs in, but the
// account's keys unlock only with mailboxPassword (salted as Proton salts it).
func (s *Server) TwoPassword(mailboxPassword string) {
	s.t.Helper()
	ctx := context.Background()
	m := s.manager()
	defer m.Close()
	c, _, err := m.NewClientWithLogin(ctx, Username, []byte(Password))
	if err != nil {
		s.t.Fatalf("protonserver: login: %v", err)
	}
	defer c.Close()
	user, err := c.GetUser(ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	salts, err := c.GetSalts(ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	relocked := map[string]string{}
	for _, k := range user.Keys {
		oldPass, err := salts.SaltForKey([]byte(Password), k.ID)
		if err != nil {
			s.t.Fatal(err)
		}
		newPass, err := salts.SaltForKey([]byte(mailboxPassword), k.ID)
		if err != nil {
			s.t.Fatal(err)
		}
		relocked[k.ID] = relock(s.t, k.PrivateKey, oldPass, newPass)
	}
	s.signIn.mu.Lock()
	defer s.signIn.mu.Unlock()
	s.signIn.userKeys = relocked
}

// relock returns the armored private key locked with newPass instead of oldPass.
func relock(t testing.TB, private, oldPass, newPass []byte) string {
	t.Helper()
	key, err := crypto.NewKey(private)
	if err != nil {
		t.Fatal(err)
	}
	unlocked, err := key.Unlock(oldPass)
	if err != nil {
		t.Fatal(err)
	}
	locked, err := unlocked.Lock(newPass)
	if err != nil {
		t.Fatal(err)
	}
	armored, err := locked.Armor()
	if err != nil {
		t.Fatal(err)
	}
	return armored
}

// signInTransport applies the sign-in model before the fake server sees a request.
type signInTransport struct {
	base  http.RoundTripper
	model *signInModel
}

func (t *signInTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	m := t.model
	switch {
	case req.Method == http.MethodPost && req.URL.Path == "/auth/v4/sessions":
		uid, token := randomID(), randomID()
		m.mu.Lock()
		m.guests[uid] = token
		m.mu.Unlock()
		return jsonResponse(req, http.StatusOK, map[string]any{"Code": 1000, "UID": uid, "AccessToken": token})
	case req.Method == http.MethodPost && req.URL.Path == "/auth/v4/info":
		if !m.guest(req) {
			return unauthorized(req)
		}
	case req.Method == http.MethodPost && req.URL.Path == "/auth/v4":
		if !m.guest(req) {
			return unauthorized(req)
		}
		return t.login(req)
	case req.Method == http.MethodPost && req.URL.Path == "/auth/v4/2fa":
		return m.secondFactor(req)
	case m.isPending(req.Header.Get("x-pm-uid")) && !(req.Method == http.MethodDelete && req.URL.Path == "/auth/v4"):
		return jsonResponse(req, http.StatusForbidden, map[string]any{"Code": 9101, "Error": "Second factor required"})
	case req.Method == http.MethodGet && req.URL.Path == "/core/v4/users":
		return t.user(req)
	}
	return t.base.RoundTrip(req)
}

// user passes a user request to the fake server and, in two-password mode, swaps in the
// user keys locked with the mailbox password.
func (t *signInTransport) user(req *http.Request) (*http.Response, error) {
	m := t.model
	m.mu.Lock()
	keys := m.userKeys
	m.mu.Unlock()
	res, err := t.base.RoundTrip(req)
	if err != nil || res.StatusCode != http.StatusOK || keys == nil {
		return res, err
	}
	var body map[string]any
	if err := decode(res, &body); err != nil {
		return nil, err
	}
	if user, ok := body["User"].(map[string]any); ok {
		list, _ := user["Keys"].([]any)
		for _, k := range list {
			if k, ok := k.(map[string]any); ok {
				if armored, ok := keys[k["ID"].(string)]; ok {
					k["PrivateKey"] = armored
				}
			}
		}
	}
	return jsonResponse(req, http.StatusOK, body)
}

// login passes a login to the fake server, unless human verification stops it, and adds the
// account's second factor and password mode to its answer.
func (t *signInTransport) login(req *http.Request) (*http.Response, error) {
	if res := t.model.challenge(req); res != nil {
		return res, nil
	}
	res, err := t.base.RoundTrip(req)
	if err != nil || res.StatusCode != http.StatusOK {
		return res, err
	}
	var auth map[string]any
	if err := decode(res, &auth); err != nil {
		return nil, err
	}
	m := t.model
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.userKeys != nil {
		auth["PasswordMode"] = 2
	}
	if m.totp != "" {
		auth["2FA"] = map[string]any{"Enabled": 1}
		if uid, ok := auth["UID"].(string); ok {
			m.pending[uid] = true
		}
	}
	return jsonResponse(req, http.StatusOK, auth)
}

// challenge returns the human verification error for a login that must pass it first, as
// the live API sends it (HTTP 422, code 9001), or nil.
func (m *signInModel) challenge(req *http.Request) *http.Response {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hvToken == "" || (m.hvSolved && req.Header.Get("x-pm-human-verification-token") == m.hvToken) {
		return nil
	}
	res, _ := jsonResponse(req, http.StatusUnprocessableEntity, map[string]any{
		"Code":  9001,
		"Error": "Human verification required",
		"Details": map[string]any{
			"HumanVerificationMethods": []string{"captcha"},
			"HumanVerificationToken":   m.hvToken,
		},
	})
	return res
}

// secondFactor checks a TOTP code for the session sending it.
func (m *signInModel) secondFactor(req *http.Request) (*http.Response, error) {
	var body struct{ TwoFactorCode string }
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	uid := req.Header.Get("x-pm-uid")
	if !m.pending[uid] || body.TwoFactorCode != m.totp {
		return jsonResponse(req, http.StatusUnprocessableEntity, map[string]any{"Code": 8002, "Error": "Incorrect login credentials. Please try again."})
	}
	delete(m.pending, uid)
	return jsonResponse(req, http.StatusOK, map[string]any{"Code": 1000, "Scopes": []string{"full", "mail"}})
}

func (m *signInModel) isPending(uid string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pending[uid]
}

func unauthorized(req *http.Request) (*http.Response, error) {
	return jsonResponse(req, http.StatusUnauthorized, map[string]any{"Code": 401, "Error": "Invalid access token"})
}

// decode reads a JSON response body into v.
func decode(res *http.Response, v any) error {
	defer res.Body.Close()
	return json.NewDecoder(res.Body).Decode(v)
}

// guest reports whether req carries a guest session's UID and access token.
func (m *signInModel) guest(req *http.Request) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	token, ok := m.guests[req.Header.Get("x-pm-uid")]
	return ok && req.Header.Get("Authorization") == "Bearer "+token
}

func jsonResponse(req *http.Request, status int, body any) (*http.Response, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return &http.Response{
		Status:     strconv.Itoa(status) + " " + http.StatusText(status),
		StatusCode: status,
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header: http.Header{
			"Content-Type":   {"application/json"},
			"Content-Length": {strconv.Itoa(len(b))},
			"Date":           {time.Now().UTC().Format(http.TimeFormat)},
		},
		Body:          io.NopCloser(bytes.NewReader(b)),
		ContentLength: int64(len(b)),
		Request:       req,
	}, nil
}

func randomID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
