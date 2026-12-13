package policy

import (
	"slices"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/mudler/agent-controller/api/v1alpha1"
)

func TestOpenCodeProviders(t *testing.T) {
	const local = "http://models.example.com:8080"
	const compatible = "https://api.openai.com/v1"
	for _, tc := range []struct{ provider, endpoint, model, key, host string }{
		{"localai", local, "org/local-model", "", "models.example.com:8080"},
		{"localai", local, "org/local-model", "model-example", "models.example.com:8080"},
		{"openai-compatible", compatible, "org/chat", "model-example", "api.openai.com:443"},
		{"chatgpt", "", "gpt-5.3-codex", "subscription", "chatgpt.com:443"},
		{"go", "", "glm-5.3", "model-example", "opencode.ai:443"},
		{"free", "", "iceman-free", "", "opencode.ai:443"},
	} {
		t.Run(tc.provider+"-"+tc.key, func(t *testing.T) {
			env := testEnv()
			pol := &env.Policy.Spec
			pol.Harnesses = append(pol.Harnesses, v1alpha1.HarnessOpenCode)
			env.HarnessVersions[v1alpha1.HarnessOpenCode] = []string{"1.19.6", "other"}
			env.Logins["subscription"] = login("subscription", v1alpha1.LoginCodexCredentials)
			pol.AllowInsecureEndpoints = true
			pol.ModelEndpoints = append(pol.ModelEndpoints, local, compatible, "https://opencode.ai", "https://chatgpt.com", "https://opencode.ai/v1")
			pol.Egress.Hosts = append(pol.Egress.Hosts, tc.host)
			p := testProfile()
			h := &env.Harnesses[p.Harness].Spec
			*h = v1alpha1.HarnessProfileSpec{Harness: v1alpha1.HarnessOpenCode, Version: "1.19.6", Model: tc.model, Endpoint: tc.endpoint, Login: tc.key, Config: &apiextensionsv1.JSON{Raw: []byte(`{"provider":"` + tc.provider + `"}`)}}
			if errs := ValidateProfile(env, p); errs != nil {
				t.Fatal(errs)
			}
			if !slices.Contains(RunHosts(p, h), tc.host) {
				t.Fatal("missing provider host")
			}
			reject := func(field string, change func(*v1alpha1.HarnessProfileSpec)) {
				t.Helper()
				bad := h.DeepCopy()
				change(bad)
				if errs := ValidateHarness(env, bad); findField(errs, field) == nil {
					t.Errorf("want %s rejection for %+v, got %v", field, bad, errs)
				}
			}
			reject("config.provider", func(h *v1alpha1.HarnessProfileSpec) { h.Config = nil })
			reject("config.provider", func(h *v1alpha1.HarnessProfileSpec) { h.Config.Raw = []byte(`{"provider":"other"}`) })
			reject("config.baseURL", func(h *v1alpha1.HarnessProfileSpec) { h.Config.Raw = []byte(`{"provider":"go","baseURL":"other"}`) })
			reject("version", func(h *v1alpha1.HarnessProfileSpec) { h.Version = "other" })
			reject("model", func(h *v1alpha1.HarnessProfileSpec) { h.Model = "bad model" })
			reject("login", func(h *v1alpha1.HarnessProfileSpec) { h.Login = "gh-example" })
			if tc.endpoint == "" {
				reject("endpoint", func(h *v1alpha1.HarnessProfileSpec) { h.Endpoint = compatible })
			}
			if tc.provider == "free" || tc.provider == "go" {
				reject("model", func(h *v1alpha1.HarnessProfileSpec) { h.Model = "unknown-free" })
			}
			if tc.provider == "free" || tc.provider == "chatgpt" {
				reject("login", func(h *v1alpha1.HarnessProfileSpec) { h.Login = "model-example" })
			}
			if tc.endpoint != "" {
				pol.Egress.Hosts = append(pol.Egress.Hosts, "opencode.ai:443", "chatgpt.com:443")
				reject("endpoint", func(h *v1alpha1.HarnessProfileSpec) { h.Endpoint = "https://opencode.ai" })
				reject("endpoint", func(h *v1alpha1.HarnessProfileSpec) { h.Endpoint = "https://opencode.ai/v1" })
				reject("endpoint", func(h *v1alpha1.HarnessProfileSpec) { h.Endpoint = "https://chatgpt.com" })
			}
			if tc.provider == "openai-compatible" {
				reject("endpoint", func(h *v1alpha1.HarnessProfileSpec) { h.Endpoint = local })
			}
			if tc.provider != "free" && tc.provider != "localai" {
				reject("login", func(h *v1alpha1.HarnessProfileSpec) { h.Login = "" })
			}
			if tc.key != "" {
				env.Logins[tc.key].Status.ExpiresAt = &metav1.Time{}
				if findField(ValidateHarness(env, h), "login") == nil {
					t.Fatal("expired login")
				}
				env.Logins[tc.key].Status.ExpiresAt = nil
			}
			pol.Egress.Hosts = nil
			if findField(ValidateHarness(env, h), "endpoint") == nil {
				t.Fatal("missing egress host")
			}
			pol.Egress.Hosts = []string{tc.host}
			pol.ModelEndpoints = nil
			if findField(ValidateHarness(env, h), "endpoint") == nil {
				t.Fatal("missing model origin")
			}
		})
	}
}
