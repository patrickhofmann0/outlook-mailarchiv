package server

import (
	"strings"
	"unicode"
)

// BuildFTSQuery converts user input into a safe FTS5 query. Every word becomes a
// prefix term ("word"*); "quoted phrases" are kept as exact phrases.
func BuildFTSQuery(q string) string {
	var terms []string
	rs := []rune(q)
	for i := 0; i < len(rs); {
		switch {
		case unicode.IsSpace(rs[i]):
			i++
		case rs[i] == '"':
			j := i + 1
			for j < len(rs) && rs[j] != '"' {
				j++
			}
			if t := strings.TrimSpace(string(rs[i+1 : j])); hasAlnum(t) {
				terms = append(terms, `"`+t+`"`)
			}
			i = j + 1
		default:
			j := i
			for j < len(rs) && !unicode.IsSpace(rs[j]) {
				j++
			}
			t := strings.ReplaceAll(string(rs[i:j]), `"`, "")
			t = strings.TrimRight(t, "*")
			if hasAlnum(t) {
				terms = append(terms, `"`+t+`"*`)
			}
			i = j
		}
	}
	return strings.Join(terms, " ")
}

func hasAlnum(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}
