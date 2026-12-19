package access

import (
	"context"
	"errors"

	"github.com/italolelis/proton-mail-mcp/internal/labels"
	"github.com/italolelis/proton-mail-mcp/internal/proton"
)

// States only the Proton backend reports.
const (
	// SignInNeeded: the Proton session is missing, expired or revoked; the owner must run the
	// sign-in command.
	SignInNeeded State = "sign_in_needed"
	// IndexBuilding: Proton answers, but the first build of the Thread index has not
	// completed yet.
	IndexBuilding State = "index_building"
)

// ProtonNote tells an agent what an OK state does and does not establish on the Proton
// backend.
const ProtonNote = "ok means the Proton session is valid, Proton answered just now, and the first " +
	"Thread index build has completed; it does not prove that writes will succeed."

// Proton checks access on the Proton backend.
type Proton struct {
	account proton.Account
	built   func() bool
}

// NewProton returns a Checker over account; built reports whether the first Thread index
// build has completed.
func NewProton(account proton.Account, built func() bool) *Proton {
	return &Proton{account: account, built: built}
}

// Assess implements Checker.
func (p *Proton) Assess(ctx context.Context) Assessment {
	ls, err := p.account.Labels(ctx)
	res := Assessment{State: Error, TriageLabels: []string{}, Note: ProtonNote}
	switch {
	case err == nil:
		res.TriageLabels = labels.ExistingTriage(ls)
		res.State = OK
		if !p.built() {
			res.State = IndexBuilding
		}
	case errors.Is(err, proton.ErrSignInNeeded):
		res.State = SignInNeeded
	case errors.Is(err, proton.ErrUnavailable):
		res.State = Unreachable
	}
	return res
}
