// Package app wires the Mail server from its configuration: the Proton account and its Thread
// index, the access assessment, the audit log, the write limiter, and the HTTP routes /mcp and
// /healthz.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/access"
	"github.com/italolelis/proton-mail-mcp/internal/audit"
	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/labels"
	"github.com/italolelis/proton-mail-mcp/internal/mcpserver"
	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/protonapi"
	"github.com/italolelis/proton-mail-mcp/internal/quota"
	"github.com/italolelis/proton-mail-mcp/internal/threadindex"
)

// ProtonAppVersion is the app version the Mail server and its sign-in command identify
// themselves to Proton with.
var ProtonAppVersion = protonapi.AppVersion(mcpserver.Version)

// HealthTimeout bounds one /healthz check.
const HealthTimeout = 5 * time.Second

// App is a wired Mail server.
type App struct {
	// Handler serves /mcp and /healthz.
	Handler http.Handler
	cfg     config.Config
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
	account     proton.Account
	hostURL     string
	transport   http.RoundTripper
	callTimeout time.Duration
}

// WithProtonAccount is the Proton account the Mail server uses, in place of the real adapter
// over the stored session.
func WithProtonAccount(a proton.Account) Option {
	return func(o *options) { o.account = a }
}

// WithProtonAPI points the real Proton adapter at another Proton API, such as a fake one in
// tests, reached through transport.
func WithProtonAPI(hostURL string, transport http.RoundTripper) Option {
	return func(o *options) { o.hostURL, o.transport = hostURL, transport }
}

// WithCallTimeout bounds every tool call that brings no deadline of its own by d, in place of
// mcpserver.DefaultCallTimeout.
func WithCallTimeout(d time.Duration) Option {
	return func(o *options) { o.callTimeout = d }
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

		CallTimeout: o.callTimeout,
	}
	if o.account == nil {
		store, err := protonapi.OpenSessionStore(cfg.DataDir, cfg.SessionKeyFile)
		if err != nil {
			return nil, err
		}
		o.account = protonapi.New(protonapi.Options{
			AppVersion: ProtonAppVersion,
			Store:      store,
			HostURL:    o.hostURL,
			Transport:  o.transport,
		})
	}
	a.account, a.index = o.account, threadindex.New(o.account)
	deps.Index, deps.Account = a.index, a.account
	deps.Access = access.New(a.account, a.index.Built)

	mux := http.NewServeMux()
	mux.Handle("/mcp", mcpserver.Handler(deps))
	mux.Handle("GET /healthz", healthz(deps.Access))
	a.Handler = mux
	return a, nil
}

// StartupTimeout bounds each startup step but the first index build.
const StartupTimeout = 30 * time.Second

// ErrAddressNotInAccount means an allowed address is not one of the Proton account's
// addresses. Retrying cannot fix it: the operator must correct the configuration.
var ErrAddressNotInAccount = errors.New("allowed address is not an address of the Proton account")

// Startup does the work the Mail server does once when it starts: it checks the allowed
// addresses against the account's (ErrAddressNotInAccount), builds the Thread index and keeps
// it current in the background, then ensures the Triage labels exist. The index does not
// depend on the labels: when Proton refuses to create one, reads still work and a later
// attempt tries the labels again. Until it succeeds the server stays usable: mailbox_status
// reports why, and label_thread creates a missing label on demand.
func (a *App) Startup(ctx context.Context) error {
	if err := bounded(ctx, func(ctx context.Context) error {
		return checkAddresses(ctx, a.account, a.cfg.AllowedAddresses)
	}); err != nil {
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
	return bounded(ctx, func(ctx context.Context) error { return labels.EnsureTriage(ctx, a.account) })
}

// bounded runs one step of the startup within StartupTimeout.
func bounded(ctx context.Context, step func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, StartupTimeout)
	defer cancel()
	return step(ctx)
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
// attempt. Waits start at retry and double up to MaxStartupRetry. Proton may be briefly
// unreachable when the Mail server starts, or the session may still need a sign-in, so one
// attempt would leave the Triage labels uncreated and the index unbuilt. It returns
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

// Close stops the index's background poll and releases the Proton adapter's connections.
func (a *App) Close() error {
	a.pollOnce.Do(func() {}) // no poll starts after Close
	if a.stopPoll != nil {
		a.stopPoll()
	}
	if c, ok := a.account.(interface{ Close() }); ok {
		c.Close()
	}
	return nil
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
