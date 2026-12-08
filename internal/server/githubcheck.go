package server

// The GitHub check: ask GitHub about a token before the owner saves it.
//
// It takes the value from the request, not from a stored login: the server
// cannot read login Secrets, and it must stay so. It talks only to the GitHub
// API, sends only GET requests, follows no redirect and never returns, logs or
// stores the token.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/mudler/agent-controller/internal/policy"
)

const (
	defaultGitHubAPI   = "https://api.github.com"
	githubCheckTimeout = 15 * time.Second
	maxGitHubBody      = 1 << 20
	// githubExpiryHeader is set for a token with an expiry.
	githubExpiryHeader = "Github-Authentication-Token-Expiration"
)

// Reasons of a failed check.
const (
	checkRejected    = "rejected"    // GitHub does not accept the token.
	checkNoAccess    = "no-access"   // The token cannot see the repository.
	checkUnavailable = "unavailable" // GitHub did not answer usefully.
)

// GitHubCheckInput is the body of POST /v1/logins/check.
type GitHubCheckInput struct {
	Value      string `json:"value"`
	Repository string `json:"repository"`
}

// GitHubCheck is what GitHub says about a token and one repository. Only
// reads are checked: a write permission cannot be proven without writing.
type GitHubCheck struct {
	OK         bool   `json:"ok"`
	Reason     string `json:"reason,omitempty"`
	Repository string `json:"repository"`
	// Private matters: any token can read a public repository.
	Private       bool   `json:"private,omitempty"`
	DefaultBranch string `json:"defaultBranch,omitempty"`
	// ReadsCode and ReadsPullRequests report two read requests.
	ReadsCode         bool `json:"readsCode,omitempty"`
	ReadsPullRequests bool `json:"readsPullRequests,omitempty"`
	// Classic marks a classic token, with its scopes.
	Classic   bool     `json:"classic,omitempty"`
	Scopes    []string `json:"scopes,omitempty"`
	ExpiresAt string   `json:"expiresAt,omitempty"`
}

func (s *Store) githubBase() string {
	if s.githubAPI != "" {
		return s.githubAPI
	}
	return defaultGitHubAPI
}

var githubClient = &http.Client{
	Timeout: githubCheckTimeout,
	// A redirect would send the token somewhere else.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// CheckGitHubToken asks GitHub about a token. Only the owner may call it.
func (s *Store) CheckGitHubToken(ctx context.Context, id *Identity, in GitHubCheckInput) (*GitHubCheck, error) {
	if err := Require(id, ScopeLoginsWrite); err != nil {
		return nil, err
	}
	if !policy.ValidSlug(in.Repository) {
		return nil, newAPIError(http.StatusUnprocessableEntity, "repository", "must be owner/name")
	}
	token := strings.TrimSpace(in.Value)
	notPrintable := func(r rune) bool { return r <= ' ' || r > '~' }
	if token == "" || token[0] == '{' || len(token) > 1024 || strings.IndexFunc(token, notPrintable) >= 0 {
		return nil, newAPIError(http.StatusUnprocessableEntity, "value", "must be only the token, on one line")
	}
	ctx, cancel := context.WithTimeout(ctx, githubCheckTimeout)
	defer cancel()

	out := &GitHubCheck{Repository: in.Repository}
	// A slug holds only letters, digits, "_", "." and "-", and neither part
	// is "." or "..", so it cannot change the host or leave the path.
	path := s.githubBase() + "/repos/" + in.Repository
	status, header, body, err := githubGet(ctx, path, token)
	switch {
	case err != nil:
		out.Reason = checkUnavailable
		return out, nil
	case status == http.StatusUnauthorized:
		out.Reason = checkRejected
		return out, nil
	case status == http.StatusNotFound || status == http.StatusForbidden:
		out.Reason = checkNoAccess
		return out, nil
	case status != http.StatusOK:
		out.Reason = checkUnavailable
		return out, nil
	}
	var repo struct {
		Private       bool   `json:"private"`
		DefaultBranch string `json:"default_branch"`
	}
	if json.Unmarshal(body, &repo) != nil {
		out.Reason = checkUnavailable
		return out, nil
	}
	out.OK, out.Private, out.DefaultBranch = true, repo.Private, repo.DefaultBranch
	if _, ok := header["X-Oauth-Scopes"]; ok {
		out.Classic = true
		for sc := range strings.SplitSeq(header.Get("X-OAuth-Scopes"), ",") {
			if sc = strings.TrimSpace(sc); sc != "" {
				out.Scopes = append(out.Scopes, sc)
			}
		}
	}
	out.ExpiresAt = githubExpiry(header.Get(githubExpiryHeader))
	// An empty repository answers 409 to the commit list, which still
	// proves the read.
	if status, _, _, err := githubGet(ctx, path+"/commits?per_page=1", token); err == nil {
		out.ReadsCode = status == http.StatusOK || status == http.StatusConflict
	}
	if status, _, _, err := githubGet(ctx, path+"/pulls?per_page=1", token); err == nil {
		out.ReadsPullRequests = status == http.StatusOK
	}
	return out, nil
}

// githubGet sends one GET. The error is dropped by the callers: it could name
// the address, and nothing about it helps the owner.
func githubGet(ctx context.Context, url, token string) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "agent-controller")
	resp, err := githubClient.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxGitHubBody))
	return resp.StatusCode, resp.Header, body, err
}

// githubExpiry turns the expiry header into RFC 3339, or returns "".
func githubExpiry(h string) string {
	for _, layout := range []string{"2006-01-02 15:04:05 MST", "2006-01-02 15:04:05 -0700"} {
		if t, err := time.Parse(layout, h); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

func (a *restAPI) checkGitHub(w http.ResponseWriter, r *http.Request) {
	if err := Require(identity(r), ScopeLoginsWrite); err != nil {
		WriteError(w, err)
		return
	}
	var body GitHubCheckInput
	if err := decode(r, &body, true); err != nil {
		WriteError(w, err)
		return
	}
	v, err := a.s.CheckGitHubToken(r.Context(), identity(r), body)
	a.respond(w, http.StatusOK, v, err)
}
