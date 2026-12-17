// Package access assesses whether the mailbox can be used now. mailbox_status and /healthz
// share one assessment, so an agent and a monitor never disagree.
//
// What an "ok" assessment establishes: Bridge is reachable on loopback, accepted the IMAP
// login, and served its mailbox list. Bridge keeps serving cached mail while Proton is
// unreachable, so "ok" does not prove Proton sync or writes work; writes surface that when
// they fail. Bridge refuses LOGIN with the same NO for a wrong credential and for an account
// whose Proton session was revoked, so both are "auth_failed".
package access

import (
	"context"
	"errors"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
)

// State is the mailbox-access state.
type State string

// States.
const (
	// OK: Bridge reachable, login accepted, mailbox list served.
	OK State = "ok"
	// Unreachable: Bridge refused, reset or did not answer the connection.
	Unreachable State = "unreachable"
	// AuthFailed: Bridge refused the login (wrong credential or signed-out account).
	AuthFailed State = "auth_failed"
	// Error: Bridge answered but the mailbox list failed.
	Error State = "error"
)

// Note tells an agent what an OK state does and does not establish.
const Note = "ok means Bridge accepted the IMAP login and listed the mailbox from its local cache; " +
	"it does not prove that Bridge is in sync with Proton or that writes will succeed."

// Assessment is the outcome of one check.
type Assessment struct {
	State State
	// Folders is the mailbox list when State is OK.
	Folders []mailbox.Folder
}

// Usable reports whether the mailbox can be used.
func (a Assessment) Usable() bool { return a.State == OK }

// Assessor checks mailbox access.
type Assessor struct {
	mailbox mailbox.FolderLister
}

// New returns an Assessor over the given mailbox.
func New(m mailbox.FolderLister) *Assessor { return &Assessor{mailbox: m} }

// Assess checks access now; it does not cache, so recovery shows on the next call.
func (a *Assessor) Assess(ctx context.Context) Assessment {
	folders, err := a.mailbox.Folders(ctx)
	switch {
	case err == nil:
		return Assessment{State: OK, Folders: folders}
	case errors.Is(err, mailbox.ErrAuth):
		return Assessment{State: AuthFailed}
	case errors.Is(err, mailbox.ErrUnavailable):
		return Assessment{State: Unreachable}
	default:
		return Assessment{State: Error}
	}
}
