# Logins

A Login is a named credential that runs use. It has two parts:

- A `Login` object in the agents namespace. It holds the metadata: kind,
  repositories, egress and a description. Anyone with `runs:read` can list it.
- A Secret with the same name in the logins namespace (`agent-logins` by
  default). It holds the value. The API never returns the value.

Only the owner writes Logins. Agent tokens never get the `logins:write` scope.

## Kinds

| Kind | Secret key | Used by | Value |
|---|---|---|---|
| `github-token` | `token` | `AgentProfile.spec.github` | A GitHub token. `repos` lists the repositories it may be used for: `owner/name`, `owner/*`, or `*` for all repositories. |
| `model-api-key` | `api-key` | `HarnessProfile.spec.login` | The API key of a model endpoint. |
| `codex-credentials` | `auth.json` | `HarnessProfile.spec.login` (harness `codex`) | A ChatGPT access token and account ID. See [Codex](#codex). |
| `claude-credentials` | `credentials.json` | `HarnessProfile.spec.login` (harness `claude-code`) | The Claude Code login file, for example a Claude subscription. |
| `claude-setup-token` | `token` | `HarnessProfile.spec.login` (harness `claude-code`) | The long-lived token that `claude setup-token` prints. See [Claude setup token](#claude-setup-token). |
| `ssh-key` | `key`, `known_hosts` | `AgentProfile.spec.ssh` | A private key and the pinned host keys, for the `destinations` of the Login. See [access.md](access.md#ssh). |
| `ssh-signing-key` | `key` | `AgentProfile.spec.git.signingKey` | A private key that signs commits. See [access.md](access.md#git-identity-and-signing). |
| `files` | `content` | `AgentProfile.spec.homeFiles` | The secret content of one file. See [access.md](access.md#home-files). |

## Sharing one Login

A Login is referenced by name, so many profiles can use the same Login:

- Many `HarnessProfile` objects can name one `model-api-key`,
  `codex-credentials`, `claude-credentials` or `claude-setup-token` Login.
- Many `AgentProfile` objects can name one `github-token` Login, as long as
  each profile repository is in the Login's `repos`.

With `"*"`, a profile can name any repository, so only the permissions of the
token limit what a run can do. `*` is a wildcard only as the whole entry or as
the name in `owner/*`. It does not change the egress rules of a run.

Runs that use the same Login can run at the same time. The launcher copies the
value into each sandbox when the run starts. A rotation applies to the runs
that start after it. Runs that are already running keep the old value.

## Create or rotate a Login with the API or the web UI

The Logins page at `/logins` lists the Logins. With an owner token you can add,
rotate and delete them. Choose the kind first: the form shows only the fields
of that kind. A saved value is never shown again.

### GitHub token

Create a fine-grained token for the repositories of the worker, with these
repository permissions:

| Permission | Access | Why |
|---|---|---|
| Contents | Read and write | Clone the code and push branches |
| Pull requests | Read and write | Open and update pull requests |
| Metadata | Read-only | GitHub adds it |

Add more only if the work needs it: Issues (comment on issues), Actions and
Commit statuses read-only (read CI results), Workflows (change files in
`.github/workflows`). The worker can do whatever GitHub lets the token do.

### With the API

`PUT` creates the Login, or rotates it when it exists:

```sh
curl -X PUT -H "Authorization: Bearer $OWNER_TOKEN" \
  -H 'Content-Type: application/json' \
  --data "$(jq -n --arg v "$GITHUB_TOKEN" \
    '{kind: "github-token", repos: ["example/repo"], value: $v}')" \
  http://localhost:8080/v1/logins/github-example
```

Use `valueBase64` instead of `value` for a binary value or a file:

```sh
jq -n --arg v "$(base64 -w0 ~/.claude/.credentials.json)" \
  '{kind: "claude-credentials", description: "Claude subscription", valueBase64: $v}' |
curl -X PUT -H "Authorization: Bearer $OWNER_TOKEN" \
  -H 'Content-Type: application/json' --data-binary @- \
  http://localhost:8080/v1/logins/claude-subscription
```

- A new Login and a kind change need a value.
- For `github-token`, `model-api-key` and `claude-setup-token`, the server
  removes the spaces, tabs and line breaks before and after the value, so a
  token sent by `echo` is stored without its newline. A value that is empty
  after this, or that has a space, line break or control character inside, is
  refused with status 400: paste only the token. The GitHub check trims the
  same way. The API filters Codex sign-ins as described below. It stores
  keys and other files as sent. kubectl does not trim.
- To change only the metadata, send the same kind without a value.
- Each change with a value sets `rotatedAt` and `rotatedBy`.
- `expiresAt` (RFC 3339) records when the value stops working, and `""` removes
  it. For a `claude-credentials` file the server reads it from the file. It is
  information only for Claude. For Codex, omit `expiresAt`. The server reads
  the expiry from the access token and refuses expired sign-ins.

## Create or rotate a Login with kubectl

You can also write both parts directly. This is useful to copy a credential
that is already in the cluster.

1. Create the Secret in the logins namespace, with the key of the kind:

   ```sh
   kubectl -n agent-logins create secret generic claude-subscription \
     --from-file=credentials.json=$HOME/.claude/.credentials.json
   ```

   To copy an existing Secret without showing its value:

   ```sh
   kubectl -n source-ns get secret my-token -o json |
     jq '{apiVersion: "v1", kind: "Secret",
          metadata: {name: "github-example", namespace: "agent-logins"},
          data: {token: .data.token}}' |
     kubectl apply -f -
   ```

2. Create the `Login` object in the agents namespace:

   ```yaml
   apiVersion: agents.mudler.dev/v1alpha1
   kind: Login
   metadata:
     name: claude-subscription
     namespace: agents
   spec:
     kind: claude-credentials
     description: Claude subscription
   ```

To rotate, replace only the Secret value:

```sh
kubectl -n agent-logins create secret generic claude-subscription \
  --from-file=credentials.json=$HOME/.claude/.credentials.json \
  --dry-run=client -o yaml | kubectl apply -f -
```

With kubectl, `rotatedAt` and `rotatedBy` stay unchanged.

## What resets approval

An `AgentProfile` is approved against the UID of its GitHub Login. A
`HarnessProfile` is approved against its Login name.

- A rotation, with the API or with kubectl, keeps the approval.
- A change to the destinations or `allowSigning` of an `ssh-key` Login resets
  the approval of the profiles that use it.
- Deleting and re-creating the `Login` object gives it a new UID. The owner
  must approve the profiles that use it again.
- Pointing a `HarnessProfile` at another Login resets its approval.

## Codex

Install a worker with Codex CLI support. Add the installed version, for
example `codex=0.177.4`, to `--harness-versions` on both the controller and
server. Allow `codex` in `AgentPolicy.spec.harnesses`. Keep the existing
versions and harnesses for other workers.

Choose one Login for the model setup. Leave `config` empty.

- For an API key, use `model-api-key` and set `endpoint` to an approved
  HTTPS Responses API endpoint. Allow its host in the egress policy.
- For a ChatGPT subscription, use `codex-credentials` and omit `endpoint`.
  Allow `https://chatgpt.com` in `modelEndpoints` and `chatgpt.com:443` in
  `egress.hosts`. The controller adds this host to the run allowlist.

On the Logins page, choose **Codex login file** and select `auth.json`
from a local Codex CLI signed in with ChatGPT. The browser sends only
the access token and account ID. To use the API, select the same fields
before upload. Set `AUTH_FILE` to the file name.

```sh
jq -c '{kind:"codex-credentials",
  valueBase64:({tokens:(.tokens | {access_token, account_id})} | @base64)}' "$AUTH_FILE" |
  curl -fsS -X PUT -H "Authorization: Bearer $OWNER_TOKEN" \
    -H 'Content-Type: application/json' --data-binary @- \
    "$SERVER_URL/v1/logins/codex-subscription"
```

Select the saved Login in the wizard or create a harness profile like this.
Replace the model name with one available to your account.

```yaml
apiVersion: agents.mudler.dev/v1alpha1
kind: HarnessProfile
metadata:
  name: codex-subscription
spec:
  harness: codex
  version: "0.177.4"
  model: example-model
  login: codex-subscription
```

Only the local CLI refreshes the sign-in. Never copy a complete Codex
login file into a Kubernetes Secret. Code in a worker can read the access
token. Use a trusted repository and restrict network access. When the
token expires, refresh the local sign-in and rotate the same Login.
Runs do not switch to API billing.

## Claude subscription

Claude Code stores its login in `~/.claude/.credentials.json` on Linux. On
macOS it is in the Keychain. Log in with `claude` on a machine you trust, then
upload the file as a `claude-credentials` Login.

The file holds OAuth tokens that expire. A sandbox does not write a refreshed
token back to the Login. When runs fail to log in, log in again on your
machine and rotate the Login with the new file.

For unattended runs, a [setup token](#claude-setup-token) lasts longer.

## Claude setup token

`claude setup-token` prints a long-lived OAuth token for a Claude
subscription. Anthropic documents it for CI pipelines and scripts: Claude Code
reads it from the `CLAUDE_CODE_OAUTH_TOKEN` environment variable. See
[Generate a long-lived token](https://code.claude.com/docs/en/authentication#generate-a-long-lived-token)
for the plans that can create one, how long it lasts and what it cannot do.

A `claude-setup-token` Login holds that token. It has two limits:

- Only a `HarnessProfile` with harness `claude-code` can use it.
- The endpoint of that profile must be `https://api.anthropic.com`, so a
  profile cannot send model requests with the token to another server. The
  `AgentPolicy` must list the endpoint in `modelEndpoints` and
  `api.anthropic.com:443` in `egress.hosts`.

The endpoint rule does not hide the token from the agent. The token is in the
environment of Claude Code, so a command that the agent runs may read it. Such a
command can send it to any host that the run can reach. Use this Login only for
repositories and tasks that you trust, and keep the egress of the profile small.

When you upgrade agent-controller, apply the new CRDs first. With the old CRDs,
the server writes the Secret and then fails to save the Login.

Create the token on a machine you trust:

```sh
claude setup-token
```

Claude Code prints the token and does not save it. Do not put it in a command
line, a file in a repository or a chat.

### With the API or the web UI

In the web UI, add a login of the kind "Claude subscription token" and paste
the token. With the REST API:

```sh
read -rs CLAUDE_TOKEN   # paste the token, then press Enter
printf %s "$CLAUDE_TOKEN" |
  jq -Rs '{kind: "claude-setup-token", description: "Claude subscription", value: .}' |
  curl -X PUT -H "Authorization: Bearer $OWNER_TOKEN" \
    -H 'Content-Type: application/json' --data-binary @- \
    http://localhost:8080/v1/logins/claude-token
unset CLAUDE_TOKEN
```

The server removes the space around the value, and rejects a value that has
more than one word or line.

### With kubectl

```sh
read -rs CLAUDE_TOKEN
printf %s "$CLAUDE_TOKEN" |
  kubectl -n agent-logins create secret generic claude-token \
    --from-file=token=/dev/stdin
unset CLAUDE_TOKEN
kubectl apply -f - <<'EOT'
apiVersion: agents.mudler.dev/v1alpha1
kind: Login
metadata:
  name: claude-token
  namespace: agents
spec:
  kind: claude-setup-token
  description: Claude subscription
EOT
```

kubectl stores the value as it is, so it must not end with a newline.
`printf %s` adds none. To rotate, run the same `create secret` command with
`--dry-run=client -o yaml | kubectl replace -f -`. Do not use `kubectl apply`
here: it also copies the value into an annotation of the Secret.

### Use it in a harness profile

```yaml
apiVersion: agents.mudler.dev/v1alpha1
kind: HarnessProfile
metadata:
  name: claude-subscription
  namespace: agents
spec:
  harness: claude-code
  version: "2.1.0" # a version installed in your runner image
  model: claude-sonnet-4-5
  endpoint: https://api.anthropic.com
  login: claude-token
```

### What the launcher must do

The controller never reads the value. The resolved run names the Login in
`logins.model`, with `"kind": "claude-setup-token"`. A launcher that supports
this kind must:

- read the key `token` of the Secret with the Login name in the logins
  namespace;
- set `CLAUDE_CODE_OAUTH_TOKEN` in the environment of the unmodified Claude
  Code process, and in no other place: not in the resolved run, an argument or
  a log;
- not set `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN` or an `apiKeyHelper`,
  which Claude Code prefers over the token;
- not pass `--bare`, because bare mode does not read the token.

A launcher that does not know the kind cannot start these runs. Update the
launcher before you create a profile that uses one.

agent-controller replaces text that looks like an Anthropic credential (`sk-ant-...`)
with `[REDACTED]` in the run logs and run messages that the API returns. This does
not change the Pod logs in the cluster. It also does not find a value that is
encoded or split across lines, or other kinds of credential. The launcher must
still not print the token.

## OpenCode

Install a worker with OpenCode CLI 1.19.6 and apply the updated CRDs.
Append `opencode=1.19.6` to `--harness-versions` on both the controller and
server. Add `opencode` to `AgentPolicy.spec.harnesses`. Keep the existing
entries for other workers.

**Before you use a Go key**, turn off **Use balance** in the OpenCode Go
console. Otherwise the provider can charge your balance after you reach
the plan limit. Save a separate Login for each service. The controller
can check the Login kind, but it cannot tell which service issued a key.

Select **OpenCode** in the wizard. Choose a provider, model and applicable
Login. In REST or MCP, set `config.provider` and use the model ID without
an OpenCode provider prefix. Do not put credentials in the profile.

| Provider | Endpoint in the profile | Model Login |
|---|---|---|
| `localai` | Approved LocalAI endpoint | Omit for anonymous access or select a `model-api-key` |
| `openai-compatible` | Approved HTTPS endpoint | `model-api-key` |
| `chatgpt` | Omit | [Codex Login](#codex) of kind `codex-credentials` |
| `go` | Omit | `model-api-key` for the Go plan |
| `free` | Omit | Omit |

Allow the endpoint in `modelEndpoints` and its host and port in
`egress.hosts`. For ChatGPT, allow `https://chatgpt.com` and
`chatgpt.com:443`. For Go or free models, allow `https://opencode.ai`
and `opencode.ai:443`. Only LocalAI accepts HTTP with an explicit port
when the policy enables `allowInsecureEndpoints`.

For example, use this profile for an anonymous LocalAI server. Replace
the endpoint and model with values from your server.

```yaml
apiVersion: agents.mudler.dev/v1alpha1
kind: HarnessProfile
metadata:
  name: opencode-local
spec:
  harness: opencode
  version: "1.19.6"
  model: local-model
  endpoint: https://models.example.com/v1
  config:
    provider: localai
```

`GET /v1/opencode-models` lists the model IDs the controller accepts for
`go` and `free`. Availability can change before a run starts. Choose
another listed model if a model becomes unavailable. When ChatGPT access
expires, import a new sign-in into the same Login.
