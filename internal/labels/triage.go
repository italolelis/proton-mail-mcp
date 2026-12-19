package labels

import (
	"context"
	"fmt"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
	"github.com/italolelis/proton-mail-mcp/internal/proton"
)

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
	for _, name := range mailbox.TriageLabels {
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
	for _, name := range mailbox.TriageLabels {
		if have[name] {
			continue
		}
		if _, err := a.CreateLabel(ctx, name); err != nil {
			return fmt.Errorf("create Triage label: %w", err)
		}
	}
	return nil
}
