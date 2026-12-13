// Home: what works, what is missing and what to do next.

import { api, path } from "./api.js";
import { h, icon, inline, quoted } from "./dom.js";
import { ANTHROPIC, CHATGPT, OPENCODE, modelAddress, ago, canRun, clock, cronText, duration, KINDS, loginHealth, phaseOf, plural, policyLines, runsOf, started, took, usersOf, when, hostOf, taskOf } from "./model.js";
import { badge, buttonLink, card, chip, copyable, dialog, button, header, link, route } from "./ui.js";
import { reasonShort } from "./runs.js";
import { changeWords } from "./workers.js";

export function policyTiles(policy) {
  const endpoints = policy.modelEndpoints || [];
  const own = endpoints.filter((e) => e !== ANTHROPIC && e !== CHATGPT && e !== OPENCODE);
  const limits = policy.limits;
  const ssh = (policy.ssh && policy.ssh.destinations) || [];
  const open = policy.egress && policy.egress.allowAll;
  const models = [endpoints.includes(ANTHROPIC) && "Claude", endpoints.includes(CHATGPT) && "ChatGPT",
    endpoints.includes(OPENCODE) && "OpenCode", own.length > 0 && plural(own.length, "own model")].filter(Boolean).join(", ") || "No model yet";
  const tile = (yes, title, text) => h("div", { class: "fact" }, icon(yes ? "check" : "x", yes ? "ok" : "muted-icon"),
    h("div", null, h("strong", null, title), h("p", { class: "muted small" }, inline(text))));
  return h("div", { class: "facts" },
    tile((policy.modelEndpoints || []).length > 0, models, (policy.modelEndpoints || []).map(hostOf).join(", ") || "no model address is listed"),
    tile(true, "Up to " + plural(limits.globalSlots, "run") + " at once",
      duration(limits.sessionSeconds) + " per session, " + limits.cpu + " CPU, " + limits.memory.replace(/Gi$/, " GiB")),
    tile(ssh.length > 0, ssh.length ? "SSH to " + plural(ssh.length, "machine") : "No SSH", ssh.join(", ") || "workers cannot log in to machines"),
    tile(Boolean(open), open ? "Open internet allowed" : "No open internet", open ? "a worker may be given any HTTPS address" : "workers reach only listed addresses"));
}

function policyCard(data) {
  if (!data.policy) {
    return card({ class: "policy-card" }, h("h2", null, "There is no policy yet"),
      h("p", { class: "muted" }, "Nothing can run until whoever runs the cluster adds an AgentPolicy named default."));
  }
  return card({ class: "policy-card desktop-only" },
    h("div", { class: "card-head" }, icon("shield"), h("strong", null, "What your policy allows"),
      h("span", { class: "muted small grow" }, "· set in Git by whoever runs the cluster; this page only reads it"),
      buttonLink("Open policy", "/policy", { kind: "quiet", size: "sm", after: "right" })),
    policyTiles(data.policy));
}

