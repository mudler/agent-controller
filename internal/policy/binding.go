package policy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/mudler/agent-controller/api/v1alpha1"
)

// canonicalConfig returns the config as JSON with sorted keys and no
// insignificant space. A missing or null config is "null". Invalid JSON is
// kept as raw bytes, so it still changes the hash.
func canonicalConfig(raw *apiextensionsv1.JSON) []byte {
	if raw == nil || len(bytes.TrimSpace(raw.Raw)) == 0 {
		return []byte("null")
	}
	var v any
	if err := json.Unmarshal(raw.Raw, &v); err != nil {
		return raw.Raw
	}
	out, err := json.Marshal(v)
	if err != nil {
		return raw.Raw
	}
	return out
}

// HarnessApprovalHash is a stable hash of the harness fields that the owner
// approves: kind, version, endpoint, login and config. The model is left
// out, so a model change keeps approval.
func HarnessApprovalHash(h *v1alpha1.HarnessProfileSpec) string {
	doc := struct {
		Harness  v1alpha1.HarnessKind `json:"harness"`
		Version  string               `json:"version"`
		Endpoint string               `json:"endpoint"`
		Login    string               `json:"login"`
		Config   json.RawMessage      `json:"config"`
	}{h.Harness, h.Version, h.Endpoint, h.Login, canonicalConfig(h.Config)}
	// Marshalling strings and valid canonical JSON does not fail; on the
	// impossible error the hash covers the fields without the config.
	b, err := json.Marshal(doc)
	if err != nil {
		doc.Config = json.RawMessage("null")
		b, _ = json.Marshal(doc)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// boundLogin is what the owner approves of one access Login. A rotation of
// the value keeps all of it.
type boundLogin struct {
	Name         string             `json:"name"`
	UID          types.UID          `json:"uid"`
	Kind         v1alpha1.LoginKind `json:"kind"`
	Destinations []string           `json:"destinations"`
	AllowSigning bool               `json:"allowSigning"`
	EgressAll    bool               `json:"egressAll"`
}

func boundLogins(env Env, names []string) []boundLogin {
	out := make([]boundLogin, 0, len(names))
	for _, name := range names {
		b := boundLogin{Name: name}
		if l, ok := env.Logins[name]; ok {
			b.UID, b.Kind = l.UID, l.Spec.Kind
			b.Destinations = slices.Sorted(slices.Values(l.Spec.Destinations))
			b.AllowSigning, b.EgressAll = l.Spec.AllowSigning, l.Spec.EgressAll
		}
		out = append(out, b)
	}
	return out
}

func digest(v any) string {
	// The values are strings, booleans and slices, so this does not fail.
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// PrivilegedHash covers everything that decides what the SSH logins, git
// identity and home files of a profile can do. It also covers the repository
// and egress next to them, so that an edit past the API drops validation. A
// profile without the three fields has no hash.
func PrivilegedHash(env Env, p *v1alpha1.AgentProfileSpec) string {
	if !usesAccess(p) {
		return ""
	}
	return digest(struct {
		Harness   string                 `json:"harness"`
		GitHub    string                 `json:"github"`
		Repos     []v1alpha1.RepoRef     `json:"repos"`
		Egress    v1alpha1.ProfileEgress `json:"egress"`
		SSH       []string               `json:"ssh"`
		Git       *v1alpha1.GitIdentity  `json:"git"`
		HomeFiles []v1alpha1.HomeFile    `json:"homeFiles"`
		Logins    []boundLogin           `json:"logins"`
	}{p.Harness, p.GitHub, p.Repos, p.Egress, p.SSH, p.Git, p.HomeFiles, boundLogins(env, AccessLogins(p))})
}

// ReviewDigest identifies what the owner saw when they reviewed a profile:
// the whole spec, the harness settings and the logins.
func ReviewDigest(env Env, h *v1alpha1.HarnessProfile, p *v1alpha1.AgentProfileSpec) string {
	spec := p.DeepCopy()
	spec.Validated = false
	names := append(AccessLogins(p), p.GitHub, h.Spec.Login)
	return digest(struct {
		Spec    *v1alpha1.AgentProfileSpec `json:"spec"`
		Harness string                     `json:"harness"`
		Model   string                     `json:"model"`
		Logins  []boundLogin               `json:"logins"`
	}{spec, HarnessApprovalHash(&h.Spec), h.Spec.Model, boundLogins(env, names)})
}

// NeedsReview reports whether validating a profile requires the digest of a
// review.
func NeedsReview(p *v1alpha1.AgentProfileSpec) bool {
	return usesAccess(p)
}

// BindingFor returns the validation binding of a profile, its harness profile
// and its GitHub login.
func BindingFor(env Env, h *v1alpha1.HarnessProfile, github *v1alpha1.Login, p *v1alpha1.AgentProfileSpec) *v1alpha1.ValidationBinding {
	return &v1alpha1.ValidationBinding{
		HarnessUID:     h.UID,
		HarnessHash:    HarnessApprovalHash(&h.Spec),
		GitHubLoginUID: github.UID,
		PrivilegedHash: PrivilegedHash(env, p),
	}
}

// ValidationCurrent reports whether a profile is validated and the harness
// profile and GitHub login it references are still the objects, with the
// same approval-relevant harness fields, that the owner validated it
// against. A deleted
// and recreated object has a new UID, so it does not match.
func ValidationCurrent(env Env, p *v1alpha1.AgentProfile) bool {
	b := p.Status.ValidatedFor
	if !p.Spec.Validated || b == nil {
		return false
	}
	h, ok := env.Harnesses[p.Spec.Harness]
	if !ok || h.UID != b.HarnessUID || HarnessApprovalHash(&h.Spec) != b.HarnessHash {
		return false
	}
	gh, ok := env.Logins[p.Spec.GitHub]
	return ok && gh.UID == b.GitHubLoginUID && PrivilegedHash(env, &p.Spec) == b.PrivilegedHash
}
