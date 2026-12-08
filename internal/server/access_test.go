package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// testKey returns a new private key, a line of it that must not appear in a
// response, and its public host key in known_hosts form.
func testKey(t *testing.T, passphrase string) (private, marker, public string) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(key, "")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(key, "", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	private = string(pem.EncodeToMemory(block))
	lines := strings.Split(private, "\n")
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return private, lines[len(lines)-4], strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
}

func (ts *testServer) allowSSH(destinations ...string) {
	ts.t.Helper()
	ts.editPolicy(func(s *policySpec) { s.SSH = &policySSH{Destinations: destinations} })
}

func TestRESTSSHKeyLogin(t *testing.T) {
	ts := newTestServer(t)
	key, marker, host := testKey(t, "")
	locked, _, _ := testKey(t, "pass")
	const path = "/v1/logins/box"
	dest := []string{"ci@build.example.com:22", "ci@192.0.2.10:2200"}
	known := "build.example.com " + host + "\n[192.0.2.10]:2200 " + host + "\n"
	body := func(edit func(map[string]any)) map[string]any {
		m := map[string]any{"kind": "ssh-key", "destinations": dest, "knownHosts": known, "value": key}
		if edit != nil {
			edit(m)
		}
		return m
	}
	for _, token := range []string{"agent-token", "reader-token"} {
		ts.mustDo(http.MethodPut, path, token, body(nil), http.StatusForbidden)
	}
	for name, tc := range map[string]struct {
		field string
		edit  func(map[string]any)
	}{
		"no destinations":   {"destinations", func(m map[string]any) { delete(m, "destinations") }},
		"bad destination":   {"destinations[0]", func(m map[string]any) { m["destinations"] = []string{"ci@localhost:22"} }},
		"no known hosts":    {"knownHosts", func(m map[string]any) { delete(m, "knownHosts") }},
		"host not pinned":   {"knownHosts", func(m map[string]any) { m["knownHosts"] = "build.example.com " + host + "\n" }},
		"pinned other port": {"knownHosts", func(m map[string]any) { m["knownHosts"] = "build.example.com " + host + "\n192.0.2.10 " + host + "\n" }},
		"wildcard pin":      {"knownHosts", func(m map[string]any) { m["knownHosts"] = known + "* " + host + "\n" }},
		"cert authority":    {"knownHosts", func(m map[string]any) { m["knownHosts"] = known + "@cert-authority build.example.com " + host + "\n" }},
		"garbage pin":       {"knownHosts", func(m map[string]any) { m["knownHosts"] = known + "build.example.com nonsense\n" }},
		"passphrase":        {"value", func(m map[string]any) { m["value"] = locked }},
		"not a key":         {"value", func(m map[string]any) { m["value"] = "rotated-value-x" }},
		"repos":             {"repos", func(m map[string]any) { m["repos"] = []string{"a/b"} }},
		"egress all":        {"egressAll", func(m map[string]any) { m["egressAll"] = true }},
		"known hosts only":  {"value", func(m map[string]any) { delete(m, "value") }},
	} {
		status, out := ts.do(http.MethodPut, path, "owner-token", body(tc.edit))
		if status != http.StatusUnprocessableEntity || !strings.Contains(out, `"field":"`+tc.field+`"`) {
			t.Errorf("%s: %d %s", name, status, out)
		}
	}

	// CRLF endings and a missing last newline are repaired.
	crlf := strings.TrimSpace(strings.ReplaceAll(key, "\n", "\r\n"))
	view := decodeInto[LoginView](t, ts.mustDo(http.MethodPut, path, "owner-token", body(func(m map[string]any) { m["value"] = crlf }), 200))
	if len(view.Destinations) != 2 || view.AllowSigning {
		t.Errorf("view = %+v", view)
	}
	data := ts.loginSecret("box")
	if len(data) != 2 || string(data["key"]) != key || string(data["known_hosts"]) != known {
		t.Errorf("secret has %d keys, key stored = %v", len(data), string(data["key"]) == key)
	}

	// Metadata can change without the value, but destinations cannot: the
	// pinned host keys must be checked against them.
	ts.mustDo(http.MethodPut, path, "owner-token", map[string]any{"kind": "ssh-key", "destinations": dest, "description": "d"}, 200)
	ts.mustDo(http.MethodPut, path, "owner-token", map[string]any{"kind": "ssh-key", "destinations": dest[:1]}, 422)

	list := ts.mustDo(http.MethodGet, "/v1/logins", "reader-token", nil, 200)
	tools := ts.mustCall(ts.mcpSession("agent-token"), "list_logins", map[string]any{})
	if !strings.Contains(tools, "ci@build.example.com:22") {
		t.Errorf("list_logins = %s", tools)
	}
	if strings.Contains(list+tools, marker) || strings.Contains(list+tools, strings.Fields(host)[1]) {
		t.Error("a login value is in a response")
	}
}

