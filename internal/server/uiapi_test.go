package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mudler/agent-controller/api/v1alpha1"
)

func TestWhoAmI(t *testing.T) {
	ts := newTestServer(t)
	type who struct {
		Name   string   `json:"name"`
		Scopes []string `json:"scopes"`
	}
	owner := decodeInto[who](t, ts.mustDo("GET", "/v1/whoami", "owner-token", nil, http.StatusOK))
	if owner.Name != "owner" || len(owner.Scopes) != len(AllScopes) || !slices.IsSorted(owner.Scopes) {
		t.Errorf("owner = %+v", owner)
	}
	agent := decodeInto[who](t, ts.mustDo("GET", "/v1/whoami", "agent-token", nil, http.StatusOK))
	if agent.Name != "planner" || !slices.Equal(agent.Scopes, []string{"profiles:write", "runs:read", "runs:write"}) {
		t.Errorf("agent = %+v", agent)
	}
	nobody := decodeInto[who](t, ts.mustDo("GET", "/v1/whoami", "none-token", nil, http.StatusOK))
	if nobody.Name != "nobody" || nobody.Scopes == nil || len(nobody.Scopes) != 0 {
		t.Errorf("nobody = %+v", nobody)
	}
	ts.mustDo("GET", "/v1/whoami", "", nil, http.StatusUnauthorized)
	ts.mustDo("GET", "/v1/whoami", "wrong", nil, http.StatusUnauthorized)
}

func TestHarnessVersions(t *testing.T) {
	ts := newTestServer(t)
	got := decodeInto[map[string][]string](t, ts.mustDo("GET", "/v1/harness-versions", "reader-token", nil, http.StatusOK))
	if !slices.Equal(got["nib"], []string{"v0.14.2"}) || !slices.Equal(got["claude-code"], []string{"2.1.326"}) {
		t.Errorf("versions = %v", got)
	}
	ts.mustDo("GET", "/v1/harness-versions", "none-token", nil, http.StatusForbidden)
}

func TestProfileViewsSayWhenTheyChangedAndWhatIsWrong(t *testing.T) {
	ts := newTestServer(t)
	before := time.Now().Add(-time.Minute)
	ts.mustDo("POST", "/v1/profiles", "agent-token", profileBody{Name: "p1", Spec: testProfileSpec()}, http.StatusCreated)

	review := decodeInto[ReviewView](t, ts.mustDo("GET", "/v1/profiles/p1/review", "reader-token", nil, http.StatusOK))
	at, err := time.Parse(time.RFC3339, review.LastChangedAt)
	if err != nil || at.Before(before) || review.LastChangedBy != "planner" {
		t.Errorf("review changed at %q by %q: %v", review.LastChangedAt, review.LastChangedBy, err)
	}
	list := decodeInto[[]ProfileView](t, ts.mustDo("GET", "/v1/profiles", "reader-token", nil, http.StatusOK))
	if len(list) != 1 || list[0].LastChangedAt != review.LastChangedAt || len(list[0].Problems) != 0 {
		t.Errorf("list = %+v", list)
	}

	ts.editPolicy(func(p *policySpec) { p.ModelEndpoints = []string{"https://api.example.com"} })
	one := decodeInto[ProfileView](t, ts.mustDo("GET", "/v1/profiles/p1", "reader-token", nil, http.StatusOK))
	if len(one.Problems) == 0 || !strings.Contains(one.Problems.Error(), "not in policy") {
		t.Errorf("problems = %v", one.Problems)
	}
}

func (ts *testServer) setRun(name string, status v1alpha1.AgentRunStatus) {
	ts.t.Helper()
	run := &v1alpha1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ts.ns},
		Spec:       v1alpha1.AgentRunSpec{Profile: "p1", Trigger: v1alpha1.TriggerManual, RequestedBy: "planner"},
	}
	if err := ts.c.Create(context.Background(), run); err != nil {
		ts.t.Fatal(err)
	}
	run.Status = status
	if err := ts.c.Status().Update(context.Background(), run); err != nil {
		ts.t.Fatal(err)
	}
}

func (ts *testServer) login(name string) LoginView {
	ts.t.Helper()
	for _, l := range decodeInto[[]LoginView](ts.t, ts.mustDo("GET", "/v1/logins", "reader-token", nil, http.StatusOK)) {
		if l.Name == name {
			return l
		}
	}
	ts.t.Fatalf("no login %s", name)
	return LoginView{}
}

