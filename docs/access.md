# SSH access, git identity, home files and private services

Four optional fields of an `AgentProfile` change what a worker has:

| Field | Gives the worker | Secret part |
|---|---|---|
| `ssh` | SSH to named machines, also for git | an `ssh-key` Login |
| `git` | A commit author and, optionally, commit signing | an `ssh-signing-key` Login |
| `homeFiles` | Files in its home directory, such as tool settings | a `files` Login |
| `services` | Plain HTTP to named private services | none |

A profile without them behaves as before.

## Read this first

**Code that the worker runs can use everything the worker has.** This includes
the code of the repository, its dependencies and the agent itself. It can use
an SSH key for any command the machine accepts, read it, copy it and sign
commits with a signing key. The settings that the launcher writes (`~/.ssh/config`,
the git configuration) are for convenience, not a wall.

What does limit it:

- **The network.** A run reaches only the HTTPS hosts of its egress, the
  `host:port` of its SSH destinations and its private services.
- **The machine.** Use a dedicated key for a restricted user, and limit it in
  [`authorized_keys`](#restrict-the-key-on-the-machine). Never use your own key.
- **Your approval.** A profile with one of the four fields does not run until
  the owner approves what they reviewed. Any later change removes the approval.

Approving such a profile lets **anyone who can start a run of it** use that
access, with any task. Approve it only if that is acceptable.

An agent can copy a key into the memory volume of the profile, where a later
run finds it. Set `memory: disabled` for a profile with a key.

## SSH

### 1. Make a key and pin the host

Make a new key for this use, without a passphrase (a run cannot type one):

```sh
ssh-keygen -t ed25519 -N '' -C agent-runs -f ./agent-key
```

Install `agent-key.pub` on the machine ([restricted](#restrict-the-key-on-the-machine)).

Get the host key of the machine **from the machine itself**, over a session you
already trust, not from the network:

```sh
# On the machine:
cat /etc/ssh/ssh_host_ed25519_key.pub
```

Write it as a `known_hosts` line. The name is `host` for port 22 and
`[host]:port` for another port, with the host written exactly as in the
destination:

```
build.example.com ssh-ed25519 AAAA...
[git.example.com]:2222 ssh-ed25519 AAAA...
```

There is no trust on first use: a run fails to connect to a host whose key is
not pinned. Wildcards, hashed names and certificate authorities are refused.

### 2. Create the Login (owner)

Use the web UI, or the API:

```sh
jq -n --rawfile key ./agent-key --rawfile hosts ./known_hosts \
  '{kind: "ssh-key", destinations: ["ci@build.example.com:22"],
    knownHosts: $hosts, value: $key}' |
curl -X PUT -H "Authorization: Bearer $OWNER_TOKEN" \
  -H 'Content-Type: application/json' --data-binary @- \
  http://localhost:8080/v1/logins/build-box
rm ./agent-key
```

With kubectl, the Secret has the keys `key` and `known_hosts`, and the `Login`
has `spec.kind: ssh-key` and `spec.destinations`. Use `create` and `replace`,
never `apply`: apply copies the value into an annotation of the Secret.

- A destination is exact: `user@host:port`. The host is a full DNS name or an
  IPv4 address. Loopback, link-local, metadata and cluster-internal names are
  refused. IPv6 literals are not supported.
- New destinations need the key and the host keys again, and reset the
  approval of the profiles that use the Login. A rotation of the key does not.
- No MCP tool writes or reads a value. `list_logins` shows destinations.

### 3. Allow the destinations in the policy

SSH is off until the `AgentPolicy` lists each destination:

```yaml
spec:
  ssh:
    destinations:
      - ci@build.example.com:22
```

### 4. Name the Login in a profile and approve it

```yaml
spec:
  ssh: [build-box]
  egress:
    mode: allowlist   # SSH needs allowlist mode
    extraHosts: [github.com:443, api.github.com:443]
  memory: disabled
```

The harness must allow a shell: tool `bash` for nib, `Bash` for Claude Code.

See [Approve a profile](#approve-a-profile).

### In the sandbox

- The key and the pinned host keys are in a memory-backed volume
  (`/agent-secrets`), readable by the agent user only. The key is never in the
  environment, the resolved run, an argument or a log.
- `~/.ssh/config` has one `Host` entry for each destination, with that key
  only, strict host key checking, and no agent, X11 or port forwarding. Other
  hosts are refused.
- Connections go through the run proxy, which accepts exactly the `host:port`
  of each destination, dials only the addresses that the launcher resolved when
  the run started, and requires both ends to speak SSH. The network policy
  opens the same addresses and port to the proxy, and nothing to the worker.
- The launcher clones the repository before the key exists in the sandbox, so
  its own steps never use it.
- A profile can have one destination for each host name.

### Git over SSH

An SSH destination also works for git: allow `git@git.example.com:22`, give the
Login that key, and the worker can run
`git clone git@git.example.com:team/project.git`. The run repository itself is
still cloned over HTTPS with the GitHub login.

## Git identity and signing

```yaml
spec:
  git:
    name: Example Bot
    email: bot@example.com
    signingKey: bot-signing   # optional
```

`name` and `email` are not secret. The API and MCP can set them, and a change
needs a new approval. Without `git`, the launcher keeps its own default.
agent-controller never adds or changes commit trailers.

With `signingKey`, commits and tags are signed with that SSH key
(`gpg.format=ssh`). The Login is of kind `ssh-signing-key`:

```sh
ssh-keygen -t ed25519 -N '' -C bot-signing -f ./signing-key
jq -n --rawfile key ./signing-key '{kind: "ssh-signing-key", value: $key}' |
curl -X PUT -H "Authorization: Bearer $OWNER_TOKEN" \
  -H 'Content-Type: application/json' --data-binary @- \
  http://localhost:8080/v1/logins/bot-signing
rm ./signing-key
```

Add `signing-key.pub` to your forge as a **signing** key. To use one key both
to reach machines and to sign, the owner sets `allowSigning: true` on the
`ssh-key` Login; without it that is refused. Anything the worker runs can sign
with the key, so a signature says "made in this sandbox", not "made by a
person".

## Home files

```yaml
spec:
  homeFiles:
    - path: .config/mytool/config.toml
      mode: "0644"
      content: |
        endpoint = "https://api.example.com"
        token_file = "~/.config/mytool/token"
    - path: .config/mytool/token
      login: mytool-token          # a Login of kind files
  egress:
    mode: allowlist
    extraHosts: [api.example.com:443]
```

The owner creates the secret file, with the content as the value:

```sh
read -rs TOKEN   # paste the token, then press Enter
printf %s "$TOKEN" | jq -Rs '{kind: "files", value: .}' |
curl -X PUT -H "Authorization: Bearer $OWNER_TOKEN" \
  -H 'Content-Type: application/json' --data-binary @- \
  http://localhost:8080/v1/logins/mytool-token
unset TOKEN
```

Rules:

- `path` is relative to the home directory. No absolute path and no `..`.
- `mode` is `0600` by default. A secret file is readable by its owner only.
- Exactly one of `content` and `login`. Inline content is **not secret**: it is
  stored in the profile, its history and the resolved run, and API and MCP
  readers see it. At most 16 KiB each and 64 KiB together, 32 files.
- A secret file is in the memory-backed volume, with a link at `path`.
- A file never widens the network. Add the host to `egress.extraHosts` and to
  the policy. A profile with egress mode `all` can use a `files` Login only
  when the Login has `egressAll: true`.
- The files are written after the launcher cloned the repository, so they do
  not affect its steps.

The launcher and the harnesses manage these paths, so a file cannot be one of
them, below one or above one: `.ssh`, `.gitconfig`, `.config/git`,
`.config/gh`, `.config/nib`, `.config/wiz`, `.nib`, `.nib.yaml`, `.wiz`,
`.wiz.yaml`, `.codex`, `.claude.json`, `.curlrc`, `.wgetrc`, `.config/curlrc` and
`.claude`. Below `.claude` only `CLAUDE.md`, `skills/`, `commands/`, `agents/`
and `rules/` are allowed.

**Some files make something run**, for example a shell startup file, a skill
with hooks, or a tool setting that names a command. agent-controller does not
try to detect them. **Your review of the content is the control.**

## Private services

A run can reach named services on your network over plain HTTP, such as a job
system or a cache. The policy lists what is allowed:

```yaml
spec:
  services:
    - box.example.com:8080
    - 192.0.2.10:80
```

A profile names the ones it needs:

```yaml
spec:
  services: [box.example.com:8080]
  egress:
    mode: allowlist   # services need allowlist mode
```

Rules:

- An entry is exact: `host:port`. The host follows the rules of an
  [SSH destination](#2-create-the-login-owner): a full DNS name or an IPv4
  address. Loopback, link-local, multicast, reserved, metadata and
  cluster-internal names are refused. Private addresses are allowed.
- The policy must list the entry, and a profile has at most 8.
- An entry cannot also be an egress host of the profile, the model endpoint or
  an SSH destination.
- The traffic is **not encrypted**, and agent-controller gives the run no
  credential for the service. Give a token that the service needs with a
  [`files` Login](#home-files).
- The worker can send any request that the service accepts, with any data it
  has. List only services where that is acceptable.

## Approve a profile

A new profile does not run until the owner approves it.

### In the web UI

Open the worker, or the link that an agent gives you
(`/profiles/<name>` redirects to the approval page), and enter the owner token.
The page shows:

- what changed since the last approval;
- everything an approval allows, in words: repository, network, SSH, private
  services, signing, secret files, limits and schedule;
- the prompt, the model setup and each home file with its content (secret files
  by name only).

**Approve this version** approves exactly what the page shows. If the profile or
a login changed while you were reading, nothing is approved and the page asks
you to read again. Only a token with `profiles:validate` can approve.

An agent may have written any text on the page. It is shown as plain text.
Invisible and layout characters are shown as their code point in a marked box,
and letters outside ASCII are underlined, so that one letter cannot pass for
another unnoticed.

The MCP tools `get_profile`, `list_profiles`, `create_profile` and
`update_profile` return `reviewURL`, the link to the page of that profile. Start
the server with `--public-url=https://agent-controller.example.com` to make it a
full address; without the flag it is the path only. Check the address of a link
before you type your token into a page.

For a profile with `ssh`, `git`, `homeFiles` or `services`, **any change removes the
approval**: see [What removes an approval](#what-removes-an-approval).

### With the API

A profile with `ssh`, `git`, `homeFiles` or `services` needs the digest of a
review. The
review shows the whole profile with the content of each inline file, and the
Logins with their destinations, never a value:

```sh
curl -s -H "Authorization: Bearer $OWNER_TOKEN" \
  http://localhost:8080/v1/profiles/my-profile/review | tee review.json | jq .
jq '{digest}' review.json |
  curl -X POST -H "Authorization: Bearer $OWNER_TOKEN" --data-binary @- \
    http://localhost:8080/v1/profiles/my-profile/validate
```

The digest ties the approval to what you read: if anything changed in between,
the server refuses and you review again.

### What removes an approval

For a profile with `ssh`, `git`, `homeFiles` or `services`, an approval holds for exactly
the version that the owner reviewed. It is lost on any change of:

- the profile: prompt, budget, schedule (also suspending or resuming it),
  resources, parallel runs, memory, repository, logins, egress, home files,
  private services;
- its harness profile: harness, version, model, endpoint, login or settings;
- a Login it uses: its kind, destinations, `allowSigning` or `egressAll`, or
  the Login deleted and created again. A rotation of the value keeps it.

The controller checks this each time it starts a run, so a direct edit of an
object counts too. An edit that is exactly reverted gives the approved version
again.

For a profile without the four fields, only the repository, GitHub login,
egress and harness settings other than the model remove the approval.

An approval does not limit the **task** of a run: anyone with `runs:write` can
add any task to the approved prompt. It also does not fix the content of the
repository or of the memory volume.

## Restrict the key on the machine

Make a user for the runs, with only the rights the work needs and no `sudo`.
Then limit the key in that user's `~/.ssh/authorized_keys`:

```
restrict,from="203.0.113.7",expiry-time="20300101" ssh-ed25519 AAAA... agent-runs
```

- `restrict` turns off port, agent and X11 forwarding and the terminal, and any
  such option that OpenSSH adds later.
- `from=` accepts the key only from the address that your cluster uses to reach
  the machine.
- `expiry-time=` ends the key on a date.
- `command="/usr/local/bin/agent-job"` runs only that program, whatever the
  worker asks for. The request is in `$SSH_ORIGINAL_COMMAND`; treat it as
  untrusted input. This is the strongest limit.
- For git only: `restrict,command="git-shell -c \"$SSH_ORIGINAL_COMMAND\""`.

Without `command=`, the worker can run anything that the user can run, and
that user's files and network are its reach. `restrict` does not stop the
machine from connecting elsewhere.

## Long jobs

A session ends at its time budget. Do not keep it open to wait for a long job.
Start the job on the machine so that it survives the session, record how to
check it, and end:

```sh
ssh ci@build.example.com 'mkdir -p ~/jobs/build-42 && cd ~/jobs/build-42 &&
  { nohup sh -c "make release > log 2>&1; echo \$? > status" > /dev/null 2>&1 < /dev/null & }'
```

The braces matter: without them the shell puts the whole `&&` chain in the
background, and `ssh` waits for the job because the chain still holds its
output.

Print the job directory and the check command at the end of the run. A later
run reads `status` and `log`. A job system (systemd user units, a queue) works
the same way: submit, record the job ID, end.

## Redaction and its limits

The launcher replaces the values it gave the run with `[REDACTED]` in the run
log: whole values, their lines and long words. The API also replaces text that
looks like a private key. Neither finds a value that is encoded, split or
transformed, and neither covers what the worker writes elsewhere (a commit, a
pull request, a file on a machine, the memory volume).

## What the launcher must do

Update the launcher and apply the new CRDs before you use these fields. A run
that has one of them has `kind: ResolvedRunWithAccess` instead of
`ResolvedRun`, so an old launcher refuses it. With old CRDs the API server
removes the fields: check the profile after you create it. The resolved run has
these optional keys, with Login names only, never a secret value:

```json
{
  "ssh": [{"name": "build-box", "destinations": ["ci@build.example.com:22"]}],
  "git": {"name": "Example Bot", "email": "bot@example.com",
          "signingKey": {"name": "bot-signing", "kind": "ssh-signing-key"}},
  "homeFiles": [{"path": ".toolrc", "mode": "0600", "content": "..."},
                {"path": ".tool-token", "mode": "0600", "login": "mytool-token"}],
  "services": ["192.0.2.10:80", "box.example.com:8080"]
}
```

A launcher must check them again against the policy and the Logins before it
reads a Secret, and do what [In the sandbox](#in-the-sandbox) and
[Home files](#home-files) say. For `services`, it must resolve each host once,
refuse an address that the rules of [Private services](#private-services) or
the cluster forbid, and open only those addresses and ports to the run proxy.
