// Package signin is the mailbox owner's interactive sign-in to Proton: it asks for the
// username and password, logs in and stores the session the Mail server restores
// (internal/protonapi). The Mail server itself never logs in.
package signin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	gpa "github.com/ProtonMail/go-proton-api"
	"github.com/go-resty/resty/v2"

	"github.com/italolelis/proton-mail-mcp/internal/protonapi"
)

// Options configure a sign-in.
type Options struct {
	// AppVersion identifies the Mail server to Proton (protonapi.AppVersion). Required.
	AppVersion string
	// Store receives the session. Required.
	Store *protonapi.SessionStore
	// HostURL is the Proton API's root; empty means Proton's own.
	HostURL string
	// Transport carries the requests; nil means http.DefaultTransport.
	Transport http.RoundTripper
	// In answers the prompts, one line each. Required. When it is a terminal, secrets are
	// read without echo.
	In io.Reader
	// Out shows the prompts and messages to the owner. Required.
	Out io.Writer
}

// Why a sign-in fails. Each is the whole message the owner needs.
var (
	ErrWrongPassword = errors.New("Proton refused the username or password")
	ErrWrongTOTP     = errors.New("Proton refused the TOTP code")
	ErrOtherFactor   = errors.New("the account's second factor is not TOTP; only TOTP is supported")
	// ErrWrongMailboxPassword means the password given for the keys does not unlock them:
	// the mailbox password in two-password mode, the login password otherwise.
	ErrWrongMailboxPassword = errors.New("the mailbox password does not unlock the account's keys")
)

