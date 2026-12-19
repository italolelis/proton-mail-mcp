// Package app wires the Mail server from its configuration: the mailbox backend (Bridge IMAP,
// or a Proton account and its Thread index), the access assessment, the audit log, the write
// limiter, and the HTTP routes /mcp and /healthz.
package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/access"
	"github.com/italolelis/proton-mail-mcp/internal/audit"
	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/imapbridge"
	"github.com/italolelis/proton-mail-mcp/internal/labels"
	"github.com/italolelis/proton-mail-mcp/internal/mcpserver"
	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/protonapi"
	"github.com/italolelis/proton-mail-mcp/internal/quota"
	"github.com/italolelis/proton-mail-mcp/internal/threadindex"
)

// HealthTimeout bounds one /healthz check.
const HealthTimeout = 5 * time.Second

// App is a wired Mail server.
type App struct {
	// Handler serves /mcp and /healthz.
	Handler http.Handler
	cfg     config.Config
	// mailbox is the Bridge backend; nil on the Proton backend.
	mailbox *imapbridge.Client
	// account and index are the Proton backend; nil on the Bridge backend.
	account proton.Account
	index   *threadindex.Index
	// pollOnce starts the index's background poll once the first build completes, or
	// never once Close has run; stopPoll ends the poll.
	pollOnce sync.Once
	stopPoll context.CancelFunc
}

// Option adjusts how New wires the Mail server.
type Option func(*options)

type options struct {
	account   proton.Account
	hostURL   string
	transport http.RoundTripper
}

// WithProtonAccount is the Proton account the Proton backend uses, in place of the real
// adapter over the stored session.
func WithProtonAccount(a proton.Account) Option {
	return func(o *options) { o.account = a }
}

// WithProtonAPI points the real Proton adapter at another Proton API, such as a fake one in
// tests, reached through transport.
func WithProtonAPI(hostURL string, transport http.RoundTripper) Option {
	return func(o *options) { o.hostURL, o.transport = hostURL, transport }
}

// New wires the Mail server. Audit records go to auditOut, one JSON object per line.
func New(cfg config.Config, auditOut io.Writer, opts ...Option) (*App, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	a := &App{cfg: cfg}
	deps := mcpserver.Deps{
		Config: cfg,
		Audit:  audit.New(auditOut, []byte(cfg.DraftSecret)),
		Quota:  quota.New(time.Now),
	}
	if cfg.Proton() {
		if o.account == nil {
			key, err := protonapi.ReadKey(cfg.SessionKeyFile)
			if err != nil {
				return nil, err
			}
			o.account = protonapi.New(protonapi.Options{
				AppVersion: protonapi.AppVersion(mcpserver.Version),
				Store:      protonapi.NewSessionStore(cfg.DataDir, key),
				HostURL:    o.hostURL,
				Transport:  o.transport,
			})
		}
		a.account, a.index = o.account, threadindex.New(o.account)
		deps.Index, deps.Account = a.index, a.account
		deps.Access = access.NewProton(a.account, a.index.Built)
	} else {
		tlsConfig, err := bridgeTLS(cfg.Bridge)
		if err != nil {
			return nil, err
		}
		a.mailbox = imapbridge.New(imapbridge.Options{
			Addr:      cfg.Bridge.Addr,
			Username:  cfg.Bridge.Username,
			Password:  cfg.Bridge.Password,
			TLSConfig: tlsConfig,
			Timeout:   cfg.Bridge.Timeout,
		})
		deps.Mailbox = a.mailbox
		deps.Access = access.New(a.mailbox)
	}

	mux := http.NewServeMux()
	mux.Handle("/mcp", mcpserver.Handler(deps))
	mux.Handle("GET /healthz", healthz(deps.Access))
	a.Handler = mux
	return a, nil
}

// StartupTimeout bounds the startup work.
const StartupTimeout = 30 * time.Second

