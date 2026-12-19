package app_test

import (
	"context"
	"net/mail"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

// start runs the Mail server against a fresh in-memory Proton account and waits until its
// startup, the first index build included, has completed.
func start(t *testing.T, opts ...func(*config.Config)) *testkit.Harness {
	t.Helper()
	h := testkit.Start(t, opts...)
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup: %v", err)
	}
	return h
}

// delivery says where a test message lands and in what state.
type delivery struct {
	// sent puts it in Sent, as mail the owner sent; otherwise it is received in the inbox.
	sent   bool
	unread bool
	// at is Proton's message time.
	at time.Time
	// labels are the labels it carries, such as a Triage label.
	labels []string
}

// delivered identifies a delivered message in the Proton account.
type delivered struct {
	protonID string
}

// deliver stores m in h's Proton account as d says. The message's conversation is its root
// as its headers name it: the first reference, else the message it replies to, else itself,
// as Proton groups an imported message.
func deliver(t *testing.T, h *testkit.Harness, m msg, d delivery) delivered {
	t.Helper()
	return delivered{protonID: h.Proton.AddMessage(protonMessage(t, h, m, d)).ID}
}

func protonMessage(t *testing.T, h *testkit.Harness, m msg, d delivery) proton.FullMessage {
	t.Helper()
	labelIDs := []string{proton.InboxLabel, proton.AllMailLabel}
	if d.sent {
		labelIDs = []string{proton.SentLabel, proton.AllSentLabel, proton.AllMailLabel}
	}
	for _, l := range d.labels {
		labelIDs = append(labelIDs, protonLabel(t, h, l).ID)
	}
	ids := func(v string) []string {
		var out []string
		for _, f := range strings.Fields(v) {
			id := strings.Trim(f, "<>")
			if !strings.HasSuffix(id, "@protonmail.internalid") {
				out = append(out, id)
			}
		}
		return out
	}
	own := strings.Trim(m.id, "<>")
	root := own
	if refs := ids(m.references); len(refs) > 0 {
		root = refs[0]
	} else if parents := ids(m.inReplyTo); len(parents) > 0 {
		root = parents[0]
	}
	mimeType := "text/plain"
	if strings.HasPrefix(m.contentType, "text/html") {
		mimeType = "text/html"
	}
	out := proton.FullMessage{
		Message: proton.Message{
			ConversationID: "conversation:" + root,
			LabelIDs:       labelIDs,
			ExternalID:     own,
			Subject:        m.subject,
			From:           address(t, m.from),
			To:             addresses(t, m.to),
			CC:             addresses(t, m.cc),
			ReplyTo:        addresses(t, m.replyTo),
			Time:           d.at,
			Unread:         d.unread,
			Sent:           d.sent,
		},
		MIMEType: mimeType,
		Body:     m.body,
	}
	return out
}

// protonLabel returns the label called name, adding it as the owner would if it is missing.
func protonLabel(t *testing.T, h *testkit.Harness, name string) proton.Label {
	t.Helper()
	for _, l := range h.Proton.LabelsNamed(name) {
		if l.Kind == proton.KindLabel {
			return l
		}
	}
	return h.Proton.AddLabel(name, proton.KindLabel)
}

// addLabel makes a label called name exist in h's Proton account, without any message.
func addLabel(t *testing.T, h *testkit.Harness, name string) {
	t.Helper()
	protonLabel(t, h, name)
}

// stillUnread reports whether a delivered message is unread now.
func stillUnread(t *testing.T, h *testkit.Harness, d delivered) bool {
	t.Helper()
	m, err := h.Proton.Message(context.Background(), d.protonID)
	if err != nil {
		t.Fatalf("message %s: %v", d.protonID, err)
	}
	return m.Unread
}

func address(t *testing.T, v string) mail.Address {
	t.Helper()
	if v == "" {
		return mail.Address{}
	}
	a, err := mail.ParseAddress(v)
	if err != nil {
		t.Fatalf("address %q: %v", v, err)
	}
	return *a
}

func addresses(t *testing.T, v string) []mail.Address {
	t.Helper()
	if v == "" {
		return nil
	}
	list, err := mail.ParseAddressList(v)
	if err != nil {
		t.Fatalf("addresses %q: %v", v, err)
	}
	out := make([]mail.Address, 0, len(list))
	for _, a := range list {
		out = append(out, *a)
	}
	return slices.Clip(out)
}
