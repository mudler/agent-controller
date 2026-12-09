package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// maxParallel must stay between 1 and the policy's per-worker limit, on
// create and on update, and the REST API reports the limit in the error.
func TestRESTMaxParallelBounds(t *testing.T) {
	ts := newTestServer(t) // The test policy allows 4 runs per worker.
	for _, tt := range []struct {
		n    int32
		want int
	}{{0, 422}, {-1, 422}, {1, 201}, {4, 201}, {5, 422}} {
		spec := testProfileSpec()
		spec.MaxParallel = tt.n
		name := fmt.Sprintf("p%d", tt.n+1)
		status, body := ts.do(http.MethodPost, "/v1/profiles", "agent-token", map[string]any{"name": name, "spec": spec})
		if status != tt.want {
			t.Fatalf("create with maxParallel %d: status %d, want %d: %s", tt.n, status, tt.want, body)
		}
		if tt.want == 422 && (!strings.Contains(body, `"field":"maxParallel"`) || !strings.Contains(body, "between 1 and 4")) {
			t.Errorf("maxParallel %d: error = %s", tt.n, body)
		}
	}

	ts.createProfile("example", testProfileSpec())
	spec := testProfileSpec()
	spec.MaxParallel = 5
	if status, body := ts.do(http.MethodPut, "/v1/profiles/example", "agent-token", map[string]any{"spec": spec}); status != 422 || !strings.Contains(body, `"field":"maxParallel"`) {
		t.Errorf("update above the limit: %d %s", status, body)
	}
	spec.MaxParallel = 4
	ts.mustDo(http.MethodPut, "/v1/profiles/example", "agent-token", map[string]any{"spec": spec}, 200)

	// When the policy lowers the limit, a stored profile above it is
	// reported as a problem and cannot be saved again unchanged.
	ts.editPolicy(func(s *policySpec) { s.Limits.MaxParallelPerProfile = 2 })
	v := decodeInto[ProfileView](t, ts.mustDo(http.MethodGet, "/v1/profiles/example", "reader-token", nil, 200))
	if len(v.Problems) == 0 || v.Problems[0].Field != "maxParallel" {
		t.Errorf("problems after the policy shrank = %+v", v.Problems)
	}
	if status, _ := ts.do(http.MethodPut, "/v1/profiles/example", "agent-token", map[string]any{"spec": spec}); status != 422 {
		t.Errorf("save above the new limit: status %d", status)
	}
	spec.MaxParallel = 2
	ts.mustDo(http.MethodPut, "/v1/profiles/example", "agent-token", map[string]any{"spec": spec}, 200)
}

// The review dry run reports a bad maxParallel before anything exists.
func TestDryRunReportsMaxParallel(t *testing.T) {
	ts := newTestServer(t)
	spec := testProfileSpec()
	spec.MaxParallel = 9
	body := ts.mustDo(http.MethodPost, "/v1/profiles?dryRun=true", "agent-token", map[string]any{"name": "p", "spec": spec}, 200)
	if !strings.Contains(body, `"field":"maxParallel"`) {
		t.Errorf("dry run = %s", body)
	}
}

// Changing maxParallel keeps the approval of a plain worker, and drops it
// for a worker with access, like every other change there.
func TestMaxParallelApproval(t *testing.T) {
	ts := newTestServer(t)
	spec := testProfileSpec()
	ts.createProfile("plain", spec)
	ts.mustDo(http.MethodPost, "/v1/profiles/plain/validate", "owner-token", nil, 200)
	spec.MaxParallel = 3
	v := decodeInto[ProfileView](t, ts.mustDo(http.MethodPut, "/v1/profiles/plain", "agent-token", map[string]any{"spec": spec}, 200))
	if !v.Spec.Validated || v.Spec.MaxParallel != 3 {
		t.Errorf("plain worker: validated=%v maxParallel=%d", v.Spec.Validated, v.Spec.MaxParallel)
	}

	access := testProfileSpec()
	access.Git = &gitIdentity{Name: "Example Bot", Email: "bot@example.com"}
	ts.createProfile("access", access)
	r := decodeInto[ReviewView](t, ts.mustDo(http.MethodGet, "/v1/profiles/access/review", "owner-token", nil, 200))
	ts.mustDo(http.MethodPost, "/v1/profiles/access/validate", "owner-token", map[string]any{"digest": r.Digest}, 200)
	access.MaxParallel = 2
	v = decodeInto[ProfileView](t, ts.mustDo(http.MethodPut, "/v1/profiles/access", "agent-token", map[string]any{"spec": access}, 200))
	if v.Spec.Validated {
		t.Error("a worker with access kept its approval after maxParallel changed")
	}
}

// The policy page reads both limits from GET /v1/policy and changes
// nothing: the policy is kept in Git, so there is no write route for it.
func TestPolicyShowsRunLimitsAndIsReadOnly(t *testing.T) {
	ts := newTestServer(t)
	body := ts.mustDo(http.MethodGet, "/v1/policy", "reader-token", nil, 200)
	for _, want := range []string{`"maxParallelPerProfile":4`, `"globalSlots":6`} {
		if !strings.Contains(body, want) {
			t.Errorf("policy = %s, missing %s", body, want)
		}
	}
	for _, m := range []string{http.MethodPut, http.MethodPatch, http.MethodPost, http.MethodDelete} {
		status, _ := ts.do(m, "/v1/policy", "owner-token", map[string]any{"limits": map[string]any{"globalSlots": 1}})
		if status < 400 {
			t.Errorf("%s /v1/policy: status %d, want an error", m, status)
		}
	}
	ts.editPolicy(func(s *policySpec) { s.Limits.GlobalSlots = 6 })
	body = ts.mustDo(http.MethodGet, "/v1/policy", "reader-token", nil, 200)
	if !strings.Contains(body, `"globalSlots":6`) {
		t.Errorf("policy after a Git edit = %s", body)
	}
}