func TestRESTSigningAndFilesLogins(t *testing.T) {
	ts := newTestServer(t)
	key, _, _ := testKey(t, "")
	ts.mustDo(http.MethodPut, "/v1/logins/signer", "owner-token", map[string]any{"kind": "ssh-signing-key", "value": key}, 200)
	if data := ts.loginSecret("signer"); len(data) != 1 || string(data["key"]) != key {
		t.Error("signing key not stored")
	}
	ts.mustDo(http.MethodPut, "/v1/logins/signer", "owner-token", map[string]any{"kind": "ssh-signing-key", "value": key, "destinations": []string{"a@b.example.com:22"}}, 422)
	ts.mustDo(http.MethodPut, "/v1/logins/signer", "owner-token", map[string]any{"kind": "ssh-signing-key", "value": key, "allowSigning": true}, 422)
	ts.mustDo(http.MethodPut, "/v1/logins/tok", "owner-token", map[string]any{"kind": "files", "value": "token = rotated-value-file\n", "egressAll": true}, 200)
	if data := ts.loginSecret("tok"); string(data["content"]) != "token = rotated-value-file\n" {
		t.Error("file content not stored as it is")
	}
	ts.mustDo(http.MethodPut, "/v1/logins/tok", "owner-token", map[string]any{"kind": "files", "value": "x", "knownHosts": "y"}, 422)
}

// An agent token can describe access, never grant it: the profile stays
// unvalidated until the owner approves exactly what they reviewed.
func TestProfileAccessNeedsAReviewedApproval(t *testing.T) {
	ts := newTestServer(t)
	key, marker, host := testKey(t, "")
	const dest = "ci@build.example.com:22"
	ts.mustDo(http.MethodPut, "/v1/logins/box", "owner-token", map[string]any{
		"kind": "ssh-key", "destinations": []string{dest}, "knownHosts": "build.example.com " + host + "\n", "value": key,
	}, 200)
	ts.mustDo(http.MethodPut, "/v1/logins/tok", "owner-token", map[string]any{"kind": "files", "value": "rotated-value-file"}, 200)

	spec := testProfileSpec()
	spec.SSH = []string{"box"}
	agent := ts.mcpSession("agent-token")
	// SSH is off until the policy allows the destination.
	if out, isErr := ts.call(agent, "create_profile", map[string]any{"name": "p", "spec": spec}); !isErr || !strings.Contains(out, "allows no SSH") {
		t.Fatalf("create without policy = %s", out)
	}
	ts.allowSSH(dest)
	content := "level = 1\n"
	spec.Git = &gitIdentity{Name: "Example Bot", Email: "bot@example.com"}
	spec.HomeFiles = []homeFile{{Path: ".toolrc", Content: &content}, {Path: ".tool-token", Login: "tok"}}
	ts.mustCall(agent, "create_profile", map[string]any{"name": "p", "spec": spec})

	review := func() ReviewView {
		return decodeInto[ReviewView](t, ts.mustDo(http.MethodGet, "/v1/profiles/p/review", "owner-token", nil, 200))
	}
	first := review()
	raw, _ := json.Marshal(first)
	for _, want := range []string{"level = 1", dest, ".tool-token", "bot@example.com"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("review lacks %q: %s", want, raw)
		}
	}
	if strings.Contains(string(raw), marker) {
		t.Error("the review shows a login value")
	}
	// Without the digest there is no approval, and an agent has none.
	ts.mustDo(http.MethodPost, "/v1/profiles/p/validate", "owner-token", nil, 422)
	ts.mustDo(http.MethodPost, "/v1/profiles/p/validate", "agent-token", map[string]any{"digest": first.Digest}, 403)

	// The content changes after the review: the old digest no longer works.
	changed := "level = 2\n"
	spec.HomeFiles[0].Content = &changed
	ts.mustCall(agent, "update_profile", map[string]any{"name": "p", "spec": spec})
	ts.mustDo(http.MethodPost, "/v1/profiles/p/validate", "owner-token", map[string]any{"digest": first.Digest}, 409)
	approve := func() {
		v := decodeInto[ProfileView](t, ts.mustDo(http.MethodPost, "/v1/profiles/p/validate", "owner-token", map[string]any{"digest": review().Digest}, 200))
		if !v.Spec.Validated || v.Status.ValidatedFor == nil || v.Status.ValidatedFor.PrivilegedHash == "" {
			t.Fatalf("approve = %+v", v)
		}
	}
	validated := func() bool {
		return decodeInto[ProfileView](t, ts.mustDo(http.MethodGet, "/v1/profiles/p", "reader-token", nil, 200)).Spec.Validated
	}
	approve()

	// Each access change by an agent drops the approval.
	spec.Git.Email = "other@example.com"
	ts.mustCall(agent, "update_profile", map[string]any{"name": "p", "spec": spec})
	if validated() {
		t.Error("a git identity change kept the approval")
	}
	approve()
	spec.HomeFiles = spec.HomeFiles[:1]
	ts.mustCall(agent, "update_profile", map[string]any{"name": "p", "spec": spec})
	if validated() {
		t.Error("a removed file kept the approval")
	}
	approve()

	// New destinations of a login drop the approval of the profiles that use
	// it. A rotation of the key does not.
	ts.mustDo(http.MethodPut, "/v1/logins/box", "owner-token", map[string]any{
		"kind": "ssh-key", "destinations": []string{dest}, "knownHosts": "build.example.com " + host + "\n", "value": key,
	}, 200)
	if !validated() {
		t.Error("a rotation dropped the approval")
	}
	ts.mustDo(http.MethodPut, "/v1/logins/box", "owner-token", map[string]any{
		"kind": "ssh-key", "destinations": []string{dest}, "allowSigning": true,
	}, 200)
	if validated() {
		t.Error("a change of what the login allows kept the approval")
	}
	approve()
	ts.mustDo(http.MethodDelete, "/v1/logins/box", "owner-token", nil, 200)
	if validated() {
		t.Error("deleting the login kept the approval")
	}
}

