package policy

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/mudler/agent-controller/api/v1alpha1"
)

// Limits of the access fields of a profile.
const (
	maxSSHLogins      = 8
	maxServices       = 8
	maxHomeFiles      = 32
	maxHomeFileSize   = 16 * 1024
	maxHomeFilesSize  = 64 * 1024
	maxHomePathLength = 200
	maxHomePathDepth  = 8
	maxGitName        = 128
	maxGitEmail       = 254
)

var (
	destinationPattern = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_.-]{0,31})@([a-z0-9.-]{1,253}):([1-9][0-9]{0,4})$`)
	servicePattern     = regexp.MustCompile(`^([a-z0-9.-]{1,253}):([1-9][0-9]{0,4})$`)
	// dnsNamePattern needs two labels or more and a last label that starts
	// with a letter, so short and numeric address forms do not pass.
	dnsNamePattern  = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	homeSegment     = regexp.MustCompile(`^[A-Za-z0-9_.@+-]+$`)
	homeModePattern = regexp.MustCompile(`^0[4-7][0145][0145]$`)
	gitEmailPattern = regexp.MustCompile(`^[^\s<>@"]+@[^\s<>@"]+$`)

	// metadataAddresses are cloud metadata and platform services outside
	// the link-local range.
	metadataAddresses = []string{"100.100.100.200", "168.63.129.16", "192.0.0.192"}
)

// Destination is one SSH destination.
type Destination struct {
	User string
	Host string
	Port int
}

// Authority is the host:port that the run network opens.
func (d Destination) Authority() string {
	return d.Host + ":" + strconv.Itoa(d.Port)
}

// ParseDestination parses an exact user@host:port destination. The host is a
// full DNS name or an IPv4 address; loopback, link-local, metadata and
// cluster-internal names are refused.
func ParseDestination(s string) (Destination, error) {
	m := destinationPattern.FindStringSubmatch(s)
	if m == nil {
		return Destination{}, errors.New("must be user@host:port, with a lowercase host")
	}
	port, err := parseHostPort(m[2], m[3])
	if err != nil {
		return Destination{}, err
	}
	return Destination{User: m[1], Host: m[2], Port: port}, nil
}

// CheckService checks an exact host:port private service. The host follows
// the rules of an SSH destination host.
func CheckService(s string) error {
	m := servicePattern.FindStringSubmatch(s)
	if m == nil {
		return errors.New("must be host:port, with a lowercase host")
	}
	_, err := parseHostPort(m[1], m[2])
	return err
}

// parseHostPort checks the host and port of an address that a run may reach
// without HTTPS, and returns the port.
func parseHostPort(host, portText string) (int, error) {
	port, err := strconv.Atoi(portText)
	if err != nil || port > 65535 {
		return 0, errors.New("port must be between 1 and 65535")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		// The pattern has no ":", so this is an IPv4 address.
		if addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsMulticast() || addr.IsUnspecified() ||
			slices.Contains(metadataAddresses, host) || strings.HasPrefix(host, "0.") || addr.As4()[0] >= 240 {
			return 0, errors.New("this address is not allowed")
		}
	} else {
		if !dnsNamePattern.MatchString(host) || strings.HasPrefix(host[strings.LastIndex(host, ".")+1:], "0x") {
			return 0, errors.New("host must be a full DNS name or an IPv4 address")
		}
		for _, suffix := range []string{".localhost", ".svc", ".cluster.local", ".internal.cluster"} {
			if strings.HasSuffix(host, suffix) {
				return 0, errors.New("cluster-internal and local names are not allowed")
			}
		}
	}
	return port, nil
}

// reservedHome lists the home paths that the launcher or a harness manages
// for security, and the files that change proxy settings. A home file cannot
// be one of them, be below one, or be a parent of one.
var reservedHome = []string{
	".ssh",
	".gitconfig",
	".config/git",
	".config/gh",
	".config/nib",
	".config/wiz",
	".nib",
	".nib.yaml",
	".wiz",
	".wiz.yaml",
	".codex",
	".opencode",
	".opencode-worker",
	".config/opencode",
	".local/share/opencode",
	".local/state/opencode",
	".cache/opencode",
	".claude",
	".claude.json",
	".curlrc",
	".wgetrc",
	".config/curlrc",
}

// claudeUserContent lists the places below .claude that hold user content,
// not settings or credentials. A trailing slash allows the files below.
var claudeUserContent = []string{
	".claude/CLAUDE.md",
	".claude/agents/",
	".claude/commands/",
	".claude/rules/",
	".claude/skills/",
}

// CheckHomePath checks a path relative to the worker home.
func CheckHomePath(path string) error {
	if path == "" || len(path) > maxHomePathLength {
		return fmt.Errorf("must have 1 to %d characters", maxHomePathLength)
	}
	segments := strings.Split(path, "/")
	if len(segments) > maxHomePathDepth {
		return fmt.Errorf("must have at most %d parts", maxHomePathDepth)
	}
	for _, s := range segments {
		if s == "." || s == ".." || !homeSegment.MatchString(s) {
			return errors.New("must be a relative path of plain names, without . or ..")
		}
	}
	for _, allowed := range claudeUserContent {
		if path == allowed || strings.HasSuffix(allowed, "/") && strings.HasPrefix(path, allowed) {
			return nil
		}
	}
	lower := strings.ToLower(path)
	for _, r := range reservedHome {
		if lower == r || strings.HasPrefix(lower, r+"/") || strings.HasPrefix(r, lower+"/") {
			return errors.New("the path " + r + " is managed by the launcher")
		}
	}
	return nil
}

// usesAccess reports whether a profile puts a secret into the worker
// beyond the GitHub and model logins, changes what it runs with, or opens
// the private network to it.
func usesAccess(p *v1alpha1.AgentProfileSpec) bool {
	return len(p.SSH) > 0 || p.Git != nil || len(p.HomeFiles) > 0 || len(p.Services) > 0
}

func validateSSH(env Env, p *v1alpha1.AgentProfileSpec, harness *v1alpha1.HarnessProfile) Errors {
	var errs Errors
	if len(p.SSH) == 0 {
		return nil
	}
	pol := env.Policy.Spec
	var allowed []string
	if pol.SSH != nil {
		allowed = pol.SSH.Destinations
	}
	if len(p.SSH) > maxSSHLogins {
		errs.add("ssh", fmt.Sprintf("must have at most %d logins", maxSSHLogins))
	}
	if p.Egress.Mode != v1alpha1.EgressAllowlist {
		errs.add("ssh", "SSH logins need egress mode allowlist", string(v1alpha1.EgressAllowlist))
	}
	var httpsHosts []string
	if harness != nil {
		httpsHosts = RunHosts(p, &harness.Spec)
	}
	seen := map[string]bool{}
	hosts := map[string]bool{}
	for i, name := range p.SSH {
		field := fmt.Sprintf("ssh[%d]", i)
		login, ok := env.Logins[name]
		switch {
		case seen[name]:
			errs.add(field, "login listed twice")
		case !ok:
			errs.add(field, "login not found")
		case login.Spec.Kind != v1alpha1.LoginSSHKey:
			errs.add(field, fmt.Sprintf("login kind %s is not ssh-key", login.Spec.Kind), string(v1alpha1.LoginSSHKey))
		case len(login.Spec.Destinations) == 0:
			errs.add(field, "the login declares no destinations")
		case len(allowed) == 0:
			errs.add(field, "the policy allows no SSH destinations")
		default:
			for _, entry := range login.Spec.Destinations {
				d, err := ParseDestination(entry)
				switch {
				case err != nil:
					errs.add(field, "destination "+entry+": "+err.Error())
				case !slices.Contains(allowed, entry):
					errs.add(field, "destination "+entry+" not in policy", allowed...)
				case hosts[d.Host]:
					errs.add(field, "a profile can have one destination per host: "+d.Host)
				case slices.Contains(httpsHosts, d.Authority()):
					errs.add(field, d.Authority()+" is already an HTTPS egress host of this profile")
				}
				if err == nil {
					hosts[d.Host] = true
				}
			}
		}
		seen[name] = true
	}
	return errs
}

func validateServices(env Env, p *v1alpha1.AgentProfileSpec, harness *v1alpha1.HarnessProfile) Errors {
	var errs Errors
	if len(p.Services) == 0 {
		return nil
	}
	allowed := env.Policy.Spec.Services
	if len(p.Services) > maxServices {
		errs.add("services", fmt.Sprintf("must have at most %d entries", maxServices))
	}
	if p.Egress.Mode != v1alpha1.EgressAllowlist {
		errs.add("services", "private services need egress mode allowlist", string(v1alpha1.EgressAllowlist))
	}
	// The egress hosts include the host of the model endpoint.
	var egressHosts, sshHosts []string
	if harness != nil {
		egressHosts = RunHosts(p, &harness.Spec)
	}
	for _, name := range p.SSH {
		login, ok := env.Logins[name]
		if !ok {
			continue
		}
		for _, entry := range login.Spec.Destinations {
			if d, err := ParseDestination(entry); err == nil {
				sshHosts = append(sshHosts, d.Authority())
			}
		}
	}
	for i, entry := range p.Services {
		field := fmt.Sprintf("services[%d]", i)
		err := CheckService(entry)
		switch {
		case err != nil:
			errs.add(field, err.Error())
		case slices.Index(p.Services, entry) < i:
			errs.add(field, "service listed twice")
		case len(allowed) == 0:
			errs.add(field, "the policy allows no private services")
		case !slices.Contains(allowed, entry):
			errs.add(field, "not in policy", allowed...)
		case slices.Contains(egressHosts, entry):
			errs.add(field, entry+" is already an egress host of this profile")
		case slices.Contains(sshHosts, entry):
			errs.add(field, entry+" is already an SSH destination of this profile")
		}
	}
	return errs
}

func validateGit(env Env, p *v1alpha1.AgentProfileSpec) Errors {
	var errs Errors
	g := p.Git
	if g == nil {
		return nil
	}
	unsafe := func(r rune) bool { return unicode.IsControl(r) || r == '<' || r == '>' }
	if g.Name == "" || g.Name != strings.TrimSpace(g.Name) || len(g.Name) > maxGitName || strings.IndexFunc(g.Name, unsafe) >= 0 {
		errs.add("git.name", "must be one line of text without < or >")
	}
	if len(g.Email) > maxGitEmail || !gitEmailPattern.MatchString(g.Email) || strings.IndexFunc(g.Email, unsafe) >= 0 {
		errs.add("git.email", "must be an email address")
	}
	if g.SigningKey == "" {
		return errs
	}
	login, ok := env.Logins[g.SigningKey]
	switch {
	case !ok:
		errs.add("git.signingKey", "login not found")
	case login.Spec.Kind == v1alpha1.LoginSSHSigningKey:
	case login.Spec.Kind == v1alpha1.LoginSSHKey && login.Spec.AllowSigning:
	case login.Spec.Kind == v1alpha1.LoginSSHKey:
		errs.add("git.signingKey", "this ssh-key login does not allow signing; the owner sets allowSigning on it")
	default:
		errs.add("git.signingKey", fmt.Sprintf("login kind %s cannot sign", login.Spec.Kind), string(v1alpha1.LoginSSHSigningKey))
	}
	if p.Egress.Mode != v1alpha1.EgressAllowlist {
		errs.add("git.signingKey", "a signing key needs egress mode allowlist", string(v1alpha1.EgressAllowlist))
	}
	return errs
}

func validateHomeFiles(env Env, p *v1alpha1.AgentProfileSpec) Errors {
	var errs Errors
	if len(p.HomeFiles) > maxHomeFiles {
		errs.add("homeFiles", fmt.Sprintf("must have at most %d files", maxHomeFiles))
		return errs
	}
	total := 0
	var paths []string
	for i := range p.HomeFiles {
		f := &p.HomeFiles[i]
		field := fmt.Sprintf("homeFiles[%d]", i)
		if err := CheckHomePath(f.Path); err != nil {
			errs.add(field+".path", err.Error())
		}
		for _, other := range paths {
			if f.Path == other || strings.HasPrefix(f.Path, other+"/") || strings.HasPrefix(other, f.Path+"/") {
				errs.add(field+".path", "overlaps the file "+other)
				break
			}
		}
		paths = append(paths, f.Path)
		if f.Mode != "" && !homeModePattern.MatchString(f.Mode) {
			errs.add(field+".mode", "must be an octal mode such as 0600, without group or world write")
		}
		if (f.Content == nil) == (f.Login == "") {
			errs.add(field, "set exactly one of content and login")
			continue
		}
		if f.Content != nil {
			total += len(*f.Content)
			if len(*f.Content) > maxHomeFileSize {
				errs.add(field+".content", fmt.Sprintf("must have at most %d bytes", maxHomeFileSize))
			}
			if strings.ContainsRune(*f.Content, 0) {
				errs.add(field+".content", "must be text")
			}
			continue
		}
		if f.Mode != "" && !strings.HasSuffix(f.Mode, "00") {
			errs.add(field+".mode", "a secret file is readable by its owner only", "0400", "0600", "0700")
		}
		login, ok := env.Logins[f.Login]
		switch {
		case !ok:
			errs.add(field+".login", "login not found")
		case login.Spec.Kind != v1alpha1.LoginFiles:
			errs.add(field+".login", fmt.Sprintf("login kind %s is not files", login.Spec.Kind), string(v1alpha1.LoginFiles))
		case p.Egress.Mode != v1alpha1.EgressAllowlist && !login.Spec.EgressAll:
			errs.add(field+".login", "login "+login.Name+" does not allow egress all")
		}
	}
	if total > maxHomeFilesSize {
		errs.add("homeFiles", fmt.Sprintf("inline content must have at most %d bytes together", maxHomeFilesSize))
	}
	return errs
}

// AccessLogins returns the names of the Logins that the SSH, git and home
// file fields of a profile use, sorted and without duplicates.
func AccessLogins(p *v1alpha1.AgentProfileSpec) []string {
	names := slices.Clone(p.SSH)
	if p.Git != nil && p.Git.SigningKey != "" {
		names = append(names, p.Git.SigningKey)
	}
	for _, f := range p.HomeFiles {
		if f.Login != "" {
			names = append(names, f.Login)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}
