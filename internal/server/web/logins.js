// Logins: the saved secrets, kind-first forms, rotation and deletion.

import { api, path } from "./api.js";
import { h, icon, inline, quoted } from "./dom.js";
import { ago, ANTHROPIC, modelAddress, hostOf, KINDS, loginHealth, usersOf, freeName, validSlug } from "./model.js";
import { button, buttonLink, callout, card, checkbox, chip, dialog, empty, errorText, field, header, input, link, nav, radio, route, table, textarea } from "./ui.js";
import { githubCheck, MORE_PERMISSIONS, PERMISSIONS, valueInput } from "./secrets.js";

const NAME = /^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$/;

function usedFor(login, data) {
  switch (login.kind) {
    case "github-token": {
      const repos = login.repos || [];
      if (repos.includes("*")) {
        return "all repositories (*)";
      }
      return repos.map((r) => (r.endsWith("/*") ? "every " + r.slice(0, -2) + " repository (" + r + ")" : r)).join(", ") || "no repository";
    }
    case "ssh-key":
      return (login.destinations || []).join(", ") + (login.allowSigning ? ", also signs commits" : "");
    case "ssh-signing-key":
      return "signing commits and tags";
    case "claude-setup-token":
      return "Claude, " + hostOf(ANTHROPIC) + " only";
    case "codex-credentials":
      return "ChatGPT with Codex or OpenCode";
    case "claude-credentials":
      return "Claude Code";
    case "model-api-key": {
      const hosts = [...data.harnesses.values()].filter((x) => x.spec.login === login.name).map((x) => hostOf(modelAddress(x.spec)));
      return [...new Set(hosts)].join(", ") || "a model server";
    }
    default:
      return "one file in a worker’s home";
  }
}

// keptFields are the settings a rotation must send again, so it changes only
// the value.
function keptFields(login) {
  const body = { kind: login.kind, description: login.description || "" };
  if (login.kind === "github-token") {
    body.repos = login.repos || [];
  }
  if (login.kind === "github-token" || login.kind === "files") {
    body.egressAll = Boolean(login.egressAll);
  }
  if (login.kind === "ssh-key") {
    body.destinations = login.destinations || [];
    body.allowSigning = Boolean(login.allowSigning);
  }
  return body;
}

function rotateDialog(login, data) {
  const users = usersOf(login.name, data);
  const health = loginHealth(login, users);
  const value = valueInput(login.kind, { label: "New value" });
  const repo = (login.repos || []).find((r) => validSlug(r)) || (users.length ? (data.workers.find((w) => w.name === users[0]).spec.repos[0] || {}).slug : "");
  const check = login.kind === "github-token" ? githubCheck(value.text, () => repo || "") : null;
  const hosts = login.kind === "ssh-key" ? textarea({ rows: 3, class: "mono" }) : null;
  const message = h("div");
  dialog("Rotate “" + login.name + "”", h("div", null,
    h("p", { class: "muted small" }, KINDS[login.kind].label + " · " + (users.length ? "used by " + users.join(", ") : "not in use") +
      (["expired", "rejected", "expiring"].includes(health.key) ? " · " + health.text.toLowerCase() : "")),
    value.node,
    hosts && field("Host key of each machine", hosts, "Needed with every new key: the pinned ones cannot be read back. Copy them from the machines over a session you trust."),
    check && repo && check.node,
    h("p", { class: "small" }, "Workers keep their approval. Runs already going keep the old value; new runs get the new one."),
    login.kind === "claude-credentials" && callout("info", "info", h("strong", null, "Better: use a Claude subscription token."),
      " It lasts about a year instead of days. ", link("/add-login/claude-setup-token", null, "Add one"), ", then choose it in the worker’s model setup."),
    message),
  (close) => {
    const save = button("Save new value", {
      kind: "primary",
      onPress: async () => {
        message.replaceChildren();
        const body = { ...keptFields(login) };
        if (!value.has()) {
          message.replaceChildren(errorText(new Error("Give the new value first.")));
          return;
        }
        if (hosts) {
          if (!hosts.value.trim()) {
            message.replaceChildren(errorText(new Error("Paste the host keys too.")));
            return;
          }
          body.knownHosts = hosts.value;
        }
        const checked = check && check.result();
        if (checked && checked.expiresAt) {
          body.expiresAt = checked.expiresAt;
        }
        save.disabled = true;
        try {
          Object.assign(body, await value.read());
          await api("PUT", path("logins", login.name), body);
          value.clear();
          close();
          nav.go("/logins", true);
        } catch (err) {
          save.disabled = false;
          message.replaceChildren(errorText(err));
        }
      },
    });
    return [button("Cancel", {
      onPress: () => {
        close();
        nav.go("/logins", true);
      },
    }), save];
  });
}

