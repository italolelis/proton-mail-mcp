package protonapi_test

import (
	"context"
	"slices"
	"testing"

	gpa "github.com/ProtonMail/go-proton-api"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/protonserver"
)

func TestEventsStreamTheChangesAfterTheLatestEvent(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	owner := s.Owner()
	read := owner.Import(protonserver.Literal("ann@sender.test", s.Email, "Old", "Old"), true, proton.InboxLabel)
	gone := owner.Import(protonserver.Literal("ann@sender.test", s.Email, "Gone", "Gone"), true, proton.InboxLabel)
	ctx := context.Background()
	a := s.Account()
	since, err := a.LatestEventID(ctx)
	if err != nil || since == "" {
		t.Fatalf("latest event = %q, %v", since, err)
	}

	added := owner.Import(protonserver.Literal("bob@sender.test", s.Email, "New", "New"), true, proton.InboxLabel)
	s.SetConversation("conversation-9", added)
	if err := owner.MarkMessagesRead(ctx, read); err != nil {
		t.Fatal(err)
	}
	if err := owner.DeleteMessage(ctx, gone); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.CreateLabel(ctx, gpa.CreateLabelReq{Name: "Projects", Type: gpa.LabelTypeLabel}); err != nil {
		t.Fatal(err)
	}

	var messages []proton.MessageChange
	var labels []proton.LabelChange
	for {
		ev, err := a.EventsSince(ctx, since)
		if err != nil {
			t.Fatalf("events since %s: %v", since, err)
		}
		if ev.Next == "" {
			t.Fatal("events carry no next event ID")
		}
		messages, labels = append(messages, ev.Messages...), append(labels, ev.Labels...)
		since = ev.Next
		if !ev.More {
			break
		}
	}

	last := map[string]proton.MessageChange{}
	for _, c := range messages {
		last[c.ID] = c
	}
	if c := last[added]; !slices.ContainsFunc(messages, func(c proton.MessageChange) bool { return c.ID == added && c.Kind == proton.Created }) ||
		c.Message.Subject != "New" || c.Message.ConversationID != "conversation-9" {
		t.Errorf("created message changes for %s: %+v", added, c)
	}
	if c := last[read]; c.Kind != proton.Updated || c.Message.Unread {
		t.Errorf("last change for the message marked read = %+v, want an update to read", c)
	}
	if c := last[gone]; c.Kind != proton.Deleted {
		t.Errorf("last change for the deleted message = %+v, want deleted", c)
	}
	if !slices.ContainsFunc(labels, func(c proton.LabelChange) bool {
		return c.Kind == proton.Created && c.Label.Name == "Projects" && c.Label.Kind == proton.KindLabel
	}) {
		t.Errorf("label changes = %+v, want Projects created", labels)
	}

	// Nothing new: the stream answers with no changes and stays put.
	ev, err := a.EventsSince(ctx, since)
	if err != nil || len(ev.Messages) != 0 || ev.More {
		t.Errorf("events with nothing new = %+v, %v", ev, err)
	}
}
