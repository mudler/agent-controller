package policy

import (
	"encoding/json"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	"github.com/mudler/agent-controller/api/v1alpha1"
)

// OpenCodeModels is the admission list for the two hosted OpenCode plans.
// The runner must also check current availability and pricing before use.
var OpenCodeModels = map[string][]string{
	"free": {
		"mimo-v2.6-flash-free", "deepseek-v4.1-flash-free", "iceman-free",
		"nemotron-3.5-super-vl-free", "nemotron-3.5-lightning-free", "hy4-flash-free",
		"flint-v1.1-free",
	},
	"go": {"deepseek-v4.1-flash", "deepseek-v4-pro", "glm-5.3", "kimi-k3", "mimo-v2.6-flash"},
}

var openCodeModel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,255}$`)
var openCodeCustomModel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,255}$`)

func openCodeProvider(raw *apiextensionsv1.JSON) (string, Errors) {
	var cfg map[string]json.RawMessage
	var errs Errors
	if raw != nil && json.Unmarshal(raw.Raw, &cfg) != nil {
		errs.add("config", "must be a JSON object")
		return "", errs
	}
	for _, key := range slices.Sorted(maps.Keys(cfg)) {
		if key != "provider" {
			errs.add("config."+key, "unknown key", "provider")
		}
	}
	var provider string
	allowed := []string{"localai", "openai-compatible", "chatgpt", "go", "free"}
	if json.Unmarshal(cfg["provider"], &provider) != nil || !slices.Contains(allowed, provider) {
		errs.add("config.provider", "select an OpenCode provider", allowed...)
	}
	return provider, errs.orNil()
}

func openCodeOrigin(provider string) string {
	switch provider {
	case "chatgpt":
		return "https://chatgpt.com"
	case "go", "free":
		return "https://opencode.ai"
	}
	return ""
}

// AnonymousModel reports whether the run can omit the model Login.
func AnonymousModel(h *v1alpha1.HarnessProfileSpec) bool {
	if h.Harness != v1alpha1.HarnessOpenCode || h.Login != "" {
		return false
	}
	provider, errs := openCodeProvider(h.Config)
	return errs == nil && (provider == "localai" || provider == "free")
}

func reservedOpenCodeHost(host string) bool {
	host = strings.TrimRight(strings.ToLower(host), ".")
	return host == "chatgpt.com" || host == "opencode.ai"
}

func validateOpenCode(env Env, h *v1alpha1.HarnessProfileSpec) Errors {
	provider, errs := openCodeProvider(h.Config)
	if errs != nil {
		return errs
	}
	if h.Version != "1.19.6" {
		errs.add("version", "unsupported OpenCode version", "1.19.6")
	}
	validModel := openCodeModel
	custom := provider == "localai" || provider == "openai-compatible"
	if custom {
		validModel = openCodeCustomModel
	}
	if models, ok := OpenCodeModels[provider]; ok && !slices.Contains(models, h.Model) {
		errs.add("model", "model is unavailable on this plan", models...)
	} else if !validModel.MatchString(h.Model) {
		errs.add("model", "use a model ID without a provider prefix")
	}
	pol := env.Policy.Spec
	endpoint := openCodeOrigin(provider)
	if endpoint == "" {
		endpoint = h.Endpoint
	} else if h.Endpoint != "" {
		errs.add("endpoint", "omit the endpoint for this provider")
	}
	u, err := url.Parse(endpoint)
	host, hostErr := endpointHost(endpoint, provider == "localai" && pol.AllowInsecureEndpoints)
	switch {
	case !slices.Contains(pol.ModelEndpoints, endpoint):
		errs.add("endpoint", "not in policy", pol.ModelEndpoints...)
	case hostErr != nil:
		errs.add("endpoint", hostErr.Error())
	case err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery:
		errs.add("endpoint", "omit credentials, query and fragment")
	case custom && reservedOpenCodeHost(u.Hostname()):
		errs.add("endpoint", "choose the subscription or free provider for this host")
	case !slices.Contains(pol.Egress.Hosts, host):
		errs.add("endpoint", "endpoint host "+host+" not in policy egress hosts", pol.Egress.Hosts...)
	}

	if AnonymousModel(h) {
		return errs.orNil()
	}
	want := v1alpha1.LoginModelAPIKey
	if provider == "chatgpt" {
		want = v1alpha1.LoginCodexCredentials
	}
	login := env.Logins[h.Login]
	switch {
	case provider == "free":
		errs.add("login", "omit the login for free models")
	case h.Login == "" || login == nil:
		errs.add("login", "select a saved "+string(want)+" login")
	case login.Spec.Kind != want:
		errs.add("login", "wrong login kind for "+provider, string(want))
	case login.Status.ExpiresAt != nil && !login.Status.ExpiresAt.Time.After(time.Now()):
		errs.add("login", "access expired. Import a fresh credential into the same login")
	}
	return errs.orNil()
}
