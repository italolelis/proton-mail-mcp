package app_test

import (
	"slices"
	"testing"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

// protonDrafts are the drafts in h's Proton account, with their bodies, oldest first.
func protonDrafts(h *testkit.Harness) []proton.FullMessage { return h.Proton.Drafts() }

// trashed is how many messages of h's Proton account are in Trash.
func trashed(t *testing.T, h *testkit.Harness) int {
	t.Helper()
	n := 0
	for _, m := range protonMessages(t, h) {
		if slices.Contains(m.LabelIDs, proton.TrashLabel) {
			n++
		}
	}
	return n
}

func TestProtonUpdateDraftChangesANewDraftInPlace(t *testing.T) {
	// The Proton harness leaves the Bridge draft-replacement switch off: it does not apply here.
	h := startProtonReady(t)
	old := createDraft(t, h)
	before := protonDrafts(h)

	got := updateDraft(t, h, map[string]any{
		"draft_id": old.DraftID,
		"to":       []string{"dora@example.org"},
		"cc":       []string{},
		"subject":  "Revised numbers",
		"body":     "Hi Dora,\nrevised.\n",
	})

	if got.DraftID != old.DraftID || got.Kind != "new" || !got.Unsent || got.From != testkit.PrimaryAddress {
		t.Errorf("result = %+v, want the same draft_id, kind new, unsent, primary sender", got)
	}
	if !slices.Equal(got.To, []string{"dora@example.org"}) || len(got.Cc) != 0 ||
		!slices.Equal(got.Bcc, []string{"cleo@example.org"}) || got.Subject != "Revised numbers" {
		t.Errorf("result fields = %+v, want new to and subject, cleared cc, kept bcc", got)
	}
	after := protonDrafts(h)
	if len(after) != 1 || after[0].ID != before[0].ID {
		t.Fatalf("drafts after the update = %d, want the one draft changed in place", len(after))
	}
	d := savedDrafts(t, h)[0]
	if d.body != "Hi Dora,\nrevised.\n" || d.subject != "Revised numbers" || !d.unsent ||
		!slices.Equal(d.to, []string{"dora@example.org"}) || len(d.cc) != 0 || !slices.Equal(d.bcc, []string{"cleo@example.org"}) {
		t.Errorf("saved draft = %+v", d)
	}
	if serverDraftID(t, h, d) != old.DraftID {
		t.Errorf("updated draft's ExternalID %q is not the marker of %q", d.messageID, old.DraftID)
	}
	if d.messageID == before[0].ExternalID {
		t.Error("updated draft kept the old stamp; want a fresh one for the new content")
	}
	if n := trashed(t, h); n != 0 {
		t.Errorf("%d messages in Trash, want none", n)
	}
}