// Startup does the work the Mail server does once when it starts. On the Bridge backend it
// ensures the Triage labels exist; an error leaves the server usable, since label_thread
// creates a missing label on demand. On the Proton backend it also checks the allowed
// addresses against the account's (ErrAddressNotInAccount) and builds the Thread index.
func (a *App) Startup(ctx context.Context) error {
	if a.account != nil {
		return a.startupProton(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, StartupTimeout)
	defer cancel()
	return labels.EnsureTriage(ctx, a.mailbox)
}

// ErrAddressNotInAccount means an allowed address is not one of the Proton account's
// addresses. Retrying cannot fix it: the operator must correct the configuration.
var ErrAddressNotInAccount = errors.New("allowed address is not an address of the Proton account")

func (a *App) startupProton(ctx context.Context) error {
	sctx, cancel := context.WithTimeout(ctx, StartupTimeout)
	defer cancel()
	if err := checkAddresses(sctx, a.account, a.cfg.AllowedAddresses); err != nil {
		return err
	}
	if err := labels.EnsureTriageProton(sctx, a.account); err != nil {
		return err
	}
	if !a.index.Built() {
		// The first build reads the whole mailbox's metadata, so it is bounded by ctx only.
		if err := a.index.Build(ctx); err != nil {
			return err
		}
	}
	a.pollOnce.Do(func() {
		pctx, cancel := context.WithCancel(context.Background())
		a.stopPoll = cancel
		go a.index.Poll(pctx, threadindex.PollInterval)
	})
	return nil
}

// checkAddresses fails with ErrAddressNotInAccount when an allowed address is not one of the
// account's. Account addresses the configuration does not list are ignored.
func checkAddresses(ctx context.Context, account proton.Account, allowed []string) error {
	have, err := account.Addresses(ctx)
	if err != nil {
		return err
	}
	for _, want := range allowed {
		if !slices.ContainsFunc(have, func(a proton.Address) bool { return strings.EqualFold(a.Email, want) }) {
			return fmt.Errorf("%w: %s", ErrAddressNotInAccount, want)
		}
	}
	return nil
}

// MaxStartupRetry caps the wait between StartupRetrying attempts.
const MaxStartupRetry = 30 * time.Second

// StartupRetrying runs Startup until it succeeds or ctx ends, calling onErr after each failed
// attempt. Waits start at retry and double up to MaxStartupRetry. In a pod, Bridge opens its
// IMAP port some seconds after the Mail server starts, and Proton may be briefly unreachable,
// so one attempt at startup would miss it and leave the Triage labels uncreated. It returns
// nil on success, ErrAddressNotInAccount at once since no retry can fix it, and ctx's error
// otherwise.
func (a *App) StartupRetrying(ctx context.Context, retry time.Duration, onErr func(error)) error {
	for {
		err := a.Startup(ctx)
		if err == nil || errors.Is(err, ErrAddressNotInAccount) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		onErr(err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retry):
		}
		retry = min(retry*2, MaxStartupRetry)
	}
}

// Close releases the Bridge connection or the Proton adapter's connections.
func (a *App) Close() error {
	a.pollOnce.Do(func() {}) // no poll starts after Close
	if a.stopPoll != nil {
		a.stopPoll()
	}
	if c, ok := a.account.(interface{ Close() }); ok {
		c.Close()
	}
	if a.mailbox == nil {
		return nil
	}
	return a.mailbox.Close()
}

// healthz reports the mailbox-access state only: never addresses, labels or errors.
func healthz(a access.Checker) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), HealthTimeout)
		defer cancel()
		res := a.Assess(ctx)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if !res.Usable() {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"access": string(res.State)})
	})
}

func bridgeTLS(b config.Bridge) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	switch {
	case b.CAFile != "":
		pem, err := os.ReadFile(b.CAFile)
		if err != nil {
			return nil, fmt.Errorf("read Bridge certificate: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("Bridge certificate file holds no PEM certificate")
		}
		cfg.RootCAs = pool
	case b.InsecureSkipVerify:
		cfg.InsecureSkipVerify = true //nolint:gosec // loopback only; config.Load enforces it
	}
	return cfg, nil
}
