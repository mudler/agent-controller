package controller

import (
	"bytes"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/mudler/agent-controller/api/v1alpha1"
)

func accessLogins() map[string]*v1alpha1.Login {
	named := func(name string, kind v1alpha1.LoginKind) *v1alpha1.Login {
		return &v1alpha1.Login{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.LoginSpec{Kind: kind}}
	}
	box := named("box", v1alpha1.LoginSSHKey)
	box.Spec.Destinations = []string{"ci@build.example.com:22"}
	return map[string]*v1alpha1.Login{
		"box":        box,
		"signer":     named("signer", v1alpha1.LoginSSHSigningKey),
		"tool-token": named("tool-token", v1alpha1.LoginFiles),
	}
}

func TestResolveAccess(t *testing.T) {
	prof := exampleProfile()
	prof.Spec.SSH = []string{"box"}
	prof.Spec.Git = &v1alpha1.GitIdentity{Name: "Example Bot", Email: "bot@example.com", SigningKey: "signer"}
	prof.Spec.HomeFiles = []v1alpha1.HomeFile{
		{Path: ".toolrc", Mode: "0644", Content: ptr.To("level = 1\n")},
		{Path: ".tool-token", Login: "tool-token"},
	}
	gh, model := exampleLogins()
	spec, err := Resolve(exampleConfig(), exampleRun(), prof, exampleHarness(), gh, model, accessLogins())
	if err != nil {
		t.Fatal(err)
	}
	got, err := spec.JSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"kind": "ResolvedRunWithAccess"`,
		`"destinations": [
        "ci@build.example.com:22"
      ]`,
		`"email": "bot@example.com"`,
		`"kind": "ssh-signing-key"`,
		`"content": "level = 1\n"`,
		`"login": "tool-token"`,
		`"mode": "0600"`,
	} {
		if !bytes.Contains(got, []byte(want)) {
			t.Errorf("resolved run lacks %s:\n%s", want, got)
		}
	}
	// SSH destinations are not HTTPS egress hosts.
	for _, h := range spec.Egress.Hosts {
		if h == "build.example.com:22" {
			t.Error("the destination is in the egress hosts")
		}
	}
	if _, err := Resolve(exampleConfig(), exampleRun(), prof, exampleHarness(), gh, model, nil); err == nil {
		t.Error("a missing access login must fail")
	}
}

func TestResolveWithoutAccessIsUnchanged(t *testing.T) {
	got, err := resolveExample(t, nil).JSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"ssh"`, `"git"`, `"homeFiles"`, `"services"`} {
		if bytes.Contains(got, []byte(key)) {
			t.Errorf("resolved run has %s", key)
		}
	}
}

func TestResolveServices(t *testing.T) {
	prof := exampleProfile()
	prof.Spec.Services = []string{"box.example.com:8080", "192.0.2.10:80"}
	gh, model := exampleLogins()
	spec, err := Resolve(exampleConfig(), exampleRun(), prof, exampleHarness(), gh, model, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := spec.JSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"kind": "ResolvedRunWithAccess"`,
		`"services": [
    "192.0.2.10:80",
    "box.example.com:8080"
  ]`,
	} {
		if !bytes.Contains(got, []byte(want)) {
			t.Errorf("resolved run lacks %s:\n%s", want, got)
		}
	}
	if prof.Spec.Services[0] != "box.example.com:8080" {
		t.Error("Resolve reordered the profile")
	}
	for _, h := range spec.Egress.Hosts {
		if h == "box.example.com:8080" || h == "192.0.2.10:80" {
			t.Error("a service is in the egress hosts")
		}
	}
}
