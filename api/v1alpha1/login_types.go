package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// LoginKind is the kind of credential a Login holds.
// +kubebuilder:validation:Enum=github-token;model-api-key;codex-credentials;claude-credentials;claude-setup-token;ssh-key;ssh-signing-key;files
type LoginKind string

const (
	LoginGitHubToken       LoginKind = "github-token"
	LoginModelAPIKey       LoginKind = "model-api-key"
	LoginCodexCredentials  LoginKind = "codex-credentials"
	LoginClaudeCredentials LoginKind = "claude-credentials"
	// LoginClaudeSetupToken is the long-lived OAuth token that
	// "claude setup-token" prints. The launcher gives it to Claude Code as
	// CLAUDE_CODE_OAUTH_TOKEN.
	LoginClaudeSetupToken LoginKind = "claude-setup-token"
	// LoginSSHKey is a private key and pinned known_hosts for the SSH
	// destinations that the Login declares.
	LoginSSHKey LoginKind = "ssh-key"
	// LoginSSHSigningKey is a private key that only signs git commits and
	// tags.
	LoginSSHSigningKey LoginKind = "ssh-signing-key"
	// LoginFiles is the secret content of one file in the worker home.
	LoginFiles LoginKind = "files"
)

// KnownHostsKey is the Secret data key of the pinned host keys of an
// ssh-key login.
const KnownHostsKey = "known_hosts"

// SecretKey returns the data key of the Secret that holds the value.
func (k LoginKind) SecretKey() string {
	switch k {
	case LoginGitHubToken, LoginClaudeSetupToken:
		return "token"
	case LoginModelAPIKey:
		return "api-key"
	case LoginCodexCredentials:
		return "auth.json"
	case LoginClaudeCredentials:
		return "credentials.json"
	case LoginSSHKey, LoginSSHSigningKey:
		return "key"
	case LoginFiles:
		return "content"
	default:
		return ""
	}
}

// AllRepos is the Repos entry that allows every repository.
const AllRepos = "*"

// LoginSpec is the metadata of a credential. The value is in a Secret with
// the same name in the logins namespace.
// +kubebuilder:validation:XValidation:rule="self.kind == 'github-token' || !has(self.repos) || size(self.repos) == 0",message="repos applies only to github-token logins"
// +kubebuilder:validation:XValidation:rule="self.kind == 'github-token' || self.kind == 'files' || !has(self.egressAll) || !self.egressAll",message="egressAll applies only to github-token and files logins"
// +kubebuilder:validation:XValidation:rule="self.kind == 'ssh-key' ? (has(self.destinations) && size(self.destinations) > 0) : (!has(self.destinations) || size(self.destinations) == 0)",message="destinations is required for ssh-key logins and applies only to them"
// +kubebuilder:validation:XValidation:rule="self.kind == 'ssh-key' || !has(self.allowSigning) || !self.allowSigning",message="allowSigning applies only to ssh-key logins"
type LoginSpec struct {
	Kind LoginKind `json:"kind"`
	// Repos lists the repositories a github-token may serve, as
	// "owner/name", "owner/*", or "*" for all repositories.
	// +kubebuilder:validation:items:Pattern=`^(\*|[A-Za-z0-9_.-]+/([A-Za-z0-9_.-]+|\*))$`
	// +optional
	Repos []string `json:"repos,omitempty"`
	// EgressAll allows profiles with egress mode "all" to use this
	// github-token or files login.
	// +optional
	EgressAll bool `json:"egressAll,omitempty"`
	// Destinations lists the exact user@host:port destinations that an
	// ssh-key login is for.
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MaxLength=300
	// +kubebuilder:validation:items:Pattern=`^[A-Za-z_][A-Za-z0-9_.-]{0,31}@[a-z0-9.-]+:[0-9]{1,5}$`
	// +listType=set
	// +optional
	Destinations []string `json:"destinations,omitempty"`
	// AllowSigning lets profiles also use this ssh-key login to sign git
	// commits. Without it, signing needs an ssh-signing-key login.
	// +optional
	AllowSigning bool `json:"allowSigning,omitempty"`
	// +kubebuilder:validation:MaxLength=512
	// +optional
	Description string `json:"description,omitempty"`
}

// LoginStatus records the last rotation and what is known of the value.
type LoginStatus struct {
	// ExpiresAt is when the value stops working, if known: read from a
	// Claude or Codex login file at upload, or given by the owner.
	// +optional
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty"`
	// +optional
	RotatedAt *metav1.Time `json:"rotatedAt,omitempty"`
	// +optional
	RotatedBy string `json:"rotatedBy,omitempty"`
}

// Login is the write-only metadata of a credential.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Kind",type=string,JSONPath=`.spec.kind`
// +kubebuilder:printcolumn:name="Rotated",type=date,JSONPath=`.status.rotatedAt`
type Login struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   LoginSpec   `json:"spec"`
	Status LoginStatus `json:"status,omitempty"`
}

// LoginList is a list of Login.
//
// +kubebuilder:object:root=true
type LoginList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Login `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Login{}, &LoginList{})
}
