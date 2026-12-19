package protonapi_test

import (
	"context"
	"slices"
	"testing"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/protonserver"
)

func TestCreatedLabelsAreAppliedToMessagesInPlace(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	owner := s.Owner()
	first := owner.Import(protonserver.Literal("ann@sender.test", s.Email, "Plans", "One"), true, proton.InboxLabel)
	second := owner.Import(protonserver.Literal("ann@sender.test", s.Email, "Re: Plans", "Two"), true, proton.InboxLabel)
	ctx := context.Background()
	a := s.Account()

	created, err := a.CreateLabel(ctx, "Triage: FYI")
	if err != nil {
		t.Fatalf("create label: %v", err)
	}
	if created.ID == "" || created.Name != "Triage: FYI" || created.Kind != proton.KindLabel {
		t.Errorf("created = %+v, want a label named Triage: FYI", created)
	}
	ls, err := a.Labels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(ls, created) {
		t.Errorf("labels %+v lack the created %+v", ls, created)
	}
	if !slices.ContainsFunc(ls, func(l proton.Label) bool { return l.ID == proton.InboxLabel && l.Kind == proton.KindSystem }) {
		t.Errorf("labels %+v lack the Inbox system location", ls)
	}

	if err := a.LabelMessages(ctx, created.ID, []string{first, second}); err != nil {
		t.Fatalf("label messages: %v", err)
	}
	// Applying it again is not an error.
	if err := a.LabelMessages(ctx, created.ID, []string{first}); err != nil {
		t.Fatalf("label messages again: %v", err)
	}
	for _, id := range []string{first, second} {
		m, err := owner.GetMessage(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(m.LabelIDs, created.ID) || !slices.Contains(m.LabelIDs, proton.InboxLabel) {
			t.Errorf("message %s labels = %v, want Inbox and %s", id, m.LabelIDs, created.ID)
		}
	}
}
