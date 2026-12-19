package protonapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"testing"

	"github.com/ProtonMail/gluon/rfc822"
	gpa "github.com/ProtonMail/go-proton-api"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/protonserver"
)

func TestAReplyDraftIsCreatedWithItsParentAndAction(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	owner := s.Owner()
	ctx := context.Background()
	// The fake drops the Message-ID of imported mail, so the parent is a message the owner
	// wrote with one; the fake places a reply by its parent's Message-ID.
	parentMsg, err := owner.CreateDraft(ctx, owner.AddrKR, gpa.CreateDraftReq{Message: gpa.DraftTemplate{
		Subject: "Plans", Sender: &mail.Address{Address: s.Email}, Body: "Shall we?",
		MIMEType: rfc822.TextPlain, ExternalID: "plans@sender.test",
	}})
	if err != nil {
		t.Fatal(err)
	}
	parent := parentMsg.ID
	a := s.Account()
	calls := s.Calls()

	draft, err := a.CreateDraft(ctx, proton.Draft{
		AddressID:  s.AddressID,
		From:       mail.Address{Address: s.Email},
		To:         []mail.Address{{Name: "Ann", Address: "ann@sender.test"}},
		Subject:    "Re: Plans",
		Body:       "Yes, Friday.",
		ExternalID: "marker.123@mail-mcp",
		ParentID:   parent,
		Action:     proton.ReplyAll,
	})

	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	if !draft.Draft || draft.ExternalID != "marker.123@mail-mcp" || draft.Subject != "Re: Plans" {
		t.Errorf("draft = %+v", draft)
	}
	sent := draftRequest(t, calls, http.MethodPost)
	if sent.ParentID != parent || sent.Action != 1 {
		t.Errorf("draft request parent %q action %d, want %q and reply-all (1)", sent.ParentID, sent.Action, parent)
	}
	saved, err := owner.GetMessage(ctx, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if refs := saved.ParsedHeaders.Values["References"]; len(refs) == 0 || !strings.Contains(refs[0], "plans@sender.test") {
		t.Errorf("draft References = %v, want the parent's Message-ID", refs)
	}
	full, err := a.FetchMessage(ctx, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if full.Body != "Yes, Friday." || len(full.To) != 1 || full.To[0].Address != "ann@sender.test" || full.From.Address != s.Email {
		t.Errorf("saved draft = %+v", full)
	}
}

func TestANewDraftHasNoParentAndIsUpdatedInPlace(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	ctx := context.Background()
	a := s.Account()
	calls := s.Calls()

	draft, err := a.CreateDraft(ctx, proton.Draft{
		AddressID:  s.AddressID,
		From:       mail.Address{Address: s.Email},
		To:         []mail.Address{{Address: "bob@sender.test"}},
		Subject:    "Hello",
		Body:       "First words",
		ExternalID: "marker.456@mail-mcp",
	})
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	if sent := draftRequest(t, calls, http.MethodPost); sent.ParentID != "" {
		t.Errorf("new draft sent parent %q, want none", sent.ParentID)
	}

	updated, err := a.UpdateDraft(ctx, draft.ID, proton.Draft{
		AddressID:  s.AddressID,
		From:       mail.Address{Address: s.Email},
		To:         []mail.Address{{Address: "bob@sender.test"}, {Address: "cat@sender.test"}},
		Subject:    "Hello again",
		Body:       "Second words",
		ExternalID: "marker.456@mail-mcp",
	})

	if err != nil {
		t.Fatalf("update draft: %v", err)
	}
	if updated.ID != draft.ID {
		t.Errorf("updated draft ID = %s, want the same %s", updated.ID, draft.ID)
	}
	full, err := a.FetchMessage(ctx, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if full.Body != "Second words" || full.Subject != "Hello again" || len(full.To) != 2 || full.ExternalID != "marker.456@mail-mcp" {
		t.Errorf("updated draft = %+v", full)
	}
}

func TestADraftKeepsItsBlindCopies(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	ctx := context.Background()
	a := s.Account()

	draft, err := a.CreateDraft(ctx, proton.Draft{
		AddressID:  s.AddressID,
		From:       mail.Address{Address: s.Email},
		To:         []mail.Address{{Address: "bob@sender.test"}},
		BCC:        []mail.Address{{Address: "cleo@sender.test"}},
		Subject:    "Hello",
		Body:       "Words",
		ExternalID: "marker.789@mail-mcp",
	})
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}

	full, err := a.FetchMessage(ctx, draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(full.BCC) != 1 || full.BCC[0].Address != "cleo@sender.test" {
		t.Errorf("draft BCC = %v, want cleo@sender.test", full.BCC)
	}
}

func TestUpdatingAMissingDraftIsNotFound(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()

	_, err := s.Account().UpdateDraft(context.Background(), "no-such-draft", proton.Draft{
		AddressID: s.AddressID, From: mail.Address{Address: s.Email}, Subject: "x", Body: "x",
	})

	if !errors.Is(err, proton.ErrNotFound) {
		t.Errorf("update = %v, want ErrNotFound", err)
	}
}

type draftReq struct {
	ParentID string
	Action   int
}

// draftRequest returns the last draft-writing request the adapter sent with method.
func draftRequest(t *testing.T, calls *protonserver.Calls, method string) draftReq {
	t.Helper()
	var req draftReq
	found := false
	for _, c := range calls.All() {
		if c.Method == method && strings.HasPrefix(c.URL.Path, "/mail/v4/messages") && strings.Contains(string(c.RequestBody), `"Message"`) {
			req, found = draftReq{}, true
			if err := json.Unmarshal(c.RequestBody, &req); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !found {
		t.Fatalf("no %s draft request was sent", method)
	}
	return req
}
