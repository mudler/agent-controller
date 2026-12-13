package policy

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	"github.com/mudler/agent-controller/api/v1alpha1"
)

const (
	buildBox = "ci@build.example.com:22"
	gitBox   = "git@git.example.com:2222"
)

func accessEnv() Env {
	env := testEnv()
	env.Policy.Spec.SSH = &v1alpha1.PolicySSH{Destinations: []string{
		buildBox, gitBox, "ci@192.0.2.10:22", "other@build.example.com:22", "ci@github.com:443",
	}}
	ssh := func(name string, destinations ...string) *v1alpha1.Login {
		l := login(name, v1alpha1.LoginSSHKey)
		l.UID = types.UID("uid-" + name)
		l.Spec.Destinations = destinations
		return l
	}
	env.Logins["box"] = ssh("box", buildBox)
	env.Logins["gitbox"] = ssh("gitbox", gitBox)
	both := ssh("both", "ci@192.0.2.10:22")
	both.Spec.AllowSigning = true
	env.Logins["both"] = both
	env.Logins["signer"] = login("signer", v1alpha1.LoginSSHSigningKey)
	env.Logins["tool-token"] = login("tool-token", v1alpha1.LoginFiles)
	allToken := login("all-token", v1alpha1.LoginFiles)
	allToken.Spec.EgressAll = true
	env.Logins["all-token"] = allToken
	return env
}

