// Package redact removes Anthropic credentials from text that the API
// returns. The server cannot read login values, so it matches their shape.
// This is a second line of defence: the launcher must not print them.
package redact

import "regexp"

// Placeholder replaces a credential.
const Placeholder = "[REDACTED]"

// anthropic matches API keys and OAuth tokens, including the long-lived
// token of "claude setup-token". Both start with "sk-ant-".
var anthropic = regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{8,}`)

// Bytes returns b with every credential replaced. It returns b itself when
// there is none.
func Bytes(b []byte) []byte {
	if !anthropic.Match(b) {
		return b
	}
	return anthropic.ReplaceAll(b, []byte(Placeholder))
}

// String is Bytes for a string.
func String(s string) string {
	return anthropic.ReplaceAllLiteralString(s, Placeholder)
}
