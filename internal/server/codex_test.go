package server

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mudler/agent-controller/api/v1alpha1"
)

func TestCodexLogin(t *testing.T) {
	ts := newTestServer(t)
	const path = "/v1/logins/codex-login"
	put := func(raw string, status int) string {
		t.Helper()
		return ts.mustDo(http.MethodPut, path, "owner-token", map[string]any{"kind": "codex-credentials", "valueBase64": base64.StdEncoding.EncodeToString([]byte(raw))}, status)
	}
	var want string
	for _, hours := range []int{1, 2} {
		exp := time.Now().Add(time.Duration(hours) * time.Hour).Unix()
		jwt := "eyJhbGciOi." + base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d}`, exp))) + ".rotated-value-access"
		raw := fmt.Sprintf(`{"auth_mode":"chatgpt","OPENAI_API_KEY":null,"login_owner_id":"ignored","oauth_provenance":{},"tokens":{"id_token":"rotated-value-id","refresh_token":"rotated-value-refresh","access_token":%q,"account_id":"account-1"}}`, jwt)
		view := decodeInto[LoginView](t, put(raw, 200))
		if view.ExpiresAt == nil || view.ExpiresAt.Unix() != exp {
			t.Fatal("expiry not read from access token")
		}
		want = fmt.Sprintf(`{"tokens":{"access_token":%q,"account_id":"account-1"}}`, jwt)
		data := ts.loginSecret("codex-login")
		if len(data) != 1 || string(data["auth.json"]) != want {
			t.Fatal("secret must hold only the current access token and account ID")
		}
	}
	for _, raw := range []string{
		`{"OPENAI_API_KEY":"rotated-value-key"}`,
		`{"tokens":{"account_id":"a","access_token":"a.eyJleHAiOjF9.b"}}`,
		`{"tokens":{"account_id":"a","access_token":"rotated-value-malformed"}}`,
		`{"tokens":{"access_token":"a.eyJleHAiOjF9.b"}}`,
	} {
		put(raw, 422)
	}
	ts.mustDo(http.MethodPut, path, "owner-token", map[string]any{"kind": "codex-credentials", "expiresAt": ""}, 422)
	if string(ts.loginSecret("codex-login")["auth.json"]) != want {
		t.Fatal("failed import changed the login")
	}
	ts.store.HarnessVersions[v1alpha1.HarnessCodex] = []string{"0.177.4"}
	h := v1alpha1.HarnessProfileSpec{Harness: v1alpha1.HarnessCodex, Version: "0.177.4", Model: "example", Login: "codex-login"}
	ts.mustDo(http.MethodPost, "/v1/harnesses", "agent-token", map[string]any{"name": "codex", "spec": h}, 422)
	ctx := context.Background()
	pol := &v1alpha1.AgentPolicy{}
	if err := ts.c.Get(ctx, client.ObjectKey{Namespace: ts.ns, Name: v1alpha1.PolicyName}, pol); err != nil {
		t.Fatal(err)
	}
	pol.Spec.Harnesses = append(pol.Spec.Harnesses, v1alpha1.HarnessCodex)
	pol.Spec.ModelEndpoints = append(pol.Spec.ModelEndpoints, "https://chatgpt.com")
	pol.Spec.Egress.Hosts = append(pol.Spec.Egress.Hosts, "chatgpt.com:443")
	if err := ts.c.Update(ctx, pol); err != nil {
		t.Fatal(err)
	}
	agent := ts.mcpSession("agent-token")
	ts.mustCall(agent, "create_harness", map[string]any{"name": "codex", "spec": specMap(t, h)})
	h.Login = "model-example"
	h.Endpoint = "https://models.example.com/v1"
	ts.mustDo(http.MethodPost, "/v1/harnesses", "agent-token", map[string]any{"name": "codex-api", "spec": h}, 201)
}
