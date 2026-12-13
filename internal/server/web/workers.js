// Workers: the list, one worker, and the approval of a version.

import { api, path } from "./api.js";
import { block, h, icon, inline, marks, quoted, visible } from "./dom.js";
import { modelAddress, active, ago, cronText, day, duration, KINDS, modelName, needsYou, NAME, otherRuns, parallelError, parallelHelp, parallelOf, persistence, phaseOf, plural, policyLines, runsOf, saveEffect, started, taskOf, took, waitReason, when } from "./model.js";
import { button, buttonLink, callout, card, checkbox, chip, copyable, counter, definitions, dialog, disclosure, empty, errorText, field, header, input, link, nav, route, select, table, textarea, writtenNote } from "./ui.js";
import { workerLine } from "./home.js";
import { advancedBody } from "./advanced.js";

const WORDS = {
  "Repository": "Repository", "GitHub login": "GitHub login", "Harness profile": "Model setup", "Harness": "Agent program",
  "Model": "Model", "Model endpoint": "Model address", "Model login": "Model login", "Harness settings": "Agent settings",
  "Prompt": "Standing instructions", "Network mode": "Network mode", "Extra hosts": "Reach on the network",
  "SSH logins": "SSH logins", "Private services": "Private services", "Git author": "Git author", "Commit signing": "Commit signing", "Session budget": "Time and steps per run",
  "Resources": "CPU, memory and disk", "Schedule": "Schedule", "Parallel runs": "Runs at once", "Memory between runs": "Memory between runs",
};

export const changeWords = (name) => WORDS[name] || name;

function stateChip(state) {
  return chip(state.tone, state.icon, state.label);
}

function findWorker(data, name) {
  const worker = data.workers.find((w) => w.name === name);
  if (!worker) {
    throw Object.assign(new Error("not found"), { status: 404 });
  }
  return worker;
}

export async function workersView(ctx) {
  const data = await ctx.data();
  const waiting = data.workers.filter((w) => needsYou(data.states.get(w.name)));
  const only = ctx.query.get("needs") === "you";
  // What waits for the owner comes first.
  const list = (only ? waiting : data.workers).slice().sort((a, b) =>
    Number(needsYou(data.states.get(b.name))) - Number(needsYou(data.states.get(a.name))) || a.name.localeCompare(b.name));
  const rows = list.map((w) => {
    const state = data.states.get(w.name);
    const last = runsOf(w.name, data)[0];
    let lastText = "Never";
    if (last) {
      lastText = active(last) ? "Running for " + took(last) : phaseOf(last).label + " " + when(started(last));
    }
    return [
      link(route("workers", w.name), { class: "cell-main" }, h("strong", null, w.name), h("span", { class: "muted small" }, inline((w.spec.repos[0] || {}).slug))),
      inline(modelName(data.harnesses.get(w.spec.harness))),
      stateChip(state),
      h("span", { class: "small" }, state.key === "cannot" && last ? workerLine(w, data) : lastText),
      h("span", { class: "small" }, inline(cronText(w.spec.schedule)), state.key === "approve" && w.spec.schedule ? ", next skipped" : ""),
    ];
  });
  const add = ctx.isOwner() ? buttonLink("Add a worker", "/add-worker", { kind: "primary", iconName: "plus" }) : null;
  return h("div", { class: "page", "data-title": "Workers" },
    header("Workers", { sub: "Each worker is one repository, one model and the access you approved.", actions: add }),
    data.workers.length ? [
      h("div", { class: "filters" },
        link("/workers", { class: "filter" + (only ? "" : " on") }, "All " + data.workers.length),
        link("/workers?needs=you", { class: "filter" + (only ? " on" : "") }, "Needs you " + waiting.length)),
      list.length ? card({ class: "flush" }, table(["Worker", "Model", "State", "Last run", "Runs"], rows, "stack"))
        : empty("check", "Nothing needs you", "Every worker is approved and can run."),
    ] : empty("bot", "No workers yet", "A worker is an agent that works on one repository, with a model and the access you give it.", add));
}

