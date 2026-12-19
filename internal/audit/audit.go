// Package audit writes one structured JSON record per tool call.
//
// The API accepts only typed, non-sensitive fields: a tool name, a Thread ID and an outcome from
// a fixed set. There is no way to pass arguments, error text, message content, addresses, tokens
// or credentials, so none can leak into the record. A Thread ID encodes its root Message-ID,
// which can carry an address, so the record holds a keyed hash of it instead: the same Thread
// always gets the same value, and only a holder of the key can tell which Thread it was.
package audit

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"io"
	"log/slog"
	"strings"
	"time"
)

// Outcome classifies how a tool call ended.
type Outcome string

// Outcomes. Later tickets append values here.
const (
	OK                 Outcome = "ok"
	InvalidInput       Outcome = "invalid_input"
	Unauthorized       Outcome = "unauthorized"
	LimitExceeded      Outcome = "limit_exceeded"
	NotFound           Outcome = "not_found"
	Forbidden          Outcome = "forbidden"
	Partial            Outcome = "partial"
	Conflict           Outcome = "conflict"
	BackendUnavailable Outcome = "backend_unavailable"
	BackendError       Outcome = "backend_error"
	InternalError      Outcome = "internal_error"
	// NotAvailable: the tool has no implementation on the configured backend yet.
	NotAvailable Outcome = "not_available"
)

// Logger writes audit records as JSON lines.
type Logger struct {
	l   *slog.Logger
	key []byte
}

// New writes records to w, one JSON object per line. key keys the hash that stands in for
// Thread IDs; it must stay the same across restarts for the values to correlate.
func New(w io.Writer, key []byte) *Logger {
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level: slog.LevelInfo,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == "duration" {
				return slog.Int64("duration_ms", a.Value.Duration().Milliseconds())
			}
			return a
		},
	})
	return &Logger{l: slog.New(h), key: key}
}

// threadRef is the record's stand-in for a Thread ID: a truncated HMAC-SHA256 under the
// Logger's key, separated from the key's other uses by a fixed label.
func (l *Logger) threadRef(threadID string) string {
	m := hmac.New(sha256.New, l.key)
	m.Write([]byte("mail-mcp audit thread\x00" + threadID))
	return "tr1." + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(m.Sum(nil)[:16]))
}

// ToolCall records one tool call. threadID may be empty; the record carries its keyed hash.
func (l *Logger) ToolCall(ctx context.Context, tool, threadID string, outcome Outcome, d time.Duration) {
	attrs := []slog.Attr{
		slog.String("event", "tool_call"),
		slog.String("tool", tool),
		slog.String("outcome", string(outcome)),
		slog.Duration("duration", d),
	}
	if threadID != "" {
		attrs = append(attrs, slog.String("thread_id", l.threadRef(threadID)))
	}
	l.l.LogAttrs(ctx, slog.LevelInfo, "audit", attrs...)
}

// Rejected records an MCP request refused before any tool ran, such as a missing or invalid
// bearer token.
func (l *Logger) Rejected(ctx context.Context, outcome Outcome) {
	l.l.LogAttrs(ctx, slog.LevelInfo, "audit",
		slog.String("event", "request_rejected"),
		slog.String("outcome", string(outcome)),
	)
}
