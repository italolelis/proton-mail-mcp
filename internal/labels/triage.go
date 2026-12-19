package labels

import (
	"context"
	"fmt"
	"slices"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
)

// Triage are the only labels the Mail server may add, in canonical order.
var Triage = []string{"Triage: Reply", "Triage: Waiting", "Triage: FYI", "Triage: Seen"}

// IsTriage reports whether name is exactly one of Triage.
func IsTriage(name string) bool { return slices.Contains(Triage, name) }

// ExistingTriage returns the Triage labels present among a Proton account's labels, in
// canonical order. Only labels count: a folder or system location that shares a Triage
// label's name is not one.
func ExistingTriage(ls []proton.Label) []string {
	present := map[string]bool{}
	for _, l := range ls {
		if l.Kind == proton.KindLabel {
			present[l.Name] = true
		}
	}
	out := []string{}
	for _, name := range Triage {
		if present[name] {
			out = append(out, name)
		}
	}
	return out
}

// EnsureTriage creates every Triage label the Proton account lacks. It never deletes, renames,
// moves or empties anything, so running it on every startup leaves existing labels and mail as
// they are.
func EnsureTriage(ctx context.Context, a proton.Account) error {
	ls, err := a.Labels(ctx)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, name := range ExistingTriage(ls) {
		have[name] = true
	}
	for _, name := range Triage {
		if have[name] {
			continue
		}
		if _, err := a.CreateLabel(ctx, name); err != nil {
			return fmt.Errorf("create Triage label: %w", err)
		}
	}
	return nil
}
