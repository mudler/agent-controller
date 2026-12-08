package server

import (
	"bytes"
	"strings"
	"testing"
)

func TestCopyLinesRedactsCredentials(t *testing.T) {
	in := "start\nexport CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-not-a-real-token\nlast sk-ant-api03-no-newline"
	var out bytes.Buffer
	if err := copyLines(&out, strings.NewReader(in)); err != nil {
		t.Fatal(err)
	}
	want := "start\nexport CLAUDE_CODE_OAUTH_TOKEN=[REDACTED]\nlast [REDACTED]"
	if out.String() != want {
		t.Errorf("copyLines() = %q, want %q", out.String(), want)
	}
}
