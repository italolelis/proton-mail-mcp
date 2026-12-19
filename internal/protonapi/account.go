package protonapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ProtonMail/gluon/async"
	gpa "github.com/ProtonMail/go-proton-api"
	"github.com/ProtonMail/gopenpgp/v2/crypto"
	"github.com/go-resty/resty/v2"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
)

// AppVersion is the app version the Mail server identifies itself with for its version.
func AppVersion(version string) string { return "linux-mail-mcp@" + version }

// Defaults for Options.
const (
	DefaultStallTimeout = 20 * time.Second
	DefaultBackoff      = time.Second
)

// Options configure an Account.
type Options struct {
	// AppVersion identifies the Mail server to Proton (see AppVersion). Required.
	AppVersion string
	// Store holds the session. Required.
	Store *SessionStore
	// HostURL is the Proton API's root; empty means Proton's own.
	HostURL string
	// Transport carries the requests; nil means http.DefaultTransport.
	Transport http.RoundTripper
	// StallTimeout fails a request that makes no progress for this long; zero means
	// DefaultStallTimeout. The call's own deadline bounds the request as a whole.
	StallTimeout time.Duration
	// Backoff is the first wait after a rate-limit response that names no wait of its own;
	// zero means DefaultBackoff. Each further wait doubles it.
	Backoff time.Duration
}

// Account is the Proton account behind a stored session, on go-proton-api. It implements
// proton.Account.
type Account struct {
	opts    Options
	manager *gpa.Manager

	// mu serialises restoring the session.
	mu   sync.Mutex
	live atomic.Pointer[live]
	// failed holds the sealed session that last failed to restore for good, so it is not
	// tried again; a different one (a new sign-in) is.
	failed []byte
}

// live is one restored session: its client and unlocked keys.
type live struct {
	client  *gpa.Client
	uid     string
	addrKRs map[string]*crypto.KeyRing
	// revoked is set when Proton refused to refresh the session.
	revoked atomic.Bool

	// unsaved is a refreshed session the store refused; the next call saves it again, so a
	// restart finds the current refresh token.
	saveMu  sync.Mutex
	unsaved *Session
}

// save stores sess, or keeps it for the next call if the store refuses it.
func (l *live) save(store *SessionStore, sess Session) {
	l.saveMu.Lock()
	defer l.saveMu.Unlock()
	if sess.UID == "" {
		sess.UID = l.uid
	}
	l.unsaved = &sess
	if store.Save(sess) == nil {
		l.unsaved = nil
	}
}

// retrySave saves a refreshed session the store refused before.
func (l *live) retrySave(store *SessionStore) {
	l.saveMu.Lock()
	defer l.saveMu.Unlock()
	if l.unsaved != nil && store.Save(*l.unsaved) == nil {
		l.unsaved = nil
	}
}

var _ proton.Account = (*Account)(nil)

// New returns the Account; it reaches Proton only when first used.
func New(o Options) *Account {
	if o.StallTimeout == 0 {
		o.StallTimeout = DefaultStallTimeout
	}
	if o.Backoff == 0 {
		o.Backoff = DefaultBackoff
	}
	if o.HostURL == "" {
		o.HostURL = gpa.DefaultHostURL
	}
	base := o.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	manager := gpa.New(
		gpa.WithHostURL(o.HostURL),
		gpa.WithAppVersion(o.AppVersion),
		gpa.WithTransport(&transport{base: base, stall: o.StallTimeout, backoff: o.Backoff}),
		// Back-off is ours: bounded by each call's deadline.
		gpa.WithRetryCount(0),
	)
	return &Account{opts: o, manager: manager}
}

// Close releases idle connections.
func (a *Account) Close() { a.manager.Close() }

