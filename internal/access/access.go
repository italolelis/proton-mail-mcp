// Package access assesses whether the mailbox can be used now. mailbox_status and /healthz
// share one assessment, so an agent and a monitor never disagree.
//
// What an "ok" assessment establishes: the stored Proton session is valid, Proton answered
// just now, and the first build of the Thread index has completed. It does not prove that
// writes will succeed; writes surface that when they fail.
package access

import (
	"context"
	"errors"

	"github.com/italolelis/proton-mail-mcp/internal/labels"
	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/threadindex"
)

// State is the mailbox-access state.
type State string

// States.
const (
	// OK: Proton answered with the stored session and the Thread index is built.
	OK State = "ok"
	// Unreachable: Proton refused, reset or did not answer the connection.
	Unreachable State = "unreachable"
	// SignInNeeded: the Proton session is missing, expired or revoked; the owner must run the
	// sign-in command.
	SignInNeeded State = "sign_in_needed"
	// IndexBuilding: Proton answers, but the first build of the Thread index has not
	// completed yet.
	IndexBuilding State = "index_building"
	// Error: Proton answered with any other failure.
	Error State = "error"
)

// Checker assesses mailbox access now, without caching, so recovery shows on the next call.
type Checker interface {
	Assess(ctx context.Context) Assessment
}

// Note tells an agent what an OK state does and does not establish.
const Note = "ok means the Proton session is valid, Proton answered just now, and the first " +
	"Thread index build has completed; it does not prove that writes will succeed."

// Assessment is the outcome of one check.
type Assessment struct {
	State State
	// TriageLabels are the Triage labels that exist, in canonical order; empty when the
	// mailbox could not be read.
	TriageLabels []string
	// Note tells an agent what an OK state does and does not establish.
	Note string
}

// Usable reports whether the mailbox can be used.
func (a Assessment) Usable() bool { return a.State == OK }

// Assessor checks access to a Proton account.
type Assessor struct {
	account proton.Account
	built   func() bool
}

// New returns an Assessor over account; built reports whether the first Thread index build
// has completed.
func New(account proton.Account, built func() bool) *Assessor {
	return &Assessor{account: account, built: built}
}

// Assess implements Checker.
func (a *Assessor) Assess(ctx context.Context) Assessment {
	ls, err := a.account.Labels(ctx)
	res := Assessment{State: StateOf(err), TriageLabels: []string{}, Note: Note}
	if err == nil {
		res.TriageLabels = labels.ExistingTriage(ls)
		if !a.built() {
			res.State = IndexBuilding
		}
	}
	return res
}

// StateOf is the access state an error of the Proton account or the Thread index stands for:
// OK for nil, SignInNeeded, Unreachable or IndexBuilding for theirs, Error for any other.
func StateOf(err error) State {
	switch {
	case err == nil:
		return OK
	case errors.Is(err, proton.ErrSignInNeeded):
		return SignInNeeded
	case errors.Is(err, proton.ErrUnavailable):
		return Unreachable
	case errors.Is(err, threadindex.ErrBuilding):
		return IndexBuilding
	}
	return Error
}
