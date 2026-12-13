package server

// What the web UI needs beyond the objects themselves: who the token is,
// which harness versions are installed, the health of logins, and a review
// of objects before they exist.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/mudler/agent-controller/api/v1alpha1"
	"github.com/mudler/agent-controller/internal/controller"
	"github.com/mudler/agent-controller/internal/policy"
)

// WhoAmI is the token behind a request.
type WhoAmI struct {
	Name   string   `json:"name"`
	Scopes []string `json:"scopes"`
}

// whoami needs only a valid token: it tells the caller about itself.
func (a *restAPI) whoami(w http.ResponseWriter, r *http.Request) {
	out := whoAmIOf(identity(r))
	writeJSON(w, http.StatusOK, out)
}

func (a *restAPI) harnessVersions(w http.ResponseWriter, r *http.Request) {
	if err := Require(identity(r), ScopeRunsRead); err != nil {
		WriteError(w, err)
		return
	}
	out := a.s.HarnessVersions
	if out == nil {
		out = map[v1alpha1.HarnessKind][]string{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *restAPI) openCodeModels(w http.ResponseWriter, r *http.Request) {
	if err := Require(identity(r), ScopeRunsRead); err != nil {
		WriteError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, policy.OpenCodeModels)
}

// LoginFailure is the last run that could not use a login.
type LoginFailure struct {
	At     metav1.Time `json:"at"`
	Reason string      `json:"reason"`
	Run    string      `json:"run"`
}

// blames reports whether a run failed because of this login.
func blames(run *v1alpha1.AgentRun, login string) bool {
	l := run.Status.Logins
	switch run.Status.Reason {
	case v1alpha1.ReasonModelLoginRejected:
		return l.Model == login
	case v1alpha1.ReasonGitHubAuthFailed:
		return l.GitHub == login
	default:
		return false
	}
}

// addHealth fills lastUsedAt and lastFailure from the runs. Only a run that
// started after the last rotation says something about the current value.
func addHealth(logins []LoginView, runs []v1alpha1.AgentRun) {
	for i := range logins {
		l := &logins[i]
		var succeeded *metav1.Time
		for j := range runs {
			run := &runs[j]
			used, start, end := run.Status.Logins, run.Status.StartTime, run.Status.CompletionTime
			if used == nil || start == nil || l.RotatedAt != nil && start.Before(l.RotatedAt) {
				continue
			}
			if used.GitHub != l.Name && used.Model != l.Name && !slices.Contains(used.Access, l.Name) {
				continue
			}
			if !controller.HasStep(run.Status.Steps, controller.StepCredentialsSent) {
				continue
			}
			if l.LastUsedAt == nil || l.LastUsedAt.Before(start) {
				l.LastUsedAt = start.DeepCopy()
			}
			if end == nil {
				continue
			}
			if run.Status.Phase == v1alpha1.PhaseSucceeded && (succeeded == nil || succeeded.Before(end)) {
				succeeded = end
			}
			if blames(run, l.Name) && (l.LastFailure == nil || l.LastFailure.At.Before(end)) {
				l.LastFailure = &LoginFailure{At: *end, Reason: run.Status.Reason, Run: run.Name}
			}
		}
		if l.LastFailure != nil && succeeded != nil && l.LastFailure.At.Before(succeeded) {
			l.LastFailure = nil
		}
	}
}

// claudeExpiry reads the expiry of a Claude Code login file, or returns nil.
func claudeExpiry(value []byte) *metav1.Time {
	var file struct {
		OAuth struct {
			ExpiresAt int64 `json:"expiresAt"` // Unix milliseconds.
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(value, &file) != nil || file.OAuth.ExpiresAt <= 0 {
		return nil
	}
	t := time.UnixMilli(file.OAuth.ExpiresAt).UTC()
	if t.Year() < 2000 || t.Year() > 9999 {
		return nil
	}
	v := metav1.NewTime(t.Truncate(time.Second))
	return &v
}

// expiry is the expiry to store with this input. set is false when the input
// says nothing about it.
func (in *LoginInput) expiry(value []byte, hasValue bool) (at *metav1.Time, set bool, err error) {
	if in.ExpiresAt != nil {
		if *in.ExpiresAt == "" {
			return nil, true, nil
		}
		t, perr := time.Parse(time.RFC3339, *in.ExpiresAt)
		if perr != nil {
			return nil, false, newAPIError(http.StatusUnprocessableEntity, "expiresAt", "must be an RFC 3339 time")
		}
		v := metav1.NewTime(t.UTC())
		return &v, true, nil
	}
	if hasValue && in.Kind == v1alpha1.LoginClaudeCredentials {
		return claudeExpiry(value), true, nil
	}
	return nil, false, nil
}

// dryRun reads ?dryRun. Only "true" is accepted, so that a typo never
// creates an object that the caller only wanted checked.
func dryRun(r *http.Request) (bool, error) {
	values, ok := r.URL.Query()["dryRun"]
	if !ok {
		return false, nil
	}
	if len(values) == 1 && values[0] == "true" {
		return true, nil
	}
	return false, newAPIError(http.StatusUnprocessableEntity, "dryRun", "must be true or absent")
}

// DraftLogin is the metadata of a login that does not exist yet. It has no
// value field.
type DraftLogin struct {
	Name         string             `json:"name"`
	Kind         v1alpha1.LoginKind `json:"kind"`
	Repos        []string           `json:"repos,omitempty"`
	EgressAll    bool               `json:"egressAll,omitempty"`
	Destinations []string           `json:"destinations,omitempty"`
	AllowSigning bool               `json:"allowSigning,omitempty"`
}

// DryRunInput is the body of POST /v1/profiles?dryRun=true. Harness and
// Logins describe objects that will be created with the profile.
type DryRunInput struct {
	Name    string                    `json:"name"`
	Spec    v1alpha1.AgentProfileSpec `json:"spec"`
	Harness *harnessBody              `json:"harness,omitempty"`
	Logins  []DraftLogin              `json:"logins,omitempty"`
}

// DryRunView is the review of a profile before it exists. It has no digest
// to approve with: only a stored profile can be approved.
type DryRunView struct {
	Name          string                      `json:"name"`
	Spec          v1alpha1.AgentProfileSpec   `json:"spec"`
	Harness       v1alpha1.HarnessProfileSpec `json:"harness"`
	Logins        []LoginView                 `json:"logins"`
	Hosts         []string                    `json:"hosts"`
	Problems      policy.Errors               `json:"problems"`
	ContentDigest string                      `json:"contentDigest"`
}

// DryRunProfile checks a profile, with the harness profile and logins that
// would be created with it, and writes nothing.
func (s *Store) DryRunProfile(ctx context.Context, id *Identity, in DryRunInput) (*DryRunView, error) {
	if err := Require(id, ScopeProfilesWrite); err != nil {
		return nil, err
	}
	// The review shows the metadata of existing logins.
	if err := Require(id, ScopeRunsRead); err != nil {
		return nil, err
	}
	env, err := s.env(ctx)
	if err != nil {
		return nil, err
	}
	problems := policy.Errors{}
	add := func(field, reason string) {
		problems = append(problems, policy.FieldError{Field: field, Reason: reason})
	}
	if checkName(in.Name, maxProfileName) != nil {
		add("name", fmt.Sprintf("must be a DNS-1035 label of at most %d characters", maxProfileName))
	} else {
		err := s.C.Get(ctx, s.key(in.Name), &v1alpha1.AgentProfile{})
		switch {
		case err == nil:
			add("name", "already exists")
		case !apierrors.IsNotFound(err):
			return nil, fmt.Errorf("getting profile: %w", err)
		}
	}
	if in.Spec.Validated {
		return nil, errValidatedByOwner
	}
	for i, d := range in.Logins {
		field := fmt.Sprintf("logins[%d]", i)
		if checkSubdomain(d.Name) != nil {
			add(field+".name", "must be a DNS-1123 subdomain")
		}
		if _, taken := env.Logins[d.Name]; taken {
			add(field+".name", "already exists")
		}
		input := LoginInput{Kind: d.Kind, Repos: d.Repos, EgressAll: d.EgressAll,
			Destinations: d.Destinations, AllowSigning: d.AllowSigning}
		if err := input.validate(); err != nil {
			add(field, err.Error())
		}
		env.Logins[d.Name] = &v1alpha1.Login{
			ObjectMeta: metav1.ObjectMeta{Name: d.Name, Namespace: s.Namespace},
			Spec: v1alpha1.LoginSpec{Kind: d.Kind, Repos: d.Repos, EgressAll: d.EgressAll,
				Destinations: d.Destinations, AllowSigning: d.AllowSigning},
		}
	}
	if h := in.Harness; h != nil {
		if checkSubdomain(h.Name) != nil {
			add("harness.name", "must be a DNS-1123 subdomain")
		}
		if _, taken := env.Harnesses[h.Name]; taken {
			add("harness.name", "already exists")
		}
		env.Harnesses[h.Name] = &v1alpha1.HarnessProfile{
			ObjectMeta: metav1.ObjectMeta{Name: h.Name, Namespace: s.Namespace}, Spec: h.Spec}
	}
	problems = append(problems, policy.ValidateProfile(env, &in.Spec)...)

	h, ok := env.Harnesses[in.Spec.Harness]
	if !ok {
		h = &v1alpha1.HarnessProfile{}
	}
	return &DryRunView{
		Name:          in.Name,
		Spec:          in.Spec,
		Harness:       h.Spec,
		Logins:        reviewLogins(env, h, &in.Spec),
		Hosts:         policy.RunHosts(&in.Spec, &h.Spec),
		Problems:      problems,
		ContentDigest: policy.ContentDigest(env, h, &in.Spec),
	}, nil
}

// DryRunHarnessView is the result of POST /v1/harnesses?dryRun=true.
type DryRunHarnessView struct {
	Name     string                      `json:"name"`
	Spec     v1alpha1.HarnessProfileSpec `json:"spec"`
	Problems policy.Errors               `json:"problems"`
}

// DryRunHarness checks a harness profile and writes nothing.
func (s *Store) DryRunHarness(ctx context.Context, id *Identity, name string, spec v1alpha1.HarnessProfileSpec) (*DryRunHarnessView, error) {
	if err := Require(id, ScopeProfilesWrite); err != nil {
		return nil, err
	}
	env, err := s.env(ctx)
	if err != nil {
		return nil, err
	}
	problems := policy.Errors{}
	if checkSubdomain(name) != nil {
		problems = append(problems, policy.FieldError{Field: "name", Reason: "must be a DNS-1123 subdomain"})
	}
	if _, taken := env.Harnesses[name]; taken {
		problems = append(problems, policy.FieldError{Field: "name", Reason: "already exists"})
	}
	problems = append(problems, policy.ValidateHarness(env, &spec)...)
	return &DryRunHarnessView{Name: name, Spec: spec, Problems: problems}, nil
}
