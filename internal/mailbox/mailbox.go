// Package mailbox is the port between the Mail server's rules and the mailbox backend.
//
// It holds domain types, errors and small capability interfaces; it never imports an IMAP
// library. Domain packages consume these interfaces; internal/imapbridge implements them
// against Bridge. A ticket that needs a new capability declares it in its own file here (for
// example threads.go) and implements it in its own file in imapbridge, so tickets add files
// rather than edit shared ones.
package mailbox

import (
	"context"
	"errors"
)

// Errors every backend operation can wrap. They describe the kind of failure only; their text
// is safe to show an agent.
var (
	// ErrUnavailable means Bridge could not be reached: connection refused, reset or timed out.
	ErrUnavailable = errors.New("mailbox unreachable")
	// ErrAuth means Bridge refused the login. Bridge gives the same refusal for a wrong
	// credential and for an account whose Proton session was lost, so the two are one state.
	ErrAuth = errors.New("mailbox login refused")
)

// Folder is one mailbox as Bridge lists it, such as "INBOX", "Folders/Work" or
// "Labels/Triage: Reply".
type Folder struct {
	Name string
	// Attrs are the IMAP mailbox attributes, such as `\Drafts` or `\Noselect`.
	Attrs []string
}

// FolderLister lists the mailbox's folders and labels. Errors wrap ErrUnavailable or ErrAuth
// when the mailbox cannot be used at all.
type FolderLister interface {
	Folders(ctx context.Context) ([]Folder, error)
}
