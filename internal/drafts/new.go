package drafts

import (
	"bytes"
	"context"
	"errors"
	"io"
	netmail "net/mail"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/emersion/go-message/mail"
)

// Input bounds for a New draft.
const (
	MaxRecipients   = 50
	MaxSubjectRunes = 250
	MaxBodyBytes    = 100_000
)

// InputError is a rejected argument. Its text is fixed and safe to show an agent.
type InputError struct{ msg string }

func (e *InputError) Error() string { return e.msg }

func invalid(msg string) error { return &InputError{msg: msg} }

// ErrSenderNotAllowed means the requested sender is not one of the owner's allowed addresses.
var ErrSenderNotAllowed = errors.New("from is not one of the mailbox owner's allowed sender addresses")

// NewDraft is what an agent asks for when it starts a Thread.
type NewDraft struct {
	// From is the sender; empty means the primary address.
	From    string
	To      []string
	Cc      []string
	Bcc     []string
	Subject string
	Body    string
}

// CreateNew validates req, takes one unit of the draft write budget, appends the New draft to
// Drafts and returns it as read back from Drafts. Bridge may rewrite the sender; a read-back
// that does not match the request returns an *UnverifiedError naming the saved draft.
func (s *Service) CreateNew(ctx context.Context, req NewDraft) (Draft, error) {
	from, err := s.sender(req.From)
	if err != nil {
		return Draft{}, err
	}
	env, err := newEnvelope(from, req.To, req.Cc, req.Bcc, req.Subject)
	if err != nil {
		return Draft{}, err
	}
	return s.create(ctx, New, env, req.Body)
}

// sender resolves the requested sender against the trusted identities.
func (s *Service) sender(requested string) (*mail.Address, error) {
	if strings.TrimSpace(requested) == "" {
		return &mail.Address{Address: s.identities.Primary}, nil
	}
	a, err := netmail.ParseAddress(requested)
	if err != nil || a.Name != "" || hasControl(requested) {
		return nil, invalid("from must be a bare email address")
	}
	addr := strings.ToLower(a.Address)
	if !slices.Contains(s.identities.Allowed, addr) {
		return nil, ErrSenderNotAllowed
	}
	return &mail.Address{Address: addr}, nil
}

func addressList(field string, raw []string, min int) ([]*mail.Address, error) {
	if len(raw) < min {
		return nil, invalid(field + " needs at least one address")
	}
	out := make([]*mail.Address, 0, len(raw))
	for _, r := range raw {
		a, err := netmail.ParseAddress(r)
		if err != nil || hasControl(r) {
			return nil, invalid(field + " contains an invalid email address")
		}
		out = append(out, &mail.Address{Name: a.Name, Address: a.Address})
	}
	return out, nil
}

func checkSubject(s string) error {
	switch {
	case strings.TrimSpace(s) == "":
		return invalid("subject is required")
	case !utf8.ValidString(s) || hasControl(s):
		return invalid("subject must be one line of text")
	case utf8.RuneCountInString(s) > MaxSubjectRunes:
		return invalid("subject is too long")
	}
	return nil
}

func checkBody(b string) error {
	switch {
	case strings.TrimSpace(b) == "":
		return invalid("body is required")
	case len(b) > MaxBodyBytes:
		return invalid("body is too long")
	case !utf8.ValidString(b):
		return invalid("body must be UTF-8 text")
	}
	for _, r := range b {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return invalid("body contains control characters")
		}
	}
	return nil
}

func hasControl(s string) bool { return strings.IndexFunc(s, unicode.IsControl) >= 0 }

func domainOf(addr string) string {
	if at := strings.LastIndexByte(addr, '@'); at >= 0 && at < len(addr)-1 {
		return addr[at+1:]
	}
	return "mail-mcp.invalid"
}

// buildMIME encodes a single-part text/plain UTF-8 draft with CRLF line endings.
func buildMIME(messageID string, hd envelope, body string) ([]byte, error) {
	var h mail.Header
	h.SetDate(time.Now())
	h.SetAddressList("From", []*mail.Address{hd.from})
	h.SetAddressList("To", hd.to)
	if len(hd.cc) > 0 {
		h.SetAddressList("Cc", hd.cc)
	}
	if len(hd.bcc) > 0 {
		h.SetAddressList("Bcc", hd.bcc)
	}
	h.SetSubject(hd.subject)
	h.SetMessageID(messageID)
	if hd.inReplyTo != "" {
		h.SetMsgIDList("In-Reply-To", []string{hd.inReplyTo})
		h.SetMsgIDList("References", hd.references)
	}
	h.Set("Content-Type", "text/plain; charset=utf-8")
	var buf bytes.Buffer
	w, err := mail.CreateSingleInlineWriter(&buf, h)
	if err != nil {
		return nil, err
	}
	body = strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n")
	if _, err := io.WriteString(w, body); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
