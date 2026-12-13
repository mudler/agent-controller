package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/mudler/agent-controller/api/v1alpha1"
	"github.com/mudler/agent-controller/internal/controller"
	"github.com/mudler/agent-controller/internal/policy"
)

// ReviewView is what the owner reads before an approval: the full profile,
// with the content of its inline files, and the logins it uses. It holds no
// login value.
type ReviewView struct {
	Name    string                      `json:"name"`
	Digest  string                      `json:"digest"`
	Spec    v1alpha1.AgentProfileSpec   `json:"spec"`
	Harness v1alpha1.HarnessProfileSpec `json:"harness"`
	Logins  []LoginView                 `json:"logins"`
	// Approved reports whether runs can use the profile as it is now.
	Approved bool `json:"approved"`
	// Hosts are the HTTPS hosts a run can reach in allowlist mode.
	Hosts []string `json:"hosts"`
	// Problems are the reasons the profile does not fit the policy.
	Problems      policy.Errors `json:"problems,omitempty"`
	LastChangedBy string        `json:"lastChangedBy,omitempty"`
	LastChangedAt string        `json:"lastChangedAt,omitempty"`
	// ContentDigest equals the one of a dry run with the same settings.
	ContentDigest string `json:"contentDigest"`
	// LastApproval and Changes compare with the last approval that this
	// server recorded.
	LastApproval *ApprovalInfo `json:"lastApproval,omitempty"`
	Changes      []Change      `json:"changes,omitempty"`
}

// ApprovalInfo says who approved a profile last, and when.
type ApprovalInfo struct {
	By string `json:"by"`
	At string `json:"at"`
}

// Change is one setting that differs from the last approval. Before is empty
// for an added setting and After for a removed one.
type Change struct {
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// approvalRecord is the stored copy of what the owner approved.
type approvalRecord struct {
	ApprovalInfo
	ProfileUID types.UID                   `json:"profileUID"`
	Spec       v1alpha1.AgentProfileSpec   `json:"spec"`
	Harness    v1alpha1.HarnessProfileSpec `json:"harness"`
	Logins     []LoginView                 `json:"logins"`
}

const approvalKey = "approved.json"

func approvalName(profile string) string {
	return profile + "-approved"
}

func reviewLogins(env policy.Env, h *v1alpha1.HarnessProfile, p *v1alpha1.AgentProfileSpec) []LoginView {
	names := append(policy.AccessLogins(p), p.GitHub, h.Spec.Login)
	slices.Sort(names)
	logins := []LoginView{}
	for _, n := range slices.Compact(names) {
		if l, ok := env.Logins[n]; ok {
			logins = append(logins, loginView(l))
		}
	}
	return logins
}

// ReviewProfile returns the review of a profile.
func (s *Store) ReviewProfile(ctx context.Context, id *Identity, name string) (*ReviewView, error) {
	if err := Require(id, ScopeRunsRead); err != nil {
		return nil, err
	}
	p := &v1alpha1.AgentProfile{}
	if err := s.C.Get(ctx, s.key(name), p); err != nil {
		return nil, fmt.Errorf("getting profile: %w", err)
	}
	env, err := s.env(ctx)
	if err != nil {
		return nil, err
	}
	h, ok := env.Harnesses[p.Spec.Harness]
	if !ok {
		return nil, newAPIError(http.StatusUnprocessableEntity, "harness", "harness profile not found")
	}
	v := &ReviewView{
		Name:          p.Name,
		Digest:        policy.ReviewDigest(env, h, &p.Spec),
		Spec:          p.Spec,
		Harness:       h.Spec,
		Logins:        reviewLogins(env, h, &p.Spec),
		Approved:      policy.ValidationCurrent(env, p),
		Hosts:         policy.RunHosts(&p.Spec, &h.Spec),
		Problems:      policy.ValidateProfile(env, &p.Spec),
		LastChangedBy: p.Annotations[controller.AnnotationLastChangedBy],
		LastChangedAt: p.Annotations[controller.AnnotationLastChangedAt],
		ContentDigest: policy.ContentDigest(env, h, &p.Spec),
	}
	last, err := s.readApproval(ctx, name)
	if err != nil {
		return nil, err
	}
	if last != nil && last.ProfileUID == p.UID {
		v.LastApproval = &last.ApprovalInfo
		v.Changes = changes(
			settings(&last.Spec, &last.Harness, last.Logins),
			settings(&v.Spec, &v.Harness, v.Logins))
	}
	return v, nil
}

// setting is one line of a profile in words, for the comparison.
type setting struct{ field, value string }

func settings(p *v1alpha1.AgentProfileSpec, h *v1alpha1.HarnessProfileSpec, logins []LoginView) []setting {
	repos := []string{}
	for _, r := range p.Repos {
		repos = append(repos, r.Slug+", branch "+r.Branch)
	}
	config := ""
	if h.Config != nil {
		config = string(h.Config.Raw)
	}
	schedule := "none"
	if p.Schedule != nil {
		schedule = fmt.Sprintf("%s %s", p.Schedule.Cron, p.Schedule.TimeZone)
		if p.Schedule.Suspend {
			schedule += " (suspended)"
		}
	}
	out := []setting{
		{"Repository", strings.Join(repos, "\n")},
		{"GitHub login", p.GitHub},
		{"Harness profile", p.Harness},
		{"Harness", string(h.Harness) + " " + h.Version},
		{"Model", h.Model},
		{"Model endpoint", policy.ModelEndpoint(h)},
		{"Model login", h.Login},
		{"Harness settings", config},
		{"Prompt", p.Prompt},
		{"Network mode", string(p.Egress.Mode)},
		{"Extra hosts", strings.Join(p.Egress.ExtraHosts, "\n")},
		{"SSH logins", strings.Join(p.SSH, "\n")},
		{"Private services", strings.Join(p.Services, "\n")},
	}
	author, signing := "launcher default", "off"
	if p.Git != nil {
		author = p.Git.Name + " <" + p.Git.Email + ">"
		if p.Git.SigningKey != "" {
			signing = "with login " + p.Git.SigningKey
		}
	}
	out = append(out,
		setting{"Git author", author},
		setting{"Commit signing", signing},
		setting{"Session budget", fmt.Sprintf("%d seconds, %d iterations", p.Budget.SessionSeconds, p.Budget.Iterations)},
		setting{"Resources", fmt.Sprintf("CPU %s, memory %s, workspace %s, tmp %s",
			p.Resources.CPU.String(), p.Resources.Memory.String(), p.Resources.Workspace.String(), p.Resources.Tmp.String())},
		setting{"Schedule", schedule},
		setting{"Parallel runs", fmt.Sprint(p.MaxParallel)},
		setting{"Memory between runs", string(p.Memory)},
	)
	for _, f := range p.HomeFiles {
		mode := f.Mode
		if mode == "" {
			mode = "0600"
		}
		value := "mode " + mode + ", secret from login " + f.Login
		if f.Content != nil {
			value = "mode " + mode + "\n" + *f.Content
		}
		out = append(out, setting{"Home file " + f.Path, value})
	}
	for _, l := range logins {
		value := "kind " + string(l.Kind)
		if len(l.Destinations) > 0 {
			value += "\ndestinations " + strings.Join(l.Destinations, ", ")
		}
		if slices.Contains(l.Repos, v1alpha1.AllRepos) {
			value += "\nall repositories"
		} else if len(l.Repos) > 0 {
			value += "\nrepositories " + strings.Join(l.Repos, ", ")
		}
		if l.AllowSigning {
			value += "\nmay sign commits"
		}
		if l.EgressAll {
			value += "\nallowed with open egress"
		}
		out = append(out, setting{"Login " + l.Name, value})
	}
	return out
}

// changes lists the settings that differ, in the order of after, with the
// removed ones at the end.
func changes(before, after []setting) []Change {
	old := map[string]string{}
	for _, s := range before {
		old[s.field] = s.value
	}
	out := []Change{}
	for _, s := range after {
		previous, had := old[s.field]
		delete(old, s.field)
		if !had || previous != s.value {
			out = append(out, Change{Field: s.field, Before: previous, After: s.value})
		}
	}
	for _, s := range before {
		if _, gone := old[s.field]; gone {
			out = append(out, Change{Field: s.field, Before: s.value})
		}
	}
	return out
}

func (s *Store) readApproval(ctx context.Context, profile string) (*approvalRecord, error) {
	cm := &corev1.ConfigMap{}
	err := s.C.Get(ctx, client.ObjectKey{Namespace: s.HistoryNamespace, Name: approvalName(profile)}, cm)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading approval: %w", err)
	}
	r := &approvalRecord{}
	if err := json.Unmarshal([]byte(cm.Data[approvalKey]), r); err != nil {
		return nil, fmt.Errorf("parsing approval: %w", err)
	}
	return r, nil
}