func TestRunViewsCarryTheCreationTime(t *testing.T) {
	ts := newTestServer(t)
	ts.setRun("p1-a", v1alpha1.AgentRunStatus{Phase: v1alpha1.PhaseFailed, Reason: "CloneFailed"})
	run := decodeInto[RunView](t, ts.mustDo("GET", "/v1/runs/p1-a", "reader-token", nil, http.StatusOK))
	if run.CreatedAt == nil || run.Status.Reason != "CloneFailed" {
		t.Errorf("run = %+v", run)
	}
}

func TestLoginExpiry(t *testing.T) {
	ts := newTestServer(t)
	file := `{"claudeAiOauth":{"accessToken":"rotated-value-a","refreshToken":"rotated-value-b","expiresAt":1802000000000}}`
	ts.mustDo("PUT", "/v1/logins/claude-file", "owner-token",
		map[string]any{"kind": "claude-credentials", "value": file}, http.StatusOK)
	want := time.UnixMilli(1802000000000).UTC()
	if l := ts.login("claude-file"); l.ExpiresAt == nil || !l.ExpiresAt.Time.Equal(want) {
		t.Errorf("expiresAt from the file = %v, want %v", l.ExpiresAt, want)
	}
	// A file without an expiry has none.
	ts.mustDo("PUT", "/v1/logins/claude-file", "owner-token",
		map[string]any{"kind": "claude-credentials", "value": `{}`}, http.StatusOK)
	if l := ts.login("claude-file"); l.ExpiresAt != nil {
		t.Errorf("a new value kept the old expiry %v", l.ExpiresAt)
	}

	// Typed by the owner, or read from GitHub by the page.
	ts.mustDo("PUT", "/v1/logins/gh-typed", "owner-token",
		map[string]any{"kind": "github-token", "value": "rotated-value-c", "expiresAt": "2027-03-06T00:00:00Z"}, http.StatusOK)
	if l := ts.login("gh-typed"); l.ExpiresAt == nil || l.ExpiresAt.Year() != 2027 || l.RotatedAt == nil {
		t.Errorf("typed expiry = %+v", l)
	}
	// A metadata change keeps it, and an empty one clears it.
	ts.mustDo("PUT", "/v1/logins/gh-typed", "owner-token",
		map[string]any{"kind": "github-token", "description": "x"}, http.StatusOK)
	if l := ts.login("gh-typed"); l.ExpiresAt == nil || l.RotatedAt == nil {
		t.Errorf("a metadata change lost the status: %+v", l)
	}
	ts.mustDo("PUT", "/v1/logins/gh-typed", "owner-token",
		map[string]any{"kind": "github-token", "expiresAt": ""}, http.StatusOK)
	if l := ts.login("gh-typed"); l.ExpiresAt != nil || l.RotatedAt == nil {
		t.Errorf("clearing = %+v", l)
	}
	ts.mustDo("PUT", "/v1/logins/gh-typed", "owner-token",
		map[string]any{"kind": "github-token", "expiresAt": "next year"}, http.StatusUnprocessableEntity)
}