// startRun is the form that starts a run of one worker.
export function startRun(ctx, worker, state, running) {
  const task = textarea({ rows: 2, placeholder: "What should this run do? Optional.", "aria-label": "Task", maxlength: 16000 });
  const message = h("div");
  let reason = "";
  if (!ctx.can("runs:write")) {
    reason = "This token cannot start runs.";
  } else if (state.key === "approve") {
    reason = "Approve the worker first: a run now would be refused.";
  } else if (state.key === "blocked") {
    reason = "The policy does not allow this worker, so a run would be refused.";
  } else if (state.key === "cannot" && (worker.problems || []).length) {
    reason = "Fix the worker first: a run now would be refused.";
  }
  const free = Math.max(0, worker.spec.maxParallel - running);
  const note = reason || (free ? (running ? free + " of " + worker.spec.maxParallel + " free." : "")
    : "0 of " + worker.spec.maxParallel + " free: the run will wait until one ends.");
  const start = button("Start", {
    kind: "primary", iconName: "play", disabled: Boolean(reason),
    onPress: async () => {
      start.disabled = true;
      message.replaceChildren();
      try {
        const run = await api("POST", "/v1/runs", { profile: worker.name, task: task.value });
        nav.go(route("runs", run.name));
      } catch (err) {
        start.disabled = false;
        message.replaceChildren(errorText(err));
      }
    },
  });
  return card({ class: "start-run" }, h("h2", null, "Start a run"), h("div", { class: "start-row" }, task, start),
    note && h("p", { class: "muted small" }, note), message);
}

// parallelCard shows how many runs of the worker go at once, how many wait,
// and what else counts: the cluster has its own number.
export function parallelCard(info, name) {
  const slot = (kind) => h("span", { class: "slot " + kind }, kind === "busy" ? icon("spinner") : null);
  const slots = [];
  for (let i = 0; i < info.cap; i += 1) {
    slots.push(slot(i < info.running ? "busy" : "free"));
  }
  if (info.waiting.length) {
    slots.push(h("span", { class: "slot-line" }), ...info.waiting.slice(0, 8).map(() => slot("queued")));
  }
  const others = otherRuns(info.elsewhere);
  const cluster = info.clusterCap
    ? "The cluster also counts: " + info.clusterBusy + " of " + info.clusterCap + " slots in use" + (info.clusterBusy ? ", " + (info.running ? info.running + " here" : "none here") + (others ? " and " + others : "") : "") + "."
    : "";
  return card({ class: "parallel" },
    h("div", { class: "parallel-top" },
      h("div", null, h("h2", null, "Runs at the same time"),
        h("p", { class: "parallel-count" }, h("strong", null, info.running + " of " + info.cap + " running"), info.waiting.length ? ", " + info.waiting.length + " waiting" : "")),
      h("div", { class: "slots", role: "img", "aria-label": info.running + " of " + info.cap + " running, " + info.waiting.length + " waiting" }, slots)),
    h("p", { class: "muted small" }, "A new run waits for a free slot and starts by itself. ", cluster),
    h("div", null, link(route("workers", name, "settings"), null, "Change in Settings")));
}

function usesCard(me, data, worker, review) {
  const spec = worker.spec;
  const harness = data.harnesses.get(spec.harness);
  const repo = spec.repos[0] || {};
  const hosts = review.hosts || [];
  const names = { "github.com:443": "GitHub", "api.github.com:443": "GitHub", "api.anthropic.com:443": "Anthropic" };
  const network = spec.egress.mode === "all" ? "any public HTTPS address" : [...new Set(hosts.map((x) => names[x] || x.replace(/:443$/, "")))].join(", ");
  const approval = review.approved && review.lastApproval;
  return card({ class: "side-card" }, h("h2", null, "Uses"),
    definitions([
      ["Repository", [inline(repo.slug), ", ", inline(repo.branch)]],
      ["GitHub", inline(spec.github)],
      ["Model", [inline(modelName(harness)), harness && (harness.spec.login ? [", ", quoted(harness.spec.login)] : ", no model login")]],
      ["Network", inline(network)],
      spec.ssh && ["SSH", inline(spec.ssh.join(", "))],
      spec.services && ["Private services", inline(spec.services.join(", "))],
      spec.schedule && ["Schedule", inline(cronText(spec.schedule))],
      ["Approved", approval ? ["by ", approval.by === me ? "you" : inline(approval.by), ", " + day(approval.at)] : review.approved ? "yes" : "no"],
    ]),
    h("div", { class: "row" }, buttonLink("Change", route("workers", worker.name, "settings"), { size: "sm", iconName: "pencil" }),
      buttonLink("Advanced", route("workers", worker.name, "advanced"), { size: "sm", kind: "quiet" })));
}

