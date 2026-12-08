package server

import "testing"

func TestBuildFTSQuery(t *testing.T) {
	cases := map[string]string{
		"":                 "",
		"rechnung":         `"rechnung"*`,
		"foo bar":          `"foo"* "bar"*`,
		`"exact phrase" x`: `"exact phrase" "x"*`,
		`a"b`:              `"ab"*`,
		"foo@bar.com":      `"foo@bar.com"*`,
		"@@ !!":            "",
		"AND OR NEAR(":     `"AND"* "OR"* "NEAR("*`,
		"abc*":             `"abc"*`,
	}
	for in, want := range cases {
		if got := BuildFTSQuery(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}
