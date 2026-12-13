// Add a worker in four steps. Nothing is created before the last one.

import { api, path } from "./api.js";
import { block, h, icon, inline, quoted } from "./dom.js";
import { ago, ANTHROPIC, CHATGPT, OPENCODE, PROVIDERS, modelAddress, cronText, freeName, GITHUB_HOSTS, hostOf, modelName, NAME, parallelError, parallelHelp, persistence, plural, policyLines, usersOf, loginHealth, validSlug } from "./model.js";
import { button, buttonLink, callout, card, checkbox, chip, copyable, counter, definitions, disclosure, errorText, field, header, input, nav, radio, route, secret, select, table, textarea } from "./ui.js";
import { githubCheck, MORE_PERMISSIONS, PERMISSIONS, valueInput } from "./secrets.js";
import { modelSetup, permissions, scheduleFields, startRun } from "./workers.js";

const CLAUDE_TOOLS = ["Bash", "Read", "Write", "Edit", "Glob", "Grep"];
const STEPS = ["Repository and GitHub", "Model", "What it does", "Review and approve"];
const CLAUDE_MODELS = [["sonnet", "Sonnet: balanced, the default"], ["opus", "Opus: the most capable"], ["haiku", "Haiku: fast and light"]];

export function newDraft() {
  return {
    step: 0,
    repos: [],
    // GitHub access. login is a saved one, or "" for a new token.
    github: { login: null, token: "", scope: "only", name: "", note: "", check: null },
    // Model login is a saved name, or "" for a new login.
    model: { kind: "claude", login: null, token: "", file: null, claudeModel: "sonnet", codexVersion: "", provider: "", address: "", name: "", key: "" },
    prompt: null,
    names: {},
    network: { open: false, hosts: "" },
    ssh: { destinations: "", login: null, key: null, knownHosts: "", sign: false },
    git: { name: "", email: "" },
    files: [],
    schedule: null,
    limits: { minutes: 45, steps: 200, parallel: 1, cpu: "2", memory: "4Gi", workspace: "10Gi", tmp: "2Gi", remember: true },
    // What this wizard has made. A second try updates these with the answers
    // as they are then, instead of making them again.
    made: { logins: new Set(), harnesses: new Set(), profiles: new Set() },
    done: null,
  };
}

const words = (text) => text.split(/[\s,]+/).map((s) => s.trim()).filter(Boolean);

const allows = (login, repo) => (login.repos || []).some((p) => p === "*" || p === repo || p === repo.split("/")[0] + "/*");

const covering = (draft, data) => data.logins.filter((l) => l.kind === "github-token" && !draft.made.logins.has(l.name) &&
  draft.repos.length > 0 && draft.repos.every((r) => allows(l, r.slug)));

const owners = (draft) => [...new Set(draft.repos.map((r) => r.slug.split("/")[0]))];

const hasSSH = (draft) => words(draft.ssh.destinations).length > 0;

const defaultPrompt = (draft) => {
  const one = draft.repos.length === 1;
  return "You work on " + (one ? draft.repos[0].slug : "the repository you are given") +
    ". Make small, focused changes. Run the tests before you push. Open a pull request for every change and never push to " +
    (one ? draft.repos[0].branch || "main" : "the default branch") + ".";
};

const promptOf = (draft) => (draft.prompt === null ? defaultPrompt(draft) : draft.prompt);

function nameOf(draft, data, repo) {
  if (draft.names[repo.slug] === undefined) {
    const taken = new Set([...data.workers.map((w) => w.name), ...Object.values(draft.names)]);
    draft.names[repo.slug] = freeName(repo.slug.split("/")[1], taken);
  }
  return draft.names[repo.slug];
}

const githubName = (draft, data) => draft.github.login || draft.github.name ||
  (draft.github.name = freeName("github-" + (owners(draft)[0] || "token"), new Set(data.logins.map((l) => l.name))));

const program = (kind) => ({ opencode: "opencode", own: "nib", claude: "claude-code", codex: "codex", "codex-key": "codex" })[kind];

function modelSpec(m, versions) {
  const harness = program(m.kind);
  if (harness === "opencode") {
    const spec = { harness, version: "1.19.6", model: m.name.trim(), config: { provider: m.provider } };
    if (!PROVIDERS[m.provider]?.address) {
      spec.endpoint = m.address.trim();
    }
    return spec;
  }
  const version = (harness === "codex" && m.codexVersion) || (versions[harness] || [])[0] || "";
  if (m.kind === "claude") {
    return { harness, version, model: m.claudeModel, endpoint: ANTHROPIC, config: { tools: CLAUDE_TOOLS } };
  }
  const spec = { harness, version, model: m.name.trim() };
  if (m.kind !== "codex") {
    spec.endpoint = m.address.trim();
  }
  return spec;
}