// Everything that decides what runs, how often and with which model needs a
// new approval when the profile has access.
func TestAccessProfileAnyChangeDropsApproval(t *testing.T) {
	ts := newTestServer(t)
	spec := testProfileSpec()
	spec.Git = &gitIdentity{Name: "Example Bot", Email: "bot@example.com"}
	agent := ts.mcpSession("agent-token")
	ts.mustCall(agent, "create_profile", map[string]any{"name": "p", "spec": spec})

	approve := func() {
		r := decodeInto[ReviewView](t, ts.mustDo(http.MethodGet, "/v1/profiles/p/review", "owner-token", nil, 200))
		ts.mustDo(http.MethodPost, "/v1/profiles/p/validate", "owner-token", map[string]any{"digest": r.Digest}, 200)
	}
	expectDropped := func(what string) {
		t.Helper()
		v := decodeInto[ProfileView](t, ts.mustDo(http.MethodGet, "/v1/profiles/p", "reader-token", nil, 200))
		if v.Spec.Validated || v.Approved == nil || *v.Approved {
			t.Errorf("%s kept the approval", what)
		}
		approve()
	}
	update := func(what string) {
		t.Helper()
		ts.mustCall(agent, "update_profile", map[string]any{"name": "p", "spec": spec})
		expectDropped(what)
	}
	approve()

	spec.Prompt = "Do something else."
	update("a new prompt")
	spec.Budget.Iterations++
	update("a new budget")
	spec.Schedule = &schedule{Cron: "* * * * *"}
	update("a new schedule")
	ts.mustCall(agent, "suspend_profile", map[string]any{"name": "p", "suspend": true})
	expectDropped("suspending")
	ts.mustCall(agent, "suspend_profile", map[string]any{"name": "p", "suspend": false})
	expectDropped("resuming")

	harness := testHarnessSpec()
	harness.Model = "other-model"
	ts.mustCall(agent, "update_harness", map[string]any{"name": "nib-default", "spec": harness})
	expectDropped("a new model")
}

// A profile without access fields is approved as before, with no body.
func TestPlainProfileApprovalNeedsNoDigest(t *testing.T) {
	ts := newTestServer(t)
	ts.mustDo(http.MethodPost, "/v1/profiles", "agent-token", map[string]any{"name": "p", "spec": testProfileSpec()}, http.StatusCreated)
	ts.mustDo(http.MethodPost, "/v1/profiles/p/validate", "owner-token", nil, 200)
}

func TestHistoryFitsAConfigMap(t *testing.T) {
	ts := newTestServer(t)
	spec := testProfileSpec()
	for i := range 4 {
		content := strings.Repeat(string(rune('a'+i)), 16000)
		spec.HomeFiles = append(spec.HomeFiles, homeFile{Path: "f" + string(rune('a'+i)), Content: &content})
	}
	ts.mustDo(http.MethodPost, "/v1/profiles", "agent-token", map[string]any{"name": "p", "spec": spec}, http.StatusCreated)
	for range 25 {
		spec.Prompt += "."
		ts.mustDo(http.MethodPut, "/v1/profiles/p", "agent-token", map[string]any{"spec": spec}, 200)
	}
}
