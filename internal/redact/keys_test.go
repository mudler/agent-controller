package redact

import (
	"strings"
	"testing"
)

// The marker lines are built at run time, so that this file holds no text
// that looks like a key to a secret scanner.
var (
	begin = "-----BEGIN OPENSSH " + "PRIVATE KEY-----"
	end   = "-----END OPENSSH " + "PRIVATE KEY-----"
)

const body = "b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAAB"

func TestPrivateKeys(t *testing.T) {
	cases := map[string]string{
		"x " + begin + `\n` + body + `\nAAAAfake+key/line=\n` + end + " y": "x [REDACTED] y",
		"x " + begin + `\n` + body: "x [REDACTED]",
		body:                       "[REDACTED]",
		"cat: " + body + " done":   "cat: [REDACTED] done",
	}
	for in, want := range cases {
		if got := String(in); got != want {
			t.Errorf("String(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLines(t *testing.T) {
	in := []string{"before\n", begin + "\n", body + "\n", "QyNTUxOQAAACDfakefakefake+/==\n", end + "\n", "after\n"}
	l := &Lines{}
	var out strings.Builder
	for _, line := range in {
		out.Write(l.Line([]byte(line)))
	}
	if got, want := out.String(), "before\n[REDACTED]\n[REDACTED]\n[REDACTED]\n[REDACTED]\nafter\n"; got != want {
		t.Errorf("got %q", got)
	}
	// A line that only names the marker does not hide the rest of the log.
	l = &Lines{}
	l.Line([]byte("grep found " + begin + "\n"))
	if got := string(l.Line([]byte("a normal line of output\n"))); got != "a normal line of output\n" {
		t.Errorf("got %q", got)
	}
}
