// Package imapbridge implements the mailbox port against Proton Mail Bridge's IMAP service
// with go-imap v2.
//
// A Client holds one authenticated connection and serialises commands on it, because an IMAP
// connection has a single selected mailbox. A command that fails at the connection level drops
// the connection; the next call dials and logs in again, so the client recovers on its own
// after Bridge restarts. Each ticket's operations live in their own file and run through do.
package imapbridge

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
)

// DefaultTimeout bounds dialing plus one operation when Options.Timeout is zero.
const DefaultTimeout = 10 * time.Second

// Options configure a Client.
type Options struct {
	// Addr is Bridge's IMAP host:port.
	Addr string
	// Username and Password are Bridge's IMAP credentials.
	Username string
	Password string
	// TLSConfig is used for STARTTLS. Bridge serves a self-signed certificate for 127.0.0.1.
	TLSConfig *tls.Config
	// Timeout bounds dialing plus one operation.
	Timeout time.Duration
}

// Client is a self-healing connection to Bridge.
type Client struct {
	opts Options

	mu   sync.Mutex
	conn *imapclient.Client
	raw  net.Conn
}

// New returns a Client; it connects lazily on first use.
func New(opts Options) *Client {
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultTimeout
	}
	return &Client{opts: opts}
}

// Close logs out and closes the connection, if any.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dropLocked()
	return nil
}

var _ mailbox.FolderLister = (*Client)(nil)

// do runs fn on an authenticated connection. If a reused connection turns out to be dead, it
// reconnects once and retries. Connection-level failures are returned wrapping
// mailbox.ErrUnavailable, refused logins wrapping mailbox.ErrAuth; IMAP NO/BAD responses from
// fn are returned as *imap.Error.
func (c *Client) do(ctx context.Context, fn func(*imapclient.Client) error) error {
	ctx, cancel := context.WithTimeout(ctx, c.opts.Timeout)
	defer cancel()

	c.mu.Lock()
	defer c.mu.Unlock()

	for attempt := 0; ; attempt++ {
		reused := c.conn != nil
		if !reused {
			if err := c.connectLocked(ctx); err != nil {
				return err
			}
		}
		err := c.runLocked(ctx, fn)
		if err == nil {
			return nil
		}
		var imapErr *imap.Error
		if errors.As(err, &imapErr) {
			return err
		}
		c.dropLocked()
		if ctx.Err() != nil || !reused || attempt > 0 {
			return fmt.Errorf("%w: %w", mailbox.ErrUnavailable, err)
		}
	}
}

// runLocked runs fn, closing the connection if ctx ends so a stalled Bridge cannot block.
func (c *Client) runLocked(ctx context.Context, fn func(*imapclient.Client) error) error {
	raw := c.raw
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	err := fn(c.conn)
	if err != nil && ctx.Err() != nil {
		return fmt.Errorf("%w (%w)", ctx.Err(), err)
	}
	return err
}

func (c *Client) connectLocked(ctx context.Context) error {
	d := &net.Dialer{}
	raw, err := d.DialContext(ctx, "tcp", c.opts.Addr)
	if err != nil {
		return fmt.Errorf("%w: dial: %w", mailbox.ErrUnavailable, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()

	tlsConfig := c.tlsConfig()
	conn, err := imapclient.NewStartTLS(raw, &imapclient.Options{TLSConfig: tlsConfig})
	if err != nil {
		_ = raw.Close()
		return fmt.Errorf("%w: starttls: %w", mailbox.ErrUnavailable, err)
	}
	if err := conn.Login(c.opts.Username, c.opts.Password).Wait(); err != nil {
		_ = conn.Close()
		var imapErr *imap.Error
		if errors.As(err, &imapErr) {
			return fmt.Errorf("%w: %s", mailbox.ErrAuth, imapErr.Type)
		}
		return fmt.Errorf("%w: login: %w", mailbox.ErrUnavailable, err)
	}
	c.conn, c.raw = conn, raw
	return nil
}

func (c *Client) tlsConfig() *tls.Config {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.opts.TLSConfig != nil {
		cfg = c.opts.TLSConfig.Clone()
	}
	if cfg.ServerName == "" {
		if host, _, err := net.SplitHostPort(c.opts.Addr); err == nil {
			cfg.ServerName = host
		}
	}
	return cfg
}

func (c *Client) dropLocked() {
	if c.conn != nil {
		_ = c.conn.Close()
	}
	c.conn, c.raw = nil, nil
}