// saveApproval keeps a copy of what was approved. The approval already stands,
// so a failure only removes the comparison: an old copy would mislead.
func (s *Store) saveApproval(ctx context.Context, profile string, r *approvalRecord) {
	r.At = time.Now().UTC().Format(time.RFC3339)
	err := func() error {
		data, err := json.Marshal(r)
		if err != nil {
			return err
		}
		cm := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      approvalName(profile),
				Namespace: s.HistoryNamespace,
				Labels:    map[string]string{controller.LabelProfile: profile},
			},
			Data: map[string]string{approvalKey: string(data)},
		}
		err = s.C.Create(ctx, cm)
		if !apierrors.IsAlreadyExists(err) {
			return err
		}
		existing := &corev1.ConfigMap{}
		if err := s.C.Get(ctx, client.ObjectKeyFromObject(cm), existing); err != nil {
			return err
		}
		existing.Data, existing.Labels = cm.Data, cm.Labels
		return s.C.Update(ctx, existing)
	}()
	if err != nil {
		logf.FromContext(ctx).Error(err, "recording the approval", "profile", profile)
		_ = s.deleteApproval(ctx, profile)
	}
}

func (s *Store) deleteApproval(ctx context.Context, profile string) error {
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: approvalName(profile), Namespace: s.HistoryNamespace}}
	if err := s.C.Delete(ctx, cm); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("deleting approval: %w", err)
	}
	return nil
}

// reviewURL is the page where the owner reviews and approves a profile.
func (s *Store) reviewURL(profile string) string {
	return strings.TrimSuffix(s.PublicURL, "/") + "/profiles/" + url.PathEscape(profile)
}

// checkPublicURL accepts the address people use to reach the pages.
func checkPublicURL(raw string) error { return checkAddress("--public-url", raw) }

// checkAddress accepts an empty value or a base address for links.
func checkAddress(flagName, raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New(flagName + " must be an http or https address without credentials, query or fragment")
	}
	return nil
}
