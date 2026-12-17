package mailbox

import "context"

// DraftsMailbox is the mailbox Bridge exposes for Proton drafts (special use \Drafts). It is the
// only destination for draft writes.
const DraftsMailbox = "Drafts"

// FlagDraft is the IMAP flag of an unsent draft.
const FlagDraft = `\Draft`

// StoredDraft is one item in DraftsMailbox, read without changing its flags.
type StoredDraft struct {
	// UID identifies the item in DraftsMailbox for the current connection epoch only: Bridge
	// may renumber after a resync, so never persist it.
	UID uint32
	// Flags are the item's IMAP flags, such as `\Draft`.
	Flags []string
	// Header is the item's raw RFC 5322 header block.
	Header []byte
}

// DraftStore writes and finds items in DraftsMailbox. Errors wrap ErrUnavailable or ErrAuth
// when the mailbox cannot be used at all.
type DraftStore interface {
	// AppendDraft saves raw (an RFC 5322 message with CRLF line endings) in DraftsMailbox as
	// an unsent draft.
	AppendDraft(ctx context.Context, raw []byte) error
	// FindDrafts returns the items in DraftsMailbox whose Message-ID header contains fragment.
	FindDrafts(ctx context.Context, fragment string) ([]StoredDraft, error)
}