async function runsTab(ctx, data, worker) {
  const state = data.states.get(worker.name);
  const [review, runs] = await Promise.all([
    api("GET", path("profiles", worker.name, "review")),
    api("GET", "/v1/runs?limit=100&profile=" + encodeURIComponent(worker.name)),
  ]);
  const info = parallelOf(worker.name, data);
  const rows = runs.map((run) => {
    const phase = phaseOf(run);
    return [
      chip(phase.tone, phase.icon, phase.label),
      h("span", { class: "clamp" }, quoted(taskOf(run)),
        run.status.phase === "Queued" && h("span", { class: "muted small run-wait" }, waitReason(info, run.name))),
      h("span", { class: "small" }, when(started(run)) + " by ", inline(run.spec.trigger === "schedule" ? "schedule" : run.spec.requestedBy === ctx.me.name ? "you" : run.spec.requestedBy)),
      h("span", { class: "small nowrap" }, took(run)),
      buttonLink("Open", route("runs", run.name), { size: "sm", kind: "quiet" }),
    ];
  });
  return h("div", { class: "split" },
    h("div", { class: "column" },
      parallelCard(info, worker.name),
      startRun(ctx, worker, state, runs.filter(active).length),
      runs.length ? card({ class: "flush" }, table(["", "Task", "Started", "Took", ""], rows, "stack"))
        : empty("play", "No runs yet", "Start one above, or let an agent start it through MCP with the name " + worker.name + ".")),
    usesCard(ctx.me.name, data, worker, review));
}

const PRESETS = [["none", "Only when started"], ["daily", "Every day"], ["weekdays", "Every weekday"], ["cron", "Custom (cron)"]];

