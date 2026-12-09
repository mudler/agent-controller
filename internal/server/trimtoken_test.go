package server

import (
	"net/http"
	"strings"
	"testing"
)

const trimMarker = "rotated-value-trim"

func TestRESTTokenLoginsAreTrimmed(t *testing.T) {
	ts := newTestServer(t)
	cases := []struct{ kind, key, token string }{
		{"github-token", "token", "ghp_" + trimMarker},
		{"model-api-key", "api-key", "sk-" + trimMarker},
		{"claude-setup-token", "token", "sk-ant-oat01-" + trimMarker},
	}
	for _, c := range cases {
		path := "/v1/logins/trim-" + c.kind
		for name, raw := range map[string]string{
			"newline":     c.token + "\n",
			"crlf":        c.token + "\r\n",
			"both sides":  " \t" + c.token + " \r\n",
			"no trimming": c.token,
		} {
			out := ts.mustDo(http.MethodPut, path, "owner-token", map[string]any{"kind": c.kind, "value": raw}, 200)
			if strings.Contains(out, trimMarker) {
				t.Errorf("%s %s: the response repeats the value: %s", c.kind, name, out)
			}
			if got := string(ts.loginSecret("trim-" + c.kind)[c.key]); got != c.token {
				t.Errorf("%s %s: stored %q, want the trimmed token", c.kind, name, got)
			}
		}
		for name, raw := range map[string]string{
			"empty":      "",
			"only space": " \r\n\t",
			"space":      c.token + " " + c.token,
			"line break": c.token + "\n" + c.token,
			"tab":        c.token[:4] + "\t" + c.token[4:],
			"control":    c.token[:4] + "\x00" + c.token[4:],
		} {
			status, out := ts.do(http.MethodPut, path, "owner-token", map[string]any{"kind": c.kind, "value": raw})
			if status != http.StatusBadRequest || !strings.Contains(out, `"field":"value"`) {
				t.Errorf("%s %s: %d %s", c.kind, name, status, out)
			}
			if strings.Contains(out, trimMarker) {
				t.Errorf("%s %s: the error repeats the value", c.kind, name)
			}
		}
		if got := string(ts.loginSecret("trim-" + c.kind)[c.key]); got != c.token {
			t.Errorf("%s: a rejected value changed the secret", c.kind)
		}
	}
	status, out := ts.do(http.MethodPut, "/v1/logins/trim-github-token", "owner-token",
		map[string]any{"kind": "github-token", "value": "a b"})
	if status != http.StatusBadRequest || !strings.Contains(out, "paste only the token") {
		t.Errorf("message: %d %s", status, out)
	}
}

func TestRESTOtherLoginsKeepTheirBytes(t *testing.T) {
	ts := newTestServer(t)
	key, _, _ := testKey(t, "")
	// The key ends with one newline, as ssh-keygen writes it.
	if !strings.HasSuffix(key, "\n") || strings.HasSuffix(key, "\n\n") {
		t.Fatal("the test key must end with exactly one newline")
	}
	ts.mustDo(http.MethodPut, "/v1/logins/signer", "owner-token", map[string]any{"kind": "ssh-signing-key", "value": key}, 200)
	if got := string(ts.loginSecret("signer")["key"]); got != key {
		t.Errorf("signing key changed: %d bytes, want %d", len(got), len(key))
	}

	creds := " {\"claudeAiOauth\": {\"x\": \"y\"}}\n\n"
	ts.mustDo(http.MethodPut, "/v1/logins/creds", "owner-token", map[string]any{"kind": "claude-credentials", "value": creds}, 200)
	if got := string(ts.loginSecret("creds")["credentials.json"]); got != creds {
		t.Errorf("credentials changed: %q", got)
	}

	file := "  line one\n\tline two  \n\n"
	ts.mustDo(http.MethodPut, "/v1/logins/notes", "owner-token", map[string]any{"kind": "files", "value": file}, 200)
	if got := string(ts.loginSecret("notes")["content"]); got != file {
		t.Errorf("file content changed: %q", got)
	}
}

func TestCleanToken(t *testing.T) {
	for in, want := range map[string]string{"abc": "abc", "abc\n": "abc", " \t\r\nabc \r\n": "abc"} {
		got, err := cleanToken([]byte(in))
		if err != nil || string(got) != want {
			t.Errorf("cleanToken(%q) = %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", " \n", "a b", "a\nb", "a\tb", "a\x00b", "a\x7fb", "a b"} {
		if _, err := cleanToken([]byte(in)); err == nil {
			t.Errorf("cleanToken(%q) accepted", in)
		}
	}
	for _, in := range []string{"{\"a\":1}", "abcé"} {
		if _, err := setupToken([]byte(in)); err == nil {
			t.Errorf("setupToken(%q) accepted", in)
		}
	}
}