func TestLoginHealthComesFromRuns(t *testing.T) {
	ts := newTestServer(t)
	at := func(d time.Duration) *metav1.Time {
		v := metav1.NewTime(time.Now().Add(d).Truncate(time.Second))
		return &v
	}
	used := &v1alpha1.RunLogins{GitHub: "gh-example", Model: "model-example"}
	sent := []v1alpha1.Step{{Name: "credentials-sent", At: *at(0)}}

	if l := ts.login("model-example"); l.LastUsedAt != nil || l.LastFailure != nil {
		t.Errorf("unused login = %+v", l)
	}
	ts.setRun("p1-ok", v1alpha1.AgentRunStatus{Phase: v1alpha1.PhaseSucceeded, Logins: used, Steps: sent,
		StartTime: at(-3 * time.Hour), CompletionTime: at(-2 * time.Hour)})
	ts.setRun("p1-bad", v1alpha1.AgentRunStatus{Phase: v1alpha1.PhaseFailed, Reason: "ModelLoginRejected", Logins: used, Steps: sent,
		StartTime: at(-time.Hour), CompletionTime: at(-time.Hour)})
	// A run that never got the values does not count as a use.
	ts.setRun("p1-never", v1alpha1.AgentRunStatus{Phase: v1alpha1.PhaseFailed, Reason: "SandboxFailed", Logins: used,
		StartTime: at(-time.Minute), CompletionTime: at(-time.Minute)})

	m := ts.login("model-example")
	if m.LastFailure == nil || m.LastFailure.Run != "p1-bad" || m.LastFailure.Reason != "ModelLoginRejected" {
		t.Errorf("model failure = %+v", m.LastFailure)
	}
	if m.LastUsedAt == nil || time.Since(m.LastUsedAt.Time) > 90*time.Minute {
		t.Errorf("model last use = %v", m.LastUsedAt)
	}
	// The failure is the model's, not the GitHub token's.
	if g := ts.login("gh-example"); g.LastFailure != nil || g.LastUsedAt == nil {
		t.Errorf("github = %+v", g)
	}
	// A later success clears the failure.
	ts.setRun("p1-fixed", v1alpha1.AgentRunStatus{Phase: v1alpha1.PhaseSucceeded, Logins: used, Steps: sent,
		StartTime: at(-time.Minute), CompletionTime: at(0)})
	if m := ts.login("model-example"); m.LastFailure != nil {
		t.Errorf("failure kept after a success: %+v", m.LastFailure)
	}
}

func TestRotationForgetsTheHealthOfTheOldValue(t *testing.T) {
	ts := newTestServer(t)
	old := metav1.NewTime(time.Now().Add(-time.Hour))
	ts.setRun("p1-old", v1alpha1.AgentRunStatus{Phase: v1alpha1.PhaseFailed, Reason: "GitHubAuthFailed",
		Logins:    &v1alpha1.RunLogins{GitHub: "gh-example", Model: "model-example"},
		Steps:     []v1alpha1.Step{{Name: "credentials-sent", At: old}},
		StartTime: &old, CompletionTime: &old})
	if l := ts.login("gh-example"); l.LastFailure == nil {
		t.Fatal("no failure before the rotation")
	}
	ts.mustDo("PUT", "/v1/logins/gh-example", "owner-token",
		map[string]any{"kind": "github-token", "repos": []string{"example-org/*"}, "value": "rotated-value-d"}, http.StatusOK)
	if l := ts.login("gh-example"); l.LastFailure != nil || l.LastUsedAt != nil {
		t.Errorf("health of the old value survived: %+v", l)
	}
}

// fakeGitHub records what the check sends.
type fakeGitHub struct {
	mu      sync.Mutex
	paths   []string
	auth    []string
	status  int
	body    string
	headers map[string]string
	srv     *httptest.Server
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{status: http.StatusOK,
		body: `{"full_name":"acme/web-shop","private":true,"default_branch":"main","permissions":{"push":true}}`}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.paths = append(f.paths, r.Method+" "+r.URL.RequestURI())
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		for k, v := range f.headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(f.status)
		if strings.Contains(r.URL.Path, "/commits") || strings.Contains(r.URL.Path, "/pulls") {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		_, _ = w.Write([]byte(f.body))
	}))
	t.Cleanup(f.srv.Close)
	return f
}

const checkToken = "rotated-value-github_pat_TESTONLY"

func checkBody(repo string) map[string]any {
	return map[string]any{"value": checkToken, "repository": repo}
}

func TestGitHubCheckIsForTheOwnerOnly(t *testing.T) {
	ts := newTestServer(t)
	gh := newFakeGitHub(t)
	ts.store.githubAPI = gh.srv.URL
	for _, token := range []string{"agent-token", "reader-token", "none-token"} {
		ts.mustDo("POST", "/v1/logins/check", token, checkBody("acme/web-shop"), http.StatusForbidden)
	}
	ts.mustDo("POST", "/v1/logins/check", "", checkBody("acme/web-shop"), http.StatusUnauthorized)
	if len(gh.paths) != 0 {
		t.Fatalf("GitHub was called: %v", gh.paths)
	}
}

