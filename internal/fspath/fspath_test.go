package fspath

import (
	"strings"
	"testing"
	"time"
)

func TestSegment(t *testing.T) {
	cases := map[string]string{
		"Posteingang":      "Posteingang",
		`A/B:C*D?"E<F>G|H`: "A_B_C_D__E_F_G_H",
		"  ..hidden. ":     "hidden",
		"":                 "_",
		"...":              "_",
		"CON":              "_CON",
		"nul.txt":          "_nul.txt",
		"Rechnung\x00\n 1": "Rechnung 1",
		"A\u0308":          "Ä", // NFC
	}
	for in, want := range cases {
		if got := Segment(in, 100); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
	long := strings.Repeat("ä", 100)
	got := Segment(long, 61)
	if len(got) > 61 || strings.ContainsRune(got, '\uFFFD') || len(got)%2 != 0 {
		t.Errorf("truncate: %d bytes %q", len(got), got)
	}
}

func TestFileName(t *testing.T) {
	ts := time.Date(2024, 11, 3, 14, 32, 0, 0, time.UTC)
	if got := FileName(ts, "Rechnung November", "3f9a1c0e"); got != "2024-11-03_1432_Rechnung November_3f9a1c0e.eml" {
		t.Error(got)
	}
	if got := FileName(ts, "  ", "abcd1234"); got != "2024-11-03_1432_(kein Betreff)_abcd1234.eml" {
		t.Error(got)
	}
	if got := FileName(ts, strings.Repeat("x", 500), "abcd1234"); len(got) > 100 {
		t.Error(len(got))
	}
}

func TestUnique(t *testing.T) {
	taken := map[string]bool{"A": true, "A (2)": true}
	if got := Unique("A", func(s string) bool { return taken[s] }); got != "A (3)" {
		t.Error(got)
	}
	if got := Unique("B", func(s string) bool { return taken[s] }); got != "B" {
		t.Error(got)
	}
}
