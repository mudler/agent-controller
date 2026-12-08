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
  (`/mcp`) and the owner pages for logins (`/logins`) and profile approval
  (`/profiles`). Set `--public-url` to the address people use, so that MCP
  tools return full review links.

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
servers without TLS (e.g. a local LocalAI at `http://192.168.68.227:31583`),
set `allowInsecureEndpoints: true` on the `default` AgentPolicy:

```yaml
apiVersion: agents.mudler.dev/v1alpha1
kind: AgentPolicy
metadata:
  name: default
spec:
  allowInsecureEndpoints: true
  modelEndpoints:
    - http://192.168.68.227:31583
  egress:
    hosts:
      - 192.168.68.227:31583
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

## Logins

Credentials are `Login` objects. Many profiles and parallel runs can share
one Login. Create and rotate them with the Logins page, the REST API or
kubectl. See [docs/logins.md](docs/logins.md).

## SSH, git identity and home files

A profile can reach named machines over SSH, commit with its own identity and
signing key, and get files in its home. The owner approves each such profile,
and SSH is off until the policy allows the destinations. Code that the worker
runs can use whatever you give it. See [docs/access.md](docs/access.md).

## Plugin for agents

[`plugins/agent-controller`](plugins/agent-controller/README.md) is a plugin in
the Claude Code plugin format. It connects an agent to the MCP server of your
installation and teaches it to use the tools. This repository is also its
marketplace.

## License

Apache License 2.0. See [LICENSE](LICENSE).
