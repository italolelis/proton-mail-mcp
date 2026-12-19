package protonapi

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/go-resty/resty/v2"
)

// go-proton-api's message structs drop the ConversationID the Proton API sends with every
// message: in metadata pages, single reads, draft writes and events. The adapter reads it from
// the raw responses of each call instead of forking the library (ADR-0002).

type conversationsKey struct{}

// conversations maps message IDs to ConversationIDs seen in one call's responses.
type conversations struct {
	mu sync.Mutex
	m  map[string]string
}

// withConversations returns ctx carrying a fresh record of the ConversationIDs its requests'
// responses hold.
func withConversations(ctx context.Context) (context.Context, *conversations) {
	c := &conversations{m: map[string]string{}}
	return context.WithValue(ctx, conversationsKey{}, c), c
}

// recordConversations is a response hook: it notes the ConversationIDs of a response to a
// request made under withConversations.
func recordConversations(_ *resty.Client, res *resty.Response) error {
	c, ok := res.Request.Context().Value(conversationsKey{}).(*conversations)
	if !ok {
		return nil
	}
	type ids struct{ ID, ConversationID string }
	type wire struct {
		ids
		// Message is set in events, which wrap the message.
		Message *ids
	}
	var doc struct {
		Message  *ids
		Messages []wire
	}
	if json.Unmarshal(res.Body(), &doc) != nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	add := func(m *ids) {
		if m != nil && m.ID != "" && m.ConversationID != "" {
			c.m[m.ID] = m.ConversationID
		}
	}
	add(doc.Message)
	for _, w := range doc.Messages {
		add(&w.ids)
		add(w.Message)
	}
	return nil
}

// of returns the ConversationID of message id; a message Proton gave none is a conversation
// of its own.
func (c *conversations) of(id string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if conv := c.m[id]; conv != "" {
		return conv
	}
	return id
}
