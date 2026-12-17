package sanitize

import (
	"net/url"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// HTMLToText renders HTML as plain text. A link becomes `[link: host]` (its text, path and
// query are dropped; a link without a web host leaves nothing), images, scripts, styles and
// the head are dropped, and block elements break lines.
func HTMLToText(src string) string {
	z := html.NewTokenizer(strings.NewReader(src))
	var b strings.Builder
	skip := 0   // depth inside elements whose content is never shown
	inLink := 0 // depth inside <a>
	var href string

	newline := func() { b.WriteString("\n") }
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			return cleanText(collapseSpaces(b.String()))
		case html.TextToken:
			if skip == 0 && inLink == 0 {
				b.Write(z.Text())
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			a := atom.Lookup(name)
			switch a {
			case atom.Script, atom.Style, atom.Head, atom.Title, atom.Noscript, atom.Template, atom.Svg, atom.Object, atom.Iframe:
				if tt == html.StartTagToken {
					skip++
				}
			case atom.A:
				if tt == html.SelfClosingTagToken {
					continue
				}
				if inLink == 0 {
					href = ""
					for hasAttr {
						var k, v []byte
						k, v, hasAttr = z.TagAttr()
						if string(k) == "href" {
							href = string(v)
						}
					}
				}
				inLink++
			case atom.Br, atom.P, atom.Div, atom.Tr, atom.Li, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6,
				atom.Blockquote, atom.Table, atom.Ul, atom.Ol, atom.Pre, atom.Hr:
				newline()
			case atom.Td, atom.Th:
				b.WriteString(" ")
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			switch atom.Lookup(name) {
			case atom.Script, atom.Style, atom.Head, atom.Title, atom.Noscript, atom.Template, atom.Svg, atom.Object, atom.Iframe:
				if skip > 0 {
					skip--
				}
			case atom.A:
				if inLink > 0 {
					inLink--
					if inLink == 0 && skip == 0 {
						if m := linkMarker(href); m != "" {
							b.WriteString(" " + m + " ")
						}
					}
				}
			case atom.P, atom.Div, atom.Tr, atom.Li, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6,
				atom.Blockquote, atom.Table, atom.Ul, atom.Ol, atom.Pre:
				newline()
			}
		}
	}
}

// linkMarker is `[link: host]` for a web URL, or "" when it has no host.
func linkMarker(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "ftp":
	default:
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || strings.ContainsAny(host, " []") {
		return ""
	}
	return "[link: " + host + "]"
}

// collapseSpaces collapses runs of spaces and tabs within each line.
func collapseSpaces(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.Join(strings.Fields(l), " ")
	}
	return strings.Join(lines, "\n")
}
