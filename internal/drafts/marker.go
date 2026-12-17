// Package drafts creates and recognises Server drafts: drafts the Mail server wrote to Bridge's
// Drafts mailbox, as opposed to the owner's own drafts, which it never touches.
//
// Bridge forwards only Subject, To, Cc, Bcc, the body and the Message-ID of an appended draft
// (the Message-ID becomes the Proton ExternalID and comes back on fetch). Custom headers,
// In-Reply-To and References are dropped. So everything the Mail server must know about its own
// draft after a restart lives in the Message-ID:
//
//	<mcp1.<kind>.<nonce>.<mac>@<domain>>
//
// kind is the draft kind, nonce is random, and mac is an HMAC-SHA256 over the version, kind and
// nonce keyed with the operator's draft secret. Only a holder of the secret can mint a marker,
// so a user's draft, or a copy of the marker shape or domain, proves nothing. The domain is
// cosmetic and ignored when verifying.
package drafts

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"strings"
)

// Kind is the kind of a Server draft.
type Kind string

// Kinds. Each has a one-letter code in the marker; codes are permanent.
const (
	// New is a New draft: it starts a Thread and the agent chose its recipients.
	New Kind = "new"
	// Reply is a Reply draft: it answers a Thread.
	Reply Kind = "reply"
)

var kindCodes = map[Kind]string{New: "n", Reply: "r"}

const (
	markerVersion = "mcp1"
	nonceBytes    = 16
	macBytes      = 16
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// ErrNotServerDraft means a Message-ID is not a marker minted with this server's secret.
var ErrNotServerDraft = errors.New("not a server draft")

// Marker is the verified identity of a Server draft.
type Marker struct {
	Kind Kind
	// ID is the draft ID agents see: the Message-ID local part.
	ID string
}

// MessageID is the Message-ID (without angle brackets) to write into the draft.
func (m Marker) MessageID(domain string) string { return m.ID + "@" + domain }

// Codec mints and verifies markers with one secret.
type Codec struct {
	secret []byte
}

// NewCodec returns a Codec keyed with secret. The secret must survive restarts, or the server
// stops recognising its earlier drafts.
func NewCodec(secret string) Codec { return Codec{secret: []byte(secret)} }

// Mint creates a fresh marker of kind.
func (c Codec) Mint(kind Kind) Marker {
	code, ok := kindCodes[kind]
	if !ok {
		panic("drafts: unknown kind " + string(kind))
	}
	n := make([]byte, nonceBytes)
	_, _ = rand.Read(n)
	nonce := strings.ToLower(b32.EncodeToString(n))
	return Marker{Kind: kind, ID: markerVersion + "." + code + "." + nonce + "." + c.mac(code, nonce)}
}

// Verify checks a draft ID or a Message-ID (with or without angle brackets and domain) and
// returns its marker, or ErrNotServerDraft.
func (c Codec) Verify(id string) (Marker, error) {
	id = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(id), "<"), ">")
	if at := strings.LastIndexByte(id, '@'); at >= 0 {
		id = id[:at]
	}
	parts := strings.Split(id, ".")
	if len(c.secret) == 0 || len(parts) != 4 || parts[0] != markerVersion {
		return Marker{}, ErrNotServerDraft
	}
	code, nonce, mac := parts[1], parts[2], parts[3]
	var kind Kind
	for k, v := range kindCodes {
		if v == code {
			kind = k
		}
	}
	if kind == "" || !hmac.Equal([]byte(mac), []byte(c.mac(code, nonce))) {
		return Marker{}, ErrNotServerDraft
	}
	return Marker{Kind: kind, ID: id}, nil
}

func (c Codec) mac(code, nonce string) string {
	h := hmac.New(sha256.New, c.secret)
	h.Write([]byte(markerVersion + "|" + code + "|" + nonce))
	return strings.ToLower(b32.EncodeToString(h.Sum(nil)[:macBytes]))
}
