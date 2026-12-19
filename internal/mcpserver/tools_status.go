package mcpserver

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/audit"
	"github.com/italolelis/proton-mail-mcp/internal/threadindex"
)

// statusCatchUpWait bounds mailbox_status's catch-up, so the status answers promptly however
// Proton's event stream fares.
const statusCatchUpWait = 2 * time.Second

type statusIn struct{}

type statusOut struct {
	Access           string   `json:"access" jsonschema:"mailbox access: ok, unreachable, sign_in_needed, index_building or error"`
	PrimaryAddress   string   `json:"primary_address" jsonschema:"the mailbox owner's default sender address"`
	AllowedAddresses []string `json:"allowed_addresses" jsonschema:"the owner's addresses a draft may be sent from"`
	TriageLabels     []string `json:"triage_labels" jsonschema:"Triage labels that exist in the mailbox"`
	Note             string   `json:"note" jsonschema:"what the access state establishes"`
}

func registerStatus(ts *toolset) {
	addTool(ts, &mcp.Tool{
		Name: "mailbox_status",
		Description: "Report whether the mailbox can be used now, the owner's trusted addresses, " +
			"and which Triage labels exist. Call it before starting triage.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ statusIn) (*mcp.CallToolResult, statusOut, error) {
		catchUp(ctx, ts.deps.Index)
		a := ts.deps.Access.Assess(ctx)
		out := statusOut{
			Access:           string(a.State),
			PrimaryAddress:   ts.deps.Config.PrimaryAddress,
			AllowedAddresses: ts.deps.Config.AllowedAddresses,
			TriageLabels:     a.TriageLabels,
			Note:             a.Note,
		}
		if !a.Usable() {
			audit.SetOutcome(ctx, audit.BackendUnavailable)
		}
		return nil, out, nil
	})
}

// catchUp pulls the index's pending events for mailbox_status, for at most statusCatchUpWait.
// It never waits for the first build, and a failure is left for the assessment to report.
func catchUp(ctx context.Context, x *threadindex.Index) {
	if !x.Built() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, statusCatchUpWait)
	defer cancel()
	_ = x.CatchUp(ctx)
}
