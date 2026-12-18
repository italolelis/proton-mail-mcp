// Package app wires the Mail server from its configuration: the Bridge IMAP client, the
// access assessment, the audit log, the write limiter, and the HTTP routes /mcp and /healthz.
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
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/access"
	"github.com/italolelis/proton-mail-mcp/internal/audit"
	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/imapbridge"
	"github.com/italolelis/proton-mail-mcp/internal/labels"
	"github.com/italolelis/proton-mail-mcp/internal/mcpserver"
	"github.com/italolelis/proton-mail-mcp/internal/quota"
)

// HealthTimeout bounds one /healthz check.
const HealthTimeout = 5 * time.Second

// App is a wired Mail server.
type App struct {
	// Handler serves /mcp and /healthz.
	Handler http.Handler
	mailbox *imapbridge.Client
}

// New wires the Mail server. Audit records go to auditOut, one JSON object per line.
func New(cfg config.Config, auditOut io.Writer) (*App, error) {
	tlsConfig, err := bridgeTLS(cfg.Bridge)
	if err != nil {
		return nil, err
	}
	mb := imapbridge.New(imapbridge.Options{
		Addr:      cfg.Bridge.Addr,
		Username:  cfg.Bridge.Username,
		Password:  cfg.Bridge.Password,
		TLSConfig: tlsConfig,
		Timeout:   cfg.Bridge.Timeout,
	})
	deps := mcpserver.Deps{
		Config:  cfg,
		Mailbox: mb,
		Access:  access.New(mb),
		Audit:   audit.New(auditOut, []byte(cfg.DraftSecret)),
		Quota:   quota.New(time.Now),
	}

	mux := http.NewServeMux()
	mux.Handle("/mcp", mcpserver.Handler(deps))
	mux.Handle("GET /healthz", healthz(deps.Access))
	return &App{Handler: mux, mailbox: mb}, nil
}

// StartupTimeout bounds the startup work.
const StartupTimeout = 30 * time.Second

// Startup does the work the Mail server does once when it starts: it ensures the Triage labels
// exist. An error leaves the server usable; label_thread creates a missing label on demand.
func (a *App) Startup(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, StartupTimeout)
	defer cancel()
	return labels.EnsureTriage(ctx, a.mailbox)
}

// MaxStartupRetry caps the wait between StartupRetrying attempts.
const MaxStartupRetry = 30 * time.Second

// StartupRetrying runs Startup until it succeeds or ctx ends, calling onErr after each failed
// attempt. Waits start at retry and double up to MaxStartupRetry. In a pod, Bridge opens its
// IMAP port some seconds after the Mail server starts, so one attempt at startup would miss it
// and leave the Triage labels uncreated until the first label_thread. It returns nil on
// success and ctx's error otherwise.
func (a *App) StartupRetrying(ctx context.Context, retry time.Duration, onErr func(error)) error {
	for {
		err := a.Startup(ctx)
		if err == nil {
			return nil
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

// Close releases the Bridge connection.
func (a *App) Close() error { return a.mailbox.Close() }

// healthz reports the mailbox-access state only: never addresses, labels or errors.
func healthz(a *access.Assessor) http.Handler {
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
