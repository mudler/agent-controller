# agent-controller plugin

A plugin in the Claude Code plugin format for people who run their own
agent-controller server. It adds:

- an MCP server entry, `agent-controller`, for the `/mcp` endpoint of your
  server (Streamable HTTP, bearer token);
- a skill, `agent-controller:agent-runs`, that teaches an agent to use the
  tools.

The plugin runs no code on your machine.

## Before you start

1. The server must be reachable from the program that uses the plugin. Use
   `https`: the token is sent with every request.
2. Make a token for the agent:

   ```sh
   agent-controller token new --name assistant --scopes runs:read,runs:write,profiles:write
   ```

   The command prints the token and an entry for `tokens.json`. Add the entry
   to the `tokens.json` key of the Secret `agent-controller-tokens` in the
   agents namespace. The server reads the Secret again within 30 seconds.

   Leave out `profiles:write` if the agent must only run existing profiles.
   Never give an agent `profiles:validate` or `logins:write`.

## Claude Code

```sh
claude plugin marketplace add mudler/agent-controller
claude plugin install agent-controller@agent-controller
```

Claude Code asks for the two settings when you enable the plugin (in a session,
`/plugin`):

| Setting | Value |
|---|---|
| `address` | The base address of the server, for example `https://agent-controller.example.com`. No `/mcp`, no final slash. |
| `token` | The token from above. It is stored as a secret. |

## LocalAI

Add the marketplace `mudler/agent-controller` and install the plugin on the
Plugins tab (see
[Plugins](https://localai.io/features/plugins/)). Use the repository form, not
the URL of the `marketplace.json` file: the plugin has a relative source.

**On LocalAI master** (not yet in a release; the last release is 5.2.0), LocalAI
asks for the two settings after you install or turn on the plugin, as Claude
Code does. Enter the `address` and the `token` from above.

- LocalAI keeps the token sealed for each person.
- LocalAI shows the address that the connector connects to.
- A private or LAN address needs an administrator to allow private connector
  addresses. Until then, the connector does not reach the server.

**LocalAI releases up to 5.2.0** do not fill the settings into the MCP server
entry. The plugin gives you the skill, but its MCP server gets no connector
("needs settings"). Add the server yourself as a connector:

1. Open **Connections**, then **MCP servers**, then **New connector**.
2. Choose a remote server. Name: `agent-controller`. Address:
   `https://agent-controller.example.com/mcp`, with your own host and with
   `/mcp`.
3. Under **Sign-in**, paste the token as the bearer token.
4. **Save and test**, then turn it on.

A saved agent must also name the connector, and must have the plugin in its
`plugins` list to get the skill.

LocalAI connectors reach only public addresses by default. For a server on a
private network, an administrator must turn on `mcp_connectors_allow_private`.
See
[MCP servers](https://localai.io/features/chats-connectors/mcp-servers/).

## Other MCP clients

Any client of Streamable HTTP MCP can use the server: the address is
`<server>/mcp` and the header is `Authorization: Bearer <token>`.

## Approvals

A profile that the agent creates, or changes in a way that widens its access,
does not run until the owner approves it. For a profile with SSH, git identity
or home files, every change needs a new approval. The agent hands the owner the review
link (`/profiles/<name>`), where they read the profile and approve it with the
owner token. Without SSH, git identity or home files, the API also works
directly:

```sh
curl -X POST -H "Authorization: Bearer $OWNER_TOKEN" \
  https://agent-controller.example.com/v1/profiles/<name>/validate
```
