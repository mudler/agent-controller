# First run and troubleshooting

This page lists what must be true before the first job runs, and what each
failure means. These are the problems that stop a first run, in the order you
meet them.

## Checklist

1. **A Login for GitHub** (`github-token`) that can read the repository. Test
   it in the UI before you save it.
2. **A Login for the model** ([Codex](logins.md#codex) `codex-credentials`,
   `claude-credentials`, `claude-setup-token` or
   `model-api-key`).
3. **A model setup** (`HarnessProfile`) that uses the model Login. For Claude
   Code it must allow the tools a job needs (see
   [Tools of an unattended run](#tools-of-an-unattended-run)).
4. **A worker** (`AgentProfile`) with a repository, the GitHub Login and the
   model setup.
5. **The owner approves the worker.** Nothing runs before this, and it is
   needed again after some edits (see [What resets approval](#what-resets-approval)).
6. **The policy allows what the worker asks for**: the model address, the egress
   hosts, and SSH destinations if the worker has an SSH key.

## What resets approval

The owner approves a worker once. These edits cancel that approval, and every
run is then refused with "profile ... is not validated by the owner" until the
owner approves again:

- Any edit of the worker's repository, GitHub login, egress or model setup. For
  a worker with SSH, a git identity or home files, every edit.
- Any edit of the model setup it uses: harness, version, endpoint, Login or
  `config`. Changing only the model name does not reset it.

A refused run starts nothing and changes nothing. The run page names the
cause and links to the approval page. Jobs that other tools start, for example
from a board, are refused the same way.

After you edit a model setup, approve again every worker that uses it.

## Runs at the same time

A worker has a number for how many of its runs may go at once. Set it on the
worker's Settings tab (field "Runs at the same time", API field
`spec.maxParallel`). It starts at 1. Extra runs wait for a free slot and start
by themselves, oldest first. The worker's Runs tab shows, for example,
"2 of 2 running, 1 waiting".

Two numbers in the policy cap every worker. The policy is kept in Git, so the
Policy page only shows them. To change one, edit the `AgentPolicy` and apply it:

- `limits.maxParallelPerProfile`: the most runs at once for one worker. A
  worker cannot be set above it. A worker that is already above it cannot run
  until you lower it or raise the policy.
- `limits.globalSlots`: the most runs at once for all workers together. Runs
  over it wait for a free slot.

The wizard asks for the number under "Limits", and shows what the policy allows.

A limit is not a permission. Changing the number does not reset the approval of
a worker without SSH, a git identity or home files. A worker with that access is
approved as exactly one version, so any edit, this one too, needs a new
approval. The Settings tab says which of the two applies before you save.

## Run failures and their causes

| Reason on the run | What it means | What to do |
|---|---|---|
| `NotApproved` | The worker is not approved, or an edit reset it. | Open the worker and approve it. |
| `GitHubAuthFailed` | GitHub answered 401 to the token. | Rotate the `github-token` Login. |
| `CloneFailed` | The launcher could not read the repository or clone it. The reason is the same for every failure other than a 401, and git's own message is not shown. | See [CloneFailed](#clonefailed). |
| `BranchMismatch` | The default branch of the repository is not the branch of the worker. | Change the branch in the worker. |
| `ModelLoginRejected` | The model refused the credential. | Rotate the model Login. For Codex, import a fresh sign-in into the same Login. |
| `SSHHostKeyMismatch` | The server key does not match the pinned `known_hosts`. | Check the Login before you trust a new key. |

### CloneFailed

Check these in order:

1. **Whitespace in the token.** The server trims the space, tab and line
   breaks around a `github-token`, `model-api-key` or `claude-setup-token`
   value when you save it, and it rejects a value with a space or a line break
   inside. A token saved by an older version, or written with kubectl, can
   still have a trailing newline: save it again, and use `printf %s "$TOKEN"`
   instead of `echo`.
2. **Access to the repository.** The token must see the repository. A
   fine-grained token needs the repository selected and "Contents: read".
3. **The branch exists** and is the default branch of the repository.
4. **Egress.** The worker must allow `github.com:443` and `api.github.com:443`,
   and the policy must list them too.

A run that fails this early leaves no sandbox: the pods are removed in a few
seconds. To look inside, start a probe run and open a shell in the sandbox
while it waits for the harness.

## Tools of an unattended run

Nobody is there to answer a permission prompt in a job. Claude Code then
refuses every shell command ("held for approval") and the job ends with
nothing done. List the tools in the model setup:

```yaml
spec:
  harness: claude-code
  config:
    tools: [Bash, Read, Edit, Write, Glob, Grep, WebFetch]
```

`Bash` lets the agent run any shell command inside its sandbox. The sandbox
limits what that can reach (egress, the logins you gave the worker). Narrow the
list if a job needs less.

## Plain HTTP model endpoints

A model on plain HTTP (for example a local server) is refused unless the policy
sets `allowInsecureEndpoints: true` and lists the endpoint. The worker's egress
must also list the host and port.

## Login values

- Save a secret with no space or newline at either end.
- The API never returns a value. To check a stored value, rotate it, or run a
  job that uses it.
- A copy of the Claude login file must not include the refresh token. Worker
  code can read the Login, and a refresh by a worker could sign the owner out.
