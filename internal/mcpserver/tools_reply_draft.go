package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/audit"
	"github.com/italolelis/proton-mail-mcp/internal/drafts"
	"github.com/italolelis/proton-mail-mcp/internal/threadindex"
)

type saveReplyDraftIn struct {
	ThreadID string `json:"thread_id" jsonschema:"a thread_id returned by list_threads"`
	Body     string `json:"body" jsonschema:"plain-text reply body"`
	ReplyAll bool   `json:"reply_all,omitempty" jsonschema:"also CC the Thread's other participants; default false"`
}

func registerSaveReplyDraft(ts *toolset) {
	svc := draftService(ts.deps)
	var protonSvc *drafts.ProtonService
	if ts.deps.Account != nil {
		protonSvc = protonDraftService(ts.deps)
	}
	addTool(ts, &mcp.Tool{
		Name: "save_reply_draft",
		Description: "Save an unsent Reply draft to a Thread in Drafts for the owner to review. It is never sent. " +
			"The server answers the Thread's last incoming message: it writes to that message's Reply-To (else From), " +
			"sends from the owner address that received it and uses one \"Re:\" subject prefix. reply_all adds the " +
			"Thread's other participants as CC, never the owner's addresses. Each call counts toward the hourly " +
			"draft write limit. Proton Mail may show the draft apart from the rest of the Thread.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in saveReplyDraftIn) (*mcp.CallToolResult, draftOut, error) {
		if ts.deps.Account != nil {
			return saveProtonReply(ctx, ts.deps.Index, protonSvc, in)
		}
		t, err := ts.threads.Find(ctx, in.ThreadID)
		if err != nil {
			return nil, draftOut{}, mailboxError(ctx, err)
		}
		audit.SetThreadID(ctx, t.ID)
		d, err := svc.CreateReply(ctx, t, in.Body, in.ReplyAll)
		if err != nil {
			return nil, draftOut{}, draftError(ctx, err)
		}
		return nil, toDraftOut(d), nil
	})
}

// saveProtonReply is save_reply_draft on the Proton backend: the Thread comes from the index.
func saveProtonReply(ctx context.Context, index *threadindex.Index, svc *drafts.ProtonService,
	in saveReplyDraftIn,
) (*mcp.CallToolResult, draftOut, error) {
	t, err := index.Find(ctx, in.ThreadID)
	if err != nil {
		return nil, draftOut{}, mailboxError(ctx, err)
	}
	audit.SetThreadID(ctx, t.ID)
	d, err := svc.CreateReply(ctx, t, in.Body, in.ReplyAll)
	if err != nil {
		return nil, draftOut{}, draftError(ctx, err)
	}
	return nil, toDraftOut(d), nil
}
