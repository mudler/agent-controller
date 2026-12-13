package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Decode only fields the worker needs. Never copy refresh tokens, ID tokens,
// API keys or provider settings from the uploaded file into the Secret.
type codexAccess struct {
	Tokens struct {
		AccessToken string `json:"access_token"`
		AccountID   string `json:"account_id"`
	} `json:"tokens"`
}

var codexAccount = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,256}$`)
var codexJWT = regexp.MustCompile(`^[a-zA-Z0-9_-]+\.[a-zA-Z0-9_-]+\.[a-zA-Z0-9_-]+$`)

func importCodex(value []byte, now time.Time) ([]byte, *metav1.Time, error) {
	var file codexAccess
	if len(value) > maxLoginValue || json.Unmarshal(value, &file) != nil || !codexAccount.MatchString(file.Tokens.AccountID) || !codexJWT.MatchString(file.Tokens.AccessToken) {
		return nil, nil, newAPIError(http.StatusUnprocessableEntity, "valueBase64", "upload a Codex sign-in with an access token and account ID")
	}
	// The provider authenticates the token. Read exp only to reject stale
	// imports and show the owner when to import a new sign-in.
	var claims struct {
		Exp int64 `json:"exp"`
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.Split(file.Tokens.AccessToken, ".")[1])
	if err != nil || json.Unmarshal(payload, &claims) != nil || claims.Exp <= now.Unix() || claims.Exp > 253402300799 {
		return nil, nil, newAPIError(http.StatusUnprocessableEntity, "valueBase64", "Codex access expired or has no valid expiry. Import a fresh sign-in")
	}
	expiry := metav1.NewTime(time.Unix(claims.Exp, 0).UTC())
	data, err := json.Marshal(file)
	return data, &expiry, err
}