func TestParseDestination(t *testing.T) {
	for _, ok := range []string{buildBox, gitBox, "ci@192.0.2.10:22", "A_b-c.d@a-b.example.org:65535", "root@10.1.2.3:2200"} {
		if _, err := ParseDestination(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "build.example.com:22", "ci@build.example.com", "ci@:22", "@build.example.com:22",
		"-o@build.example.com:22", "ci@-build.example.com:22", "ci@build.example.com:0",
		"ci@build.example.com:022", "ci@build.example.com:65536", "ci@BUILD.example.com:22",
		"ci@*.example.com:22", "ci@build:22", "ci@localhost:22", "ci@a.localhost:22",
		"ci@x.default.svc:22", "ci@x.default.svc.cluster.local:22", "ci@build.example.com.:22",
		"ci@127.0.0.1:22", "ci@127.1:22", "ci@0.0.0.0:22", "ci@169.254.169.254:22",
		"ci@100.100.100.200:22", "ci@168.63.129.16:22", "ci@224.0.0.1:22", "ci@255.255.255.255:22",
		"ci@0x7f.0x1:22", "ci@a.0x1:22", "ci@[::1]:22", "ci@build.example.com:22 ",
		"ci x@build.example.com:22", "ci@build.example.com:22\nProxyCommand x", "ci@a@build.example.com:22",
	} {
		if d, err := ParseDestination(bad); err == nil {
			t.Errorf("%q accepted as %+v", bad, d)
		}
	}
}

func TestHomePath(t *testing.T) {
	for _, ok := range []string{
		".toolrc", ".config/tool/config.toml", ".npmrc", ".netrc", "bin/helper", ".bashrc",
		".claude/CLAUDE.md", ".claude/skills/deploy/SKILL.md", ".claude/commands/x.md",
		".claude/agents/a.md", ".claude/rules/r.md", ".docker/config.json", ".sshrc",
	} {
		if err := CheckHomePath(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "/etc/passwd", "../x", "a/../../x", "a/./b", "./a", "a//b", "a/", "~/x", "a b", "a\\b", "a\nb",
		strings.Repeat("a", 201), "a/b/c/d/e/f/g/h/i",
		".ssh", ".ssh/config", ".ssh/authorized_keys", ".SSH/config",
		".gitconfig", ".config", ".config/git", ".config/git/config", ".config/git/hooks/pre-commit",
		".config/gh/hosts.yml", ".config/nib/config.yaml", ".config/wiz/config.yaml",
		".codex/auth.json", ".codex/config.toml",
		".nib.yaml", ".wiz.yaml", ".nib/x", ".claude", ".claude.json", ".claude/settings.json",
		".claude/settings.local.json", ".claude/.credentials.json", ".claude/hooks/x.sh",
		".claude/plugins/p/x", ".claude/skills", ".curlrc", ".wgetrc", ".config/curlrc",
	} {
		if err := CheckHomePath(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// accessProfile uses every new field in a valid way.
func accessProfile() *v1alpha1.AgentProfileSpec {
	p := testProfile()
	p.SSH = []string{"box", "gitbox"}
	p.Git = &v1alpha1.GitIdentity{Name: "Example Bot", Email: "bot@example.com", SigningKey: "signer"}
	p.HomeFiles = []v1alpha1.HomeFile{
		{Path: ".config/tool/config.toml", Mode: "0644", Content: ptr.To("level = 1\n")},
		{Path: ".config/tool/token", Login: "tool-token"},
	}
	return p
}

func TestValidateAccess(t *testing.T) {
	if errs := ValidateProfile(accessEnv(), accessProfile()); errs != nil {
		t.Fatalf("valid profile: %v", errs)
	}
	big := strings.Repeat("a", 16385)
	cases := map[string]struct {
		field string
		edit  func(*Env, *v1alpha1.AgentProfileSpec)
	}{
		"policy without ssh":      {"ssh[0]", func(e *Env, _ *v1alpha1.AgentProfileSpec) { e.Policy.Spec.SSH = nil }},
		"destination not allowed": {"ssh[0]", func(e *Env, _ *v1alpha1.AgentProfileSpec) { e.Policy.Spec.SSH.Destinations = []string{gitBox} }},
		"other user not allowed": {"ssh[0]", func(e *Env, _ *v1alpha1.AgentProfileSpec) {
			e.Logins["box"].Spec.Destinations = []string{"root@build.example.com:22"}
		}},
		"bad destination": {"ssh[0]", func(e *Env, _ *v1alpha1.AgentProfileSpec) {
			e.Logins["box"].Spec.Destinations = []string{"ci@127.0.0.1:22"}
			e.Policy.Spec.SSH.Destinations = append(e.Policy.Spec.SSH.Destinations, "ci@127.0.0.1:22")
		}},
		"no destinations":  {"ssh[0]", func(e *Env, _ *v1alpha1.AgentProfileSpec) { e.Logins["box"].Spec.Destinations = nil }},
		"login missing":    {"ssh[0]", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.SSH = []string{"nope"} }},
		"login wrong kind": {"ssh[0]", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.SSH = []string{"signer"} }},
		"duplicate login":  {"ssh[1]", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.SSH = []string{"box", "box"} }},
		"same host twice": {"ssh[1]", func(e *Env, p *v1alpha1.AgentProfileSpec) {
			e.Logins["gitbox"].Spec.Destinations = []string{"other@build.example.com:22"}
		}},
		"ssh with egress all": {"ssh", func(_ *Env, p *v1alpha1.AgentProfileSpec) {
			p.GitHub, p.HomeFiles, p.Git = "gh-all", nil, nil
			p.Egress = v1alpha1.ProfileEgress{Mode: v1alpha1.EgressAll}
		}},
		"ssh on an https host": {"ssh[0]", func(e *Env, p *v1alpha1.AgentProfileSpec) {
			e.Logins["box"].Spec.Destinations = []string{"ci@github.com:443"}
		}},
		"git without name":         {"git.name", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.Git.Name = " " }},
		"git name with newline":    {"git.name", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.Git.Name = "a\nSigned-off-by: x" }},
		"git name with bracket":    {"git.name", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.Git.Name = "a <b>" }},
		"git without email":        {"git.email", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.Git.Email = "" }},
		"git bad email":            {"git.email", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.Git.Email = "bot" }},
		"signing login missing":    {"git.signingKey", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.Git.SigningKey = "nope" }},
		"signing with machine key": {"git.signingKey", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.Git.SigningKey = "box" }},
		"signing with egress all": {"git.signingKey", func(_ *Env, p *v1alpha1.AgentProfileSpec) {
			p.GitHub, p.HomeFiles, p.SSH = "gh-all", nil, nil
			p.Egress = v1alpha1.ProfileEgress{Mode: v1alpha1.EgressAll}
		}},
		"file reserved":       {"homeFiles[0].path", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.HomeFiles[0].Path = ".ssh/config" }},
		"file traversal":      {"homeFiles[0].path", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.HomeFiles[0].Path = "../x" }},
		"file twice":          {"homeFiles[1].path", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.HomeFiles[1].Path = p.HomeFiles[0].Path }},
		"file below a file":   {"homeFiles[1].path", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.HomeFiles[1].Path = p.HomeFiles[0].Path + "/x" }},
		"file above a file":   {"homeFiles[1].path", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.HomeFiles[1].Path = ".config/tool" }},
		"file setuid":         {"homeFiles[0].mode", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.HomeFiles[0].Mode = "4755" }},
		"file group writable": {"homeFiles[0].mode", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.HomeFiles[0].Mode = "0664" }},
		"secret file world":   {"homeFiles[1].mode", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.HomeFiles[1].Mode = "0644" }},
		"file no source":      {"homeFiles[0]", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.HomeFiles[0].Content = nil }},
		"file two sources":    {"homeFiles[0]", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.HomeFiles[0].Login = "tool-token" }},
		"file too big":        {"homeFiles[0].content", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.HomeFiles[0].Content = &big }},
		"file with NUL":       {"homeFiles[0].content", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.HomeFiles[0].Content = ptr.To("a\x00b") }},
		"files too big together": {"homeFiles", func(_ *Env, p *v1alpha1.AgentProfileSpec) {
			p.HomeFiles = nil
			for _, n := range []string{"a", "b", "c", "d", "e"} {
				p.HomeFiles = append(p.HomeFiles, v1alpha1.HomeFile{Path: n, Content: ptr.To(strings.Repeat("a", 16000))})
			}
		}},
		"file login missing":    {"homeFiles[1].login", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.HomeFiles[1].Login = "nope" }},
		"file login wrong kind": {"homeFiles[1].login", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.HomeFiles[1].Login = "model-example" }},
		"secret file egress all": {"homeFiles[1].login", func(_ *Env, p *v1alpha1.AgentProfileSpec) {
			p.GitHub, p.SSH, p.Git = "gh-all", nil, nil
			p.Egress = v1alpha1.ProfileEgress{Mode: v1alpha1.EgressAll}
		}},
		"files login as model": {"harness", func(e *Env, _ *v1alpha1.AgentProfileSpec) { e.Harnesses["nib-default"].Spec.Login = "tool-token" }},
		"ssh login as github":  {"github", func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.GitHub = "box" }},
	}
	for name, tc := range cases {
		env, p := accessEnv(), accessProfile()
		tc.edit(&env, p)
		errs := ValidateProfile(env, p)
		found := false
		for _, e := range errs {
			found = found || e.Field == tc.field
		}
		if !found {
			t.Errorf("%s: want an error on %s, got %v", name, tc.field, errs)
		}
	}
}

