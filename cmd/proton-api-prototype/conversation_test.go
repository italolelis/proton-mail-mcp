package main

import (
	"net/http"
	"testing"
)

// Response shapes follow Proton's /mail/v4/messages API: a metadata page lists Messages,
// a single message read returns Message. go-proton-api drops ConversationID from both.
const (
	parentDetail = `{"Code":1000,"Message":{"ID":"parent","ConversationID":"conv-1","Subject":"Test"}}`
	draftDetail  = `{"Code":1000,"Message":{"ID":"draft","ConversationID":"conv-1","Subject":"Re: Test"}}`
	otherDraft   = `{"Code":1000,"Message":{"ID":"draft","ConversationID":"conv-2","Subject":"Re: Test"}}`
	metadataPage = `{"Code":1000,"Messages":[{"ID":"parent","ConversationID":"conv-1"}],"Stale":0}`
)

func TestConversationsMatchWhenParentAndDraftShareAConversation(t *testing.T) {
	c := newConversations()
	mustRecord(t, c, http.MethodGet, "/api/mail/v4/messages/parent", parentDetail)
	mustRecord(t, c, http.MethodGet, "/api/mail/v4/messages/draft", draftDetail)
	if got := c.report("parent", "draft"); got != "Parent ConversationID present=true, draft ConversationID present=true, match=true" {
		t.Fatalf("report = %q", got)
	}
}

func TestConversationsReportADifferentConversation(t *testing.T) {
	c := newConversations()
	mustRecord(t, c, http.MethodPost, "/api/mail/v4/messages", metadataPage)
	mustRecord(t, c, http.MethodGet, "/api/mail/v4/messages/draft", otherDraft)
	if got := c.report("parent", "draft"); got != "Parent ConversationID present=true, draft ConversationID present=true, match=false" {
		t.Fatalf("report = %q", got)
	}
}

func TestConversationsReportAMissingConversationAsNoMatch(t *testing.T) {
	c := newConversations()
	mustRecord(t, c, http.MethodGet, "/api/mail/v4/messages/parent", parentDetail)
	mustRecord(t, c, http.MethodGet, "/api/core/v4/users", `{"Code":1000,"User":{"ID":"draft"}}`)
	if got := c.report("parent", "draft"); got != "Parent ConversationID present=true, draft ConversationID present=false, match=false" {
		t.Fatalf("report = %q", got)
	}
}

func mustRecord(t *testing.T, c *conversations, method, path, body string) {
	t.Helper()
	if err := c.record(method, path, []byte(body)); err != nil {
		t.Fatal(err)
	}
}