func TestGitHubCheckTalksOnlyToTheFixedHost(t *testing.T) {
	if (&Store{}).githubBase() != "https://api.github.com" {
		t.Fatalf("default base = %q", (&Store{}).githubBase())
	}
	ts := newTestServer(t)
	gh := newFakeGitHub(t)
	ts.store.githubAPI = gh.srv.URL
	for _, repo := range []string{"", "acme", "acme/..", "../web", "acme/web-shop/hooks", "acme/web?x=1", "acme/*",
		"https://evil.example.com/a", "acme/a#b", "acme/a%2f"} {
		ts.mustDo("POST", "/v1/logins/check", "owner-token", checkBody(repo), http.StatusUnprocessableEntity)
	}
	for _, value := range []string{"", "two words", "a\nb", `{"x":1}`} {
		ts.mustDo("POST", "/v1/logins/check", "owner-token",
			map[string]any{"value": value, "repository": "acme/web-shop"}, http.StatusBadRequest)
	}
	// The caller cannot choose the host.
	ts.mustDo("POST", "/v1/logins/check", "owner-token",
		map[string]any{"value": checkToken, "repository": "acme/web-shop", "url": "https://evil.example.com"},
		http.StatusUnprocessableEntity)
	if len(gh.paths) != 0 {
		t.Fatalf("GitHub was called: %v", gh.paths)
	}

	// A redirect is not followed, so the token does not travel.
	other := newFakeGitHub(t)
	gh.status = http.StatusMovedPermanently
	gh.headers = map[string]string{"Location": other.srv.URL + "/repos/acme/web-shop"}
	got := decodeInto[GitHubCheck](t, ts.mustDo("POST", "/v1/logins/check", "owner-token", checkBody("acme/web-shop"), http.StatusOK))
	if got.OK || len(other.paths) != 0 {
		t.Errorf("redirect followed: %+v %v", got, other.paths)
	}
}

func TestGitHubCheckUsesTheTrimmedToken(t *testing.T) {
	ts := newTestServer(t)
	gh := newFakeGitHub(t)
	ts.store.githubAPI = gh.srv.URL
	body := map[string]any{"value": " \t" + checkToken + "\r\n", "repository": "acme/web-shop"}
	ts.mustDo("POST", "/v1/logins/check", "owner-token", body, http.StatusOK)
	if len(gh.auth) == 0 {
		t.Fatal("GitHub was not called")
	}
	for _, a := range gh.auth {
		if a != "Bearer "+checkToken {
			t.Errorf("authorization header = %q", a)
		}
	}
}

func TestGitHubCheckResults(t *testing.T) {
	ts := newTestServer(t)
	gh := newFakeGitHub(t)
	ts.store.githubAPI = gh.srv.URL
	gh.headers = map[string]string{"github-authentication-token-expiration": "2027-03-06 11:22:33 UTC"}
	check := func() GitHubCheck {
		t.Helper()
		body := ts.mustDo("POST", "/v1/logins/check", "owner-token", checkBody("acme/web-shop"), http.StatusOK)
		if strings.Contains(body, "TESTONLY") {
			t.Fatalf("the answer repeats the token: %s", body)
		}
		return decodeInto[GitHubCheck](t, body)
	}

	got := check()
	if !got.OK || !got.Private || got.DefaultBranch != "main" || !got.ReadsCode || !got.ReadsPullRequests ||
		got.ExpiresAt != "2027-03-06T11:22:33Z" || got.Classic {
		t.Errorf("check = %+v", got)
	}
	if gh.paths[0] != "GET /repos/acme/web-shop" || gh.auth[0] != "Bearer "+checkToken {
		t.Errorf("sent %v %v", gh.paths, gh.auth)
	}
	for _, p := range gh.paths {
		if !strings.HasPrefix(p, "GET /repos/acme/web-shop") {
			t.Errorf("unexpected call %q", p)
		}
	}

	// Nothing is stored: no login, no secret.
	list := &v1alpha1.LoginList{}
	if err := ts.c.List(context.Background(), list, client.InNamespace(ts.ns)); err != nil || len(list.Items) != 2 {
		t.Errorf("logins = %d, %v", len(list.Items), err)
	}

	gh.headers = map[string]string{"X-OAuth-Scopes": "repo, workflow"}
	if got := check(); !got.Classic || !slices.Equal(got.Scopes, []string{"repo", "workflow"}) || got.ExpiresAt != "" {
		t.Errorf("classic = %+v", got)
	}

	gh.headers = nil
	for status, reason := range map[int]string{
		http.StatusUnauthorized: "rejected", http.StatusNotFound: "no-access",
		http.StatusForbidden: "no-access", http.StatusInternalServerError: "unavailable",
	} {
		gh.status = status
		gh.body = `{"message":"` + checkToken + `"}`
		if got := check(); got.OK || got.Reason != reason {
			t.Errorf("status %d: %+v", status, got)
		}
	}

	gh.srv.Close()
	if got := check(); got.OK || got.Reason != "unavailable" {
		t.Errorf("unreachable = %+v", got)
	}
}

