// Package sanitize renders untrusted email into bounded plain text for an agent.
//
// HTML becomes plain text; a link keeps its visible text followed by `[link: host]`, so its
// path and query (which may carry tokens) never reach the agent; images and scripts are dropped. Bare URLs
// in plain text are rewritten the same way. Each rendered body is capped at MaxRunes.
// Attachments are reported as metadata only. Everything returned is still untrusted data.
package sanitize

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	gomessage "github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // decode non-UTF-8 charsets
	"github.com/emersion/go-message/mail"
)

// MaxRunes caps one rendered body.
const MaxRunes = 20000

// maxPartBytes bounds how much of one text part is read.
const maxPartBytes = 4 * MaxRunes * 4

// TruncatedMarker ends a body that was cut.
const TruncatedMarker = "\n[truncated]"

// Attachment is an attachment's metadata. Filename and ContentType are untrusted data.
type Attachment struct {
	Filename    string
	ContentType string
	// Size is the decoded size in bytes, as far as the message was read.
	Size int64
}

// Rendered is one message's body as an agent sees it.
type Rendered struct {
	Text        string
	Truncated   bool
	Attachments []Attachment
	// AttachmentsTruncated says the message was cut before its end, so attachments after the
	// cut are missing from Attachments and the last one's Size may be short.
	AttachmentsTruncated bool
}

// Render renders a raw RFC 5322 message. incomplete says raw was cut before its end, so the
// body is marked truncated.
func Render(raw []byte, incomplete bool) Rendered {
	var out Rendered
	var plain, html string
	var plainSeen, htmlSeen, partCut bool

	mr, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil && !gomessage.IsUnknownCharset(err) && !gomessage.IsUnknownEncoding(err) {
		return Rendered{Text: "[body could not be parsed]", Truncated: incomplete, AttachmentsTruncated: incomplete}
	}
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) || (err != nil && p == nil) {
			break
		}
		switch h := p.Header.(type) {
		case *mail.InlineHeader:
			ct, params, _ := h.ContentType()
			switch {
			case strings.HasPrefix(ct, "image/"):
				// Inline images are omitted entirely.
			case ct == "text/plain" && !plainSeen:
				plain, partCut = readText(p.Body)
				plainSeen = true
			case ct == "text/html" && !htmlSeen:
				var cut bool
				html, cut = readText(p.Body)
				partCut = partCut || cut
				htmlSeen = true
			case ct == "text/plain" || ct == "text/html":
				// A later alternative or inline text part: not shown.
			default:
				out.Attachments = append(out.Attachments, attachment(params["name"], ct, p.Body))
			}
		case *mail.AttachmentHeader:
			ct, _, _ := h.ContentType()
			name, _ := h.Filename()
			out.Attachments = append(out.Attachments, attachment(name, ct, p.Body))
		}
	}

	var text string
	switch {
	case plainSeen:
		text = cleanText(plain)
	case htmlSeen:
		text = HTMLToText(html)
	}
	out.AttachmentsTruncated = incomplete
	return finish(out, text, incomplete || partCut)
}

// RenderText renders a body already decoded to text, as Proton returns a decrypted one:
// mimeType text/html is converted, anything else is treated as plain text. The rules are
// Render's; the result lists no attachments.
func RenderText(mimeType, body string) Rendered {
	b, cut := readText(strings.NewReader(body))
	if mimeType == "text/html" {
		return finish(Rendered{}, HTMLToText(b), cut)
	}
	return finish(Rendered{}, cleanText(b), cut)
}

// finish caps text and sets it as out's body; cut says the body was already cut short.
func finish(out Rendered, text string, cut bool) Rendered {
	out.Text, out.Truncated = capRunes(text, MaxRunes)
	out.Truncated = out.Truncated || cut
	if out.Truncated && !strings.HasSuffix(out.Text, TruncatedMarker) {
		out.Text += TruncatedMarker
	}
	return out
}

func readText(r io.Reader) (string, bool) {
	b, _ := io.ReadAll(io.LimitReader(r, maxPartBytes+1))
	cut := len(b) > maxPartBytes
	if cut {
		b = b[:maxPartBytes]
	}
	return strings.ToValidUTF8(string(b), "�"), cut
}

func attachment(name, ct string, body io.Reader) Attachment {
	n, _ := io.Copy(io.Discard, body)
	if name == "" {
		if _, params, err := mime.ParseMediaType(ct); err == nil {
			name = params["name"]
		}
	}
	return Attachment{Filename: cleanLine(name), ContentType: cleanLine(ct), Size: n}
}

var bareURL = regexp.MustCompile(`(?i)\b(?:https?|ftp)://[^\s<>"'()\[\]]+`)

// cleanText normalises plain text: bare URLs become [link: host], control characters go, runs
// of blank lines collapse.
func cleanText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = bareURL.ReplaceAllStringFunc(s, func(u string) string { return linkMarker(u) })
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || r == '​' || r == ' ' || r == ' ' {
			return -1
		}
		return r
	}, s)
	lines := strings.Split(s, "\n")
	var out []string
	blank := 0
	for _, l := range lines {
		l = strings.TrimRightFunc(l, unicode.IsSpace)
		if l == "" {
			blank++
			if blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// cleanLine makes a header-like value one safe line.
func cleanLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s, _ = capRunes(strings.Join(strings.Fields(s), " "), 256)
	return s
}

// capRunes cuts s to n runes.
func capRunes(s string, n int) (string, bool) {
	if utf8.RuneCountInString(s) <= n {
		return s, false
	}
	r := []rune(s)
	return string(r[:n]), true
}
