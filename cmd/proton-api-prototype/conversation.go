package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// conversations keeps the ConversationID of each message seen in raw /mail/v4/messages
// responses, because go-proton-api's message structs drop that field.
type conversations struct {
	listed map[string]string
	detail map[string]string
}

func newConversations() *conversations {
	return &conversations{listed: make(map[string]string), detail: make(map[string]string)}
}

type wireMessage struct {
	ID             string
	ConversationID string
}

// record reads ConversationIDs from a raw API response; other routes are ignored.
func (c *conversations) record(method, path string, body []byte) error {
	if !strings.Contains(path, "/mail/v4/messages") {
		return nil
	}
	var wire struct {
		Message  wireMessage
		Messages []wireMessage
	}
	if err := json.Unmarshal(body, &wire); err != nil {
		return fmt.Errorf("decode raw message response: %w", err)
	}
	if method == http.MethodGet && wire.Message.ID != "" {
		c.detail[wire.Message.ID] = wire.Message.ConversationID
	}
	for _, msg := range wire.Messages {
		c.listed[msg.ID] = msg.ConversationID
	}
	return nil
}

// of returns a message's ConversationID, preferring a single-message read over a list entry.
func (c *conversations) of(id string) string {
	if conversation := c.detail[id]; conversation != "" {
		return conversation
	}
	return c.listed[id]
}

func (c *conversations) report(parentID, draftID string) string {
	parent, draft := c.of(parentID), c.of(draftID)
	return fmt.Sprintf("Parent ConversationID present=%t, draft ConversationID present=%t, match=%t", parent != "", draft != "", parent != "" && parent == draft)
}