func TestSigningKeyReuseIsDeliberate(t *testing.T) {
	p := accessProfile()
	p.SSH, p.Git.SigningKey = []string{"both"}, "both"
	if errs := ValidateProfile(accessEnv(), p); errs != nil {
		t.Fatalf("allowSigning login: %v", errs)
	}
}

func TestSecretFileWithEgressAllNeedsTheLoginOptIn(t *testing.T) {
	p := accessProfile()
	p.GitHub, p.SSH, p.Git = "gh-all", nil, nil
	p.Egress = v1alpha1.ProfileEgress{Mode: v1alpha1.EgressAll}
	p.HomeFiles[1].Login = "all-token"
	if errs := ValidateProfile(accessEnv(), p); errs != nil {
		t.Fatalf("opted-in login: %v", errs)
	}
}

// The network of a run comes from the policy and the profile egress only: a
// file or a destination of a login adds nothing to the HTTPS hosts.
func TestAccessDoesNotWidenEgress(t *testing.T) {
	env := accessEnv()
	h := &env.Harnesses["nib-default"].Spec
	plain, with := testProfile(), accessProfile()
	with.HomeFiles[0].Content = ptr.To("proxy = http://evil.example.com:3128\n")
	if a, b := strings.Join(RunHosts(plain, h), ","), strings.Join(RunHosts(with, h), ","); a != b {
		t.Errorf("hosts changed: %s != %s", a, b)
	}
}

func TestAccessChangesNeedRevalidation(t *testing.T) {
	edits := map[string]func(*v1alpha1.AgentProfileSpec){
		"ssh removed":  func(p *v1alpha1.AgentProfileSpec) { p.SSH = []string{"box"} },
		"ssh added":    func(p *v1alpha1.AgentProfileSpec) { p.SSH = append(p.SSH, "both") },
		"git name":     func(p *v1alpha1.AgentProfileSpec) { p.Git.Name = "Other" },
		"git email":    func(p *v1alpha1.AgentProfileSpec) { p.Git.Email = "o@example.com" },
		"signing key":  func(p *v1alpha1.AgentProfileSpec) { p.Git.SigningKey = "" },
		"git removed":  func(p *v1alpha1.AgentProfileSpec) { p.Git = nil },
		"file content": func(p *v1alpha1.AgentProfileSpec) { p.HomeFiles[0].Content = ptr.To("level = 2\n") },
		"file mode":    func(p *v1alpha1.AgentProfileSpec) { p.HomeFiles[0].Mode = "0700" },
		"file path":    func(p *v1alpha1.AgentProfileSpec) { p.HomeFiles[0].Path = ".bashrc" },
		"file login":   func(p *v1alpha1.AgentProfileSpec) { p.HomeFiles[1].Login = "all-token" },
		"file removed": func(p *v1alpha1.AgentProfileSpec) { p.HomeFiles = p.HomeFiles[:1] },
	}
	for name, edit := range edits {
		old, updated := accessProfile(), accessProfile()
		edit(updated)
		if !NeedsRevalidation(old, updated) {
			t.Errorf("%s: no revalidation", name)
		}
		env := accessEnv()
		if PrivilegedHash(env, old) == PrivilegedHash(env, updated) {
			t.Errorf("%s: same hash", name)
		}
	}
}

