package protonapi

import (
	"errors"
	"io"
	"strings"

	"github.com/emersion/go-message"
	// Decodes bodies in the charsets mail uses besides UTF-8.
	_ "github.com/emersion/go-message/charset"
)

// textBody returns the readable body of a decrypted message. Proton gives a text/plain or
// text/html body as it is; for multipart/mixed (PGP/MIME) the body is a whole MIME entity,
// whose first text/plain part is preferred over its first text/html part.
func textBody(mimeType string, body []byte) (string, string, error) {
	if !strings.HasPrefix(mimeType, "multipart/") {
		return mimeType, string(body), nil
	}
	e, err := message.Read(strings.NewReader(string(body)))
	if err != nil && !message.IsUnknownCharset(err) {
		return "", "", err
	}
	var plain, html *string
	walkErr := e.Walk(func(_ []int, part *message.Entity, err error) error {
		if err != nil && !message.IsUnknownCharset(err) {
			return err
		}
		t, _, _ := part.Header.ContentType()
		if (t != "text/plain" || plain != nil) && (t != "text/html" || html != nil) {
			return nil
		}
		if disp, _, _ := part.Header.ContentDisposition(); disp == "attachment" {
			return nil
		}
		b, err := io.ReadAll(part.Body)
		if err != nil {
			return err
		}
		s := string(b)
		if t == "text/plain" {
			plain = &s
		} else {
			html = &s
		}
		return nil
	})
	switch {
	case walkErr != nil:
		return "", "", walkErr
	case plain != nil:
		return "text/plain", *plain, nil
	case html != nil:
		return "text/html", *html, nil
	}
	return "", "", errors.New("message has no text part")
}
