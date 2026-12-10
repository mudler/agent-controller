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
// out, so a model change keeps the approval of a profile without access;
// PrivilegedHash adds it for a profile with access.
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

// PrivilegedHash is the approval hash of a profile with access: an SSH
// login, a git identity, home files or private services. It covers everything that decides what
// runs, how often, with which model and endpoint, and what a run can reach:
// the whole spec, every field of the harness profile and the settings of every
// login. Any such change drops the approval, also a direct object edit. A
// profile without access has no hash.
func PrivilegedHash(env Env, p *v1alpha1.AgentProfileSpec) string {
	if !usesAccess(p) {
		return ""
	}
	// A missing harness profile never counts as validated; the zero value
	// only keeps the hash defined.
	h, ok := env.Harnesses[p.Harness]
	if !ok {
		h = &v1alpha1.HarnessProfile{}
	}
	return ReviewDigest(env, h, p)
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

// ContentDigest identifies the settings of a review without the object
// identities, so that a review of objects that do not exist yet can be
// compared with the review of the created ones.
func ContentDigest(env Env, h *v1alpha1.HarnessProfile, p *v1alpha1.AgentProfileSpec) string {
	spec := p.DeepCopy()
	spec.Validated = false
	names := append(AccessLogins(p), p.GitHub, h.Spec.Login)
	logins := boundLogins(env, names)
	repos := make([][]string, len(logins))
	for i := range logins {
		logins[i].UID = ""
		if l, ok := env.Logins[logins[i].Name]; ok {
			repos[i] = slices.Sorted(slices.Values(l.Spec.Repos))
		}
	}
	return digest(struct {
		Spec    *v1alpha1.AgentProfileSpec `json:"spec"`
		Harness string                     `json:"harness"`
		Model   string                     `json:"model"`
		Logins  []boundLogin               `json:"logins"`
		Repos   [][]string                 `json:"repos"`
	}{spec, HarnessApprovalHash(&h.Spec), h.Spec.Model, logins, repos})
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