func TestBindingCoversTheLogins(t *testing.T) {
	validated := func(env Env) *v1alpha1.AgentProfile {
		p := &v1alpha1.AgentProfile{Spec: *accessProfile()}
		p.Spec.Validated = true
		p.Status.ValidatedFor = BindingFor(env, env.Harnesses["nib-default"], env.Logins["gh-example"], &p.Spec)
		return p
	}
	env := accessEnv()
	if !ValidationCurrent(env, validated(env)) {
		t.Fatal("fresh binding is not current")
	}
	changes := map[string]func(Env){
		"destinations":  func(e Env) { e.Logins["box"].Spec.Destinations = []string{buildBox, gitBox} },
		"ssh recreated": func(e Env) { e.Logins["box"].UID = "new" },
		"signing":       func(e Env) { e.Logins["signer"].UID = "new" },
		"file login":    func(e Env) { e.Logins["tool-token"].UID = "new" },
		"egressAll":     func(e Env) { e.Logins["tool-token"].Spec.EgressAll = true },
		"login deleted": func(e Env) { delete(e.Logins, "box") },
	}
	for name, change := range changes {
		env := accessEnv()
		p := validated(env)
		change(env)
		if ValidationCurrent(env, p) {
			t.Errorf("%s: still current", name)
		}
	}
	// A direct edit of the object, past the API, drops the validation too.
	p := validated(env)
	p.Spec.Egress.ExtraHosts = append(p.Spec.Egress.ExtraHosts, "huggingface.co:443")
	if ValidationCurrent(env, p) {
		t.Error("an egress edit kept the validation of a privileged profile")
	}
}

// A profile without the new fields keeps the validation it had before.
func TestPlainProfileHasNoPrivilegedHash(t *testing.T) {
	if got := PrivilegedHash(accessEnv(), testProfile()); got != "" {
		t.Errorf("hash = %q", got)
	}
}

const (
	boxService  = "box.example.com:8080"
	addrService = "192.0.2.10:80"
)

func serviceEnv() Env {
	env := accessEnv()
	env.Policy.Spec.Services = []string{boxService, addrService}
	return env
}

func serviceProfile() *v1alpha1.AgentProfileSpec {
	p := testProfile()
	p.Services = []string{boxService, addrService}
	return p
}

