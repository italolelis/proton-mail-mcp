package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strings"

	"github.com/ProtonMail/go-proton-api"
	"github.com/ProtonMail/gopenpgp/v2/crypto"
	"github.com/go-resty/resty/v2"
)

func reply(ctx context.Context, client *proton.Client, passphrase []byte, userKeys *crypto.KeyRing, input *bufio.Reader) error {
	subject, err := prompt(input, "Exact subject of the incoming test message", false)
	if err != nil {
		return err
	}
	if len(subject) == 0 {
		return errors.New("enter a subject to select the parent")
	}

	type conversation struct {
		ID             string
		ConversationID string
	}
	listed := make(map[string]string)
	details := make(map[string]string)
	client.AddPostRequestHook(func(_ *resty.Client, res *resty.Response) error {
		path := res.RawResponse.Request.URL.Path
		if !strings.Contains(path, "/mail/v4/messages") {
			return nil
		}
		var wire struct {
			Message  conversation
			Messages []conversation
		}
		if err := json.Unmarshal(res.Body(), &wire); err != nil {
			return fmt.Errorf("decode raw message response: %w", err)
		}
		if res.Request.Method == http.MethodGet && wire.Message.ID != "" {
			details[wire.Message.ID] = wire.Message.ConversationID
		}
		for _, msg := range wire.Messages {
			listed[msg.ID] = msg.ConversationID
		}
		return nil
	})

	parentID, err := findParent(ctx, client, string(subject))
	if err != nil {
		return err
	}
	parent, err := client.GetMessage(ctx, parentID)
	if err != nil {
		return fmt.Errorf("get parent: %w", err)
	}
	fmt.Printf("Parent ConversationID present in message list=%t, message detail=%t\n", listed[parentID] != "", details[parentID] != "")
	address, err := client.GetAddress(ctx, parent.AddressID)
	if err != nil {
		return fmt.Errorf("get parent mailbox address: %w", err)
	}
	addressKeys, err := address.Keys.Unlock(passphrase, userKeys)
	if err != nil {
		return fmt.Errorf("unlock address keys: %w", err)
	}
	recipient := parent.Sender
	if len(parent.ReplyTos) > 0 {
		recipient = parent.ReplyTos[0]
	}
	if recipient == nil || recipient.Address == "" {
		return errors.New("parent has no reply recipient")
	}
	replySubject := parent.Subject
	if !strings.HasPrefix(strings.ToLower(replySubject), "re:") {
		replySubject = "Re: " + replySubject
	}
	marker := "<" + rand.Text() + "@mail-server.invalid>"
	draft, err := client.CreateDraft(ctx, addressKeys, proton.CreateDraftReq{
		ParentID: parent.ID,
		Action:   proton.ReplyAction,
		Message: proton.DraftTemplate{
			Subject:    replySubject,
			Sender:     &mail.Address{Name: address.DisplayName, Address: address.Email},
			ToList:     []*mail.Address{recipient},
			MIMEType:   "text/plain",
			Body:       "Mail MCP prototype reply. Please leave this draft unsent.",
			ExternalID: marker,
		},
	})
	if err != nil {
		return fmt.Errorf("create reply draft: %w", err)
	}
	fmt.Printf("Reply draft created; marker=%s, ExternalID exact on create=%t\n", marker, draft.ExternalID == marker)
	saved, err := client.GetMessage(ctx, draft.ID)
	if err != nil {
		return fmt.Errorf("re-fetch created reply draft: %w", err)
	}
	parentConversation := details[parentID]
	if parentConversation == "" {
		parentConversation = listed[parentID]
	}
	draftConversation := details[saved.ID]
	fmt.Printf("Re-fetched message is a draft=%t\n", saved.IsDraft())
	fmt.Printf("Draft ConversationID present=%t, matches parent=%t\n", draftConversation != "", draftConversation != "" && draftConversation == parentConversation)
	fmt.Printf("ExternalID exact on read=%t, marker preserved ignoring angle brackets=%t\n", saved.ExternalID == marker, strings.Trim(saved.ExternalID, "<>") == strings.Trim(marker, "<>"))
	fmt.Println("Open the original conversation in Proton Mail to check that its reply draft opens there")
	return nil
}

func findParent(ctx context.Context, client *proton.Client, subject string) (string, error) {
	const pageSize = 50
	var id string
	for page := 0; ; page++ {
		messages, err := client.GetMessageMetadataPage(ctx, page, pageSize, proton.MessageFilter{Subject: subject})
		if err != nil {
			return "", fmt.Errorf("find parent: %w", err)
		}
		for _, msg := range messages {
			if msg.Subject != subject || msg.Flags&proton.MessageFlagReceived == 0 {
				continue
			}
			if id != "" && id != msg.ID {
				return "", errors.New("more than one incoming message has this subject; choose a unique test message")
			}
			id = msg.ID
		}
		if len(messages) < pageSize {
			break
		}
	}
	if id == "" {
		return "", errors.New("no incoming message matches the exact subject")
	}
	return id, nil
}
