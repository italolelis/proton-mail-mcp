package protonapi_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/protonserver"
)

func TestMessageMetadataCarriesTheConversationProtonSends(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	owner := s.Owner()
	first := owner.Import(protonserver.Literal("ann@sender.test", s.Email, "Plans", "Shall we?"), true, proton.InboxLabel)
	reply := owner.Import(protonserver.Literal("ann@sender.test", s.Email, "Re: Plans", "Well?"), false, proton.InboxLabel)
	alone := owner.Import(protonserver.Literal("bob@sender.test", s.Email, "Other", "Hi"), false, proton.InboxLabel)
	s.SetConversation("conversation-1", first, reply)
	ctx := context.Background()
	a := s.Account()

	page, err := a.MessagePage(ctx, 0, 150)
	if err != nil {
		t.Fatalf("message page: %v", err)
	}
	byID := map[string]proton.Message{}
	for _, m := range page {
		byID[m.ID] = m
	}
	if len(byID) != 3 {
		t.Fatalf("page has %d messages, want 3", len(byID))
	}
	m := byID[first]
	if m.ConversationID != "conversation-1" || byID[reply].ConversationID != "conversation-1" {
		t.Errorf("conversations = %q, %q; want both conversation-1", m.ConversationID, byID[reply].ConversationID)
	}
	if m.Subject != "Plans" || m.From.Address != "ann@sender.test" || len(m.To) != 1 || m.To[0].Address != s.Email {
		t.Errorf("metadata = %+v", m)
	}
	if !m.Unread || byID[reply].Unread || m.Draft || m.Sent || m.AddressID != s.AddressID {
		t.Errorf("flags of %+v", m)
	}
	if !slices.Contains(m.LabelIDs, proton.InboxLabel) || m.Time.IsZero() {
		t.Errorf("labels %v, time %v", m.LabelIDs, m.Time)
	}
	// A message Proton gives no conversation is a conversation of its own.
	if got := byID[alone].ConversationID; got != alone {
		t.Errorf("conversation of a lone message = %q, want its own ID %q", got, alone)
	}

	one, err := a.Message(ctx, reply)
	if err != nil {
		t.Fatalf("message: %v", err)
	}
	if one.ConversationID != "conversation-1" || one.Subject != "Re: Plans" {
		t.Errorf("message = %+v", one)
	}
}

func TestFetchedMessagesAreDecrypted(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	id := s.Owner().Import(protonserver.Literal("ann@sender.test", s.Email, "Plans", "Shall we meet on Friday?"), true, proton.InboxLabel)
	s.SetConversation("conversation-1", id)

	m, err := s.Account().FetchMessage(context.Background(), id)

	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if m.Body != "Shall we meet on Friday?" || m.MIMEType != "text/plain" {
		t.Errorf("body = %q (%s), want the plain text", m.Body, m.MIMEType)
	}
	if m.ConversationID != "conversation-1" || m.Subject != "Plans" {
		t.Errorf("metadata = %+v", m.Message)
	}
}

func TestAMissingMessageIsNotFound(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	a := s.Account()

	if _, err := a.Message(context.Background(), "no-such-message"); !errors.Is(err, proton.ErrNotFound) {
		t.Errorf("message = %v, want ErrNotFound", err)
	}
	if _, err := a.FetchMessage(context.Background(), "no-such-message"); !errors.Is(err, proton.ErrNotFound) {
		t.Errorf("fetch = %v, want ErrNotFound", err)
	}
}

func TestAMultipartMessageIsFetchedAsItsTextPart(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	literal := "From: ann@sender.test\r\nTo: " + s.Email + "\r\nSubject: Plans\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=b1\r\n\r\n" +
		"--b1\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nPlain words\r\n" +
		"--b1\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p>Rich words</p>\r\n--b1--\r\n"
	id := s.Owner().Import(literal, true, proton.InboxLabel)

	m, err := s.Account().FetchMessage(context.Background(), id)

	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if m.MIMEType != "text/plain" || m.Body != "Plain words" {
		t.Errorf("body = %q (%s), want the text/plain part", m.Body, m.MIMEType)
	}
}

func TestFetchedMessagesListTheirAttachments(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	literal := "From: ann@sender.test\r\nTo: " + s.Email + "\r\nSubject: Report\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=b1\r\n\r\n" +
		"--b1\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nSee the report.\r\n" +
		"--b1\r\nContent-Type: application/pdf; name=\"report.pdf\"\r\n" +
		"Content-Disposition: attachment; filename=\"report.pdf\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
		"UERGLUNPTlRFTlQ=\r\n--b1--\r\n"
	id := s.Owner().Import(literal, true, proton.InboxLabel)

	m, err := s.Account().FetchMessage(context.Background(), id)

	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if m.Body != "See the report." {
		t.Errorf("body = %q, want the text part", m.Body)
	}
	// The fake server does not record attachment sizes; the live suite checks them.
	want := []proton.Attachment{{Name: "report.pdf", MIMEType: "application/pdf"}}
	if !slices.Equal(m.Attachments, want) {
		t.Errorf("attachments = %+v, want %+v", m.Attachments, want)
	}
}