// plan is everything the answers would create, as the API would receive it.
export function plan(draft, data, versions) {
  const logins = [];
  const taken = new Set(data.logins.map((l) => l.name).filter((n) => !draft.made.logins.has(n)));
  const github = githubName(draft, data);
  if (!draft.github.login) {
    const scope = draft.github.scope === "all" ? ["*"] : draft.github.scope === "owner" ? [owners(draft)[0] + "/*"] : draft.repos.map((r) => r.slug);
    const body = { kind: "github-token", repos: scope, egressAll: draft.network.open, description: draft.github.note, value: draft.github.token.trim() };
    const checked = draft.github.check;
    if (checked && checked.token === body.value && checked.result.expiresAt) {
      body.expiresAt = checked.result.expiresAt;
    }
    logins.push({ name: github, body });
  }

  const m = draft.model;
  let modelLogin = m.kind === "opencode" && m.provider === "free" ? "" : m.login;
  if (!modelLogin && m.kind !== "opencode") {
    if (m.kind === "codex") {
      modelLogin = freeName("codex-file", taken);
      logins.push({ name: modelLogin, body: { kind: "codex-credentials", valueBase64: m.file.base64 } });
    } else if (m.kind === "claude") {
      modelLogin = freeName(m.file ? "claude-file" : "claude-subscription", taken);
      logins.push({ name: modelLogin, body: m.file ? { kind: "claude-credentials", valueBase64: m.file.base64 } : { kind: "claude-setup-token", value: m.token.trim() } });
    } else {
      modelLogin = freeName("model-" + hostOf(m.address.trim()).split(":")[0], taken);
      logins.push({ name: modelLogin, body: { kind: "model-api-key", value: m.key.trim() } });
    }
  }
  const harness = modelSpec(m, versions);
  if (modelLogin) {
    harness.login = modelLogin;
  }

  const ssh = [];
  const destinations = words(draft.ssh.destinations);
  if (destinations.length) {
    let key = draft.ssh.login;
    if (!key) {
      key = freeName("ssh-" + (destinations[0].split("@")[1] || "key").split(":")[0].split(".")[0], taken);
      logins.push({ name: key, body: { kind: "ssh-key", destinations, allowSigning: draft.ssh.sign, knownHosts: draft.ssh.knownHosts, ...(draft.ssh.key || {}) } });
    }
    ssh.push(key);
  }

  // The same model setup is shared instead of made again.
  const same = [...data.harnesses.values()].find((x) => x.spec.harness === harness.harness && x.spec.version === harness.version &&
    x.spec.model === harness.model && (x.spec.endpoint || "") === (harness.endpoint || "") && (x.spec.login || "") === (harness.login || "") &&
    JSON.stringify(x.spec.config || null) === JSON.stringify(harness.config || null));
  const prefix = m.kind === "own" ? "" : m.kind === "claude" ? "claude-" : harness.harness + "-";
  const harnessName = same ? same.name : freeName(prefix + harness.model, new Set(data.harnesses.keys()));
  const newHarness = same ? null : { name: harnessName, spec: harness };

  const limits = draft.limits;
  const spec = (repo) => {
    const out = {
      harness: harnessName,
      repos: [{ slug: repo.slug, branch: repo.branch.trim() }],
      github,
      prompt: promptOf(draft),
      egress: draft.network.open ? { mode: "all" } : { mode: "allowlist", extraHosts: [...new Set([...GITHUB_HOSTS, ...words(draft.network.hosts)])] },
      budget: { sessionSeconds: Math.round(limits.minutes * 60), iterations: Number(limits.steps) },
      resources: { cpu: String(limits.cpu), memory: limits.memory, workspace: limits.workspace, tmp: limits.tmp },
      maxParallel: Number(limits.parallel),
      memory: limits.remember && !destinations.length ? "enabled" : "disabled",
      validated: false,
    };
    if (draft.schedule) {
      out.schedule = draft.schedule;
    }
    if (ssh.length) {
      out.ssh = ssh;
    }
    if (draft.git.name.trim() || draft.git.email.trim()) {
      out.git = { name: draft.git.name.trim(), email: draft.git.email.trim() };
      if (draft.ssh.sign && ssh.length) {
        out.git.signingKey = ssh[0];
      }
    }
    const files = draft.files.filter((f) => f.path.trim()).map((f) => {
      const entry = { path: f.path.trim().replace(/^~\//, "") };
      if (f.login) {
        entry.login = f.login;
      } else {
        entry.content = f.content;
      }
      return entry;
    });
    if (files.length) {
      out.homeFiles = files;
    }
    return out;
  };

  const workers = draft.repos.map((repo) => ({ name: nameOf(draft, data, repo), repo, spec: spec(repo) }));
  return { logins, github, harness, harnessName, newHarness, workers, modelLogin };
}

// metadata is a login for a dry run: it never carries the value.
function metadata(login) {
  const { kind, repos, egressAll, destinations, allowSigning } = login.body;
  return { name: login.name, kind, repos, egressAll: Boolean(egressAll) && (kind === "github-token" || kind === "files"), destinations, allowSigning };
}

// dryRun reviews the answers, not what an earlier try stored.
function dryRun(p, worker) {
  const body = { name: worker.name, spec: worker.spec, logins: p.logins.map(metadata) };
  if (p.newHarness) {
    body.harness = p.newHarness;
  }
  return api("POST", "/v1/profiles?dryRun=true", body);
}

// ownName reports a "taken name" that this wizard took itself.
function ownName(draft, p, worker, problem) {
  if (problem.reason !== "already exists") {
    return false;
  }
  if (problem.field === "name") {
    return draft.made.profiles.has(worker.name);
  }
  if (problem.field === "harness.name") {
    return draft.made.harnesses.has(p.harnessName);
  }
  const login = /^logins\[(\d+)\]\.name$/.exec(problem.field);
  return Boolean(login) && draft.made.logins.has(p.logins[Number(login[1])].name);
}

// create makes the objects in order: logins, model setup, workers. With
// approve it approves each worker, but only when the stored version is the one
// the owner just read.
async function create(draft, p, reviews, approve) {
  for (const login of p.logins) {
    await api("PUT", path("logins", login.name), login.body);
    draft.made.logins.add(login.name);
  }
  if (p.newHarness) {
    if (draft.made.harnesses.has(p.harnessName)) {
      await api("PUT", path("harnesses", p.harnessName), p.newHarness);
    } else {
      await api("POST", "/v1/harnesses", p.newHarness);
      draft.made.harnesses.add(p.harnessName);
    }
  }
  const done = [];
  for (const [i, worker] of p.workers.entries()) {
    if (draft.made.profiles.has(worker.name)) {
      await api("PUT", path("profiles", worker.name), { spec: worker.spec });
    } else {
      await api("POST", "/v1/profiles", { name: worker.name, spec: worker.spec });
      draft.made.profiles.add(worker.name);
    }
    let approved = false;
    let changed = false;
    if (approve) {
      const stored = await api("GET", path("profiles", worker.name, "review"));
      if (stored.contentDigest === reviews[i].contentDigest) {
        await api("POST", path("profiles", worker.name, "validate"), { digest: stored.digest });
        approved = true;
      } else {
        changed = true;
      }
    }
    done.push({ name: worker.name, repo: worker.repo.slug, approved, changed });
  }
  return done;
}

export async function wizardView(ctx) {
  if (!ctx.isOwner()) {
    return h("div", { class: "page", "data-title": "Add a worker" }, header("Add a worker"),
      callout("info", "lock", "Adding a worker saves logins and approves it, which needs the owner token. ", button("Switch token", { size: "sm", onPress: ctx.signOut })));
  }
  const data = await ctx.data();
  const versions = await api("GET", "/v1/harness-versions");
  const catalog = versions.opencode ? await api("GET", "/v1/opencode-models").catch(() => null) : null;
  const draft = ctx.draft();
  const root = h("div", { class: "page wizard", "data-title": "Add a worker" });

  const paint = () => {
    if (!ctx.current()) {
      return;
    }
    window.scrollTo(0, 0);
    root.replaceChildren();
    if (draft.done) {
      root.append(donePage(ctx, data, draft));
      return;
    }
    const aside = summary(draft);
    const go = (step) => {
      draft.step = step;
      paint();
    };
    const views = [repoStep, modelStep, whatStep, reviewStep];
    root.append(
      header("Add a worker", { crumbs: [["Workers", "/workers"], ["Add a worker"]], actions: buttonLink("Cancel", "/workers", { kind: "quiet" }) }),
      h("ol", { class: "stepper" }, STEPS.map((label, i) => h("li", { class: i === draft.step ? "on" : i < draft.step ? "done" : "", "aria-current": i === draft.step ? "step" : undefined },
        h("button", { type: "button", disabled: i > draft.step, on: { click: () => go(i) } }, h("span", { class: "step-dot" }, i < draft.step ? icon("check") : String(i + 1)), h("span", { class: "step-label" }, label))))),
      h("div", { class: "wizard-grid" + (draft.step === 3 ? " one" : "") },
        h("div", { class: "column" }, views[draft.step]({ ctx, data, versions, catalog, draft, go, paint, refreshSummary: () => aside.update() })),
        draft.step < 3 && aside.node));
  };
  paint();
  return root;
}

// summary is the side panel that fills up as the owner answers.
function summary(draft) {
  const body = h("div");
  const update = () => {
    const m = draft.model;
    const extras = [hasSSH(draft) && "SSH", draft.schedule && "schedule", (draft.git.name || draft.git.email) && "git identity",
      draft.files.length && "files", draft.network.open && "open internet"].filter(Boolean);
    const repo = draft.repos.length ? draft.repos.map((r) => r.slug + ", branch " + r.branch).join("; ") : "…";
    const github = draft.step < 1 ? "…" : draft.github.login ? "saved token “" + draft.github.login + "”" : "new token “" + draft.github.name + "”";
    let model = "…";
    if (draft.step >= 1) {
      const spec = modelSpec(m, {});
      model = modelName({ ...spec, model: spec.model || "your model" }) +
        (spec.endpoint && m.kind !== "claude" ? " at " + hostOf(spec.endpoint) : "") + (m.login ? ", login “" + m.login + "”" : "");
    }
    // The words of the page around names and the owner's own typing.
    body.replaceChildren(definitions([["Repository", repo], ["GitHub", github], ["Model", model], ["Extras", extras.length ? extras.join(", ") : "…"]]));
  };
  update();
  return { node: card({ class: "side-card summary" }, h("h2", null, "This worker so far"), body, h("p", { class: "muted tiny" }, "Nothing is created until you press Create on the last step.")), update };
}

function repoStep({ data, draft, go, paint, refreshSummary }) {
  const add = input({ placeholder: draft.repos.length ? "owner/name, for another worker" : "owner/name", "aria-label": "Repository" });
  const message = h("div");
  const take = () => {
    const values = words(add.value.replace(/^https:\/\/github\.com\//, "").replace(/\.git$/, ""));
    if (!values.length) {
      return false;
    }
    const bad = values.find((v) => !validSlug(v));
    if (bad) {
      message.replaceChildren(errorText(new Error("“" + bad + "” is not owner/name.")));
      return false;
    }
    for (const value of values) {
      if (!draft.repos.some((r) => r.slug === value)) {
        draft.repos.push({ slug: value, branch: "main" });
      }
    }
    // The access that was chosen may not cover the new list.
    draft.github.login = null;
    draft.github.name = "";
    add.value = "";
    return true;
  };
  add.addEventListener("keydown", (e) => {
    if (e.key === "Enter" || e.key === ",") {
      e.preventDefault();
      if (take()) {
        paint();
      }
    }
  });
  add.addEventListener("change", () => take() && paint());

  const repoCard = card(null, h("h2", null, "Which repository?"),
    h("div", { class: "field" }, h("label", null, "Repository"),
      h("div", { class: "chips-input" },
        draft.repos.map((r) => h("span", { class: "repo-chip" }, inline(r.slug),
          h("button", { type: "button", "aria-label": "Remove " + r.slug, on: { click: () => {
            draft.repos.splice(draft.repos.indexOf(r), 1);
            draft.github.login = null;
            draft.github.name = "";
            paint();
          } } }, icon("x")))),
        add),
      h("p", { class: "hint" }, "One worker works on one repository. Add more and you get one worker for each, sharing the same logins and model.")),
    draft.repos.map((r) => field(draft.repos.length > 1 ? "Branch of " + r.slug + " it starts from" : "Branch it starts from",
      input({ value: r.branch, class: "short", on: { input: (e) => {
        r.branch = e.target.value.trim();
        refreshSummary();
      } } }),
      "It must be the default branch on GitHub, or the run stops before it starts.")),
    message);

  let githubCard = null;
  const covers = covering(draft, data);
  if (draft.repos.length) {
    if (draft.github.login === null) {
      draft.github.login = covers.length ? covers[0].name : "";
    }
    githubName(draft, data);
    const list = draft.repos.map((r) => r.slug).join(", ");
    const pick = (name) => {
      draft.github.login = name;
      if (!name) {
        draft.github.name = "";
      }
      paint();
    };
    const choices = covers.length ? h("div", null,
      covers.map((l) => {
        const users = usersOf(l.name, data);
        return radio("github", l.name, draft.github.login === l.name, "Use “" + l.name + "”",
          "Allows " + ((l.repos || []).join(", ")) + ". " + loginHealth(l, users).text + ". " + (users.length ? "Used by " + users.join(", ") + "." : "Not used yet."), pick);
      }),
      radio("github", "", draft.github.login === "", "Use a different token for this repository", "For example a token that can only read.", () => pick(""))) : null;
    githubCard = card(null,
      h("div", { class: "card-head" }, h("h2", { class: "grow" }, "GitHub access"),
        covers.length ? chip("ok", "check", "Covered") : chip("warn", "warning", "No saved token covers " + list)),
      choices,
      draft.github.login ? h("p", { class: "muted small" }, "Nothing to paste: the saved token is reused.") : newToken(draft, data, list));
  }

  const next = button("Continue", {
    kind: "primary", after: "arrow", onPress: () => {
      take();
      message.replaceChildren();
      if (!draft.repos.length) {
        return message.replaceChildren(errorText(new Error("Add a repository, as owner/name.")));
      }
      if (draft.repos.some((r) => !r.branch)) {
        return message.replaceChildren(errorText(new Error("Name the branch.")));
      }
      if (!draft.github.login && !draft.github.token.trim()) {
        return message.replaceChildren(errorText(new Error("Paste the GitHub token.")));
      }
      if (!draft.github.login && (!NAME.test(draft.github.name) || data.login.has(draft.github.name))) {
        return message.replaceChildren(errorText(new Error("Choose a login name that is free: small letters, digits and dashes.")));
      }
      go(1);
    },
  });
  return [repoCard, githubCard, h("div", { class: "step-actions" }, h("span", { class: "grow" }, message), next)];
}

function newToken(draft, data, list) {
  const g = draft.github;
  const owner = owners(draft);
  const token = secret({ value: g.token, on: { input: (e) => (g.token = e.target.value) } });
  const check = githubCheck(() => g.token, () => draft.repos[0].slug, (result) => (g.check = { token: g.token.trim(), result }));
  const scope = (value) => (g.scope = value);
  if (g.scope === "owner" && owner.length > 1) {
    g.scope = "only";
  }
  return h("div", { class: "new-token" },
    h("div", { class: "row spread" }, h("p", null, "Make a fine-grained token on GitHub for this worker:"),
      h("a", { href: "https://github.com/settings/personal-access-tokens/new", target: "_blank", rel: "noopener noreferrer", class: "external" }, "Open GitHub token settings", icon("external"))),
    h("ol", { class: "small steps-list" },
      h("li", null, "On GitHub: Settings › Developer settings › Fine-grained tokens › Generate new token."),
      h("li", null, "Resource owner ", h("strong", null, inline(owner.join(", "))), ". Repository access: ", h("strong", null, "Only select repositories"), " › ", inline(list), "."),
      h("li", null, "Give it these permissions and nothing else:")),
    table(["Permission", "Access", "Why"], PERMISSIONS.map(([a, b, c]) => [h("strong", null, a), b, h("span", { class: "muted" }, c)])),
    h("p", { class: "hint" }, MORE_PERMISSIONS),
    h("p", { class: "small" }, "4. Pick an expiry. If you check the token here, you get a warning 7 days before it ends."),
    h("hr"),
    field("Paste the token", token, "Saved as a secret. Nobody can read it back from this page, the API or an agent."),
    h("fieldset", null, h("legend", null, "Which repositories may this token be used for?"),
      radio("scope", "only", g.scope === "only", "Only " + list, "Safest. Other workers need their own token.", scope),
      owner.length === 1 && radio("scope", "owner", g.scope === "owner", "Every repository of " + owner[0] + " (" + owner[0] + "/*)", "Later workers for " + owner[0] + " repositories reuse it without asking.", scope),
      radio("scope", "all", g.scope === "all", "All repositories (*)", "Only the token’s own GitHub permissions limit it.", scope)),
    check.node,
    disclosure("pencil", "Name and note", "Saved as “" + g.name + "”", [
      field("Name", input({ value: g.name, on: { input: (e) => (g.name = e.target.value.trim()) } })),
      field("Note", input({ value: g.note, maxlength: 512, on: { input: (e) => (g.note = e.target.value) } })),
    ]));
}

// Reserved subscription hosts cannot serve as custom OpenCode endpoints.
export function openCodeEndpoint(url, allowHTTP) {
  try {
    const host = new URL(url).hostname.toLowerCase().replace(/\.+$/, "");
    return url !== ANTHROPIC && host !== "chatgpt.com" && host !== "opencode.ai" &&
      (url.startsWith("https://") || (allowHTTP && url.startsWith("http://")));
  } catch {
    return false;
  }
}

function modelStep({ data, versions, catalog, draft, go, paint, refreshSummary }) {
  const m = draft.model;
  const policy = data.policy;
  const saved = (kind) => data.logins.filter((l) => l.kind === kind && !draft.made.logins.has(l.name));
  const claudeTokens = saved("claude-setup-token");
  const message = h("div");
  const choose = (kind) => {
    if (m.kind !== kind) {
      m.kind = kind;
      m.provider = "";
      m.useFile = false;
      m.key = "";
      m.address = "";
      m.name = "";
      m.login = null;
      m.file = null;
      paint();
    }
  };
  const modelCard = (kind, title, about, body) => h("section", { class: "card model-card" + (m.kind === kind ? " on" : "") },
    h("label", { class: "choice" },
      h("input", { type: "radio", name: "model-kind", checked: m.kind === kind, on: { change: () => choose(kind) } }),
      h("span", { class: "grow" }, h("span", { class: "choice-label" }, title), h("span", { class: "hint" }, about)),
      m.kind === kind && chip("info", "check", "Chosen")),
    m.kind === kind && body());

  const claudeBody = () => {
    if (m.login === null) {
      m.login = claudeTokens.length ? claudeTokens[0].name : "";
    }
    const files = saved("claude-credentials");
    const fileChosen = m.file || files.some((l) => l.name === m.login) || m.useFile;
    const pick = (name) => {
      m.login = name;
      m.useFile = false;
      m.file = null;
      paint();
    };
    const token = secret({ value: m.token, on: { input: (e) => (m.token = e.target.value) } });
    const upload = h("input", { type: "file", on: { change: async (e) => {
      const f = e.target.files[0];
      if (!f) {
        m.file = null;
        return;
      }
      const reader = new FileReader();
      reader.onload = () => {
        if (!upload.isConnected || upload.files[0] !== f) {
          return;
        }
        m.file = { base64: String(reader.result).split(",", 2)[1] || "", name: f.name };
        // The chosen file replaces a saved login.
        m.login = "";
        m.useFile = true;
        paint();
      };
      reader.readAsDataURL(f);
    } } });
    return h("div", { class: "model-body" },
      claudeTokens.map((l) => radio("claude-login", l.name, m.login === l.name && !fileChosen, "Use “" + l.name + "”",
        "Claude subscription token, added " + (l.rotatedAt ? ago(l.rotatedAt) : "earlier") + ". Used by " + plural(usersOf(l.name, data).length, "worker") + ".", pick)),
      radio("claude-login", "", m.login === "" && !fileChosen, "Add a new Claude token", "Run claude setup-token on a computer you trust and paste what it prints.", () => pick("")),
      m.login === "" && !fileChosen && field("Claude token", token),
      field("Model", select(CLAUDE_MODELS, m.claudeModel, { on: { change: (e) => {
        m.claudeModel = e.target.value;
        refreshSummary();
      } } })),
      fileChosen ? h("div", null,
        files.map((l) => radio("claude-login", l.name, m.login === l.name, "Use the login file “" + l.name + "”", loginHealth(l).text, (name) => {
          m.login = name;
          m.file = null;
          paint();
        })),
        field("Claude login file", upload, m.file ? "Chosen: " + m.file.name : "The file ~/.claude/.credentials.json. It expires often: not recommended for unattended work."))
        : h("button", { type: "button", class: "text-button", on: { click: () => {
          m.useFile = true;
          m.login = "";
          paint();
        } } }, "I have a Claude login file instead (expires often, not recommended for unattended work)"));
  };

  const warning = h("div");
  const next = button("Continue", { kind: "primary", after: "arrow" });
  const checkPolicy = () => {
    const spec = { egress: { mode: draft.network.open ? "all" : "allowlist", extraHosts: [] } };
    const harness = modelSpec(m, versions);
    const lines = modelAddress(harness) ? policyLines(policy, harness, spec) : "";
    warning.replaceChildren();
    next.querySelector("span").textContent = lines ? "Continue anyway" : "Continue";
    if (!policy) {
      warning.append(callout("err", "alert", h("strong", null, "There is no policy yet."), " Nothing can be created until whoever runs the cluster adds one."));
    } else if (lines) {
      warning.append(callout("warn", "warning", h("strong", null, "Your policy does not allow this model setup yet."),
        h("p", null, "Workers may only use model addresses listed in the policy, and the policy is kept in Git, not here. Ask whoever manages the cluster to add these lines, then press Check again."),
        copyable(lines, button("Check again", { size: "sm", iconName: "refresh", onPress: async () => {
          data.policy = await api("GET", "/v1/policy").catch(() => null);
          paint();
        } })),
        h("p", { class: "small" }, "You can continue to see the whole worker. It can be created once the policy allows it.")));
    } else if (m.kind === "claude") {
      warning.append(h("p", { class: "muted small" }, "Your policy allows Claude at " + hostOf(ANTHROPIC) + "."));
    }
  };

  const modelFields = () => [
    field("Model", input({ value: m.name, placeholder: "the model name the server knows", on: { input: (e) => {
      m.name = e.target.value;
      refreshSummary();
    } } })),
    program(m.kind) === "codex" && field("Codex version", select((versions.codex || []).map((v) => [v, v]),
      modelSpec(m, versions).version, { on: { change: (e) => (m.codexVersion = e.target.value) } })),
  ];

  const codexBody = () => {
    const files = saved("codex-credentials");
    if (m.login === null) {
      m.login = files.length ? files[0].name : "";
      refreshSummary();
    }
    const chooseFile = valueInput("codex-credentials", { onInput: async () => {
      message.replaceChildren();
      m.file = null;
      const file = chooseFile.node.querySelector("input").files[0];
      if (!file) {
        return;
      }
      try {
        const { valueBase64 } = await chooseFile.read();
        if (chooseFile.node.isConnected && chooseFile.node.querySelector("input").files[0] === file) {
          m.file = { base64: valueBase64, name: file.name };
          paint();
        }
      } catch (err) {
        message.replaceChildren(errorText(err));
      }
    } });
    return h("div", { class: "model-body" },
      files.length > 0 && field("Login", select([["", "Import auth.json"], ...files.map((l) => [l.name, l.name + " · " + loginHealth(l).text])], m.login,
        { on: { change: (e) => {
          m.login = e.target.value;
          m.file = null;
          paint();
        } } })),
      !m.login && chooseFile.node,
      m.file && h("p", { class: "hint" }, "Chosen: ", inline(m.file.name)),
      modelFields());
  };

  const ownBody = () => {
    const keys = saved("model-api-key");
    if (m.login === null) {
      m.login = "";
    }
    const codexKey = m.kind === "codex-key";
    const address = input({ value: m.address, placeholder: codexKey ? "https://api.openai.com/v1" : "https://llm.example.com/v1", type: "url", on: { input: (e) => {
      m.address = e.target.value;
      refreshSummary();
      checkPolicy();
    } } });
    const allowed = ((policy && policy.modelEndpoints) || []).filter((e) => e !== ANTHROPIC && e !== CHATGPT && e !== OPENCODE && (!codexKey || e.startsWith("https://")));
    return h("div", { class: "model-body" },
      field("Address", address, [codexKey ? "Use the HTTPS base URL for the Responses API." : "The base URL that ends in /v1.", allowed.length ? [" The policy lists: ", inline(allowed.join(", "))] : null]),
      modelFields(),
      keys.length > 0 && field("Key", select([["", "A new key"], ...keys.map((l) => [l.name, "Saved: " + l.name])], m.login, { on: { change: (e) => {
        m.login = e.target.value;
        paint();
      } } })),
      !m.login && field(keys.length ? "New key" : "Key", secret({ value: m.key, on: { input: (e) => (m.key = e.target.value) } }),
        "Saved as a secret and never shown again. If the server needs no key, type any word."));
  };

  const provider = PROVIDERS[m.provider];
  const fixedModels = m.provider === "go" || m.provider === "free";
  const models = catalog?.[m.provider] || [];
  const endpoints = (policy?.modelEndpoints || []).filter((url) =>
    openCodeEndpoint(url, m.provider === "localai" && policy.allowInsecureEndpoints));
  const logins = provider?.login ? saved(provider.login) : [];

  const openCodeBody = () => {
    const change = (key) => (e) => {
      m[key] = e.target.value;
      if (key === "provider") {
        m.address = "";
      }
      m.name = "";
      m.key = "";
      m.login = "";
      paint();
    };
    const fields = [field("Provider", select([["", "Choose a provider"], ...Object.entries(PROVIDERS).map(([id, p]) => [id, p.label])],
      m.provider, { on: { change: change("provider") } }), "OpenCode " + modelSpec(m, versions).version)];
    if (provider && !provider.address) {
      fields.push(field("Address", select([["", "Choose an approved endpoint"], ...endpoints.map((url) => [url, url])],
        m.address, { on: { change: change("address") } }), !endpoints.length ? "The policy lists no compatible endpoints."
          : m.address.startsWith("http://") ? "HTTP sends requests and API keys without encryption." : ""));
    }
    if (provider && (provider.address || m.address)) {
      const setModel = (e) => {
        m.name = e.target.value;
        refreshSummary();
      };
      if (fixedModels) {
        fields.push(field("Model", select([["", "Choose a model"], ...models.map((name) => [name, name])],
          m.name, { on: { change: setModel } }), !models.length ? "No models are available. Reload the page to check again." : ""));
      } else {
        const known = new Set(m.provider === "chatgpt" ? ["gpt-5.3-codex", "gpt-5.4", "gpt-5.5", "gpt-6-luna", "gpt-6-sol", "gpt-6.1-sol", "gpt-6.1-terra"] : []);
        for (const { spec } of data.harnesses.values()) {
          if (modelAddress(spec) === (provider.address || m.address)) {
            known.add(spec.model);
          }
        }
        fields.push(field("Model", input({ value: m.name, list: "opencode-models", on: { input: setModel } }),
          "Enter the model ID without a provider prefix."),
          h("datalist", { id: "opencode-models" }, [...known].map((value) => h("option", { value }))));
      }
      if (!provider.login) {
        fields.push(h("p", { class: "hint" }, "This worker uses no model login. If the model leaves the free list, the run stops."));
      } else {
        if (m.provider === "go") {
          fields.push(callout("warn", "warning", "Before using a subscription key, turn off “Use balance” in the OpenCode Go settings. Otherwise the provider can charge you after the plan limit."));
        }
        const hint = m.provider === "chatgpt" ? "Choose a Codex login. When it expires, import auth.json again into the same login."
          : m.provider === "go" ? "Choose a Go plan key."
          : "Use a key for the selected endpoint.";
        fields.push(field("Saved login", select([["", m.provider === "localai" ? "No model login" : "Choose a saved login"],
          ...logins.map((l) => [l.name, l.name + " · " + loginHealth(l).text])], m.login || "", { on: { change: (e) => {
          m.login = e.target.value;
          refreshSummary();
        } } }), hint));
        if (!logins.length) {
          fields.push(buttonLink(provider.login === "codex-credentials" ? "Add a Codex login" : "Add a model key", "/add-login/" + provider.login));
        }
      }
    }
    return h("div", { class: "model-body" }, fields);
  };

  const claude = modelCard("claude", "Claude subscription", "Uses your Claude plan through Claude Code. Best for real code changes.", claudeBody);
  const codex = modelCard("codex", "Codex with ChatGPT", "Use a saved subscription login or import auth.json. Workers cannot refresh the login.", codexBody);
  const codexKey = modelCard("codex-key", "Codex with an API key", "Use a Responses API endpoint. API usage is billed separately from ChatGPT.", ownBody);
  const opencode = modelCard("opencode", "OpenCode", "Choose a provider, then a model and a saved login if needed.", openCodeBody);
  const own = modelCard("own", "Your own model", "Any OpenAI-compatible server: LocalAI, vLLM, llama.cpp. You give its address, model name and key.", ownBody);
  checkPolicy();

  next.addEventListener("click", () => {
    message.replaceChildren();
    const fail = (text) => message.replaceChildren(errorText(new Error(text)));
    const { harness, version } = modelSpec(m, versions);
    if (!(versions[harness] || []).includes(version)) {
      return fail("Choose an installed version of " + harness + ".");
    }
    if (m.kind === "opencode") {
      if (!provider) {
        return fail("Choose an OpenCode provider.");
      }
      if (!provider.address && !endpoints.includes(m.address)) {
        return fail("Choose an approved endpoint.");
      }
      const modelID = provider.address ? /^[A-Za-z0-9][A-Za-z0-9._:-]{0,255}$/ : /^[A-Za-z0-9][A-Za-z0-9._:\/-]{0,255}$/;
      if (fixedModels ? !models.includes(m.name) : !modelID.test(m.name.trim())) {
        return fail(fixedModels ? "Choose a listed model." : "Enter a model ID without a provider prefix.");
      }
      if (provider.login && (m.login || m.provider !== "localai")) {
        const login = logins.find((l) => l.name === m.login);
        if (!login) {
          return fail("Choose a compatible saved login.");
        }
        if (loginHealth(login).key === "expired") {
          return fail("This login expired. Rotate it on the Logins page.");
        }
      }
    } else if (m.kind === "codex") {
      if (!m.login && !m.file) {
        return fail("Choose a saved login or import auth.json.");
      }
      if (!m.name.trim()) {
        return fail("Give the model name.");
      }
    } else if (m.kind !== "claude") {
      if (!/^https?:\/\/[^\s]+$/.test(m.address.trim()) || !m.name.trim()) {
        return fail("Give the address and the model name.");
      }
      if (m.kind === "codex-key" && !m.address.trim().startsWith("https://")) {
        return fail("Codex requires an HTTPS address.");
      }
      if (!m.login && !m.key.trim()) {
        return fail("Give the key.");
      }
    } else if (m.useFile && !m.file && !m.login) {
      return fail("Choose the login file.");
    } else if (!m.login && !m.file && !m.token.trim()) {
      return fail("Paste the Claude token.");
    }
    go(2);
  });

  return [
    h("h2", null, "Which model should it think with?"),
    claude, codex, codexKey, opencode, own,
    m.kind === "claude" && h("p", { class: "small" }, h("strong", null, "What the worker can do with this login. "),
      "The token is in the worker’s environment, so code that the worker runs can read it and send it to any address the worker can reach. The next step keeps the network small by default."),
    warning,
    h("div", { class: "step-actions" }, button("Back", { onPress: () => go(0) }), h("span", { class: "grow" }, message), next),
  ];
}

function whatStep({ data, draft, go, paint, refreshSummary }) {
  const policy = data.policy || { egress: {}, limits: {} };
  const message = h("div");
  // Which optional parts are open survives a repaint.
  draft.openParts = draft.openParts || new Set();
  const part = (key, iconName, title, summaryText, body) => {
    const el = disclosure(iconName, title, summaryText(), body, {
      open: draft.openParts.has(key),
      onToggle: (open) => (open ? draft.openParts.add(key) : draft.openParts.delete(key)),
    });
    const sub = el.querySelector(".d-sub");
    const update = () => {
      sub.textContent = summaryText();
      limitsSub.textContent = limitsText();
      refreshSummary();
    };
    el.addEventListener("input", update);
    el.addEventListener("change", update);
    return el;
  };
  const text = (obj, key, props) => input({ value: obj[key], ...props, on: { input: (e) => (obj[key] = e.target.value) } });

  const network = part("network", "shield", "Network",
    () => (draft.network.open ? "Open: any public HTTPS address." : words(draft.network.hosts).length ? "GitHub, the model and " + words(draft.network.hosts).join(", ") : "Only GitHub and the model. Recommended."),
    [
      field("More addresses it may reach", textarea({ rows: 2, value: draft.network.hosts, placeholder: "host:443, one per line", on: { input: (e) => (draft.network.hosts = e.target.value) } }),
        ["Only addresses the policy lists: ", inline(((policy.egress || {}).hosts || []).join(", ") || "none")]),
      policy.egress && policy.egress.allowAll && checkbox(draft.network.open, "Open internet", "Any public HTTPS address. A saved token must allow this.", (v) => (draft.network.open = v)),
    ]);

  const keys = data.logins.filter((l) => l.kind === "ssh-key" && !draft.made.logins.has(l.name));
  const sshDestinations = (policy.ssh && policy.ssh.destinations) || [];
  const wanted = words(draft.ssh.destinations);
  const fitting = keys.filter((l) => wanted.every((d) => (l.destinations || []).includes(d)));
  if (draft.ssh.login === null && wanted.length) {
    draft.ssh.login = fitting.length ? fitting[0].name : "";
  }
  const newKey = valueInput("ssh-key", { onInput: async () => (draft.ssh.key = await newKey.read()) });
  const ssh = part("ssh", "key", "Machines over SSH",
    () => (hasSSH(draft) ? words(draft.ssh.destinations).join(", ") + (draft.ssh.sign ? ", signs commits" : "") : "None"),
    [
      field("Destinations", input({ value: draft.ssh.destinations, placeholder: "user@host:port", on: { change: (e) => {
        draft.ssh.destinations = e.target.value;
        draft.ssh.login = null;
        paint();
      } } }), ["user@host:port. The policy lists: ", inline(sshDestinations.join(", ") || "none")]),
      wanted.length > 0 && [
        fitting.map((l) => radio("ssh-login", l.name, draft.ssh.login === l.name, "Use the saved key “" + l.name + "”", (l.destinations || []).join(", "), (v) => {
          draft.ssh.login = v;
          draft.ssh.sign = false;
          paint();
        })),
        radio("ssh-login", "", !draft.ssh.login, "Paste a new private key", "Make a new key for this only, without a passphrase.", () => {
          draft.ssh.login = "";
          paint();
        }),
        !draft.ssh.login && [newKey.node,
          draft.ssh.key && h("p", { class: "muted tiny" }, "A key is entered. Type again to replace it."),
          field("Host key of each machine", textarea({ rows: 3, class: "mono", value: draft.ssh.knownHosts, on: { input: (e) => (draft.ssh.knownHosts = e.target.value) } }),
            "Copy it from the machine itself over a session you trust, not from the network.")],
        (!draft.ssh.login || (keys.find((l) => l.name === draft.ssh.login) || {}).allowSigning) &&
          checkbox(draft.ssh.sign, "Also sign commits with this key", "Needs a git identity below. Commits show as verified if the key is on the bot account.", (v) => (draft.ssh.sign = v)),
        callout("warn", "warning", h("strong", null, "The worker can use this key for any command the machine accepts."),
          " Use a dedicated key for a restricted user, and limit it in authorized_keys. Memory between runs is turned off for workers with a key."),
      ],
    ]);

  const git = part("git", "pencil", "Git identity",
    () => (draft.git.name || draft.git.email ? "Commits as “" + draft.git.name + " <" + draft.git.email + ">”" : "Default bot identity, unsigned"),
    h("div", { class: "field-grid" }, field("Name", text(draft.git, "name")), field("Email", text(draft.git, "email", { type: "email" }))));

  const secretFiles = data.logins.filter((l) => l.kind === "files");
  const files = part("files", "list", "Files in its home",
    () => (draft.files.length ? draft.files.map((f) => "~/" + f.path).join(", ") : "None. For example ~/.npmrc for a private registry."),
    [
      draft.files.map((f, i) => h("div", { class: "home-file" },
        field("Path below the home", text(f, "path", { placeholder: ".npmrc" })),
        secretFiles.length > 0 && field("Content", select([["", "Text written here (not secret)"], ...secretFiles.map((l) => [l.name, "Secret file: " + l.name])], f.login, { on: { change: (e) => {
          f.login = e.target.value;
          paint();
        } } })),
        !f.login && field("Text", textarea({ rows: 3, class: "mono", value: f.content, on: { input: (e) => (f.content = e.target.value) } }), "Everyone who can read the worker sees this text."),
        button("Remove", { size: "sm", kind: "quiet", onPress: () => {
          draft.files.splice(i, 1);
          paint();
        } }))),
      button("Add a file", { size: "sm", iconName: "plus", onPress: () => {
        draft.files.push({ path: "", content: "", login: "" });
        paint();
      } }),
    ]);

  const when = scheduleFields(draft.schedule);
  when.node.addEventListener("change", () => (draft.schedule = when.read()));
  const schedule = part("schedule", "clock", "Schedule", () => (draft.schedule ? cronText(draft.schedule) + ", " + draft.schedule.timeZone : "Only when started"), when.node);

  const l = draft.limits;
  const limitsText = () => l.minutes + " min per run, " + l.parallel + " at a time, " + l.cpu + " CPU, " + l.memory + ", " +
    (hasSSH(draft) ? "no memory between runs (it has a key)" : l.remember ? "remembers between runs" : "no memory between runs");
  const number = (key, label) => field(label, text(l, key, { type: "number", min: 1 }));
  const maxParallel = policy.limits.maxParallelPerProfile || 0;
  const parallel = counter(l.parallel, { min: 1, max: maxParallel, label: "Runs at the same time", onChange: (v) => {
    l.parallel = v;
    limitsSub.textContent = limitsText();
  } });
  const limits = disclosure("list", "Limits", limitsText(), [
    h("div", { class: "field-grid" }, number("minutes", "Minutes per run"), number("steps", "Steps per run"), field("Runs at the same time", parallel.node, ["Start with 1. Raise it when you trust the worker. ", parallelHelp(data.policy, 0)]),
      field("CPU", text(l, "cpu")), field("Memory", text(l, "memory")), field("Disk for the work", text(l, "workspace")), field("Temporary disk", text(l, "tmp"))),
    !hasSSH(draft) && checkbox(l.remember, "Remember notes between runs", "A later run can read what an earlier one saved.", (v) => (l.remember = v)),
  ], { open: draft.openParts.has("limits"), onToggle: (open) => (open ? draft.openParts.add("limits") : draft.openParts.delete("limits")) });
  const limitsSub = limits.querySelector(".d-sub");
  for (const type of ["input", "change"]) {
    limits.addEventListener(type, () => (limitsSub.textContent = limitsText()));
  }

  const prompt = textarea({ rows: 5, value: promptOf(draft), on: { input: (e) => (draft.prompt = e.target.value) } });
  const next = button("Review", {
    kind: "primary", after: "arrow", onPress: async () => {
      message.replaceChildren();
      const fail = (value) => message.replaceChildren(errorText(new Error(value)));
      const names = draft.repos.map((r) => nameOf(draft, data, r));
      const taken = new Set(data.workers.map((w) => w.name).filter((n) => !draft.made.profiles.has(n)));
      if (names.some((n) => !NAME.test(n) || n.length > 40 || taken.has(n)) || new Set(names).size !== names.length) {
        return fail("Each worker needs its own free name: small letters, digits and dashes.");
      }
      if (!promptOf(draft).trim()) {
        return fail("Say what it should do.");
      }
      const badParallel = parallelError(l.parallel, maxParallel);
      if (badParallel) {
        draft.openParts.add("limits");
        return fail(badParallel);
      }
      if (hasSSH(draft) && !draft.ssh.login && (!draft.ssh.key || !draft.ssh.knownHosts.trim())) {
        return fail("The SSH access needs a key and the host keys.");
      }
      go(3);
    },
  });

  return [
    card(null, h("h2", null, "What should it do?"),
      draft.repos.map((r) => field(draft.repos.length > 1 ? "Name of the worker for " + r.slug : "Worker name",
        input({ value: nameOf(draft, data, r), maxlength: 40, on: { input: (e) => (draft.names[r.slug] = e.target.value.trim()) } }), "Agents use this name to start it.")),
      field("Standing instructions", prompt, "Sent with every run. The task of a run is added after it.")),
    card(null, h("h2", null, "Optional"), h("p", { class: "muted small" }, "Closed by default. Open one only if this worker needs it."),
      network, ssh, git, files, schedule, limits),
    h("div", { class: "step-actions" }, button("Back", { onPress: () => go(1) }), h("span", { class: "grow" }, message), next),
  ];
}

function reviewStep({ ctx, data, versions, draft, go, paint }) {
  const out = h("div", { class: "column" }, h("p", { class: "muted" }, "Checking with the server…"));
  const p = plan(draft, data, versions);
  Promise.all(p.workers.map((w) => dryRun(p, w))).then((reviews) => {
    if (!ctx.current() || draft.step !== 3) {
      return;
    }
    const problems = reviews.map((r, i) => (r.problems || []).filter((x) => !ownName(draft, p, p.workers[i], x)));
    const bad = problems.some((x) => x.length);
    const message = h("div", { role: "status" });
    const buttons = [];
    const run = (approve) => async () => {
      buttons.forEach((b) => (b.disabled = true));
      message.replaceChildren(h("p", { class: "muted" }, "Creating…"));
      try {
        const done = await create(draft, p, reviews, approve);
        // The secrets are saved: forget them.
        draft.github.token = "";
        draft.model.token = "";
        draft.model.key = "";
        draft.model.file = null;
        draft.ssh.key = null;
        draft.github.check = null;
        const logins = p.logins.map((l) => ({ name: l.name, body: { kind: l.body.kind } }));
        draft.done = { workers: done, plan: { ...p, logins } };
        paint();
      } catch (err) {
        buttons.forEach((b) => (b.disabled = false));
        const made = [...draft.made.logins, ...draft.made.harnesses, ...draft.made.profiles];
        message.replaceChildren(errorText(err), made.length ? h("p", { class: "small" }, "Already created: ", inline(made.join(", ")), ". Press Create again to finish: these are updated, not made twice.") : "");
      }
    };
    buttons.push(button("Create, approve later", { disabled: bad, onPress: run(false) }),
      button("Create and approve", { kind: "primary", iconName: "check", disabled: bad, onPress: run(true) }));

    const created = p.logins.length;
    out.replaceChildren(
      ...p.workers.map((w, i) => {
        const r = reviews[i];
        return card(null,
          h("div", { class: "card-head" }, h("h2", { class: "grow" }, "What " + w.name + " will be allowed to do"),
            problems[i].length ? chip("err", "alert", "Does not fit yet") : chip("ok", "check", "Fits your policy")),
          problems[i].length > 0 && callout("err", "alert", h("strong", null, "It cannot be created as it is."),
            h("ul", { class: "plain" }, problems[i].map((x) => h("li", null, inline(x.field + ": " + x.reason)))),
            policyLines(data.policy, r.harness, r.spec) && copyable(policyLines(data.policy, r.harness, r.spec))),
          permissions(r.spec, r.harness, r.logins, r.hosts),
          h("h3", null, "Standing instructions"), block(r.spec.prompt, "quote"),
          h("h3", null, "Model setup"), modelSetup(r.spec, r.harness));
      }),
      disclosure("code", "What will be created",
        [created, " new " + (created === 1 ? "login" : "logins") + ", " + plural(p.newHarness ? 1 : 0, "model setup") + ", " + plural(p.workers.length, "worker") + ". Shown with their technical names."],
        h("ul", { class: "plain" },
          p.logins.map((l) => h("li", null, "Login ", quoted(l.name), " (" + l.body.kind + ")")),
          p.newHarness ? h("li", null, "HarnessProfile ", quoted(p.harnessName), ": ", inline(p.harness.harness + " " + p.harness.version + ", model " + p.harness.model))
            : h("li", null, "HarnessProfile ", quoted(p.harnessName), " (reused)"),
          p.workers.map((w) => h("li", null, "AgentProfile ", quoted(w.name))))),
      callout("warn", "warning", h("strong", null, "Approve only what you would let anyone with a run token use."),
        " Once approved, anyone who can start a run of this worker can use its access, with any task. ", persistence(p.workers[0].spec)),
      message,
      h("div", { class: "step-actions" }, button("Back", { onPress: () => go(2) }),
        bad && button("Check again", { iconName: "refresh", onPress: async () => {
          data.policy = await api("GET", "/v1/policy").catch(() => null);
          paint();
        } }),
        h("span", { class: "grow" }), buttons));
  }).catch((err) => {
    if (ctx.current() && draft.step === 3) {
      out.replaceChildren(errorText(err), h("div", { class: "step-actions" }, button("Back", { onPress: () => go(2) })));
    }
  });
  return out;
}

function donePage(ctx, data, draft) {
  const { workers, plan: p } = draft.done;
  const all = workers.every((w) => w.approved);
  const one = workers.length === 1;
  const title = (one ? workers[0].name + (workers[0].approved ? " is ready" : " is saved") : plural(workers.length, "worker") + (all ? " are ready" : " are saved"));
  const items = [
    ...p.logins.map((l) => ["Login ", quoted(l.name), ": " + l.body.kind]),
    ["Model setup ", quoted(p.harnessName), ": " + modelName(p.harness), p.modelLogin ? [" with ", quoted(p.modelLogin)] : " without a model login", p.newHarness ? "" : " (reused)"],
    ...workers.map((w) => ["Worker ", quoted(w.name), w.approved ? ", approved" : ", waiting for your approval"]),
  ];
  return h("div", { class: "column narrow" },
    header(title, { sub: all ? "Approved by you just now. " + (draft.schedule ? "It runs on its schedule and when you or an agent start it." : "It runs when you or an agent start it.") : "It cannot run before you approve it." }),
    workers.filter((w) => w.changed).map((w) => callout("err", "warning", h("strong", null, w.name + " was not approved: "),
      "what is stored is not what you read. Review it before you approve.")),
    workers.map((w) => (w.approved
      ? startRun(ctx, { name: w.name, spec: p.workers.find((x) => x.name === w.name).spec }, { key: "ready" }, 0)
      : card(null, h("h2", null, w.name), buttonLink("Review and approve", route("workers", w.name, "approve"), { kind: "primary", iconName: "shield" })))),
    all && h("p", { class: "muted small" }, "Agents start it through MCP with the name ", inline(workers.map((w) => w.name).join(", ")), ". The run page shows its progress, its log and why it stopped."),
    card(null, h("h2", null, "Created"), h("ul", { class: "created" }, items.map((x) => h("li", null, icon("check", "ok"), h("span", null, x))))),
    h("div", { class: "row" }, button("Done", { onPress: () => {
      ctx.dropDraft();
      nav.go(one ? route("workers", workers[0].name) : "/workers");
    } })));
}

