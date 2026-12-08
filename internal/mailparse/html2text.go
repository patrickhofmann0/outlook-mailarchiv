package mailparse

import (
	"strings"

	"golang.org/x/net/html"
)

var blockTags = map[string]bool{
	"br": true, "p": true, "div": true, "tr": true, "li": true, "ul": true, "ol": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"table": true, "blockquote": true, "hr": true, "pre": true,
}

// HTMLToText strips tags and returns readable plain text (at most max bytes).
func HTMLToText(s string, max int) string {
	z := html.NewTokenizer(strings.NewReader(s))
	var sb strings.Builder
	skip := 0
	for sb.Len() < max {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		switch tt {
		case html.TextToken:
			if skip == 0 {
				sb.Write(z.Text())
			}
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			nb, _ := z.TagName()
			name := string(nb)
			switch name {
			case "script", "style", "head", "title":
				if tt == html.StartTagToken {
					skip++
				} else if tt == html.EndTagToken && skip > 0 {
					skip--
				}
			case "td", "th":
				sb.WriteByte(' ')
			default:
				if blockTags[name] {
					sb.WriteByte('\n')
				}
			}
		}
	}
	return collapse(sb.String())
}

func collapse(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.NewReplacer("\u00a0", " ", "\t", " ", "\r", "").Replace(s)
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := 0
	for _, l := range lines {
		l = strings.Join(strings.Fields(l), " ")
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
