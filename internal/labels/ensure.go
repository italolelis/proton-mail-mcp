package labels

import (
	"context"
	"slices"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
)

// Store is the part of the mailbox EnsureTriage needs.
type Store interface {
	mailbox.FolderLister
	mailbox.LabelWriter
}

// EnsureTriage creates every Triage label the mailbox lacks. It never deletes, renames or
// empties anything, so running it on every startup leaves existing labels and mail as they are.
func EnsureTriage(ctx context.Context, s Store) error {
	folders, err := s.Folders(ctx)
	if err != nil {
		return err
	}
	have := mailbox.ExistingTriageLabels(folders)
	for _, l := range mailbox.TriageLabels {
		if slices.Contains(have, l) {
			continue
		}
		if err := s.CreateLabel(ctx, l); err != nil {
			return err
		}
	}
	return nil
}
