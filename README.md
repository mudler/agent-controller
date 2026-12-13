# agent-controller

agent-controller starts, watches and stops sandboxed agent runs on Kubernetes.
Agents and operators use it through an MCP server and a REST API. A policy
object in Git sets the outer limits for everything that callers create.

## Roles

One binary serves two roles. Deploy each role as its own Deployment.

- `agent-controller controller` admits queued `AgentRun` objects, writes the
  resolved run to a ConfigMap and creates the launcher Job. It mirrors the Job
  state into the run status and deletes run resources at the end.
- `agent-controller server` serves the REST API (`/v1`), the MCP server
  (`/mcp`) and the [web UI](#web-ui). Set `--public-url` to the address people
  use, so that MCP tools return full review links.

## Custom resources

All resources are in the API group `agents.mudler.dev/v1alpha1`:

| Kind | Written by | Purpose |
|---|---|---|
| `AgentPolicy` | Git only | Allowed harnesses, egress hosts, model endpoints and limits |
| `Login` | Owner only | Metadata of a credential. The value is in a Secret in the logins namespace |
| `HarnessProfile` | API or MCP | Harness kind, version, model, endpoint and login |
| `AgentProfile` | API or MCP | Repository, prompt, egress, budget, resources and schedule |
| `AgentRun` | API, MCP or schedule | One run of a profile, with an optional task |

## Insecure model endpoints

By default, model endpoints must be `https://` on port 443. For LAN-only
servers without TLS (e.g. a local LocalAI at `http://192.0.2.10:31583`),
set `allowInsecureEndpoints: true` on the `default` AgentPolicy:

```yaml
apiVersion: agents.mudler.dev/v1alpha1
kind: AgentPolicy
metadata:
  name: default
spec:
  allowInsecureEndpoints: true
  modelEndpoints:
    - http://192.0.2.10:31583
  egress:
    hosts:
      - 192.0.2.10:31583
```

With the flag on, HarnessProfile endpoints may use `http://host:port`. An
explicit port is required; `http://host` without a port is rejected. The
endpoint host (`host:port`) must be listed in `egress.hosts` like any other
allowlist host. Traffic to plain-http endpoints is unencrypted.

## Build

```sh
make generate manifests   # deep-copy code, CRDs and RBAC
make test                 # unit and envtest tests
make build                # bin/agent-controller
```

## Example

```sh
agent-controller token new --name planner --scopes runs:read,runs:write,profiles:write
curl -H "Authorization: Bearer $TOKEN" -d '{"profile":"example","task":"Fix the flaky test"}' \
  http://agent-controller.agents.svc:8080/v1/runs
```

## Web UI

Open the address of the server and enter a token. The UI adds a worker in four
steps, lists runs with the reason of a failure and their logs, manages logins
and approves versions. A worker has a "Runs at the same time" setting, capped
by the policy (see [Runs at the same time](docs/first-run.md#runs-at-the-same-time)).
The owner token can do all of it. Another token sees
what its scopes allow.

### Sessions

Signing in trades the token for a session. The browser keeps only a random
session id in the `ac_session` cookie (`HttpOnly`, `SameSite=Strict`, and
`Secure` on HTTPS or when a proxy sends `X-Forwarded-Proto: https`). The
token stays in server memory and the browser never stores it. A reload or a
new tab stays signed in.

- A session ends after 12 hours without a request, and 7 days after it began.
- The server checks the token against the token store on every request, so
  removing or rotating a token ends its sessions at once.
- **Sign out** in the UI (or `DELETE /ui/session`) ends the session at once.
- A server restart ends all sessions. The server keeps at most 256; the
  oldest goes first.
- A request with an `Authorization` header never uses the cookie. The MCP
  endpoint accepts bearer tokens only.
- A write that the cookie authenticates must send `X-Requested-With:
  agent-controller`, and its `Origin` header, if any, must match the host.
  The server sends no CORS headers.
- One token has at most 16 sessions. A new one evicts that token's oldest,
  never another token's.

Cookies are not isolated by port. Another service on the same host name but
another port receives the cookie, so do not host untrusted services on that
host name. A proxy must keep the original `Host` header, or browser writes are
refused.

The UI uses other words than the API:

| UI | API and custom resource |
|---|---|
| worker | `AgentProfile` |
| model setup | `HarnessProfile` |
| login | `Login` |
| run | `AgentRun` |
| policy (view only) | `AgentPolicy` |

The token stays in the memory of the tab. A reload asks for it again. Pages
load nothing from other hosts. Use HTTPS for anything but a local test: over
plain HTTP the token and every value you save cross the network unencrypted.

The old addresses `/profiles` and `/profiles/<name>` redirect to the worker
pages.

### API used by the UI

| Request | Scope | Purpose |
|---|---|---|
| `GET /v1/whoami` | any token | Name and scopes of the token |
| `GET /v1/harness-versions` | `runs:read` | Installed harness versions |
| `GET /v1/opencode-models` | `runs:read` | Allowed model IDs for [OpenCode Go and free profiles](docs/logins.md#opencode) |
| `POST /v1/profiles?dryRun=true` | `profiles:write` and `runs:read` | Check a profile before it exists. The body may describe the harness profile and the metadata of logins that come with it. Nothing is saved |
| `POST /v1/harnesses?dryRun=true` | `profiles:write` | Check a harness profile |
| `POST /v1/logins/check` | `logins:write` | Ask GitHub about a token and one repository, with `{"value": "...", "repository": "owner/name"}` |

The GitHub check needs egress from the server to `api.github.com:443`. It sends
only read requests, and it does not save or log the token. It cannot prove
write access, and it cannot check a saved login, because the server cannot read
login Secrets. Without the egress, the check answers `unavailable` and
everything else works.

### Why a run failed

`status.reason` of an `AgentRun` is a short code:

| Code | Meaning |
|---|---|
| `ProfileNotFound`, `PolicyRefused`, `NotApproved` | The run was not admitted |
| `Cancelled` | Someone stopped it |
| `NoCapacity` | It waited too long for a free slot |
| `OutOfTime` | It reached its time limit |
| `NoResult`, `LauncherLost`, `LauncherFailed` | The launcher gave no usable result |
| `HarnessFailed` | The agent program failed |
| `RunCheckFailed`, `SandboxFailed`, `LoginUnavailable` | The launcher could not prepare the run |
| `ModelLoginRejected`, `GitHubAuthFailed` | A login was refused |
| `CloneFailed`, `BranchMismatch` | The repository could not be prepared |
| `SSHHostKeyMismatch` | A machine did not have the pinned host key |

A launcher reports one of the last four rows as `reason` in its termination
message. The controller ignores a value that is not in this list. Without it, a
failure of the agent program is `HarnessFailed`.

The code of the run shares the sandbox with the program that starts it. A
launcher must accept `GitHubAuthFailed`, `CloneFailed` and `BranchMismatch`
only when they come before the agent starts. `ModelLoginRejected` and
`SSHHostKeyMismatch` come after it, so they are a report and not proof.

`status.logins` names the logins that the admitted run uses. The API derives
`lastUsedAt` and `lastFailure` of a login from it.

## Run files

A worker can return files, such as logs and screenshots. The controller gives
each launcher a token for its own run (`--upload-url` of the controller role:
the address of the server inside the cluster, such as
`http://agent-controller:8080`), the launcher uploads the files, and
`get_run`, `wait_run` and `GET /v1/runs/{name}` list them. The feature is off
until both flags are set: `--upload-url` and `--files-dir`.

| Server flag | Default | Meaning |
|---|---|---|
| `--files-dir` | empty (off) | Directory for the files. Mount a volume here. |
| `--files-url` | `--public-url` | Base address of the download links. Without one, files are listed with no link. |
| `--files-max-total` | `8Gi` | Limit of all runs together |
| `--files-ttl` | `168h` | Files of a run are removed after this time |
| `--files-attach-max` | `64Mi` | Limit of the files that one `get_run_files` call returns |

One file has at most 64 MiB. One run has at most 40 files and 256 MiB.

The directory needs a volume:

- Give the server a volume of its own, writable by its user (65532 in the
  image; set `fsGroup: 65532`), larger than `--files-max-total`. Use it for
  nothing else: the server removes old directories in it.
- Run **one replica** per volume, with the Deployment strategy `Recreate`. The
  limits and the link key are in memory, and a second server on the volume
  removes the uploads in progress of the first.
  `RollingUpdate` with `maxSurge: 0` and `maxUnavailable: 1` also runs one Pod
  at a time and can be applied over a Deployment that already has the default
  strategy, but the new Pod can start while the old one still shuts down.

Each file comes with a download link that needs no token. It works for 15
minutes, for that file only, and ends sooner when the run is deleted or the
server restarts; read the run again for a new link. Anyone who has the link can
use it. The files come from the agent and are untrusted: the server always
sends them as an attachment, never as a page. The address of `--files-url` must
be reachable by whoever downloads; over `http` the link and the file are not
encrypted.

The MCP tool `get_run_files` returns files as attachments, for a client that
cannot use a link. It takes `run` and `names` (1 to 10 file names) and needs the
scope `runs:read`. The result is one text with `files` and `skipped`, then one
embedded resource for each entry of `files`. A file that does not exist, or that
does not fit in `--files-attach-max`, is in `skipped` with the reason. The
client must accept an answer that is about a third larger than the files.

The server holds the attachments in memory. It runs one `get_run_files` call at
a time: another call waits up to 30 seconds and then gets a "busy" error. The
caller has 2 minutes to read the answer.

Without `GOMEMLIMIT`, the flag needs about 11 times its value in Pod memory.
`config/default/server.yaml` sets a memory limit of 768Mi and
`GOMEMLIMIT=650MiB` for the default of `64Mi`. If you raise the flag, raise
both.

## Logins

Credentials are `Login` objects. Many profiles and parallel runs can share
one Login. Create and rotate them in the web UI, with the REST API or with
kubectl. See [docs/logins.md](docs/logins.md). If a first run fails, see [docs/first-run.md](docs/first-run.md).

## SSH, git identity, home files and private services

A profile can reach named machines over SSH, commit with its own identity and
signing key, get files in its home, and reach private plain-HTTP services. The owner approves each such profile,
and SSH is off until the policy allows the destinations. Code that the worker
runs can use whatever you give it. See [docs/access.md](docs/access.md).

## Plugin for agents

[`plugins/agent-controller`](plugins/agent-controller/README.md) is a plugin in
the Claude Code plugin format. It connects an agent to the MCP server of your
installation and teaches it to use the tools. This repository is also its
marketplace.

## License

Apache License 2.0. See [LICENSE](LICENSE).
