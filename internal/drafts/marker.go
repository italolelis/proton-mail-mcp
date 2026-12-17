// Package drafts creates and recognises Server drafts: drafts the Mail server wrote to Bridge's
// Drafts mailbox, as opposed to the owner's own drafts, which it never touches.
//
// Bridge forwards only Subject, To, Cc, Bcc, the body and the Message-ID of an appended draft
// (the Message-ID becomes the Proton ExternalID and comes back on fetch). Custom headers,
// In-Reply-To and References are dropped. So everything the Mail server must know about its own
// draft after a restart lives in the Message-ID:
//
//	<mcp1.<kind>.<nonce>.<mac>.<stamp>@<domain>>
//
// kind is the draft kind, nonce is random, and mac is an HMAC-SHA256 over the version, kind and
// nonce keyed with the operator's draft secret. Only a holder of the secret can mint a marker,
// so a user's draft, or a copy of the marker shape or domain, proves nothing. The draft ID is
// everything before the stamp; every version of a draft shares it. The stamp is an HMAC over
// the draft ID and the content this version was written with (sender, recipients, subject and
// body), so a version whose content no longer matches its stamp was changed outside the Mail
// server. The domain is cosmetic and ignored when verifying.
package drafts

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"errors"
	"slices"
	"strings"

	"github.com/emersion/go-message/mail"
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
	// ID is the draft ID agents see: the Message-ID local part without the stamp.
	ID string
	// Stamp is the content stamp of one version, or "" when the Message-ID carries none.
	Stamp string
}

// MessageID is the Message-ID (without angle brackets) to write into the draft.
func (m Marker) MessageID(domain string) string {
	if m.Stamp == "" {
		return m.ID + "@" + domain
	}
	return m.ID + "." + m.Stamp + "@" + domain
}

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

// Verify checks a draft ID or a Message-ID (with or without angle brackets, domain and stamp)
// and returns its marker, or ErrNotServerDraft. It does not check the stamp against content.
func (c Codec) Verify(id string) (Marker, error) {
	id = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(id), "<"), ">")
	if at := strings.LastIndexByte(id, '@'); at >= 0 {
		id = id[:at]
	}
	parts := strings.Split(id, ".")
	var stamp string
	if len(parts) == 5 {
		stamp, parts = parts[4], parts[:4]
		if stamp == "" {
			return Marker{}, ErrNotServerDraft
		}
	}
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
	return Marker{Kind: kind, ID: strings.Join(parts, "."), Stamp: stamp}, nil
}

// stamp is the content stamp of a version of draft id with content env and body.
func (c Codec) stamp(id string, env envelope, body string) string {
	h := hmac.New(sha256.New, c.secret)
	h.Write([]byte(markerVersion + "|stamp|" + id + "\x00" + canonical(env, body)))
	return strings.ToLower(b32.EncodeToString(h.Sum(nil)[:macBytes]))
}

// canonical is the content a stamp covers, in a form Bridge's round trip should not change:
// bare lower-case addresses with each list sorted, the subject with runs of space collapsed,
// and the body with LF line endings and no trailing space on any line or at the end.
func canonical(env envelope, body string) string {
	list := func(as []*mail.Address) string {
		out := make([]string, 0, len(as))
		for _, a := range as {
			out = append(out, strings.ToLower(a.Address))
		}
		slices.Sort(out)
		return strings.Join(out, ",")
	}
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	from := ""
	if env.from != nil {
		from = strings.ToLower(env.from.Address)
	}
	return strings.Join([]string{
		from, list(env.to), list(env.cc), list(env.bcc),
		strings.Join(strings.Fields(env.subject), " "),
		strings.TrimRight(strings.Join(lines, "\n"), "\n"),
	}, "\x00")
}

func (c Codec) mac(code, nonce string) string {
	h := hmac.New(sha256.New, c.secret)
	h.Write([]byte(markerVersion + "|" + code + "|" + nonce))
	return strings.ToLower(b32.EncodeToString(h.Sum(nil)[:macBytes]))
}
