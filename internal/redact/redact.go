// Package redact removes credentials from text that the API returns:
// Anthropic and OpenAI credentials, and SSH or PEM private keys. The server cannot
// read login values, so it matches their shape. This is a second line of
// defence: the launcher knows the values and must not print them.
package redact

import (
	"bytes"
	"regexp"
)

// Placeholder replaces a credential.
const Placeholder = "[REDACTED]"

var (
	// anthropic matches API keys and OAuth tokens, including the long-lived
	// token of "claude setup-token". Both start with "sk-ant-".
	anthropic = regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{8,}`)
	openAI    = regexp.MustCompile(`sk-(?:proj-|svcacct-)?[A-Za-z0-9_-]{20,}`)
	jwt       = regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)
	// keyBlock is a whole private key on one line, as JSON output has it.
	keyBlock = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	// keyStart is the start of a key that does not end on the line.
	keyStart = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*`)
	keyEnd   = regexp.MustCompile(`^.*-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	// openssh is the start of an OpenSSH private key body: the base64 form
	// of "openssh-key-v1".
	openssh = regexp.MustCompile(`b3BlbnNzaC1rZXktdjE[A-Za-z0-9+/=]*`)
	// keyBody is a line inside a PEM block: base64 or a header.
	keyBody = regexp.MustCompile(`^\s*([A-Za-z0-9+/=]{16,}|[A-Za-z0-9+/]*={1,2}|[A-Za-z0-9+/]{1,}|(Proc-Type|DEK-Info|Comment): .*)?\s*$`)

	patterns = []*regexp.Regexp{anthropic, openAI, jwt, keyBlock, keyStart, openssh}
)

// Bytes returns b with every credential replaced. It returns b itself when
// there is none.
func Bytes(b []byte) []byte {
	for _, p := range patterns {
		if p.Match(b) {
			b = p.ReplaceAll(b, []byte(Placeholder))
		}
	}
	return b
}

// String is Bytes for a string.
func String(s string) string {
	return string(Bytes([]byte(s)))
}

// Lines redacts a log one line at a time, and remembers when a private key
// goes on over the following lines.
type Lines struct {
	inKey bool
}

// Line returns line with every credential replaced.
func (l *Lines) Line(line []byte) []byte {
	text := bytes.TrimRight(line, "\r\n")
	ending := line[len(text):]
	replaced := func(b []byte) []byte { return append(b, ending...) }
	if l.inKey {
		if loc := keyEnd.FindIndex(text); loc != nil {
			l.inKey = false
			return replaced(append([]byte(Placeholder), Bytes(text[loc[1]:])...))
		}
		if keyBody.Match(text) {
			return replaced([]byte(Placeholder))
		}
		l.inKey = false
	}
	if loc := keyStart.FindIndex(text); loc != nil && !keyBlock.Match(text) {
		l.inKey = true
	}
	return Bytes(line)
}