// Run signs the owner in and stores the session in o.Store. On any failure it stores nothing.
func Run(ctx context.Context, o Options) error {
	if o.HostURL == "" {
		o.HostURL = gpa.DefaultHostURL
	}
	if o.Transport == nil {
		o.Transport = http.DefaultTransport
	}
	p := &prompter{in: bufio.NewReader(o.In), out: o.Out}
	if f, ok := o.In.(*os.File); ok {
		p.raw = f
	}
	m := gpa.New(
		gpa.WithHostURL(o.HostURL),
		gpa.WithAppVersion(o.AppVersion),
		gpa.WithTransport(o.Transport),
		gpa.WithRetryCount(0),
	)
	defer m.Close()

	username, err := p.ask(ctx, "Proton username")
	if err != nil {
		return err
	}
	password, err := p.askSecret(ctx, "Password")
	if err != nil {
		return err
	}
	defer clear(password)

	if err := guestSession(ctx, o, m); err != nil {
		return err
	}
	var (
		l      *login
		user   gpa.User
		stored bool
	)
	defer func() {
		if l != nil {
			l.end(ctx, stored)
		}
	}()
	// Proton may challenge the login or the first account request. Either way the whole
	// login is repeated with the challenge's token, as Bridge's CLI does.
	err = retryOnHumanVerification(ctx, p, func(hv *gpa.APIHVDetails) error {
		if l != nil {
			l.end(ctx, false)
			l = nil
		}
		c, auth, err := m.NewClientWithLoginWithHVToken(ctx, string(username), password, hv)
		if err != nil {
			return loginError(err)
		}
		cur := &login{c: c, auth: auth}
		l = cur
		// go-proton-api refreshes on its own when the access token expires; keep the
		// newest refresh token.
		c.AddAuthHandler(func(updated gpa.Auth) { cur.auth.RefreshToken = updated.RefreshToken })
		if err := secondFactor(ctx, p, c, auth.TwoFA.Enabled); err != nil {
			return err
		}
		if user, err = c.GetUserWithHV(ctx, hv); err != nil {
			return fmt.Errorf("read the account: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}

	mailboxPassword := password
	if l.auth.PasswordMode == gpa.TwoPasswordMode {
		if mailboxPassword, err = p.askSecret(ctx, "Mailbox password"); err != nil {
			return err
		}
		defer clear(mailboxPassword)
	}
	salts, err := l.c.GetSalts(ctx)
	if err != nil {
		return fmt.Errorf("read the key salts: %w", err)
	}
	pass, err := salts.SaltForKey(mailboxPassword, user.Keys.Primary().ID)
	if err != nil {
		return fmt.Errorf("derive the key passphrase: %w", err)
	}
	// The Mail server unlocks the keys with this passphrase; check it does before storing it.
	kr, err := user.Keys.Unlock(pass, nil)
	if err != nil {
		return ErrWrongMailboxPassword
	}
	kr.ClearPrivateParams()
	if err := o.Store.Save(protonapi.Session{UID: l.auth.UID, RefreshToken: l.auth.RefreshToken, KeyPassphrase: pass}); err != nil {
		return err
	}
	stored = true
	fmt.Fprintln(o.Out, "Signed in. The Mail server picks up the new session on its next request.")
	return nil
}

// login is one logged-in Proton session, not yet stored.
type login struct {
	c    *gpa.Client
	auth gpa.Auth
}

// end stops using the session and, unless it was stored, ends it on Proton's side too, so a
// failed sign-in leaves no session behind.
func (l *login) end(ctx context.Context, stored bool) {
	if !stored {
		_ = l.c.AuthDelete(context.WithoutCancel(ctx))
	}
	l.c.Close()
}

// secondFactor passes the account's second factor: a TOTP code the owner types.
func secondFactor(ctx context.Context, p *prompter, c *gpa.Client, enabled gpa.TwoFAStatus) error {
	switch {
	case enabled&gpa.HasTOTP != 0:
		code, err := p.askSecret(ctx, "TOTP code")
		if err != nil {
			return err
		}
		if err := c.Auth2FA(ctx, gpa.Auth2FAReq{TwoFactorCode: strings.TrimSpace(string(code))}); err != nil {
			var apiErr *gpa.APIError
			if errors.As(err, &apiErr) {
				return ErrWrongTOTP
			}
			return fmt.Errorf("send the TOTP code: %w", err)
		}
	case enabled != 0:
		return ErrOtherFactor
	}
	return nil
}

// loginError explains why Proton refused the login. A human verification challenge passes
// through unchanged for retryOnHumanVerification.
func loginError(err error) error {
	var apiErr *gpa.APIError
	if !errors.As(err, &apiErr) || apiErr.IsHVError() {
		return fmt.Errorf("log in: %w", err)
	}
	if apiErr.Code == gpa.PasswordWrong || apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusUnprocessableEntity {
		return ErrWrongPassword
	}
	return fmt.Errorf("log in: %w", err)
}

// guestSession starts the unauthenticated session Proton requires before a login and makes
// the login requests carry it. go-proton-api has no call for it.
func guestSession(ctx context.Context, o Options, m *gpa.Manager) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.HostURL+"/auth/v4/sessions", strings.NewReader("{}"))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-pm-appversion", o.AppVersion)
	res, err := (&http.Client{Transport: o.Transport}).Do(req)
	if err != nil {
		return fmt.Errorf("start a guest session: %w", err)
	}
	defer res.Body.Close()
	var guest struct {
		Code        gpa.Code
		Error       string
		UID         string
		AccessToken string
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&guest); err != nil {
		return fmt.Errorf("start a guest session: HTTP %d: %w", res.StatusCode, err)
	}
	if guest.Code != gpa.SuccessCode || guest.UID == "" || guest.AccessToken == "" {
		return fmt.Errorf("start a guest session: %w", gpa.APIError{Status: res.StatusCode, Code: guest.Code, Message: guest.Error})
	}
	m.AddPreRequestHook(func(_ *resty.Client, req *resty.Request) error {
		if req.URL == "/auth/v4/info" || req.URL == "/auth/v4" {
			req.SetHeader("x-pm-uid", guest.UID).SetAuthToken(guest.AccessToken)
		}
		return nil
	})
	return nil
}
