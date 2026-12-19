package mcpserver

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/audit"
	"github.com/italolelis/proton-mail-mcp/internal/drafts"
	"github.com/italolelis/proton-mail-mcp/internal/quota"
)

type createDraftIn struct {
	To      []string `json:"to" jsonschema:"recipient addresses; at least one"`
	Cc      []string `json:"cc,omitempty" jsonschema:"carbon-copy addresses"`
	Bcc     []string `json:"bcc,omitempty" jsonschema:"blind carbon-copy addresses"`
	Subject string   `json:"subject" jsonschema:"one-line subject"`
	Body    string   `json:"body" jsonschema:"plain-text body"`
	From    string   `json:"from,omitempty" jsonschema:"sender; one of mailbox_status allowed_addresses; defaults to the primary address"`
}

type draftOut struct {
	DraftID string   `json:"draft_id" jsonschema:"opaque ID of the Server draft, for later draft tools"`
	Kind    string   `json:"kind" jsonschema:"new or reply"`
	From    string   `json:"from"`
	To      []string `json:"to"`
	Cc      []string `json:"cc"`
	Bcc     []string `json:"bcc"`
	Subject string   `json:"subject"`
	Unsent  bool     `json:"unsent" jsonschema:"true: the draft sits unsent in Drafts for the owner to review"`
}

// draftService builds the Server draft service. Every caller shares the draft write budget,
// because the budget lives in the shared Limiter keyed by mailbox.
func draftService(d Deps) *drafts.Service {
	budget := quota.NewBudget(d.Quota, quota.DraftWrites, d.Config.PrimaryAddress, d.Config.Limits.DraftWritesPerHour)
	ids := drafts.Identities{Primary: d.Config.PrimaryAddress, Allowed: d.Config.AllowedAddresses}
	return drafts.NewService(d.Account, d.Index, drafts.NewCodec(d.Config.DraftSecret), budget, ids)
}

func registerCreateDraft(ts *toolset) {
	create, index := draftService(ts.deps).CreateNew, ts.deps.Index
	addTool(ts, &mcp.Tool{
		Name: "create_draft",
		Description: "Save an unsent New draft (one that starts a new Thread) in Drafts for the owner to review. " +
			"It is never sent. from defaults to the primary address and must be one of the owner's allowed addresses. " +
			"Each call counts toward the hourly draft write limit.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in createDraftIn) (*mcp.CallToolResult, draftOut, error) {
		// A New draft needs nothing from the index, so it does not wait for the first build.
		if index.Built() {
			if err := index.CatchUp(ctx); err != nil {
				return nil, draftOut{}, mailboxError(ctx, err)
			}
		}
		d, err := create(ctx, drafts.NewDraft{
			From: in.From, To: in.To, Cc: in.Cc, Bcc: in.Bcc, Subject: in.Subject, Body: in.Body,
		})
		if err != nil {
			return nil, draftOut{}, draftError(ctx, err)
		}
		return nil, toDraftOut(d), nil
	})
}

func toDraftOut(d drafts.Draft) draftOut {
	return draftOut{
		DraftID: d.ID, Kind: string(d.Kind), From: d.From,
		To: d.To, Cc: d.Cc, Bcc: d.Bcc, Subject: d.Subject, Unsent: d.Unsent,
	}
}

// draftError maps a drafts error to an audit outcome and fixed agent-facing text.
func draftError(ctx context.Context, err error) error {
	var in *drafts.InputError
	var unverified *drafts.UnverifiedError
	switch {
	case errors.As(err, &unverified):
		return toolError(ctx, audit.BackendError, drafts.ErrNotVerified.Error()+"; it may differ from the request. "+
			"draft_id: "+unverified.ID+"; check it in Drafts, then revise it with update_draft or leave it for the owner")
	case errors.As(err, &in):
		return toolError(ctx, audit.InvalidInput, in.Error())
	case errors.Is(err, drafts.ErrSenderNotAllowed):
		return toolError(ctx, audit.Forbidden, drafts.ErrSenderNotAllowed.Error())
	case errors.Is(err, drafts.ErrNoParent):
		return toolError(ctx, audit.InvalidInput, drafts.ErrNoParent.Error())
	case errors.Is(err, drafts.ErrNoSender):
		return toolError(ctx, audit.Forbidden, drafts.ErrNoSender.Error())
	case errors.Is(err, drafts.ErrLimit):
		return toolError(ctx, audit.LimitExceeded, drafts.ErrLimit.Error())
	case errors.Is(err, drafts.ErrNotServerDraft):
		return toolError(ctx, audit.Forbidden, "draft_id is not a draft this server created")
	case errors.Is(err, drafts.ErrNotFound):
		return toolError(ctx, audit.NotFound, drafts.ErrNotFound.Error())
	case errors.Is(err, drafts.ErrAmbiguous):
		return toolError(ctx, audit.BackendError, drafts.ErrAmbiguous.Error())
	case errors.Is(err, drafts.ErrNotVerified):
		return toolError(ctx, audit.BackendError, drafts.ErrNotVerified.Error()+"; check Drafts before retrying")
	default:
		return mailboxError(ctx, err)
	}
}
