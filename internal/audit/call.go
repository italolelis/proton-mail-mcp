package audit

import (
	"context"
	"sync"
)

// Call collects what a tool handler learns about its call, for the record written after it
// returns. The MCP middleware creates one per tool call; handlers fill it through the context.
type Call struct {
	mu       sync.Mutex
	threadID string
	outcome  Outcome
}

type callKey struct{}

// Begin attaches a fresh Call to ctx.
func Begin(ctx context.Context) (context.Context, *Call) {
	c := &Call{}
	return context.WithValue(ctx, callKey{}, c), c
}

// SetThreadID records the opaque Thread ID the call worked on. It is a no-op outside a call.
func SetThreadID(ctx context.Context, id string) {
	if c, ok := ctx.Value(callKey{}).(*Call); ok {
		c.mu.Lock()
		c.threadID = id
		c.mu.Unlock()
	}
}

// SetOutcome records how the call ended. It is a no-op outside a call.
func SetOutcome(ctx context.Context, o Outcome) {
	if c, ok := ctx.Value(callKey{}).(*Call); ok {
		c.mu.Lock()
		c.outcome = o
		c.mu.Unlock()
	}
}

// ThreadID is the Thread ID a handler recorded, if any.
func (c *Call) ThreadID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.threadID
}

// Outcome is the outcome a handler recorded, or "" if it recorded none.
func (c *Call) Outcome() Outcome {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.outcome
}