function firstVisit(ctx, data) {
  const owner = ctx.isOwner();
  const step = (done, n, title, text, action) => h("li", { class: "check-step" + (done ? " done" : "") },
    h("span", { class: "step-dot" }, done ? icon("check") : String(n)),
    h("div", { class: "grow" }, h("strong", null, title), h("p", { class: "muted" }, text)), action);
  return h("div", { class: "page", "data-title": "Welcome" },
    header("Welcome", { sub: "Nothing is set up yet." }),
    card(null,
      h("h2", null, "Get your first worker running"),
      h("p", { class: "muted" }, "A worker is an agent that works on one repository, with a model and the access you give it. Setting one up takes about 3 minutes."),
      h("ol", { class: "checklist" },
        step(owner, 1, owner ? "Signed in with the owner token" : "Sign in with the owner token",
          owner ? "You can add logins and approve workers." : "This token cannot add logins or approve workers.",
          !owner && button("Switch token", { onPress: ctx.signOut })),
        step(false, 2, "Add a worker", "Pick the repository, give GitHub access and choose a model. You read what it may do and approve it at the end.",
          owner ? buttonLink("Add a worker", "/add-worker", { kind: "primary", iconName: "plus" }) : button("Add a worker", { disabled: true, title: "Needs the owner token" })),
        step(false, 3, "Start a run", "From this page, or from an agent through MCP: “run web-shop-fixer: fix the flaky test”."))),
    card(null,
      h("h2", null, "You will need"),
      h("ul", { class: "needs" },
        h("li", null, icon("key"), h("span", null, "A GitHub token for the repository. The next page says exactly which permissions to give it.")),
        h("li", null, icon("bot"), h("span", null, "A model: an OpenCode provider, a ChatGPT subscription with Codex, a Claude subscription (run ", h("code", null, "claude setup-token"), ") or the address of your own OpenAI-compatible server.")),
        h("li", null, icon("check"), h("span", null, "Nothing else. Machines over SSH, a git identity, schedules and limits are optional and can wait.")))),
    policyCard(data));
}

function showPolicyLines(worker, lines) {
  dialog("What to add for " + worker, h("div", null,
    h("p", null, "The policy is kept in Git, not here. Ask whoever manages the cluster to add these lines."),
    copyable(lines)), (close) => button("Close", { onPress: close }));
}

async function approvalItem(worker) {
  const review = await api("GET", path("profiles", worker.name, "review"));
  const fields = (review.changes || []).map((c) => c.field);
  const who = review.lastChangedBy;
  let text;
  let short;
  if (review.lastApproval && fields.length) {
    const what = fields.slice(0, 3).map(changeWords).join(", ") + (fields.length > 3 ? " and more" : "");
    text = ["The token ", quoted(who), " changed ", what.toLowerCase(), review.lastChangedAt ? ", " + ago(review.lastChangedAt) : "", "."];
    short = [plural(fields.length, "setting") + " changed by ", inline(who)];
  } else if (review.lastApproval) {
    text = ["Its approval is out of date: something it uses was replaced."];
    short = ["approval is out of date"];
  } else {
    text = who ? ["The token ", quoted(who), " wrote it", review.lastChangedAt ? " " + ago(review.lastChangedAt) : "", ". It runs after you approve it."] : ["It runs after you approve it."];
    short = ["not approved yet"];
  }
  const next = worker.spec.schedule && !worker.spec.schedule.suspend && worker.status.nextScheduleTime;
  if (next) {
    text.push(" Its " + clock(next) + " run will be skipped until you approve.");
  }
  const to = route("workers", worker.name, "approve");
  return {
    tone: "warn", iconName: "shield", to,
    title: review.lastApproval ? [worker.name + " changed. Approve it to run again"] : [worker.name + " waits for your approval"],
    shortTitle: "Approve " + worker.name,
    text, short,
    actions: [buttonLink(review.lastApproval ? "Review changes" : "Review", to, { kind: "primary", size: "sm" })],
  };
}

