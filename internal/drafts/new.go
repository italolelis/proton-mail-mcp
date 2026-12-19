package drafts

import (
	"errors"
	netmail "net/mail"
	"slices"
	"strings"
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

// sender resolves the requested sender against the trusted identities.
func (ids Identities) sender(requested string) (*mail.Address, error) {
	if strings.TrimSpace(requested) == "" {
		return &mail.Address{Address: ids.Primary}, nil
	}
	a, err := netmail.ParseAddress(requested)
	if err != nil || a.Name != "" || hasControl(requested) {
		return nil, invalid("from must be a bare email address")
	}
	addr := strings.ToLower(a.Address)
	if !slices.Contains(ids.Allowed, addr) {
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
