// Package sanitize renders untrusted email into bounded plain text for an agent.
//
// HTML becomes plain text; a link keeps its visible text followed by `[link: host]`, so its
// path and query (which may carry tokens) never reach the agent; images and scripts are dropped. Bare URLs
// in plain text are rewritten the same way. Each rendered body is capped at MaxRunes.
// Everything returned is still untrusted data.
package sanitize

import (
	"io"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxRunes caps one rendered body.
const MaxRunes = 20000

// maxPartBytes bounds how much of one text part is read.
const maxPartBytes = 4 * MaxRunes * 4

// TruncatedMarker ends a body that was cut.
const TruncatedMarker = "\n[truncated]"

// Rendered is one message's body as an agent sees it.
type Rendered struct {
	Text      string
	Truncated bool
}

// RenderText renders a body already decoded to text, as Proton returns a decrypted one:
// mimeType text/html is converted, anything else is treated as plain text.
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

// capRunes cuts s to n runes.
func capRunes(s string, n int) (string, bool) {
	if utf8.RuneCountInString(s) <= n {
		return s, false
	}
	r := []rune(s)
	return string(r[:n]), true
}

// IsControl reports whether r is a control character that has no place in one line of text:
// a C0 control character or DEL.
func IsControl(r rune) bool { return r < ' ' || r == 0x7f }

// OneLine makes untrusted text one line: control characters become spaces, and runs of white
// space one space, with none at either end.
func OneLine(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if IsControl(r) {
			return ' '
		}
		return r
	}, s)), " ")
}