// scheduleFields edits a schedule and returns it, or null.
export function scheduleFields(schedule) {
  const m = schedule && /^(\d{1,2}) (\d{1,2}) \* \* (\*|1-5)$/.exec(schedule.cron);
  const preset = select(PRESETS, !schedule ? "none" : m ? (m[3] === "*" ? "daily" : "weekdays") : "cron", { "aria-label": "When" });
  const at = input({ type: "time", value: m ? m[2].padStart(2, "0") + ":" + m[1].padStart(2, "0") : "06:00" });
  const cron = input({ value: schedule ? schedule.cron : "0 6 * * 1-5", class: "mono" });
  const zone = input({ value: (schedule && schedule.timeZone) || (schedule ? "UTC" : Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC") });
  const atField = field("At", at);
  const cronField = field("Cron expression", cron, "Minute, hour, day of month, month, day of week.");
  const zoneField = field("Time zone", zone);
  const hint = h("p", { class: "hint" });
  let touched = false;
  const read = () => {
    if (!touched) {
      return schedule || null;
    }
    if (preset.value === "none") {
      return null;
    }
    const [hh, mm] = at.value.split(":").map(Number);
    const expr = preset.value === "cron" ? cron.value.trim() : (mm || 0) + " " + (hh || 0) + " * * " + (preset.value === "daily" ? "*" : "1-5");
    return { cron: expr, timeZone: zone.value.trim(), suspend: Boolean(schedule && schedule.suspend) };
  };
  const refresh = () => {
    atField.hidden = !(preset.value === "daily" || preset.value === "weekdays");
    cronField.hidden = preset.value !== "cron";
    zoneField.hidden = preset.value === "none";
    const value = read();
    hint.textContent = value ? "cron " + value.cron + ". A scheduled run uses the standing instructions as its task." : "";
  };
  for (const el of [preset, at, cron, zone]) {
    el.addEventListener("change", () => {
      touched = true;
      refresh();
    });
  }
  refresh();
  return { node: h("div", { class: "field-grid" }, field("When", preset), atField, cronField, zoneField, hint), read };
}

function settingsTab(ctx, data, worker) {
  const spec = worker.spec;
  const editable = ctx.can("profiles:write");
  const prompt = textarea({ rows: 8, value: spec.prompt });
  const harness = select([...data.harnesses.values()].map((x) => [x.name, modelName(x) + " (" + x.name + ")"]), spec.harness);
  const schedule = scheduleFields(spec.schedule);
  const minutes = input({ type: "number", min: 1, value: String(Math.round(spec.budget.sessionSeconds / 60)) });
  const steps = input({ type: "number", min: 1, value: String(spec.budget.iterations) });
  const maxParallel = (data.policy && data.policy.limits && data.policy.limits.maxParallelPerProfile) || 0;
  const parallel = counter(spec.maxParallel, { min: 1, max: maxParallel, label: "Runs at the same time", onChange: () => notify() });
  const cpu = input({ value: spec.resources.cpu });
  const memory = input({ value: spec.resources.memory });
  let remember = spec.memory === "enabled";
  const message = h("div");
  // Everything this form does not show is kept as it is.
  const read = () => {
    const next = structuredClone(spec);
    next.prompt = prompt.value;
    next.harness = harness.value;
    const when2 = schedule.read();
    if (when2) {
      next.schedule = when2;
    } else {
      delete next.schedule;
    }
    if (Math.round(spec.budget.sessionSeconds / 60) !== Number(minutes.value)) {
      next.budget.sessionSeconds = Math.round(Number(minutes.value) * 60);
    }
    next.budget.iterations = Number(steps.value);
    next.maxParallel = parallelError(parallel.value(), maxParallel) ? spec.maxParallel : Number(parallel.value().trim());
    next.resources.cpu = cpu.value.trim();
    next.resources.memory = memory.value.trim();
    next.memory = remember ? "enabled" : "disabled";
    return next;
  };
  const notice = h("div", { class: "save-notice", role: "status" });
  const save = button("Save", {
    kind: "primary", disabled: !editable,
    onPress: async () => {
      const bad = parallelError(parallel.value(), maxParallel);
      if (bad) {
        message.replaceChildren(errorText(new Error(bad)));
        return;
      }
      const next = read();
      save.disabled = true;
      message.replaceChildren();
      try {
        // The form is built from what was read when the page opened.
        const stored = await api("GET", path("profiles", worker.name));
        if (JSON.stringify(stored.spec) !== JSON.stringify(spec)) {
          throw new Error("This worker changed while the page was open. Reload the page and make your change again.");
        }
        const saved = await api("PUT", path("profiles", worker.name), { spec: next });
        nav.go(saved.spec.validated ? route("workers", worker.name) : route("workers", worker.name, "approve"));
      } catch (err) {
        save.disabled = false;
        message.replaceChildren(errorText(err));
      }
    },
  });
  // The notice says what a save does to the approval, for the form as it is.
  function notify() {
    let effect;
    try {
      effect = saveEffect(spec, read());
    } catch {
      notice.replaceChildren();
      return;
    }
    const out = [];
    if (!worker.approved) {
      if (effect.changed) {
        out.push(callout("info", "info", h("strong", null, "This worker is not approved now."), " Saving does not change that."));
      }
    } else if (effect.pauses && effect.access) {
      out.push(callout("warn", "warning", h("strong", null, "Saving pauses approval."), " ", inline(worker.name),
        " has SSH, a git identity, home files or private services, so any change needs your approval again. Until you approve, new runs wait" + (spec.schedule ? " and the schedule is skipped" : "") + "."));
    } else if (effect.pauses) {
      out.push(callout("warn", "warning", h("strong", null, "Saving pauses approval."),
        " A new model setup needs your approval again. Until you approve, new runs wait" + (spec.schedule ? " and the schedule is skipped" : "") + "."));
    } else if (effect.changed) {
      out.push(callout("info", "info", h("strong", null, "Saving keeps the approval."), " ",
        effect.onlyParallel ? "This worker has no SSH, git identity, home files or private services, so the number of runs does not need a new approval."
          : "This worker has no SSH, git identity, home files or private services, and nothing you changed needs a new approval."));
    }
    notice.replaceChildren(...out);
    save.querySelector("span").textContent = worker.approved && effect.pauses ? "Save and review" : "Save";
  }
  const remove = button("Delete worker", {
    kind: "danger", size: "sm", disabled: !editable,
    onPress: () => dialog("Delete “" + worker.name + "”?",
      h("p", null, "It stops running, and agents can no longer start it. Its logins and its model setup stay."),
      (close) => [button("Cancel", { onPress: close }), button("Delete worker", {
        kind: "danger", onPress: async () => {
          close();
          try {
            await api("DELETE", path("profiles", worker.name));
            nav.go("/workers");
          } catch (err) {
            message.replaceChildren(errorText(err));
          }
        },
      })]),
  });
  const page = h("div", { class: "column narrow" },
    !editable && callout("info", "lock", "This token cannot change workers."),
    card(null, h("h2", null, "What it does"),
      field("Standing instructions", prompt, "Sent with every run. The task of a run is added after it."),
      field("Model setup", harness, "Changing the model setup can pause the worker until you approve it.")),
    card(null, h("h2", null, "Schedule"), schedule.node),
    card(null, h("h2", null, "Limits"),
      h("div", { class: "field-grid" },
        field("Minutes per run", minutes), field("Steps per run", steps), field("Runs at the same time", parallel.node, parallelHelp(data.policy, spec.maxParallel), "wide"),
        field("CPU", cpu), field("Memory", memory, "For example 4Gi.")),
      checkbox(remember, "Remember notes between runs", "A later run can read what an earlier one saved.", (v) => {
        remember = v;
      })),
    notice,
    card(null, h("p", { class: "muted small" }, persistence(spec), " The repository, logins and network are set when the worker is added; change them with the API or kubectl."),
      h("div", { class: "row" }, save, buttonLink("Cancel", route("workers", worker.name), { kind: "quiet" }), h("span", { class: "grow" }), remove), message));
  for (const type of ["input", "change"]) {
    page.addEventListener(type, notify);
  }
  notify();
  return page;
}

async function historyTab(worker) {
  const entries = await api("GET", path("profiles", worker.name, "history"));
  if (!entries.length) {
    return empty("list", "No history", "Versions appear here when the worker changes.");
  }
  return card(null, h("h2", null, "Versions"),
    writtenNote("Written by the tokens named. Shown as plain text, never as a link or formatting."),
    entries.map((e) => disclosure("list", "Version " + e.version, [when(e.at) + ", by ", inline(e.changedBy)], block(JSON.stringify(e.spec, null, 2), "code"))));
}

export async function workerView(ctx) {
  const [name, tab = ""] = ctx.params;
  const data = await ctx.data();
  const worker = findWorker(data, name);
  const state = data.states.get(name);
  const harness = data.harnesses.get(worker.spec.harness);
  const running = runsOf(name, data).find(active);
  const actions = [];
  if (running && ctx.can("runs:write")) {
    actions.push(button("Stop current run", {
      iconName: "stop", onPress: async (e) => {
        e.currentTarget.disabled = true;
        await api("POST", path("runs", running.name, "cancel")).catch(() => {});
        nav.reload();
      },
    }));
  }
  if (state.key === "approve") {
    actions.push(buttonLink("Review and approve", route("workers", name, "approve"), { kind: "primary", iconName: "shield" }));
  }
  const history = await api("GET", path("profiles", name, "history")).catch(() => []);
  const count = (n) => n ? h("span", { class: "count" }, String(n)) : null;
  const tabs = [["", "Runs", runsOf(name, data).length], ["settings", "Settings"], ["history", "History", history.length], ["advanced", "Advanced"]];
  let body;
  if (tab === "settings") {
    body = settingsTab(ctx, data, worker);
  } else if (tab === "history") {
    body = await historyTab(worker);
  } else if (tab === "advanced") {
    body = await advancedBody(data, worker);
  } else {
    body = await runsTab(ctx, data, worker);
  }
  const problems = worker.problems || [];
  const lines = state.key === "blocked" ? policyLines(data.policy, harness && harness.spec, worker.spec) : "";
  return h("div", { class: "page", "data-title": name },
    header(name, {
      crumbs: [["Workers", "/workers"], [name]],
      chips: stateChip(state),
      sub: [inline((worker.spec.repos[0] || {}).slug), " · ", inline(modelName(harness)), " · ",
        worker.spec.schedule ? inline("runs " + cronText(worker.spec.schedule).toLowerCase()) : "runs when started"],
      actions: actions.length ? actions : null,
    }),
    problems.length > 0 && callout("err", state.icon, h("strong", null, "It cannot run."), " ",
      inline(problems.map((p) => p.field + ": " + p.reason).join("; ")), lines && copyable(lines)),
    state.key === "cannot" && !problems.length && state.login && callout("err", "key", h("strong", null, "It cannot run."), " The login ", quoted(state.login.name), " does not work. ",
      ctx.can("logins:write") && link("/logins?rotate=" + encodeURIComponent(state.login.name), null, "Rotate it")),
    h("nav", { class: "tabs" }, tabs.map(([key, label, n]) =>
      link(key ? route("workers", name, key) : route("workers", name), { class: "tab-link" + (key === tab ? " on" : "") }, label, count(n)))),
    body);
}

// permissions is what an approval of a version allows, in plain words.
export function permissions(spec, harness, logins, hosts) {
  const byName = new Map((logins || []).map((l) => [l.name, l]));
  const repo = (spec.repos || [])[0] || {};
  const gh = byName.get(spec.github);
  const items = [];
  const item = (iconName, title, ...text) => items.push(h("li", null, icon(iconName), h("div", null, h("strong", null, title), h("p", { class: "muted small" }, text))));
  item("code", ["Work on ", inline(repo.slug), " (branch ", inline(repo.branch), ")"],
    "It gets the GitHub token ", quoted(spec.github), " and can do whatever GitHub lets that token do. ",
    gh && gh.repos && gh.repos.length ? ["The login allows ", inline(gh.repos.includes("*") ? "all repositories" : gh.repos.join(", ")), "."] : null);
  item("bot", ["Think with ", inline(modelName(harness))], harness.login
    ? ["Model login ", quoted(harness.login), ", at ", inline(modelAddress(harness)), ". Code the worker runs can read the key or token."]
    : ["No model login at ", inline(modelAddress(harness)), "."]);
  if (spec.egress.mode === "all") {
    item("warning", "Send data to ANY public HTTPS address", "Open internet: any host on port 443.");
  } else {
    item("shield", "Reach only these addresses", inline((hosts || []).join(", ") || "none"), ". Nothing else on the internet or your network" + ((spec.services || []).length ? ", except the private services below." : "."));
  }
  const destinations = [];
  for (const name of spec.ssh || []) {
    const login = byName.get(name);
    destinations.push(...(login && login.destinations ? login.destinations.map((d) => d + " (key " + name + ")") : ["unknown: login " + name + " does not exist"]));
  }
  if (destinations.length) {
    item("key", "Log in to machines over SSH and run any command the account allows", inline(destinations.join("; ")));
  }
  const services = spec.services || [];
  if (services.length) {
    item("warning", "Send plain HTTP requests to private services", inline(services.join(", ")),
      ". The traffic is not encrypted. The worker can send any request that a service accepts.");
  }
  const signing = spec.git && spec.git.signingKey;
  if (spec.git) {
    item("pencil", ["Commit as ", inline(spec.git.name + " <" + spec.git.email + ">")], signing ? ["Commits and tags are signed with the key of login ", quoted(signing), "."] : "Commits are not signed.");
  } else {
    item("pencil", "Commit as the default bot identity", "Commits are not signed.");
  }
  const files = spec.homeFiles || [];
  if (files.length) {
    item("list", "Put " + plural(files.length, "file") + " in its home", "A file can make a tool or shell run commands. Read each one.",
      files.map((f) => f.login ? h("div", null, inline("~/" + f.path), " (mode " + (f.mode || "0600") + "): secret from login ", quoted(f.login), ". Its content is not shown.")
        : h("div", null, inline("~/" + f.path), " (mode " + (f.mode || "0600") + ")", block(f.content || "", "code"))));
  }
  item("clock", spec.schedule ? [inline(cronText(spec.schedule)), " and when someone starts it"] : "Run when someone starts it",
    spec.schedule ? ["cron ", inline(spec.schedule.cron + " " + (spec.schedule.timeZone || "UTC")), ". "] : null,
    "You, or an agent with a token that may start runs. They choose the task, and the worker uses everything above for it.");
  item("list", "Within these limits",
    duration(spec.budget.sessionSeconds) + " and " + spec.budget.iterations + " steps per run, " + plural(spec.maxParallel, "run") + " at a time, ",
    inline(spec.resources.cpu + " CPU, " + spec.resources.memory + " memory, " + spec.resources.workspace + " workspace, " + spec.resources.tmp + " tmp"),
    spec.memory === "enabled" ? ". A later run can read what an earlier one saved." : ". Nothing is kept between runs.");
  return h("ul", { class: "permissions" }, items);
}

function loginLines(logins) {
  return h("ul", { class: "plain" }, (logins || []).map((l) => h("li", null, quoted(l.name), ": " + ((KINDS[l.kind] || {}).label || l.kind),
    l.destinations ? [", ", inline(l.destinations.join(", "))] : null,
    l.repos && l.repos.length ? [", ", inline(l.repos.includes("*") ? "all repositories" : l.repos.join(", "))] : null,
    l.description ? [", note ", quoted(l.description)] : null)));
}

export function modelSetup(spec, harness) {
  return definitions([
    ["Name", inline(spec.harness)], ["Program", inline(harness.harness + " " + harness.version)], ["Model", inline(harness.model)],
    ["Address", inline(modelAddress(harness))], ["Login", harness.login ? inline(harness.login) : "none"],
    ["Settings", harness.config ? block(JSON.stringify(harness.config, null, 2), "code") : "none"],
  ]);
}

// everything is the whole version, down to the stored settings.
function everything(review) {
  const spec = review.spec;
  const harness = review.harness;
  return [
    permissions(spec, harness, review.logins, review.hosts),
    h("h3", null, "Standing instructions"), block(spec.prompt, "quote"),
    h("p", { class: "muted tiny" }, spec.prompt.replace(/\n$/, "").split("\n").length + " lines, " + spec.prompt.length + " characters"),
    h("h3", null, "Model setup"),
    modelSetup(spec, harness),
    h("h3", null, "Logins used"), loginLines(review.logins),
    disclosure("code", "The worker as stored (JSON)", null, block(JSON.stringify(spec, null, 2), "code")),
  ];
}

// countMarks counts the characters to mark in every string of a value. The
// page's own counters are left as they were.
function countMarks(value) {
  const before = { ...marks };
  const walk = (v) => {
    if (typeof v === "string") {
      visible(v);
    } else if (v && typeof v === "object") {
      for (const [key, x] of Object.entries(v)) {
        visible(key);
        walk(x);
      }
    }
  };
  walk(value);
  const out = { hidden: marks.hidden - before.hidden, foreign: marks.foreign - before.foreign };
  Object.assign(marks, before);
  return out;
}

function listDiff(before, after) {
  const old = new Set((before || "").split("\n"));
  const items = (after || "").split("\n").filter(Boolean);
  return h("span", { class: "text" }, items.map((x, i) => [i > 0 && ", ", old.has(x) ? inline(x) : h("strong", { class: "added" }, inline(x))]));
}

// readable turns the stored form of a limit into words.
function readable(value) {
  const m = /^(\d+) seconds, (\d+) iterations$/.exec(value || "");
  return m ? duration(Number(m[1])) + ", " + m[2] + " steps" : value;
}

function changeValue(change, side) {
  const value = change.field === "Session budget" ? readable(change[side]) : change[side];
  if (!value) {
    return h("span", { class: "muted" }, side === "before" ? "not set" : "removed");
  }
  if (["Extra hosts", "SSH logins", "Private services"].includes(change.field)) {
    return side === "after" ? listDiff(change.before, value) : inline(value.split("\n").join(", "));
  }
  if (change.field === "Prompt" || change.field === "Harness settings" || value.includes("\n") || value.length > 80) {
    return block(value, "quote");
  }
  return inline(value);
}

export async function approveView(ctx) {
  const [name] = ctx.params;
  if (!NAME.test(name) && !/^[a-z0-9.-]+$/.test(name)) {
    throw Object.assign(new Error("not found"), { status: 404 });
  }
  const data = await ctx.data();
  const review = await api("GET", path("profiles", name, "review"));
  const spec = review.spec;
  const problems = review.problems || [];
  const changes = review.changes || [];
  const owner = ctx.can("profiles:validate");
  // The state of the version on screen, not of the list read before it.
  const state = problems.length ? { tone: "err", icon: "alert", label: "Cannot be approved" }
    : review.approved ? { tone: "ok", icon: "check-circle", label: "Approved" } : { tone: "warn", icon: "shield", label: "Needs your approval" };

  const changed = review.lastApproval && changes.length ? card(null,
    h("div", { class: "card-head" }, h("h2", null, "What changed"), h("span", { class: "muted small grow" }, plural(changes.length, "setting"))),
    h("div", { class: "written-slot" }),
    table(["Setting", "When approved (" + day(review.lastApproval.at) + ")", "Now"],
      changes.map((c) => [h("strong", { class: "small" }, WORDS[c.field] ? changeWords(c.field) : inline(c.field)), changeValue(c, "before"), changeValue(c, "after")]), "stack diff")) : null;

  const repo = (spec.repos || [])[0] || {};
  const all = disclosure("list", "Everything it will be allowed to do",
    [inline(repo.slug), " with ", quoted(spec.github), " · ", inline(modelName(review.harness)), " · ",
      spec.egress.mode === "all" ? "open internet" : plural((review.hosts || []).length, "address").replace("addresss", "addresses"), " · ",
      spec.schedule ? inline(cronText(spec.schedule).toLowerCase()) : "when started", " · ", spec.ssh && spec.ssh.length ? "SSH" : "no SSH",
      spec.services && spec.services.length ? " · private services" : ""],
    everything(review), { open: !changed });

  const message = h("div", { role: "status" });
  const approve = button("Approve this version", {
    kind: "primary", iconName: "check", disabled: !owner || problems.length > 0 || review.approved,
    title: owner ? undefined : "Needs the owner token",
    onPress: async () => {
      approve.disabled = true;
      message.replaceChildren();
      try {
        // The digest of exactly what is on screen.
        await api("POST", path("profiles", name, "validate"), { digest: review.digest });
        nav.reload({ keep: "approved" });
      } catch (err) {
        if (err.status === 409) {
          // Show the new version. Approving it takes a new click.
          nav.reload({ keep: "changed" });
          return;
        }
        approve.disabled = false;
        message.replaceChildren(errorText(err.status === 403 ? new Error("This token cannot approve workers. Use the owner token.") : err));
      }
    },
  });

  let banner = null;
  if (problems.length) {
    const lines = policyLines(data.policy, review.harness, spec);
    banner = callout("err", "alert", h("strong", null, "It cannot be approved until this is fixed."), " ",
      inline(problems.map((p) => p.field + ": " + p.reason).join("; ")), lines && copyable(lines));
  } else if (review.approved) {
    banner = callout("ok", "check-circle", h("strong", null, ctx.keep === "approved" ? "Approved." : "This version is approved."), " Runs can use the worker as it is now.");
  } else {
    banner = callout("warn", "warning",
      h("strong", null, review.lastApproval && review.lastChangedAt ? "Paused since " + ago(review.lastChangedAt) + "." : "Not approved yet."), " ",
      review.lastChangedBy ? ["The token ", quoted(review.lastChangedBy), review.lastApproval ? " changed " + plural(changes.length, "setting") + ". " : " wrote it. "] : null,
      "Runs" + (spec.schedule ? ", including the schedule," : "") + " wait until you approve this version.");
  }

  const page = h("div", { class: "page", "data-title": "Approve " + name },
    header(name, {
      crumbs: [["Workers", "/workers"], [name, route("workers", name)]],
      chips: chip(state.tone, state.icon, state.label),
      actions: button("Read again", { kind: "quiet", iconName: "refresh", onPress: () => nav.reload() }),
    }),
    ctx.keep === "changed" && callout("err", "warning", h("strong", null, "Not approved: it changed while you were reading."), " This is the new version. Read it again."),
    !owner && callout("info", "lock", "This token cannot approve workers. Sign in with the owner token to approve."),
    banner,
    h("div", { class: "warnings-slot" }),
    changed,
    all,
    h("div", { class: "approve-bar" },
      h("p", { class: "muted small grow" }, "Approve sends exactly the version shown here. If it changes while you read, you are asked to read again. ", persistence(spec)),
      buttonLink("Not now", route("workers", name), { cls: "not-now" }), approve),
    message);

  // Counted once per setting, however often the page shows it.
  const hidden = countMarks({ spec, harness: review.harness });
  const author = review.lastChangedBy;
  const note = writtenNote(author ? ["Written by the token ", quoted(author), ". "] : null,
    "Shown as plain text, never as a link or formatting.",
    hidden.hidden ? " " + plural(hidden.hidden, "hidden or layout character") + (hidden.hidden === 1 ? " is" : " are") + " marked." : "");
  (page.querySelector(".written-slot") || page.querySelector(".warnings-slot")).replaceChildren(note);
  if (hidden.hidden || marks.hidden) {
    page.querySelector(".warnings-slot").append(callout("err", "eye-off", h("strong", null, "This version has hidden or layout characters."),
      " They are marked in the text. They can make it read differently from what it does."));
  }
  if (hidden.foreign || marks.foreign) {
    page.querySelector(".warnings-slot").append(h("p", { class: "muted small" }, "Some characters are not plain ASCII. They are highlighted: check that none imitates another letter."));
  }
  return page;
}

