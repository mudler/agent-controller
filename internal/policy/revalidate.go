package policy

import (
	"k8s.io/apimachinery/pkg/api/equality"

	"github.com/mudler/agent-controller/api/v1alpha1"
)

// NeedsRevalidation reports whether a profile update must reset validated:
// a change to repos, github, egress, harness, SSH logins, git identity, home
// files or private services. For a profile that has or gets access, every change does:
// also the prompt, budget, schedule, resources, parallel runs and memory.
func NeedsRevalidation(old, updated *v1alpha1.AgentProfileSpec) bool {
	if usesAccess(old) || usesAccess(updated) {
		a, b := old.DeepCopy(), updated.DeepCopy()
		a.Validated, b.Validated = false, false
		return !equality.Semantic.DeepEqual(a, b)
	}
	return !equality.Semantic.DeepEqual(old.Repos, updated.Repos) ||
		old.GitHub != updated.GitHub ||
		!equality.Semantic.DeepEqual(old.Egress, updated.Egress) ||
		old.Harness != updated.Harness ||
		!equality.Semantic.DeepEqual(old.SSH, updated.SSH) ||
		!equality.Semantic.DeepEqual(old.Git, updated.Git) ||
		!equality.Semantic.DeepEqual(old.HomeFiles, updated.HomeFiles) ||
		!equality.Semantic.DeepEqual(old.Services, updated.Services)
}

// HarnessChangeResets reports whether a harness profile update must reset
// validated on every profile that references it: a change to harness,
// version, endpoint, login or config. A model change alone resets only the
// profiles with access (see UsesAccess).
func HarnessChangeResets(old, updated *v1alpha1.HarnessProfileSpec) bool {
	return HarnessApprovalHash(old) != HarnessApprovalHash(updated)
}

// UsesAccess reports whether a profile has an SSH login, a git identity,
// home files or private services. Every change to such a profile or to what it refers to needs a
// new approval.
func UsesAccess(p *v1alpha1.AgentProfileSpec) bool {
	return usesAccess(p)
}
