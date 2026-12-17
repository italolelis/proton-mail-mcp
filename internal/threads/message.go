package threads

import (
	"bufio"
	"bytes"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	gomessage "github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // decode non-UTF-8 encoded words
	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
)

// HeaderFields are the header fields fetched to build Threads.
var HeaderFields = []string{
	"Message-ID", "In-Reply-To", "References", "X-Pm-Internal-Id",
	"From", "Reply-To", "To", "Cc", "Subject", "Date",
}

// protonInternalDomain marks the synthetic reference Bridge adds to every message's References;
// it names the message itself, not a real parent.
const protonInternalDomain = "@protonmail.internalid"

// Message is one message of a Thread: the metadata of every copy of one underlying message,
// merged. All strings are untrusted data from the message's headers.
type Message struct {
	// MessageID is the Message-ID without angle brackets; empty if the message has none.
	MessageID string
	// InternalID is Bridge's X-Pm-Internal-Id; empty outside Bridge.
	InternalID string
	InReplyTo  []string
	References []string

	From    *mail.Address
	ReplyTo []*mail.Address
	To      []*mail.Address
	Cc      []*mail.Address
	Subject string
	// Date is the Date header, or the arrival time when it is missing or invalid.
	Date time.Time

	// Unread is true when the message has no \Seen flag.
	Unread bool
	// Sent is true when the owner wrote the message: it sits in Sent or is from an owner
	// address.
	Sent bool
	// Locations are every folder copy of the message.
	Locations []mailbox.Location
}

// key identifies the underlying message, so copies in several folders merge into one.
func (m *Message) key() string {
	switch {
	case m.InternalID != "":
		return "p:" + m.InternalID
	case m.MessageID != "":
		return "m:" + m.MessageID
	default:
		l := m.Locations[0]
		return "l:" + l.Folder + "\x00" + strconv.FormatUint(uint64(l.UID), 10)
	}
}

// root is the Ref of the Thread root as this message names it.
func (m *Message) root() (Ref, bool) {
	switch {
	case len(m.References) > 0:
		return Ref{RootMessageID, m.References[0]}, true
	case len(m.InReplyTo) > 0:
		return Ref{RootMessageID, m.InReplyTo[0]}, true
	case m.MessageID != "":
		return Ref{RootMessageID, m.MessageID}, true
	case m.InternalID != "":
		return Ref{ProtonInternalID, m.InternalID}, true
	}
	return Ref{}, false
}

// links are the graph nodes this message joins: its own IDs and the IDs it replies to.
func (m *Message) links() []string {
	var out []string
	if m.MessageID != "" {
		out = append(out, "m:"+m.MessageID)
	}
	if m.InternalID != "" {
		out = append(out, "p:"+m.InternalID)
	}
	for _, id := range m.InReplyTo {
		out = append(out, "m:"+id)
	}
	for _, id := range m.References {
		out = append(out, "m:"+id)
	}
	return out
}

var msgIDPattern = regexp.MustCompile(`<([^<>\s]+)>`)

// parseMeta turns one fetched copy into a Message. owner holds the owner's addresses in lower
// case; sentFolders the names of Sent folders.
func parseMeta(meta mailbox.MessageMeta, owner, sentFolders map[string]bool) Message {
	th, _ := textproto.ReadHeader(bufio.NewReader(bytes.NewReader(meta.Header)))
	h := mail.Header{Header: gomessage.Header{Header: th}}

	m := Message{
		Locations: []mailbox.Location{meta.Location},
		Unread:    !slices.Contains(meta.Flags, `\Seen`),
	}
	if ids := msgIDs(h.Get("Message-Id")); len(ids) > 0 {
		m.MessageID = ids[0]
	}
	m.InternalID = strings.Trim(strings.TrimSpace(h.Get("X-Pm-Internal-Id")), "<>")
	if !validRefValue(m.InternalID) {
		m.InternalID = ""
	}
	m.InReplyTo = msgIDs(h.Get("In-Reply-To"))
	m.References = msgIDs(h.Get("References"))

	if from, err := h.AddressList("From"); err == nil && len(from) > 0 {
		m.From = from[0]
	}
	m.ReplyTo, _ = h.AddressList("Reply-To")
	m.To, _ = h.AddressList("To")
	m.Cc, _ = h.AddressList("Cc")
	if s, err := h.Subject(); err == nil {
		m.Subject = s
	} else {
		m.Subject = h.Get("Subject")
	}
	if d, err := h.Date(); err == nil && !d.IsZero() {
		m.Date = d
	} else {
		m.Date = meta.InternalDate
	}
	m.Sent = sentFolders[meta.Location.Folder] || (m.From != nil && owner[strings.ToLower(m.From.Address)])
	return m
}

// msgIDs extracts the message IDs of a header value, dropping Bridge's synthetic ones and
// any value unsafe to search for.
func msgIDs(v string) []string {
	var out []string
	for _, sm := range msgIDPattern.FindAllStringSubmatch(v, -1) {
		id := sm[1]
		if strings.HasSuffix(strings.ToLower(id), protonInternalDomain) || !validRefValue(id) || slices.Contains(out, id) {
			continue
		}
		out = append(out, id)
	}
	return out
}

// merge folds another copy of the same message into m.
func (m *Message) merge(o Message) {
	m.Locations = append(m.Locations, o.Locations...)
	m.Unread = m.Unread || o.Unread
	m.Sent = m.Sent || o.Sent
}
