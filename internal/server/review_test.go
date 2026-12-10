package server

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mudler/agent-controller/api/v1alpha1"
)

func (ts *testServer) review(name string) ReviewView {
	ts.t.Helper()
	return decodeInto[ReviewView](ts.t, ts.mustDo(http.MethodGet, "/v1/profiles/"+name+"/review", "owner-token", nil, 200))
}

func changeFields(changes []Change) []string {
	out := []string{}
	for _, c := range changes {
		out = append(out, c.Field)
	}
	return out
}

func TestReviewShowsStateAndChangesSinceApproval(t *testing.T) {
	ts := newTestServer(t)
	spec := testProfileSpec()
	content := "level = 1\n"
	spec.HomeFiles = []homeFile{{Path: ".toolrc", Content: &content}}
	ts.mustDo(http.MethodPost, "/v1/profiles", "agent-token", map[string]any{"name": "p", "spec": spec}, 201)

	first := ts.review("p")
	if first.Approved || first.LastApproval != nil || len(first.Changes) != 0 || len(first.Problems) != 0 {
		t.Errorf("new profile: %+v", first)
	}
	if !slices.Contains(first.Hosts, "api.github.com:443") || first.LastChangedBy != "planner" {
		t.Errorf("hosts %v, changed by %q", first.Hosts, first.LastChangedBy)
	}
	ts.mustDo(http.MethodPost, "/v1/profiles/p/validate", "owner-token", map[string]any{"digest": first.Digest}, 200)

	approved := ts.review("p")
	if !approved.Approved || approved.LastApproval == nil || approved.LastApproval.By != "owner" || approved.LastApproval.At == "" || len(approved.Changes) != 0 {
		t.Fatalf("approved: %+v %+v", approved.LastApproval, approved.Changes)
	}
	list := decodeInto[[]ProfileView](t, ts.mustDo(http.MethodGet, "/v1/profiles", "reader-token", nil, 200))
	if len(list) != 1 || list[0].Approved == nil || !*list[0].Approved {
		t.Errorf("list: %+v", list)
	}

	// A prompt change drops the approval of a profile with access.
	spec.Prompt = "Do something else."
	ts.mustDo(http.MethodPut, "/v1/profiles/p", "agent-token", map[string]any{"spec": spec}, 200)
	prompt := ts.review("p")
	if prompt.Approved || !slices.Equal(changeFields(prompt.Changes), []string{"Prompt"}) || prompt.Changes[0].After != "Do something else." {
		t.Errorf("after a prompt change: %v %+v", prompt.Approved, prompt.Changes)
	}

	changed := "level = 2\n"
	spec.HomeFiles = []homeFile{{Path: ".toolrc", Content: &changed}, {Path: ".extra", Content: &content}}
	ts.mustDo(http.MethodPut, "/v1/profiles/p", "agent-token", map[string]any{"spec": spec}, 200)
	files := ts.review("p")
	if files.Approved {
		t.Error("a file change kept the approval")
	}
	got := changeFields(files.Changes)
	for _, want := range []string{"Prompt", "Home file .toolrc", "Home file .extra"} {
		if !slices.Contains(got, want) {
			t.Errorf("changes %v lack %q", got, want)
		}
	}

	// A deleted and recreated profile does not inherit the old approval.
	ts.mustDo(http.MethodDelete, "/v1/profiles/p", "agent-token", nil, 200)
	spec.Validated = false
	ts.mustDo(http.MethodPost, "/v1/profiles", "agent-token", map[string]any{"name": "p", "spec": spec}, 201)
	if again := ts.review("p"); again.LastApproval != nil || len(again.Changes) != 0 {
		t.Errorf("recreated profile has an approval: %+v", again.LastApproval)
	}
}