async function needsList(ctx, data) {
  const items = [];
  const approvals = data.workers.filter((w) => data.states.get(w.name).key === "approve");
  items.push(...await Promise.all(approvals.map(approvalItem)));
  const explained = new Set();
  for (const login of data.logins) {
    const users = usersOf(login.name, data);
    const health = loginHealth(login, users);
    if (!["rejected", "expired", "expiring"].includes(health.key)) {
      continue;
    }
    const kind = KINDS[login.kind].label;
    const used = users.length ? users.join(", ") + (users.length === 1 ? " uses it" : " use it") : "No worker uses it";
    const actions = [];
    if (ctx.can("logins:write")) {
      actions.push(buttonLink("Rotate it", "/logins?rotate=" + encodeURIComponent(login.name), { size: "sm" }));
    }
    if (login.lastFailure) {
      actions.push(buttonLink("See the run", route("runs", login.lastFailure.run), { kind: "quiet", size: "sm" }));
    }
    const verb = health.key === "rejected" ? "was refused " + ago(login.lastFailure.at)
      : health.key === "expired" ? "expired " + ago(login.expiresAt) : "expires " + health.text.replace("Expires ", "");
    items.push({
      tone: health.key === "expiring" ? "warn" : "err", iconName: "key", to: "/logins?rotate=" + encodeURIComponent(login.name),
      title: ["The " + (/^(Codex|Claude|GitHub|SSH)/.test(kind) ? kind : kind.toLowerCase()) + " ", quoted(login.name), " " + verb],
      shortTitle: login.name + (health.key === "rejected" ? " was refused" : health.key === "expired" ? " expired" : " expires soon"),
      text: [used + (health.key === "expiring" ? ". Rotate it before then." : users.length ? " and cannot run until you replace it." : ".")],
      short: [users.length ? users.join(", ") + (health.key === "expiring" ? " uses it" : " cannot run") : "not in use"],
      actions,
    });
    users.forEach((u) => health.key !== "expiring" && explained.add(u));
  }
  for (const worker of data.workers) {
    const state = data.states.get(worker.name);
    const harness = data.harnesses.get(worker.spec.harness);
    const to = route("workers", worker.name);
    if (state.key === "blocked") {
      const lines = policyLines(data.policy, harness && harness.spec, worker.spec);
      const noEndpoint = harness && data.policy && !(data.policy.modelEndpoints || []).includes(modelAddress(harness.spec));
      items.push({
        tone: "err", iconName: "shield", to,
        title: [worker.name + " cannot run: " + (noEndpoint ? "the policy does not allow its model address" : "the policy does not allow something it asks for")],
        shortTitle: worker.name + " blocked",
        text: noEndpoint ? ["Its model is at ", inline(modelAddress(harness.spec)), ". The policy lives in Git, so someone must add the address there."]
          : [inline((worker.problems || []).map((p) => p.field + ": " + p.reason).join("; "))],
        short: [noEndpoint ? "model address not in the policy" : "not allowed by the policy"],
        actions: [lines ? button("Show what to add", { size: "sm", onPress: () => showPolicyLines(worker.name, lines) }) : buttonLink("Open", to, { size: "sm" })],
      });
    } else if (state.key === "cannot" && !explained.has(worker.name)) {
      const problem = (worker.problems || [])[0];
      items.push({
        tone: "err", iconName: "alert", to,
        title: [worker.name + " cannot run"],
        shortTitle: worker.name + " cannot run",
        text: [problem ? inline(problem.field + ": " + problem.reason) : "One of its logins does not work."],
        short: [problem ? inline(problem.reason) : "a login does not work"],
        actions: [buttonLink("Open", to, { size: "sm" })],
      });
    }
  }
  return items;
}

function needsCard(items) {
  if (!items.length) {
    return card({ class: "all-good" }, h("span", { class: "tile ok" }, icon("check")), h("div", null, h("strong", null, "Nothing needs you"),
      h("p", { class: "muted small" }, "Every worker is approved and its logins work as far as the last runs show.")));
  }
  return card({ class: "needs-you" },
    h("div", { class: "section-head" }, h("h2", { class: "caps" }, "Needs you"), badge(items.length)),
    items.map((item) => h("div", { class: "need" },
      h("span", { class: "tile " + item.tone }, icon(item.iconName)),
      h("div", { class: "grow desktop-only" }, h("strong", null, item.title), h("p", { class: "muted small" }, item.text)),
      h("div", { class: "actions desktop-only" }, item.actions),
      link(item.to, { class: "need-link phone-only" }, h("span", { class: "grow" }, h("strong", null, item.shortTitle), h("span", { class: "muted small" }, item.short)), icon("right")))));
}

