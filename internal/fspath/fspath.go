// Package fspath builds safe file and directory names (SMB/Windows/eCryptfs friendly).
package fspath

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const forbidden = `\/:*?"<>|`

var reserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// Segment turns arbitrary text into a single safe path segment of at most maxBytes bytes.
func Segment(s string, maxBytes int) string {
	s = norm.NFC.String(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r < 32 || r == 0x7f || r == utf8.RuneError:
		case strings.ContainsRune(forbidden, r):
			b.WriteRune('_')
		case unicode.IsSpace(r):
			b.WriteRune(' ')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	out = strings.TrimLeft(out, ". ")
	out = truncate(out, maxBytes)
	out = strings.TrimRight(out, ". ")
	if out == "" {
		return "_"
	}
	base := out
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	if reserved[strings.ToUpper(strings.TrimSpace(base))] {
		out = "_" + out
	}
	return out
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// FileName builds "YYYY-MM-DD_HHMM_<subject>_<hash>.eml".
func FileName(t time.Time, subject, hash string) string {
	if strings.TrimSpace(subject) == "" {
		subject = "(kein Betreff)"
	}
	return t.Format("2006-01-02_1504") + "_" + Segment(subject, 60) + "_" + hash + ".eml"
}

// Unique appends " (2)", " (3)", ... to base until taken(candidate) is false.
func Unique(base string, taken func(string) bool) string {
	if !taken(base) {
		return base
	}
	for i := 2; ; i++ {
		c := base + " (" + itoa(i) + ")"
		if !taken(c) {
			return c
		}
	}
}

func itoa(i int) string {
	var buf [12]byte
	p := len(buf)
	for i > 0 {
		p--
		buf[p] = byte('0' + i%10)
		i /= 10
	}
	return string(buf[p:])
}
