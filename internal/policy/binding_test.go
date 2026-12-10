package policy

import (
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/mudler/agent-controller/api/v1alpha1"
)

// A direct object edit, past the API, must drop the approval of a profile
// with access.
func TestValidationCurrentWithAccess(t *testing.T) {
	newEnv := func() Env {
		env := testEnv()
		env.Harnesses["nib-default"].UID = "h-1"
		env.Logins["gh-example"].UID = "gh-1"
		env.Logins["box"] = &v1alpha1.Login{Spec: v1alpha1.LoginSpec{
			Kind: v1alpha1.LoginSSHKey, Destinations: []string{"ci@build.example.com:22"},
		}}
		return env
	}
	model := func(env *Env) *v1alpha1.Login { return env.Logins[env.Harnesses["nib-default"].Spec.Login] }
	spec := func(f func(p *v1alpha1.AgentProfileSpec)) func(*Env, *v1alpha1.AgentProfile) {
		return func(_ *Env, p *v1alpha1.AgentProfile) { f(&p.Spec) }
	}
	tests := map[string]func(env *Env, p *v1alpha1.AgentProfile){
		"prompt":      spec(func(p *v1alpha1.AgentProfileSpec) { p.Prompt = "other" }),
		"budget":      spec(func(p *v1alpha1.AgentProfileSpec) { p.Budget.SessionSeconds++ }),
		"iterations":  spec(func(p *v1alpha1.AgentProfileSpec) { p.Budget.Iterations++ }),
		"schedule":    spec(func(p *v1alpha1.AgentProfileSpec) { p.Schedule = &v1alpha1.Schedule{Cron: "* * * * *"} }),
		"resources":   spec(func(p *v1alpha1.AgentProfileSpec) { p.Resources.Memory = resource.MustParse("1Gi") }),
		"maxParallel": spec(func(p *v1alpha1.AgentProfileSpec) { p.MaxParallel++ }),
		"memory":      spec(func(p *v1alpha1.AgentProfileSpec) { p.Memory = "other" }),
		"model": func(env *Env, _ *v1alpha1.AgentProfile) {
			env.Harnesses["nib-default"].Spec.Model = "other-model"
		},
		"destinations": func(env *Env, _ *v1alpha1.AgentProfile) {
			env.Logins["box"].Spec.Destinations = []string{"root@build.example.com:22"}
		},
		"model login recreated": func(env *Env, _ *v1alpha1.AgentProfile) { model(env).UID = "m-2" },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			env := newEnv()
			p := &v1alpha1.AgentProfile{Spec: *testProfile()}
			p.Spec.SSH = []string{"box"}
			p.Spec.Validated = true
			p.Status.ValidatedFor = BindingFor(env, env.Harnesses["nib-default"], env.Logins["gh-example"], &p.Spec)
			if !ValidationCurrent(env, p) {
				t.Fatal("not current right after the approval")
			}
			change(&env, p)
			if ValidationCurrent(env, p) {
				t.Error("the approval survived the change")
			}
		})
	}
}

func TestValidationCurrent(t *testing.T) {
	newEnv := func() Env {
		env := testEnv()
		env.Harnesses["nib-default"].UID = "h-1"
		env.Logins["gh-example"].UID = "gh-1"
		return env
	}
	bound := func(env Env) *v1alpha1.AgentProfile {
		p := &v1alpha1.AgentProfile{Spec: *testProfile()}
		p.Spec.Validated = true
		p.Status.ValidatedFor = BindingFor(env, env.Harnesses["nib-default"], env.Logins["gh-example"], &p.Spec)
		return p
	}
	tests := []struct {
		name   string
		mutate func(env *Env, p *v1alpha1.AgentProfile)
		want   bool
	}{
		{name: "current", mutate: func(*Env, *v1alpha1.AgentProfile) {}, want: true},
		{name: "not validated", mutate: func(_ *Env, p *v1alpha1.AgentProfile) { p.Spec.Validated = false }},
		{name: "no binding", mutate: func(_ *Env, p *v1alpha1.AgentProfile) { p.Status.ValidatedFor = nil }},
		{name: "harness recreated", mutate: func(env *Env, _ *v1alpha1.AgentProfile) { env.Harnesses["nib-default"].UID = "h-2" }},
		{name: "harness config changed", mutate: func(env *Env, _ *v1alpha1.AgentProfile) {
			env.Harnesses["nib-default"].Spec.Config = &apiextensionsv1.JSON{Raw: []byte(`{"tools":["bash","read","write"]}`)}
		}},
		{name: "harness endpoint changed", mutate: func(env *Env, _ *v1alpha1.AgentProfile) {
			env.Harnesses["nib-default"].Spec.Endpoint = "https://api.example.com"
		}},
		{name: "harness model changed only", mutate: func(env *Env, _ *v1alpha1.AgentProfile) {
			env.Harnesses["nib-default"].Spec.Model = "other-model"
			env.Harnesses["nib-default"].Generation++
		}, want: true},
		{name: "harness deleted", mutate: func(env *Env, _ *v1alpha1.AgentProfile) { delete(env.Harnesses, "nib-default") }},
		{name: "login recreated", mutate: func(env *Env, _ *v1alpha1.AgentProfile) { env.Logins["gh-example"].UID = "gh-2" }},
		{name: "login deleted", mutate: func(env *Env, _ *v1alpha1.AgentProfile) { delete(env.Logins, "gh-example") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newEnv()
			p := bound(env)
			tt.mutate(&env, p)
			if got := ValidationCurrent(env, p); got != tt.want {
				t.Errorf("ValidationCurrent() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestServicesChangeDropsTheBinding(t *testing.T) {
	env := testEnv()
	env.Harnesses["nib-default"].UID = "h-1"
	env.Logins["gh-example"].UID = "gh-1"
	for name, change := range map[string]func(p *v1alpha1.AgentProfileSpec){
		"added":   func(p *v1alpha1.AgentProfileSpec) { p.Services = append(p.Services, "192.0.2.10:80") },
		"changed": func(p *v1alpha1.AgentProfileSpec) { p.Services = []string{"192.0.2.10:80"} },
		"removed": func(p *v1alpha1.AgentProfileSpec) { p.Services = nil },
		"prompt":  func(p *v1alpha1.AgentProfileSpec) { p.Prompt = "other" },
	} {
		p := &v1alpha1.AgentProfile{Spec: *testProfile()}
		p.Spec.Services = []string{"box.example.com:8080"}
		p.Spec.Validated = true
		p.Status.ValidatedFor = BindingFor(env, env.Harnesses["nib-default"], env.Logins["gh-example"], &p.Spec)
		if !ValidationCurrent(env, p) {
			t.Fatalf("%s: not current right after the approval", name)
		}
		change(&p.Spec)
		if ValidationCurrent(env, p) {
			t.Errorf("%s: the approval survived the change", name)
		}
	}
}
