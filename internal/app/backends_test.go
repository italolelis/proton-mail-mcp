package app_test

import (
	"context"
	"net/mail"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

// backend is a mailbox backend the behaviour tests run on: Bridge with its IMAP fake, or the
// Proton backend with the in-memory Proton account. Until #25 removes Bridge, the listing tests
// are the specification both must satisfy.
type backend struct {
	name  string
	start func(t *testing.T) *testkit.Harness
	// reads is set when read_thread works on the backend.
	reads bool
}

var backends = []backend{
	{name: "bridge", start: func(t *testing.T) *testkit.Harness { return testkit.Start(t) }, reads: true},
	{name: "proton", start: startProtonReady, reads: true},
}

// startProtonReady starts the Proton backend and waits until its startup, the first index
// build included, has completed.
func startProtonReady(t *testing.T) *testkit.Harness {
	t.Helper()
	h := testkit.StartProton(t)
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup: %v", err)
	}
	return h
}

// onEachBackend runs test once per backend, each on a fresh harness.
func onEachBackend(t *testing.T, test func(t *testing.T, b backend, h *testkit.Harness)) {
	t.Helper()
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) { test(t, b, b.start(t)) })
	}
}

// delivery says where a test message lands and in what state.
type delivery struct {
	// sent puts it in Sent, as mail the owner sent; otherwise it is received in the inbox.
	sent   bool
	unread bool
	// at is when it arrived: the IMAP internal date, and Proton's message time.
	at time.Time
	// labels are the labels it carries, such as a Triage label.
	labels []string
	// folders are further copies Bridge shows it in. A Proton message is in one location
	// only, so the Proton backend ignores them.
	folders []string
}

// delivered identifies a delivered message on its backend.
type delivered struct {
	folder   string
	uid      imap.UID
	protonID string
}

// deliver stores m on h's backend as d says. On Proton, the message's conversation is its
// root as its headers name it: the first reference, else the message it replies to, else
// itself, as Proton groups an imported message.
func deliver(t *testing.T, h *testkit.Harness, m msg, d delivery) delivered {
	t.Helper()
	if h.Proton != nil {
		return delivered{protonID: h.Proton.AddMessage(protonMessage(t, h, m, d)).ID}
	}
	folder := "INBOX"
	if d.sent {
		folder = "Sent"
	}
	flags := seen()
	if d.unread {
		flags = nil
	}
	raw := m.raw()
	uid := h.IMAP.Append(folder, raw, flags, d.at)
	for _, l := range d.labels {
		h.IMAP.Append("Labels/"+l, raw, flags, d.at)
	}
	for _, f := range d.folders {
		h.IMAP.Append("Folders/"+f, raw, flags, d.at)
	}
	return delivered{folder: folder, uid: uid}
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

// addLabel makes a label called name exist on h's backend, without any message.
func addLabel(t *testing.T, h *testkit.Harness, name string) {
	t.Helper()
	if h.Proton != nil {
		protonLabel(t, h, name)
		return
	}
	h.IMAP.CreateMailbox("Labels/" + name)
}

// stillUnread reports whether a delivered message is unread now.
func stillUnread(t *testing.T, h *testkit.Harness, d delivered) bool {
	t.Helper()
	if h.Proton != nil {
		m, err := h.Proton.Message(context.Background(), d.protonID)
		if err != nil {
			t.Fatalf("message %s: %v", d.protonID, err)
		}
		return m.Unread
	}
	return !h.IMAP.Seen(d.folder, d.uid)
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