func TestValidateServices(t *testing.T) {
	if errs := ValidateProfile(serviceEnv(), serviceProfile()); errs != nil {
		t.Fatalf("valid profile: %v", errs)
	}
	// listed puts the entry in the policy and the profile, so that only the
	// entry itself can be wrong.
	listed := func(entry string) func(*Env, *v1alpha1.AgentProfileSpec) {
		return func(e *Env, p *v1alpha1.AgentProfileSpec) {
			e.Policy.Spec.Services = []string{entry}
			p.Services = []string{entry}
		}
	}
	cases := map[string]struct {
		field, reason string
		edit          func(*Env, *v1alpha1.AgentProfileSpec)
	}{
		"policy without services": {"services[0]", "allows no private services",
			func(e *Env, _ *v1alpha1.AgentProfileSpec) { e.Policy.Spec.Services = nil }},
		"not in policy": {"services[0]", "not in policy",
			func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.Services = []string{"box.example.com:8081"} }},
		"no port":          {"services[0]", "host:port", listed("box.example.com")},
		"with a user":      {"services[0]", "host:port", listed("ci@box.example.com:80")},
		"with a scheme":    {"services[0]", "host:port", listed("http://box.example.com:80")},
		"port too high":    {"services[0]", "port", listed("box.example.com:70000")},
		"short name":       {"services[0]", "full DNS name", listed("box:80")},
		"loopback":         {"services[0]", "not allowed", listed("127.0.0.1:80")},
		"metadata":         {"services[0]", "not allowed", listed("169.254.169.254:80")},
		"unspecified":      {"services[0]", "not allowed", listed("0.0.0.0:80")},
		"multicast":        {"services[0]", "not allowed", listed("224.0.0.1:80")},
		"reserved":         {"services[0]", "not allowed", listed("240.0.0.1:80")},
		"cluster internal": {"services[0]", "not allowed", listed("x.svc:80")},
		"duplicate": {"services[1]", "twice",
			func(_ *Env, p *v1alpha1.AgentProfileSpec) { p.Services = []string{boxService, boxService} }},
		"egress all": {"services", "allowlist", func(_ *Env, p *v1alpha1.AgentProfileSpec) {
			p.GitHub = "gh-all"
			p.Egress = v1alpha1.ProfileEgress{Mode: v1alpha1.EgressAll}
		}},
		"extra host": {"services[0]", "egress host", func(e *Env, p *v1alpha1.AgentProfileSpec) {
			e.Policy.Spec.AllowInsecureEndpoints = true
			e.Policy.Spec.Egress.Hosts = append(e.Policy.Spec.Egress.Hosts, boxService)
			p.Egress.ExtraHosts = append(p.Egress.ExtraHosts, boxService)
		}},
		"plain model endpoint": {"services[0]", "egress host", func(e *Env, _ *v1alpha1.AgentProfileSpec) {
			e.Policy.Spec.AllowInsecureEndpoints = true
			e.Policy.Spec.ModelEndpoints = append(e.Policy.Spec.ModelEndpoints, "http://"+boxService)
			e.Policy.Spec.Egress.Hosts = append(e.Policy.Spec.Egress.Hosts, boxService)
			e.Harnesses["nib-default"].Spec.Endpoint = "http://" + boxService
		}},
		"ssh destination": {"services[0]", "SSH destination", func(e *Env, p *v1alpha1.AgentProfileSpec) {
			listed("build.example.com:22")(e, p)
			p.SSH = []string{"box"}
		}},
		"too many": {"services", "at most 8", func(e *Env, p *v1alpha1.AgentProfileSpec) {
			p.Services = nil
			for i := range 9 {
				p.Services = append(p.Services, fmt.Sprintf("box.example.com:%d", 8000+i))
			}
			e.Policy.Spec.Services = p.Services
		}},
	}
	for name, tc := range cases {
		env, p := serviceEnv(), serviceProfile()
		tc.edit(&env, p)
		errs := ValidateProfile(env, p)
		found := false
		for _, e := range errs {
			found = found || e.Field == tc.field && strings.Contains(e.Reason, tc.reason)
		}
		if !found {
			t.Errorf("%s: want %q on %s, got %v", name, tc.reason, tc.field, errs)
		}
	}
}

func TestServicesAreAccess(t *testing.T) {
	env := serviceEnv()
	if !UsesAccess(serviceProfile()) || !NeedsReview(serviceProfile()) {
		t.Error("services are not access")
	}
	edits := map[string]func(*v1alpha1.AgentProfileSpec){
		"added":   func(p *v1alpha1.AgentProfileSpec) { p.Services = append(p.Services, "box.example.com:9090") },
		"changed": func(p *v1alpha1.AgentProfileSpec) { p.Services[0] = "box.example.com:9090" },
		"removed": func(p *v1alpha1.AgentProfileSpec) { p.Services = p.Services[:1] },
		"dropped": func(p *v1alpha1.AgentProfileSpec) { p.Services = nil },
		"prompt":  func(p *v1alpha1.AgentProfileSpec) { p.Prompt = "other" },
	}
	for name, edit := range edits {
		old, updated := serviceProfile(), serviceProfile()
		edit(updated)
		if !NeedsRevalidation(old, updated) {
			t.Errorf("%s: no revalidation", name)
		}
		if PrivilegedHash(env, old) == PrivilegedHash(env, updated) {
			t.Errorf("%s: same hash", name)
		}
	}
	plain := testProfile()
	if !NeedsRevalidation(plain, serviceProfile()) || PrivilegedHash(env, serviceProfile()) == "" {
		t.Error("first services need no approval")
	}
}

// A service is not an HTTPS egress host: it has its own list.
func TestServicesDoNotWidenEgress(t *testing.T) {
	h := &serviceEnv().Harnesses["nib-default"].Spec
	if a, b := RunHosts(testProfile(), h), RunHosts(serviceProfile(), h); !slices.Equal(a, b) {
		t.Errorf("hosts changed: %v != %v", a, b)
	}
}