// objects counts what the API holds, to prove a dry run writes nothing.
func (ts *testServer) objects() string {
	ts.t.Helper()
	var out []string
	for _, path := range []string{"/v1/profiles", "/v1/harnesses", "/v1/logins"} {
		out = append(out, ts.mustDo("GET", path, "owner-token", nil, http.StatusOK))
	}
	return strings.Join(out, "\n")
}

func draftRequest() map[string]any {
	spec := testProfileSpec()
	spec.Harness, spec.GitHub = "draft-model", "draft-github"
	h := testHarnessSpec()
	h.Login = "draft-key"
	return map[string]any{
		"name": "drafted", "spec": spec,
		"harness": map[string]any{"name": "draft-model", "spec": h},
		"logins": []map[string]any{
			{"name": "draft-github", "kind": "github-token", "repos": []string{"example-org/example-repo"}},
			{"name": "draft-key", "kind": "model-api-key"},
		},
	}
}

func TestDryRunProfile(t *testing.T) {
	ts := newTestServer(t)
	before := ts.objects()
	got := decodeInto[DryRunView](t, ts.mustDo("POST", "/v1/profiles?dryRun=true", "owner-token", draftRequest(), http.StatusOK))
	if len(got.Problems) != 0 || got.ContentDigest == "" || len(got.Logins) != 2 ||
		!slices.Equal(got.Hosts, []string{"api.github.com:443", "github.com:443", "models.example.com:443"}) {
		t.Fatalf("dry run = %+v", got)
	}
	if after := ts.objects(); after != before {
		t.Fatalf("a dry run wrote something:\n%s\n%s", before, after)
	}

	// The same objects, created for real, review as the same content.
	req := draftRequest()
	ts.mustDo("PUT", "/v1/logins/draft-github", "owner-token",
		map[string]any{"kind": "github-token", "repos": []string{"example-org/example-repo"}, "value": "rotated-value-e"}, http.StatusOK)
	ts.mustDo("PUT", "/v1/logins/draft-key", "owner-token",
		map[string]any{"kind": "model-api-key", "value": "rotated-value-f"}, http.StatusOK)
	ts.mustDo("POST", "/v1/harnesses", "owner-token", req["harness"], http.StatusCreated)
	ts.mustDo("POST", "/v1/profiles", "owner-token", map[string]any{"name": "drafted", "spec": req["spec"]}, http.StatusCreated)
	review := decodeInto[ReviewView](t, ts.mustDo("GET", "/v1/profiles/drafted/review", "owner-token", nil, http.StatusOK))
	if review.ContentDigest != got.ContentDigest {
		t.Errorf("content digest %s, reviewed %s", review.ContentDigest, got.ContentDigest)
	}
	// A change by someone else shows.
	spec := review.Spec
	spec.Prompt = "Something else."
	ts.mustDo("PUT", "/v1/profiles/drafted", "agent-token", map[string]any{"spec": spec}, http.StatusOK)
	changed := decodeInto[ReviewView](t, ts.mustDo("GET", "/v1/profiles/drafted/review", "owner-token", nil, http.StatusOK))
	if changed.ContentDigest == got.ContentDigest {
		t.Error("the content digest ignores the prompt")
	}
}

func TestDryRunReportsProblemsAndTakenNames(t *testing.T) {
	ts := newTestServer(t)
	req := draftRequest()
	req["harness"].(map[string]any)["name"] = "nib-default"
	spec := testProfileSpec()
	spec.Harness, spec.GitHub = "nib-default", "gh-example"
	spec.Egress.ExtraHosts = []string{"pypi.example.org:443"}
	req["spec"] = spec
	req["logins"] = []map[string]any{{"name": "gh-example", "kind": "github-token", "repos": []string{"*"}}}
	got := decodeInto[DryRunView](t, ts.mustDo("POST", "/v1/profiles?dryRun=true", "owner-token", req, http.StatusOK))
	fields := map[string]bool{}
	for _, p := range got.Problems {
		fields[p.Field] = true
	}
	for _, want := range []string{"harness.name", "logins[0].name", "egress.extraHosts[0]"} {
		if !fields[want] {
			t.Errorf("no problem for %s in %v", want, got.Problems)
		}
	}
}

