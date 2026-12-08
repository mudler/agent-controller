package v1alpha1_test

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mudler/agent-controller/api/v1alpha1"
	"github.com/mudler/agent-controller/internal/testenv"
)

func TestAccessCRDRules(t *testing.T) {
	c := testenv.Client(t)
	ctx := context.Background()
	ns := newNamespace(t, c)
	login := func(spec v1alpha1.LoginSpec) client.Object {
		return &v1alpha1.Login{ObjectMeta: metav1.ObjectMeta{GenerateName: "l-", Namespace: ns}, Spec: spec}
	}
	dest := []string{"ci@build.example.com:22"}
	profile := validProfile(ns, "access")
	profile.Spec.SSH = []string{"box"}
	profile.Spec.Git = &v1alpha1.GitIdentity{Name: "Bot", Email: "bot@example.com", SigningKey: "signer"}
	profile.Spec.HomeFiles = []v1alpha1.HomeFile{{Path: ".toolrc", Mode: "0644", Content: ptr.To("")}}
	pol := validPolicy(ns)
	pol.Spec.SSH = &v1alpha1.PolicySSH{Destinations: dest}
	for name, obj := range map[string]client.Object{
		"ssh-key":     login(v1alpha1.LoginSpec{Kind: v1alpha1.LoginSSHKey, Destinations: dest, AllowSigning: true}),
		"signing key": login(v1alpha1.LoginSpec{Kind: v1alpha1.LoginSSHSigningKey}),
		"files":       login(v1alpha1.LoginSpec{Kind: v1alpha1.LoginFiles, EgressAll: true}),
		"profile":     profile,
		"policy":      pol,
	} {
		if err := c.Create(ctx, obj); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// An empty inline file is kept, not dropped.
	got := &v1alpha1.AgentProfile{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(profile), got); err != nil || got.Spec.HomeFiles[0].Content == nil {
		t.Errorf("empty content = %v, %v", got.Spec.HomeFiles, err)
	}

	badMode := validProfile(ns, "bad-mode")
	badMode.Spec.HomeFiles = []v1alpha1.HomeFile{{Path: "a", Mode: "4755", Content: ptr.To("x")}}
	for name, obj := range map[string]client.Object{
		"ssh-key without destinations": login(v1alpha1.LoginSpec{Kind: v1alpha1.LoginSSHKey}),
		"destination without user":     login(v1alpha1.LoginSpec{Kind: v1alpha1.LoginSSHKey, Destinations: []string{"build.example.com:22"}}),
		"destinations on files":        login(v1alpha1.LoginSpec{Kind: v1alpha1.LoginFiles, Destinations: dest}),
		"signing on files":             login(v1alpha1.LoginSpec{Kind: v1alpha1.LoginFiles, AllowSigning: true}),
		"egressAll on ssh-key":         login(v1alpha1.LoginSpec{Kind: v1alpha1.LoginSSHKey, Destinations: dest, EgressAll: true}),
		"repos on files":               login(v1alpha1.LoginSpec{Kind: v1alpha1.LoginFiles, Repos: []string{"a/b"}}),
		"setuid mode":                  badMode,
	} {
		if err := c.Create(ctx, obj); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