function deleteDialog(login, data) {
  const users = usersOf(login.name, data);
  const message = h("div");
  dialog("Delete “" + login.name + "”?", h("div", null,
    users.length ? [
      h("p", null, users.length + (users.length === 1 ? " worker uses it: " : " workers use it: "), users.map((u, i) => [i > 0 && ", ", h("strong", null, u)]),
        ". " + (users.length === 1 ? "It stops" : "They stop") + " running at once. " + (login.kind === "github-token"
          ? "If you add a login with the same name later, you must approve " + (users.length === 1 ? "it" : "them") + " again."
          : "A login added later with the same name is used again, not always after a new approval.")),
      h("p", { class: "muted" }, "To change the value only, rotate it instead. That keeps the approvals."),
    ] : h("p", null, "No worker uses it. Its value is removed and cannot be recovered."),
    message),
  (close) => [
    users.length ? button("Rotate instead", {
      onPress: () => {
        close();
        rotateDialog(login, data);
      },
    }) : button("Cancel", { onPress: close }),
    button("Delete login", {
      kind: "danger", onPress: async () => {
        try {
          await api("DELETE", path("logins", login.name));
          close();
          nav.reload();
        } catch (err) {
          message.replaceChildren(errorText(err));
        }
      },
    }),
  ]);
}

export async function loginsView(ctx) {
  const data = await ctx.data();
  const owner = ctx.can("logins:write");
  const add = owner ? buttonLink("Add a login", "/add-login", { kind: "primary", iconName: "plus" })
    : button("Add a login", { disabled: true, iconName: "plus", title: "Needs the owner token" });
  const rows = data.logins.map((login) => {
    const users = usersOf(login.name, data);
    const health = loginHealth(login, users);
    const blocked = (u) => (data.states.get(u).key === "blocked" ? u + " (blocked)" : u);
    return [
      h("div", { class: "cell-main" }, h("strong", null, login.name), h("span", { class: "muted small" }, (KINDS[login.kind] || {}).label || login.kind),
        login.description && h("span", { class: "muted tiny" }, inline(login.description))),
      h("span", { class: "small" }, login.kind === "files" ? usedFor(login, data) : inline(usedFor(login, data))),
      h("span", { class: "small" }, users.length ? users.map((u, i) => [i > 0 && ", ", link(route("workers", u), null, blocked(u))]) : "nothing"),
      h("span", { class: "small" }, login.rotatedAt ? ago(login.rotatedAt) : "never"),
      chip(health.tone, null, health.text),
      h("div", { class: "row end nowrap" },
        button("Rotate", { size: "sm", disabled: !owner, onPress: () => rotateDialog(login, data) }),
        owner && h("button", { type: "button", class: "icon-button", "aria-label": "Delete " + login.name, title: "Delete", on: { click: () => deleteDialog(login, data) } }, icon("x"))),
    ];
  });
  const page = h("div", { class: "page", "data-title": "Logins" },
    header("Logins", { sub: "Secrets your workers use. After you save a value, nobody can read it back: not this page, the API or an agent.", actions: add }),
    !owner && callout("info", "lock", h("strong", null, "You are signed in with the token “" + ctx.me.name + "”."),
      " It cannot add logins or approve. Sign in with the owner token to do that. ", button("Switch token", { size: "sm", onPress: ctx.signOut })),
    data.logins.length ? [
      card({ class: "flush" }, table(["Login", "For", "Used by", "Saved", "Health", ""], rows, "stack")),
      h("p", { class: "muted small" }, "Health comes from the runs that used each login, and from the expiry when it is known."),
    ] : empty("key", "No logins yet",
      "Logins hold the secrets workers use: a GitHub token, a model key. The easiest way to add them is to add a worker; it asks for exactly what it needs.",
      owner && buttonLink("Add a worker", "/add-worker", { kind: "primary" }), owner && buttonLink("Add a login only", "/add-login")));
  const rotate = ctx.query.get("rotate");
  if (rotate && owner && data.login.has(rotate)) {
    // After the page is on screen.
    window.setTimeout(() => ctx.current() && rotateDialog(data.login.get(rotate), data), 0);
  }
  return page;
}

