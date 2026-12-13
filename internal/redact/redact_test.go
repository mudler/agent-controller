package redact

import "testing"

func TestString(t *testing.T) {
	tests := map[string]string{
		"Bearer eyJhbGciOi.test.signature": "Bearer [REDACTED]",
		"sk-proj-01234567890123456789":     "[REDACTED]",
		"":                                 "",
		"plain line":                       "plain line",
		"sk-ant- is a name":                "sk-ant- is a name",
		"CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-aaaa_BBBB-cccc1234":    "CLAUDE_CODE_OAUTH_TOKEN=[REDACTED]",
		`{"key":"sk-ant-api03-abcdefghij","other":1}`:                `{"key":"[REDACTED]","other":1}`,
		"two sk-ant-oat01-first000 and sk-ant-oat01-second00 tokens": "two [REDACTED] and [REDACTED] tokens",
	}
	for in, want := range tests {
		if got := String(in); got != want {
			t.Errorf("String(%q) = %q, want %q", in, got, want)
		}
		if got := string(Bytes([]byte(in))); got != want {
			t.Errorf("Bytes(%q) = %q, want %q", in, got, want)
		}
	}
}
