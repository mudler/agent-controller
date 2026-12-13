package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// HarnessKind names a harness implementation in the runner image.
// +kubebuilder:validation:Enum=nib;claude-code;codex;opencode
type HarnessKind string

const (
	HarnessNib        HarnessKind = "nib"
	HarnessCodex      HarnessKind = "codex"
	HarnessOpenCode   HarnessKind = "opencode"
	HarnessClaudeCode HarnessKind = "claude-code"
)

// PolicyName is the only accepted name of an AgentPolicy.
const PolicyName = "default"

// AgentPolicySpec sets the outer limits for profiles, harness profiles and runs.
type AgentPolicySpec struct {
	// Harnesses lists the harness kinds that HarnessProfiles may use.
	// +listType=set
	Harnesses []HarnessKind `json:"harnesses"`
	Egress    PolicyEgress  `json:"egress"`
	Limits    PolicyLimits  `json:"limits"`
	// ModelEndpoints lists the endpoints that HarnessProfiles may use.
	// +kubebuilder:validation:items:Pattern=`^(https://|http://)`
	// +listType=set
	ModelEndpoints []string `json:"modelEndpoints"`
	// AllowInsecureEndpoints permits plain-http model endpoints. Endpoints
	// must then carry an explicit port. Defaults to false: only https
	// endpoints on port 443 are accepted.
	// +optional
	// +kubebuilder:default=false
	AllowInsecureEndpoints bool `json:"allowInsecureEndpoints"`
	// SSH allows runs to reach machines over SSH. Without it, no profile
	// can use an ssh-key login.
	// +optional
	SSH *PolicySSH `json:"ssh,omitempty"`
	// Services lists the exact host:port private plain-HTTP services that
	// profiles may reach. Without it, no profile can have services.
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9.-]+:[0-9]{1,5}$`
	// +listType=set
	// +optional
	Services []string `json:"services,omitempty"`
}

// PolicySSH is the ceiling for SSH destinations.
type PolicySSH struct {
	// Destinations lists the exact user@host:port destinations that
	// ssh-key logins of a profile may declare.
	// +kubebuilder:validation:items:Pattern=`^[A-Za-z_][A-Za-z0-9_.-]{0,31}@[a-z0-9.-]+:[0-9]{1,5}$`
	// +listType=set
	// +optional
	Destinations []string `json:"destinations,omitempty"`
}

// PolicyEgress is the egress ceiling.
type PolicyEgress struct {
	// Hosts lists the exact host:port authorities that runs may reach in
	// allowlist mode. Port 443 is always allowed; other ports only when the
	// policy sets allowInsecureEndpoints.
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9.-]+:[0-9]+$`
	// +listType=set
	Hosts []string `json:"hosts"`
	// AllowAll permits profiles with egress mode "all".
	AllowAll bool `json:"allowAll"`
}

// PolicyLimits holds the ceilings for every profile.
type PolicyLimits struct {
	// +kubebuilder:validation:Minimum=1
	SessionSeconds int32             `json:"sessionSeconds"`
	CPU            resource.Quantity `json:"cpu"`
	Memory         resource.Quantity `json:"memory"`
	Workspace      resource.Quantity `json:"workspace"`
	// +kubebuilder:validation:Minimum=1
	MaxParallelPerProfile int32 `json:"maxParallelPerProfile"`
	// +kubebuilder:validation:Minimum=1
	GlobalSlots int32 `json:"globalSlots"`
}

// AgentPolicy is the Git-owned policy. Only one object, named "default", exists.
//
// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Namespaced
// +kubebuilder:validation:XValidation:rule="self.metadata.name == 'default'",message="the AgentPolicy must be named default"
// +kubebuilder:validation:XValidation:rule="self.spec.allowInsecureEndpoints || self.spec.egress.hosts.all(h, h.endsWith(':443'))",message="spec.egress.hosts must use port 443 unless allowInsecureEndpoints is set"
type AgentPolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec AgentPolicySpec `json:"spec"`
}

// AgentPolicyList is a list of AgentPolicy.
//
// +kubebuilder:object:root=true
type AgentPolicyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AgentPolicy `json:"items"`
}

func init() {
	SchemeBuilder.Register(&AgentPolicy{}, &AgentPolicyList{})
}
