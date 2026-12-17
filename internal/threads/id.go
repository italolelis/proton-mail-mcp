package threads

import (
	"encoding/base64"
	"errors"
	"strings"
)

// ErrInvalidID means a string is not a Thread ID this server issued. Its text is safe to show
// an agent.
var ErrInvalidID = errors.New("invalid thread_id")

// RefKind says which header a Ref's value comes from.
type RefKind byte

// Ref kinds.
const (
	// RootMessageID: the Message-ID (without angle brackets) of the Thread's root message, as
	// the Thread's earliest message names it.
	RootMessageID RefKind = 'm'
	// ProtonInternalID: the X-Pm-Internal-Id of a lone message that has no Message-ID.
	ProtonInternalID RefKind = 'p'
)

// Ref is what a Thread ID encodes: enough to find the Thread again from mailbox headers alone,
// so an ID works across MCP sessions and server restarts. It never encodes an IMAP UID, which
// is only valid within one folder and UIDVALIDITY.
type Ref struct {
	Kind  RefKind
	Value string
}

const (
	idPrefix = "t1."
	// maxRefLen bounds a decoded Ref value; RFC 5322 lines are at most 998 characters.
	maxRefLen = 998
)

// EncodeID returns the opaque Thread ID for r.
func EncodeID(r Ref) string {
	return idPrefix + base64.RawURLEncoding.EncodeToString(append([]byte{byte(r.Kind)}, r.Value...))
}

// DecodeID parses a Thread ID. It rejects anything EncodeID would not produce for a valid Ref,
// so the value can be used in an IMAP SEARCH.
func DecodeID(id string) (Ref, error) {
	enc, ok := strings.CutPrefix(id, idPrefix)
	if !ok || len(enc) > base64.RawURLEncoding.EncodedLen(maxRefLen+1) {
		return Ref{}, ErrInvalidID
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil || len(raw) < 2 {
		return Ref{}, ErrInvalidID
	}
	r := Ref{Kind: RefKind(raw[0]), Value: string(raw[1:])}
	if (r.Kind != RootMessageID && r.Kind != ProtonInternalID) || !validRefValue(r.Value) {
		return Ref{}, ErrInvalidID
	}
	return r, nil
}

func validRefValue(v string) bool {
	if v == "" || len(v) > maxRefLen {
		return false
	}
	for _, c := range v {
		if c <= ' ' || c == 0x7f || c == '<' || c == '>' || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}
