package policy

import (
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	"github.com/mudler/agent-controller/api/v1alpha1"
)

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