// session returns the live session, restoring it from the store if there is none.
func (a *Account) session(ctx context.Context) (*live, error) {
	if l := a.live.Load(); l != nil && !l.revoked.Load() {
		return l, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if l := a.live.Load(); l != nil {
		if !l.revoked.Load() {
			return l, nil
		}
		a.live.Store(nil)
	}
	sealed, err := a.opts.Store.sealed()
	if err != nil {
		if errors.Is(err, ErrNoSession) {
			return nil, fmt.Errorf("%w: %w", proton.ErrSignInNeeded, err)
		}
		return nil, err
	}
	if a.failed != nil && bytes.Equal(sealed, a.failed) {
		return nil, fmt.Errorf("%w: the stored session was refused", proton.ErrSignInNeeded)
	}
	l, err := a.restore(ctx, sealed)
	if errors.Is(err, proton.ErrSignInNeeded) {
		// Restoring may have rotated and saved the token before failing; remember what
		// is stored now.
		a.failed = sealed
		if now, err := a.opts.Store.sealed(); err == nil {
			a.failed = now
		}
	}
	if err != nil {
		return nil, err
	}
	a.failed = nil
	a.live.Store(l)
	return l, nil
}

// restore refreshes the sealed session, saves the rotated token and unlocks the keys.
func (a *Account) restore(ctx context.Context, sealed []byte) (*live, error) {
	sess, err := a.opts.Store.open(sealed)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", proton.ErrSignInNeeded, err)
	}
	defer clear(sess.KeyPassphrase)
	var client *gpa.Client
	var auth gpa.Auth
	client, auth, err = a.manager.NewClientWithRefresh(ctx, sess.UID, sess.RefreshToken)
	if err != nil {
		if refused(err) {
			return nil, fmt.Errorf("%w: Proton refused the stored session", proton.ErrSignInNeeded)
		}
		return nil, a.mapErr(nil, err)
	}
	l := &live{client: client, uid: auth.UID}
	l.save(a.opts.Store, Session{UID: auth.UID, RefreshToken: auth.RefreshToken, KeyPassphrase: bytes.Clone(sess.KeyPassphrase)})
	client.AddDeauthHandler(func() { l.revoked.Store(true) })
	client.AddPostRequestHook(recordConversations)
	pass := bytes.Clone(sess.KeyPassphrase)
	client.AddAuthHandler(func(auth gpa.Auth) {
		l.save(a.opts.Store, Session{UID: auth.UID, RefreshToken: auth.RefreshToken, KeyPassphrase: pass})
	})

	var user gpa.User
	var addrs []gpa.Address
	user, err = client.GetUser(ctx)
	if err == nil {
		addrs, err = client.GetAddresses(ctx)
	}
	if err != nil {
		client.Close()
		return nil, a.mapErr(l, err)
	}
	_, l.addrKRs, err = gpa.Unlock(user, addrs, sess.KeyPassphrase, async.NoopPanicHandler{})
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("%w: the stored key passphrase does not unlock the account", proton.ErrSignInNeeded)
	}
	return l, nil
}

// refused reports whether Proton turned a refresh token down for good.
func refused(err error) bool {
	var apiErr *gpa.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status == http.StatusBadRequest || apiErr.Status == http.StatusUnprocessableEntity ||
			apiErr.Status == http.StatusUnauthorized || apiErr.Code == gpa.AuthRefreshTokenInvalid
	}
	var resErr *resty.ResponseError
	if errors.As(err, &resErr) && resErr.Response != nil {
		s := resErr.Response.StatusCode()
		return s == http.StatusBadRequest || s == http.StatusUnprocessableEntity
	}
	return false
}

// do runs fn with the live session, mapping its errors to the proton package's.
func (a *Account) do(ctx context.Context, fn func(context.Context, *live) error) error {
	l, err := a.session(ctx)
	if err != nil {
		return err
	}
	l.retrySave(a.opts.Store)
	return a.mapErr(l, fn(ctx, l))
}

// mapErr wraps err in the proton package's errors. A revoked session drops the live one, so
// the next call checks the store again.
func (a *Account) mapErr(l *live, err error) error {
	if err == nil {
		return nil
	}
	if l != nil && l.revoked.Load() {
		return fmt.Errorf("%w: Proton refused to refresh the session", proton.ErrSignInNeeded)
	}
	var netErr *gpa.NetError
	var apiErr *gpa.APIError
	switch {
	case errors.As(err, &netErr), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return fmt.Errorf("%w: %w", proton.ErrUnavailable, err)
	case errors.As(err, &apiErr) && (apiErr.Status == http.StatusTooManyRequests || apiErr.Status >= 500):
		return fmt.Errorf("%w: %w", proton.ErrUnavailable, err)
	}
	return err
}

// Addresses implements proton.Account.
func (a *Account) Addresses(ctx context.Context) ([]proton.Address, error) {
	var out []proton.Address
	err := a.do(ctx, func(ctx context.Context, l *live) error {
		addrs, err := l.client.GetAddresses(ctx)
		for _, ad := range addrs {
			out = append(out, proton.Address{ID: ad.ID, Email: strings.ToLower(ad.Email)})
		}
		return err
	})
	return out, err
}
