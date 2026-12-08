package server

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mudler/agent-controller/api/v1alpha1"
)

// checkNoSecret rejects any response with the "rotated-value-" marker.
const testSetupToken = "sk-ant-oat01-rotated-value-setup"

func (ts *testServer) loginSecret(name string) map[string][]byte {
	ts.t.Helper()
	secret := &corev1.Secret{}
	if err := ts.c.Get(context.Background(), client.ObjectKey{Namespace: ts.logins, Name: name}, secret); err != nil {
		ts.t.Fatal(err)
	}
	return secret.Data
}

func TestRESTClaudeSetupTokenLogin(t *testing.T) {
	ts := newTestServer(t)
	const path = "/v1/logins/claude-token"
	body := map[string]any{"kind": "claude-setup-token", "description": "subscription", "value": testSetupToken + "\n"}
	for _, token := range []string{"agent-token", "reader-token"} {
		ts.mustDo(http.MethodPut, path, token, body, http.StatusForbidden)
	}
	view := decodeInto[LoginView](t, ts.mustDo(http.MethodPut, path, "owner-token", body, 200))
	if view.Kind != v1alpha1.LoginClaudeSetupToken || view.RotatedAt == nil {
		t.Errorf("view = %+v", view)
	}
	data := ts.loginSecret("claude-token")
	if len(data) != 1 || string(data["token"]) != testSetupToken {
		t.Errorf("secret keys = %d, token stored without the newline = %v", len(data), string(data["token"]) == testSetupToken)
	}

	// A file upload is trimmed too.
	file := base64.StdEncoding.EncodeToString([]byte("  " + testSetupToken + "-2\r\n"))
	ts.mustDo(http.MethodPut, path, "owner-token", map[string]any{"kind": "claude-setup-token", "valueBase64": file}, 200)
	if got := string(ts.loginSecret("claude-token")["token"]); got != testSetupToken+"-2" {
		t.Error("file value not trimmed")
	}

	for name, value := range map[string]string{
		"blank":            " \n",
		"two lines":        testSetupToken + "\n" + testSetupToken,
		"shell assignment": "export CLAUDE_CODE_OAUTH_TOKEN=" + testSetupToken,
		"credentials file": `{"claudeAiOauth":"rotated-value-json"}`,
		"non-ASCII":        testSetupToken + "é",
	} {
		status, out := ts.do(http.MethodPut, path, "owner-token", map[string]any{"kind": "claude-setup-token", "value": value})
		if status != http.StatusUnprocessableEntity || !strings.Contains(out, `"field":"value"`) {
			t.Errorf("%s: %d %s", name, status, out)
		}
	}
	if got := string(ts.loginSecret("claude-token")["token"]); got != testSetupToken+"-2" {
		t.Error("a rejected value changed the secret")
	}

	ts.mustDo(http.MethodPut, path, "owner-token", map[string]any{"kind": "claude-setup-token", "repos": []string{"a/b"}}, 422)
	// A kind change needs a new value.
	ts.mustDo(http.MethodPut, path, "owner-token", map[string]any{"kind": "claude-credentials"}, 422)

	list := ts.mustDo(http.MethodGet, "/v1/logins", "reader-token", nil, 200)
	if !strings.Contains(list, `"kind":"claude-setup-token"`) {
		t.Errorf("list = %s", list)
	}
	reader := ts.mcpSession("reader-token")
	if out := ts.mustCall(reader, "list_logins", map[string]any{}); !strings.Contains(out, `{"name":"claude-token","kind":"claude-setup-token"}`) {
		t.Errorf("list_logins = %s", out)
	}

	// A claude-code harness profile may use the login, only with the
	// Anthropic API.
	harness := testHarnessSpec()
	harness.Harness = v1alpha1.HarnessClaudeCode
	harness.Version = "2.1.326"
	harness.Login = "claude-token"
	harness.Config = nil
	out := ts.mustDo(http.MethodPost, "/v1/harnesses", "agent-token", map[string]any{"name": "claude", "spec": harness}, 422)
	if !strings.Contains(out, "only the Anthropic API") {
		t.Errorf("other endpoint = %s", out)
	}

	pol := &v1alpha1.AgentPolicy{}
	if err := ts.c.Get(context.Background(), client.ObjectKey{Namespace: ts.ns, Name: v1alpha1.PolicyName}, pol); err != nil {
		t.Fatal(err)
	}
	pol.Spec.Harnesses = []v1alpha1.HarnessKind{v1alpha1.HarnessNib, v1alpha1.HarnessClaudeCode}
	pol.Spec.ModelEndpoints = append(pol.Spec.ModelEndpoints, "https://api.anthropic.com")
	if err := ts.c.Update(context.Background(), pol); err != nil {
		t.Fatal(err)
	}
	harness.Endpoint = "https://api.anthropic.com"
	ts.mustDo(http.MethodPost, "/v1/harnesses", "agent-token", map[string]any{"name": "claude", "spec": harness}, http.StatusCreated)

	ts.mustDo(http.MethodDelete, path, "owner-token", nil, 200)
	// checkNoSecret runs at cleanup over every recorded response.
}
