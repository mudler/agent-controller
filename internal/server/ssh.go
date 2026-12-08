package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/mudler/agent-controller/api/v1alpha1"
	"github.com/mudler/agent-controller/internal/policy"
)

// maxDestinations is the most destinations of one ssh-key login.
const maxDestinations = 16

// validateSSH checks the fields of an ssh-key login that are not secret.
func (in *LoginInput) validateSSH() policy.Errors {
	var errs policy.Errors
	if in.Kind != v1alpha1.LoginSSHKey {
		if len(in.Destinations) > 0 {
			errs = append(errs, policy.FieldError{Field: "destinations", Reason: "applies only to ssh-key logins"})
		}
		if in.AllowSigning {
			errs = append(errs, policy.FieldError{Field: "allowSigning", Reason: "applies only to ssh-key logins"})
		}
		if in.KnownHosts != nil {
			errs = append(errs, policy.FieldError{Field: "knownHosts", Reason: "applies only to ssh-key logins"})
		}
		return errs
	}
	if len(in.Destinations) == 0 || len(in.Destinations) > maxDestinations {
		errs = append(errs, policy.FieldError{Field: "destinations", Reason: fmt.Sprintf("list 1 to %d destinations as user@host:port", maxDestinations)})
	}
	for i, d := range in.Destinations {
		field := fmt.Sprintf("destinations[%d]", i)
		if _, err := policy.ParseDestination(d); err != nil {
			errs = append(errs, policy.FieldError{Field: field, Reason: err.Error()})
		} else if slices.Index(in.Destinations, d) != i {
			errs = append(errs, policy.FieldError{Field: field, Reason: "listed twice"})
		}
	}
	return errs
}

// privateKey checks that value is a private key that works without a
// passphrase, and repairs line endings that a paste changes. The error never
// repeats the value.
func privateKey(value []byte) ([]byte, error) {
	key := append(bytes.TrimSpace(bytes.ReplaceAll(value, []byte("\r\n"), []byte("\n"))), '\n')
	if _, err := ssh.ParseRawPrivateKey(key); err != nil {
		reason := "must be a private key in OpenSSH or PEM format"
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			reason = "the key has a passphrase; a run cannot type it, so use a dedicated key without one"
		}
		return nil, newAPIError(http.StatusUnprocessableEntity, "value", reason)
	}
	return key, nil
}

// knownHostName is the name of a destination in a known_hosts file.
func knownHostName(d policy.Destination) string {
	if d.Port == 22 {
		return d.Host
	}
	return "[" + d.Host + "]:" + strconv.Itoa(d.Port)
}

// pinnedHosts checks a known_hosts file: plain entries only, and one for
// every destination. Wildcards, hashed names and certificate authorities are
// refused, so that each destination has exactly the keys written down.
func pinnedHosts(text string, destinations []string) ([]byte, error) {
	fail := func(reason string) ([]byte, error) {
		return nil, newAPIError(http.StatusUnprocessableEntity, "knownHosts", reason)
	}
	if len(text) > maxLoginValue {
		return fail("too large")
	}
	data := []byte(strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")) + "\n")
	pinned := map[string]bool{}
	for line := range strings.SplitSeq(string(data), "\n") {
		if line = strings.TrimSpace(line); line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		marker, hosts, _, _, rest, err := ssh.ParseKnownHosts([]byte(line))
		switch {
		case err != nil && !errors.Is(err, io.EOF), len(hosts) == 0, len(rest) > 0:
			return fail("has a line that is not a host key entry")
		case marker != "":
			return fail("@cert-authority and @revoked entries are not supported")
		}
		for _, h := range hosts {
			if strings.ContainsAny(h, "*?!|") {
				return fail("wildcard, negated and hashed host names are not supported")
			}
			pinned[h] = true
		}
	}
	for _, entry := range destinations {
		d, err := policy.ParseDestination(entry)
		if err != nil {
			return fail("check the destinations first")
		}
		if !pinned[knownHostName(d)] {
			return fail("has no host key for " + knownHostName(d))
		}
	}
	return data, nil
}

func sameSet(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}
