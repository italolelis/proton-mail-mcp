// Package mcpserver wires the Mail server's tools into an MCP server and serves it over
// bearer-authenticated streamable HTTP. It holds no mailbox logic: each tool lives in its own
// tools_<name>.go file with a register function, and New calls each one.
package mcpserver

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/access"
	"github.com/italolelis/proton-mail-mcp/internal/audit"
	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/quota"
	"github.com/italolelis/proton-mail-mcp/internal/threadindex"
)

// Version is reported to MCP clients.
const Version = "0.1.0"

// DefaultCallTimeout bounds a tool call whose request brings no deadline of its own. Each tool
// call runs under one deadline, so Proton's back-off and the index's waits end with it.
const DefaultCallTimeout = 30 * time.Second

// Deps are what tools need.
type Deps struct {
	Config config.Config
	// Index owns the Threads.
	Index  *threadindex.Index
	Access access.Checker
	Audit  *audit.Logger
	Quota  *quota.Limiter
	// Account is the Proton account.
	Account proton.Account
	// CallTimeout bounds a tool call whose request brings no deadline of its own; zero means
	// DefaultCallTimeout.
	CallTimeout time.Duration
}

// New builds the MCP server with every tool registered.
func New(deps Deps) *mcp.Server {
	ts := &toolset{
		srv:   mcp.NewServer(&mcp.Implementation{Name: "mail-mcp", Version: Version}, nil),
		deps:  deps,
		names: map[string]bool{},
	}

	registerStatus(ts)
	registerThreads(ts)
	registerCreateDraft(ts)
	registerLabelThread(ts)
	registerSaveReplyDraft(ts)
	registerUpdateDraft(ts)

	timeout := deps.CallTimeout
	if timeout <= 0 {
		timeout = DefaultCallTimeout
	}
	ts.srv.AddReceivingMiddleware(auditMiddleware(deps.Audit, ts.names), deadlineMiddleware(timeout))
	return ts.srv
}

// Handler serves the MCP server over streamable HTTP and refuses any request without the
// configured bearer token.
func Handler(deps Deps) http.Handler {
	s := New(deps)
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil)
	return requireBearer(deps.Config.Token, deps.Audit, h)
}

// toolset is what a register function adds its tool to.
type toolset struct {
	srv   *mcp.Server
	deps  Deps
	names map[string]bool
}

// addTool registers a typed tool and makes its name known to the audit log.
func addTool[In, Out any](ts *toolset, tool *mcp.Tool, h mcp.ToolHandlerFor[In, Out]) {
	ts.names[tool.Name] = true
	mcp.AddTool(ts.srv, tool, h)
}

// toolError ends a tool call with an error the agent sees. message must be fixed text: never
// include mailbox content, addresses, credentials or wrapped error text.
func toolError(ctx context.Context, o audit.Outcome, message string) error {
	audit.SetOutcome(ctx, o)
	return errors.New(message)
}

func auditMiddleware(log *audit.Logger, known map[string]bool) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "tools/call" {
				return next(ctx, method, req)
			}
			tool := "unknown"
			if p, ok := req.GetParams().(*mcp.CallToolParamsRaw); ok && known[p.Name] {
				tool = p.Name
			}
			ctx, call := audit.Begin(ctx)
			start := time.Now()
			res, err := next(ctx, method, req)
			outcome := call.Outcome()
			switch {
			case err != nil:
				if outcome == "" {
					outcome = audit.InvalidInput
				}
			case isToolError(res):
				if outcome == "" || outcome == audit.OK {
					// Argument validation fails inside the SDK, before a handler runs.
					outcome = audit.InvalidInput
				}
			case outcome == "":
				outcome = audit.OK
			}
			log.ToolCall(ctx, tool, call.ThreadID(), outcome, time.Since(start))
			return res, err
		}
	}
}

// deadlineMiddleware gives a tool call whose request has no deadline the deadline timeout.
func deadlineMiddleware(timeout time.Duration) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if _, ok := ctx.Deadline(); method == "tools/call" && !ok {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, timeout)
				defer cancel()
			}
			return next(ctx, method, req)
		}
	}
}

func isToolError(res mcp.Result) bool {
	r, ok := res.(*mcp.CallToolResult)
	return ok && r != nil && r.IsError
}

func requireBearer(token string, log *audit.Logger, next http.Handler) http.Handler {
	want := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || len(want) == 0 || subtle.ConstantTimeCompare([]byte(got), want) != 1 {
			log.Rejected(r.Context(), audit.Unauthorized)
			w.Header().Set("WWW-Authenticate", `Bearer realm="mail-mcp"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