func TestDryRunScopesAndInput(t *testing.T) {
	ts := newTestServer(t)
	before := ts.objects()
	ts.mustDo("POST", "/v1/profiles?dryRun=true", "reader-token", draftRequest(), http.StatusForbidden)
	ts.mustDo("POST", "/v1/harnesses?dryRun=true", "reader-token",
		harnessBody{Name: "x", Spec: testHarnessSpec()}, http.StatusForbidden)
	// A dry run shows login metadata, so it needs the scope that reads it.
	ts.mustDo("POST", "/v1/profiles?dryRun=true", "writer-token", draftRequest(), http.StatusForbidden)
	// Anything but true must not silently create.
	for _, q := range []string{"dryRun=1", "dryRun=yes", "dryRun=", "dryRun=false&dryRun=true"} {
		ts.mustDo("POST", "/v1/profiles?"+q, "owner-token",
			profileBody{Name: "p9", Spec: testProfileSpec()}, http.StatusUnprocessableEntity)
		ts.mustDo("POST", "/v1/harnesses?"+q, "owner-token",
			harnessBody{Name: "h9", Spec: testHarnessSpec()}, http.StatusUnprocessableEntity)
	}
	// A draft login carries no value.
	req := draftRequest()
	req["logins"] = []map[string]any{{"name": "x", "kind": "model-api-key", "value": "rotated-value-g"}}
	ts.mustDo("POST", "/v1/profiles?dryRun=true", "owner-token", req, http.StatusUnprocessableEntity)
	if after := ts.objects(); after != before {
		t.Fatalf("something was written:\n%s", after)
	}
}

func TestDryRunHarnessWritesNothingAndKeepsApprovals(t *testing.T) {
	ts := newTestServer(t)
	ts.mustDo("POST", "/v1/profiles", "owner-token", profileBody{Name: "p1", Spec: testProfileSpec()}, http.StatusCreated)
	ts.mustDo("POST", "/v1/profiles/p1/validate", "owner-token", nil, http.StatusOK)
	before := ts.objects()
	// Same name as an existing one: a real create resets the profiles first.
	spec := testHarnessSpec()
	spec.Endpoint = "https://other.example.com"
	body := ts.mustDo("POST", "/v1/harnesses?dryRun=true", "agent-token", harnessBody{Name: "nib-default", Spec: spec}, http.StatusOK)
	if !strings.Contains(body, "already exists") || !strings.Contains(body, "not in policy") {
		t.Errorf("dry run = %s", body)
	}
	if after := ts.objects(); after != before {
		t.Fatalf("a dry run wrote something:\n%s\n%s", before, after)
	}
}

func TestOpenCodeModelCatalogAndHarness(t *testing.T) {
	ts := newTestServer(t)
	ts.store.HarnessVersions[v1alpha1.HarnessOpenCode] = []string{"1.19.6"}
	ts.editPolicy(func(p *policySpec) {
		p.Harnesses = append(p.Harnesses, v1alpha1.HarnessOpenCode)
		p.ModelEndpoints = append(p.ModelEndpoints, "https://opencode.ai")
		p.Egress.Hosts = append(p.Egress.Hosts, "opencode.ai:443")
	})
	models := decodeInto[map[string][]string](t, ts.mustDo("GET", "/v1/opencode-models", "reader-token", nil, http.StatusOK))
	ts.mustDo("GET", "/v1/opencode-models", "none-token", nil, http.StatusForbidden)
	if !slices.Contains(models["free"], "iceman-free") || !slices.Contains(models["go"], "glm-5.3") {
		t.Fatal(models)
	}
	spec := map[string]any{"harness": "opencode", "version": "1.19.6", "config": map[string]string{"provider": "free"}, "model": models["free"][0]}
	body := map[string]any{"name": "free-example", "spec": spec}
	ts.mustCall(ts.mcpSession("agent-token"), "create_harness", body)
	ts.mustDo("GET", "/v1/harnesses/free-example", "reader-token", nil, http.StatusOK)
	body["name"] = "paid-example"
	spec["login"] = "model-example"
	ts.mustDo("POST", "/v1/harnesses", "agent-token", body, http.StatusUnprocessableEntity)
}
