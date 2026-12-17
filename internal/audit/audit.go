// Package audit writes one structured JSON record per tool call.
//
// The API accepts only typed, non-sensitive fields: a tool name, an opaque Thread ID and an
// outcome from a fixed set. There is no way to pass arguments, error text, message content,
// addresses, tokens or credentials, so none can leak into the record.
package audit

import (
	"context"
	"io"
	"log/slog"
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
	BackendUnavailable Outcome = "backend_unavailable"
	BackendError       Outcome = "backend_error"
	InternalError      Outcome = "internal_error"
)

// Logger writes audit records as JSON lines.
type Logger struct {
	l *slog.Logger
}

// New writes records to w, one JSON object per line.
func New(w io.Writer) *Logger {
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{
		Level: slog.LevelInfo,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) == 0 && a.Key == "duration" {
				return slog.Int64("duration_ms", a.Value.Duration().Milliseconds())
			}
			return a
		},
	})
	return &Logger{l: slog.New(h)}
}

// ToolCall records one tool call. threadID may be empty.
func (l *Logger) ToolCall(ctx context.Context, tool, threadID string, outcome Outcome, d time.Duration) {
	attrs := []slog.Attr{
		slog.String("event", "tool_call"),
		slog.String("tool", tool),
		slog.String("outcome", string(outcome)),
		slog.Duration("duration", d),
	}
	if threadID != "" {
		attrs = append(attrs, slog.String("thread_id", threadID))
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