function kindPicker() {
  let picked = "github-token";
  const groups = ["Code", "Models", "Files"].map((group) => [
    h("h2", { class: "caps" }, group),
    h("div", { class: "kind-grid" }, Object.entries(KINDS).filter(([, k]) => k.group === group).map(([key, k]) =>
      h("label", { class: "kind" },
        h("input", { type: "radio", name: "kind", value: key, checked: key === picked, on: { change: () => (picked = key) } }),
        h("span", null, h("strong", null, k.label), h("span", { class: "muted small" }, k.about))))),
  ]);
  return h("div", { class: "page", "data-title": "Add a login" },
    header("Add a login", { crumbs: [["Logins", "/logins"], ["Add"]], sub: "What kind of secret is it? You only see the fields for that kind.", actions: buttonLink("Cancel", "/logins", { kind: "quiet" }) }),
    card(null, groups),
    h("div", { class: "row end" }, button("Continue", { kind: "primary", after: "arrow", onPress: () => nav.go(route("add-login", picked)) })));
}

function lines(text) {
  return text.split(/[\s,]+/).map((s) => s.trim()).filter(Boolean);
}

export async function addLoginView(ctx) {
  const [kind] = ctx.params;
  if (!ctx.can("logins:write")) {
    return h("div", { class: "page" }, header("Add a login"), callout("info", "lock", "Adding a login needs the owner token."));
  }
  if (!kind || !Object.hasOwn(KINDS, kind)) {
    return kindPicker();
  }
  const data = await ctx.data();
  const info = KINDS[kind];
  const taken = new Set(data.logins.map((l) => l.name));
  const base = { "github-token": "github", "ssh-key": "ssh-key", "ssh-signing-key": "ssh-signing-key", "claude-setup-token": "claude-subscription",
    "claude-credentials": "claude-file", "codex-credentials": "codex-file", "model-api-key": "model-key", files: "secret-file" }[kind];
  const name = input({ value: freeName(base, taken) });
  const note = input({ maxlength: 512, placeholder: "Optional" });
  const value = valueInput(kind);
  const message = h("div");
  let scope = "some";
  let egressAll = false;
  let signing = false;
  const fields = [];
  let repos = null;
  let owner = null;
  let check = null;
  let destinations = null;
  let hosts = null;

  if (kind === "github-token") {
    repos = input({ placeholder: "owner/name, one or more", "aria-label": "Repositories" });
    owner = input({ placeholder: "owner", "aria-label": "Owner" });
    const checkRepo = input({ placeholder: "owner/name" });
    const checkField = field("Repository to check", checkRepo);
    checkField.hidden = true;
    const pick = (v) => {
      scope = v;
      checkField.hidden = v === "some";
    };
    check = githubCheck(value.text, () => (scope === "some" ? lines(repos.value)[0] || "" : checkRepo.value));
    fields.push(
      value.node,
      disclosureTable(),
      h("fieldset", null, h("legend", null, "May be used for"),
        radio("scope", "some", true, "Some repositories", null, pick), repos,
        radio("scope", "owner", false, "Every repository of one owner", null, pick), h("div", { class: "suffix" }, owner, h("span", null, "/*")),
        radio("scope", "all", false, "All repositories (*)", "Only the token’s own GitHub permissions limit it.", pick)),
      checkbox(false, "Also for workers with open internet access", "Off: workers that may reach any address cannot use this token.", (v) => (egressAll = v)),
      checkField, check.node);
  } else if (kind === "ssh-key") {
    const allowed = (data.policy && data.policy.ssh && data.policy.ssh.destinations) || [];
    destinations = textarea({ rows: 2, placeholder: "user@host:port, one per line" });
    hosts = textarea({ rows: 3, class: "mono", placeholder: "[host]:port ssh-ed25519 AAAA…" });
    fields.push(
      field("Destinations", destinations, ["Exact user@host:port. ", allowed.length ? ["The policy allows: ", inline(allowed.join(", ")), "."] : "The policy allows none yet."]),
      value.node,
      field("Host key of each machine", hosts, "Copy it from the machine itself (cat /etc/ssh/ssh_host_ed25519_key.pub) over a session you trust, not from the network."),
      checkbox(false, "Also allow signing commits with this key", null, (v) => (signing = v)),
      callout("warn", "warning", h("strong", null, "A worker with this key can run any command the machine allows for that user."), " Restrict the key in authorized_keys on the machine."));
  } else {
    fields.push(value.node);
    if (kind === "files") {
      fields.push(checkbox(false, "Also for workers with open internet access", "Off: workers that may reach any address cannot use this file.", (v) => (egressAll = v)));
    }
  }

  const save = button("Save", {
    kind: "primary",
    onPress: async () => {
      message.replaceChildren();
      const fail = (text) => message.replaceChildren(errorText(new Error(text)));
      const id = name.value.trim();
      if (!NAME.test(id)) {
        return fail("The name takes small letters, digits, dots and dashes.");
      }
      // Saving over a name would replace that login.
      if (taken.has(id)) {
        return fail("A login named " + id + " already exists. Rotate it, or choose another name.");
      }
      if (!value.has()) {
        return fail("Give the value first.");
      }
      const body = { kind, description: note.value.trim() };
      if (kind === "github-token") {
        body.repos = scope === "all" ? ["*"] : scope === "owner" ? [owner.value.trim() + "/*"] : lines(repos.value);
        if (!body.repos.length || (scope === "owner" && !owner.value.trim())) {
          return fail("Say which repositories the token may be used for.");
        }
        const checked = check.result();
        if (checked && checked.expiresAt) {
          body.expiresAt = checked.expiresAt;
        }
      }
      if (kind === "github-token" || kind === "files") {
        body.egressAll = egressAll;
      }
      if (kind === "ssh-key") {
        body.destinations = lines(destinations.value);
        body.allowSigning = signing;
        body.knownHosts = hosts.value;
      }
      save.disabled = true;
      try {
        Object.assign(body, await value.read());
        await api("PUT", path("logins", id), body);
        value.clear();
        nav.go("/logins");
      } catch (err) {
        save.disabled = false;
        message.replaceChildren(errorText(err));
      }
    },
  });

  return h("div", { class: "page", "data-title": info.label },
    header(info.label, { crumbs: [["Logins", "/logins"], ["Add", "/add-login"], [info.label]], actions: buttonLink("Cancel", "/logins", { kind: "quiet" }) }),
    card({ class: "narrow" }, field("Name", name, "Workers refer to it by this name."), fields, field("Note", note), message),
    h("div", { class: "row end narrow" }, buttonLink("Back", "/add-login"), save));
}

function disclosureTable() {
  return h("details", { class: "permissions-help" }, h("summary", null, "Which permissions to give the token"),
    table(["Permission", "Access", "Why"], PERMISSIONS.map(([a, b, c]) => [h("strong", null, a), b, h("span", { class: "muted" }, c)])),
    h("p", { class: "hint" }, MORE_PERMISSIONS));
}

