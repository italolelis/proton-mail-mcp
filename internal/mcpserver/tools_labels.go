package mcpserver

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/audit"
	"github.com/italolelis/proton-mail-mcp/internal/labels"
	"github.com/italolelis/proton-mail-mcp/internal/quota"
)

type labelThreadIn struct {
	ThreadID string `json:"thread_id" jsonschema:"a thread_id returned by list_threads"`
	Label    string `json:"label"`
}

type labelThreadOut struct {
	ThreadID       string `json:"thread_id"`
	Label          string `json:"label"`
	Messages       int    `json:"messages" jsonschema:"messages in the Thread"`
	NewlyLabeled   int    `json:"newly_labeled" jsonschema:"messages this call labeled"`
	AlreadyLabeled int    `json:"already_labeled" jsonschema:"messages that already had the label"`
}

// labeler adds a Triage label to a Thread: *labels.Service on Bridge, *labels.ProtonService on
// Proton.
type labeler interface {
	Apply(ctx context.Context, threadID, label string) (labels.Result, error)
}

func registerLabelThread(ts *toolset) {
	d := ts.deps
	budget := quota.NewBudget(d.Quota, quota.LabelApplications, d.Config.Bridge.Username, d.Config.Limits.LabelApplicationsPerHour)
	var svc labeler = labels.New(ts.threads, d.Mailbox, budget)
	if d.Index != nil {
		svc = labels.NewProton(d.Index, d.Account, budget)
	}
	addTool(ts, &mcp.Tool{
		Name: "label_thread",
		Description: "Add one Triage label (" + triageLabelNames() + ") to every " +
			"message of a Thread. Folders and other labels are kept. Repeating a call is safe; after a partial " +
			"failure, call again to finish. Each call that changes something counts toward the hourly Thread label limit.",
		Annotations: &mcp.ToolAnnotations{IdempotentHint: true},
		InputSchema: inputSchema[labelThreadIn](map[string]string{"label": "one of: " + triageLabelNames()}),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in labelThreadIn) (*mcp.CallToolResult, labelThreadOut, error) {
		r, err := svc.Apply(ctx, in.ThreadID, in.Label)
		if r.ThreadID != "" {
			audit.SetThreadID(ctx, r.ThreadID)
		}
		if err != nil {
			return nil, labelThreadOut{}, labelError(ctx, err)
		}
		return nil, labelThreadOut(r), nil
	})
}

// labelError maps a labels error to an audit outcome and fixed agent-facing text.
func labelError(ctx context.Context, err error) error {
	var partial *labels.PartialError
	switch {
	case errors.As(err, &partial):
		return toolError(ctx, audit.Partial, partial.Error())
	case errors.Is(err, labels.ErrLimit):
		return toolError(ctx, audit.LimitExceeded, labels.ErrLimit.Error())
	case errors.Is(err, labels.ErrNotTriageLabel):
		return toolError(ctx, audit.InvalidInput, labels.ErrNotTriageLabel.Error())
	default:
		return mailboxError(ctx, err)
	}
}
