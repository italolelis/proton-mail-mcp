package protonapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"
)

// maxUnboundedRetries caps the retries of a rate-limited request whose context has no
// deadline, such as the first Thread index build.
const maxUnboundedRetries = 8

// maxWait caps one wait for a request whose context has no deadline.
const maxWait = time.Minute

// transport carries the adapter's requests. It fails a request that makes no progress for
// stall, and waits out Proton's rate-limit responses (429, 503) as long as the request's
// deadline allows: Retry-After when Proton names a wait, otherwise backoff, doubling.
type transport struct {
	base    http.RoundTripper
	stall   time.Duration
	backoff time.Duration
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	wait := t.backoff
	for attempt := 1; ; attempt++ {
		res, err := t.once(req)
		if err != nil || (res.StatusCode != http.StatusTooManyRequests && res.StatusCode != http.StatusServiceUnavailable) {
			return res, err
		}
		d := wait
		if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s > 0 {
			d = time.Duration(s) * time.Second
		}
		wait *= 2
		if !fits(ctx, d, attempt) || (req.Body != nil && req.GetBody == nil) {
			// Proton's answer stands: the caller sees a rate-limit error now rather
			// than after its deadline.
			return res, nil
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
		res.Body.Close()
		timer := time.NewTimer(d)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		if req, err = rewind(req); err != nil {
			return nil, err
		}
	}
}

// fits reports whether waiting d leaves the request time to be sent again.
func fits(ctx context.Context, d time.Duration, attempt int) bool {
	if deadline, ok := ctx.Deadline(); ok {
		return time.Until(deadline) > d
	}
	return d <= maxWait && attempt <= maxUnboundedRetries
}

func rewind(req *http.Request) (*http.Request, error) {
	next := req.Clone(req.Context())
	if req.GetBody != nil {
		body, err := req.GetBody()
		if err != nil {
			return nil, err
		}
		next.Body = body
	}
	return next, nil
}

// once sends req, cancelling it when neither its response nor a piece of its body arrives
// for t.stall.
func (t *transport) once(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(req.Context())
	var stalled atomic.Bool
	timer := time.AfterFunc(t.stall, func() {
		stalled.Store(true)
		cancel()
	})
	res, err := t.base.RoundTrip(req.WithContext(ctx))
	if err != nil {
		timer.Stop()
		cancel()
		if stalled.Load() {
			return nil, fmt.Errorf("Proton made no progress for %s: %w", t.stall, err)
		}
		return nil, err
	}
	timer.Reset(t.stall)
	res.Body = &stallBody{ReadCloser: res.Body, timer: timer, stall: t.stall, cancel: cancel}
	return res, nil
}

// stallBody restarts the stall timer on every read and releases the request on close.
type stallBody struct {
	io.ReadCloser
	timer  *time.Timer
	stall  time.Duration
	cancel context.CancelFunc
}

func (b *stallBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.timer.Reset(b.stall)
	return n, err
}

func (b *stallBody) Close() error {
	b.timer.Stop()
	b.cancel()
	return b.ReadCloser.Close()
}