export function workerLine(worker, data) {
  const state = data.states.get(worker.name);
  const runs = runsOf(worker.name, data);
  const last = runs[0];
  if (state.key === "running") {
    const run = runs.find((r) => r.status.phase === "Running" || r.status.phase === "Starting");
    return ["Running now: ", quoted(taskOf(run))];
  }
  if (state.key === "approve" && worker.spec.schedule) {
    return [inline(cronText(worker.spec.schedule)), ". Next run skipped"];
  }
  if (!last) {
    return ["Never ran"];
  }
  if (last.status.phase === "Failed" || last.status.phase === "Rejected") {
    const why = reasonShort(last);
    return ["Last run " + phaseOf(last).label.toLowerCase() + (why ? ": " + why : "")];
  }
  return ["Last run " + phaseOf(last).label.toLowerCase() + " " + when(started(last))];
}

function workersCard(data) {
  const ready = data.workers.filter((w) => canRun(data.states.get(w.name))).length;
  return card({ class: "workers-card" },
    h("div", { class: "card-head" }, h("div", { class: "grow" }, h("h2", null, "Workers"), h("p", { class: "small" }, ready + " of " + data.workers.length + " can run now")),
      h("span", { class: "desktop-only" }, buttonLink("All workers", "/workers", { kind: "quiet", size: "sm", after: "right" }))),
    h("ul", { class: "rows" }, data.workers.slice(0, 8).map((w) => {
      const state = data.states.get(w.name);
      return h("li", null, link(route("workers", w.name), { class: "worker-row" },
        h("span", { class: "name" }, h("strong", null, w.name), h("span", { class: "muted small desktop-only" }, inline((w.spec.repos[0] || {}).slug))),
        h("span", { class: "state" }, chip(state.tone, state.icon, state.label)),
        h("span", { class: "muted small about desktop-only" }, workerLine(w, data)),
        h("span", { class: "desktop-only" }, icon("right"))));
    })));
}

function runsCard(data) {
  const about = (run) => {
    const at = started(run);
    if (run.status.phase === "Running" || run.status.phase === "Starting") {
      return ["started " + ago(at) + " by ", inline(run.spec.trigger === "schedule" ? "its schedule" : run.spec.requestedBy)];
    }
    const why = reasonShort(run);
    return [when(at) + ", " + (why || (took(run) ? took(run) : phaseOf(run).label.toLowerCase()))];
  };
  return card({ class: "runs-card desktop-only" },
    h("div", { class: "card-head" }, h("h2", { class: "grow" }, "Recent runs"), buttonLink("All runs", "/runs", { kind: "quiet", size: "sm", after: "right" })),
    data.runs.length ? h("ul", { class: "rows" }, data.runs.slice(0, 4).map((run) => {
      const phase = phaseOf(run);
      return h("li", null, link(route("runs", run.name), { class: "run-row" },
        h("span", { class: "row" }, chip(phase.tone, phase.icon, phase.label), h("strong", { class: "small" }, run.spec.profile)),
        h("span", { class: "small clamp" }, quoted(taskOf(run))),
        h("span", { class: "muted tiny" }, about(run))));
    })) : h("p", { class: "muted small" }, "No runs yet."));
}

export async function home(ctx) {
  const data = await ctx.data();
  if (!data.workers.length) {
    return firstVisit(ctx, data);
  }
  const items = await needsList(ctx, data);
  const add = ctx.isOwner() ? buttonLink("Add a worker", "/add-worker", { kind: "primary", iconName: "plus" }) : null;
  return h("div", { class: "page", "data-title": "Home" },
    header("Home", { sub: h("span", { class: "desktop-only" }, "What works, what is missing and what to do next."), actions: add && h("span", { class: "desktop-only" }, add) }),
    needsCard(items),
    h("div", { class: "home-grid" }, workersCard(data), runsCard(data)),
    add && h("div", { class: "phone-only" }, buttonLink("Add a worker", "/add-worker", { kind: "primary", iconName: "plus", size: "lg", cls: "wide" })),
    policyCard(data));
}