// The model is not part of the approval binding, but the owner sees it change.
func TestReviewShowsHarnessChanges(t *testing.T) {
	ts := newTestServer(t)
	ts.mustDo(http.MethodPost, "/v1/profiles", "agent-token", map[string]any{"name": "p", "spec": testProfileSpec()}, 201)
	r := ts.review("p")
	ts.mustDo(http.MethodPost, "/v1/profiles/p/validate", "owner-token", map[string]any{"digest": r.Digest}, 200)
	h := r.Harness
	h.Model = "another-model"
	ts.mustDo(http.MethodPut, "/v1/harnesses/"+r.Spec.Harness, "agent-token", map[string]any{"spec": h}, 200)
	after := ts.review("p")
	if !slices.Equal(changeFields(after.Changes), []string{"Model"}) || after.Digest == r.Digest {
		t.Errorf("changes %+v", after.Changes)
	}
	// The old review cannot approve the new model.
	ts.mustDo(http.MethodPost, "/v1/profiles/p/validate", "owner-token", map[string]any{"digest": r.Digest}, 409)
}

func TestMCPGivesTheReviewLink(t *testing.T) {
	ts := newTestServer(t)
	ts.store.PublicURL = "https://agents.example.com/"
	const link = `https://agents.example.com/profiles/p`
	agent := ts.mcpSession("agent-token")
	for tool, args := range map[string]map[string]any{
		"create_profile": {"name": "p", "spec": testProfileSpec()},
	} {
		if out := ts.mustCall(agent, tool, args); !strings.Contains(out, link) || !strings.Contains(out, "approv") {
			t.Errorf("%s = %s", tool, out)
		}
	}
	for tool, args := range map[string]map[string]any{
		"get_profile":    {"name": "p"},
		"list_profiles":  {},
		"update_profile": {"name": "p", "spec": testProfileSpec()},
	} {
		if out := ts.mustCall(agent, tool, args); !strings.Contains(out, link) {
			t.Errorf("%s = %s", tool, out)
		}
	}
	// Without a public address the link is the path.
	ts.store.PublicURL = ""
	if out := ts.mustCall(agent, "get_profile", map[string]any{"name": "p"}); !strings.Contains(out, `"reviewURL":"/profiles/p"`) {
		t.Errorf("relative link = %s", out)
	}
}

func TestPublicURLFlag(t *testing.T) {
	for _, ok := range []string{"", "http://localhost:8080", "https://agents.example.com/controller"} {
		if err := checkPublicURL(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"agents.example.com", "javascript:alert(1)", "https://user:pw@agents.example.com", "https://agents.example.com/?a=1", "https://agents.example.com/#x", "https://"} {
		if err := checkPublicURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// The owner reads "all repositories", not a bare star.
func TestReviewNamesAllRepositories(t *testing.T) {
	logins := []LoginView{{Name: "gh", Kind: v1alpha1.LoginGitHubToken, Repos: []string{"a/b", "*"}}}
	got := settings(&v1alpha1.AgentProfileSpec{}, &v1alpha1.HarnessProfileSpec{}, logins)
	i := slices.IndexFunc(got, func(s setting) bool { return s.field == "Login gh" })
	if i < 0 || got[i].value != "kind github-token\nall repositories" {
		t.Errorf("settings = %+v", got)
	}
}

// A profile that an agent creates with private services waits for the owner,
// who sees the services and what changed.
func TestReviewShowsPrivateServices(t *testing.T) {
	ts := newTestServer(t)
	ts.editPolicy(func(s *policySpec) { s.Services = []string{"box.example.com:8080", "192.0.2.10:80"} })
	spec := testProfileSpec()
	spec.Services = []string{"box.example.com:8080"}
	agent := ts.mcpSession("agent-token")
	ts.mustCall(agent, "create_profile", map[string]any{"name": "p", "spec": spec})

	first := ts.review("p")
	if first.Approved || !slices.Equal(first.Spec.Services, spec.Services) || len(first.Problems) != 0 {
		t.Fatalf("new profile: %+v", first)
	}
	ts.mustDo(http.MethodPost, "/v1/profiles/p/validate", "owner-token", nil, 422)
	ts.mustDo(http.MethodPost, "/v1/profiles/p/validate", "owner-token", map[string]any{"digest": first.Digest}, 200)

	spec.Services = []string{"box.example.com:8080", "192.0.2.10:80"}
	ts.mustCall(agent, "update_profile", map[string]any{"name": "p", "spec": spec})
	got := ts.review("p")
	want := []Change{{Field: "Private services", Before: "box.example.com:8080", After: "box.example.com:8080\n192.0.2.10:80"}}
	if got.Approved || !slices.Equal(got.Changes, want) {
		t.Errorf("after a change: %v %+v", got.Approved, got.Changes)
	}
}
