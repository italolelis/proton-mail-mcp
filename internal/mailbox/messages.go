package mailbox

import (
	"context"
	"errors"
	"time"
)

// Message reading capabilities, added for Threads (ticket #3). Every read here preserves the
// message's flags: in particular it never marks unread mail as read.

// ErrMessageGone means a message is no longer at the Location it was found at.
var ErrMessageGone = errors.New("message no longer in the mailbox")

// Location is where one copy of a message sits: a folder and its IMAP UID in that folder. A
// Proton message has one location per folder or label it appears in. Locations are valid only
// while Bridge keeps the folder's UIDVALIDITY, so never persist them.
type Location struct {
	Folder string
	UID    uint32
	// UIDValidity is the folder's UIDVALIDITY when UID was read; zero when unknown.
	UIDValidity uint32
}

// HeaderMatch matches messages whose header Key contains Value (case-insensitive substring,
// as IMAP SEARCH HEADER does). Callers re-check matches on the fetched header.
type HeaderMatch struct {
	Key   string
	Value string
}

// Criteria narrows a Search. The zero value matches every message in the folder. Later tickets
// append fields.
type Criteria struct {
	// AnyHeader, when not empty, matches messages that satisfy at least one HeaderMatch.
	AnyHeader []HeaderMatch

	// Subject, From and To, when set, match messages whose header contains the value
	// (case-insensitive substring). To matches the To or the Cc header.
	Subject, From, To string
	// SentSince and SentBefore, when not zero, bound the Date header by calendar day as IMAP
	// SENTSINCE and SENTBEFORE do: only their dates count.
	SentSince, SentBefore time.Time
	// Unseen matches only messages without the \Seen flag.
	Unseen bool
}

// MessageMeta is a message's metadata: flags, arrival time and the requested header fields.
type MessageMeta struct {
	Location     Location
	Flags        []string
	InternalDate time.Time
	// Header is the raw header block holding only the requested fields, ending with a blank
	// line. It is untrusted data.
	Header []byte
}

// MessageReader searches and reads messages without changing their flags. Errors wrap
// ErrUnavailable or ErrAuth when the mailbox cannot be used at all.
type MessageReader interface {
	// Search returns the UIDs in folder that match c, in ascending order.
	Search(ctx context.Context, folder string, c Criteria) ([]uint32, error)
	// FetchMeta returns metadata for the given UIDs of folder, fetching only headerFields.
	// UIDs that no longer exist are skipped.
	FetchMeta(ctx context.Context, folder string, uids []uint32, headerFields []string) ([]MessageMeta, error)
	// FetchRaw returns at most maxBytes of the full RFC 5322 message at loc. ErrMessageGone means
	// the message is no longer there.
	FetchRaw(ctx context.Context, loc Location, maxBytes int64) ([]byte, error)
}
