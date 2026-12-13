// What the objects of the API mean in the words of the UI: a worker is an
// AgentProfile, a model setup is a HarnessProfile.

import { api } from "./api.js";

export const PERIOD = 7 * 24 * 3600 * 1000;
export const ANTHROPIC = "https://api.anthropic.com";
export const CHATGPT = "https://chatgpt.com";

export const OPENCODE = "https://opencode.ai";
export const PROVIDERS = {
  localai: { label: "LocalAI", login: "model-api-key" },
  "openai-compatible": { label: "OpenAI-compatible endpoint", login: "model-api-key" },
  chatgpt: { label: "ChatGPT subscription", address: CHATGPT, login: "codex-credentials" },
  go: { label: "OpenCode Go subscription", address: OPENCODE, login: "model-api-key" },
  free: { label: "Free OpenCode models", address: OPENCODE },
};

// Subscription profiles omit the endpoint. Only the policy needs its address.
export function modelAddress(harness) {
  if (harness.harness === "opencode") {
    return PROVIDERS[harness.config?.provider]?.address || harness.endpoint;
  }
  return harness.harness === "codex" && !harness.endpoint ? CHATGPT : harness.endpoint;
}

export const GITHUB_HOSTS = ["github.com:443", "api.github.com:443"];

export const KINDS = {
  "github-token": { label: "GitHub token", group: "Code", about: "Lets a worker clone, push and open pull requests." },
  "ssh-key": { label: "SSH key", group: "Code", about: "Log in to named machines. You pin their host keys." },
  "ssh-signing-key": { label: "Commit signing key", group: "Code", about: "Only signs commits and tags." },
  "claude-setup-token": { label: "Claude subscription token", group: "Models", about: "From claude setup-token. Lasts about a year." },
  "claude-credentials": { label: "Claude login file", group: "Models", about: "The Claude Code login file. Expires often." },
  "codex-credentials": { label: "Codex login file", group: "Models", about: "Use a ChatGPT subscription. Import auth.json again when access expires." },
  "model-api-key": { label: "Model key", group: "Models", about: "An API key for a model server or OpenCode Go." },
  files: { label: "Secret file", group: "Files", about: "A secret file for the worker’s home, such as ~/.npmrc." },
};

export const PHASES = {
  Queued: { label: "Waiting", tone: "idle", icon: "clock" },
  Starting: { label: "Starting", tone: "info", icon: "spinner" },
  Running: { label: "Running", tone: "info", icon: "spinner" },
  Succeeded: { label: "Succeeded", tone: "ok", icon: "check-circle" },
  Failed: { label: "Failed", tone: "err", icon: "alert" },
  TimedOut: { label: "Out of time", tone: "warn", icon: "clock" },
  Cancelled: { label: "Cancelled", tone: "idle", icon: "stop" },
  Rejected: { label: "Refused", tone: "err", icon: "shield" },
};

export const phaseOf = (run) => PHASES[run.status.phase] || { label: "New", tone: "idle", icon: "clock" };
export const finished = (run) => ["Succeeded", "Failed", "TimedOut", "Cancelled", "Rejected"].includes(run.status.phase);
export const active = (run) => run.status.phase === "Starting" || run.status.phase === "Running";

// loadAll reads everything the pages are made of.
export async function loadAll() {
  const [policy, workers, harnesses, logins, runs] = await Promise.all([
    api("GET", "/v1/policy").catch((err) => {
      if (err.status === 404) {
        return null;
      }
      throw err;
    }),
    api("GET", "/v1/profiles"),
    api("GET", "/v1/harnesses"),
    api("GET", "/v1/logins"),
    api("GET", "/v1/runs?limit=500"),
  ]);
  const data = {
    policy,
    workers: workers.sort((a, b) => a.name.localeCompare(b.name)),
    harnesses: new Map(harnesses.map((x) => [x.name, x])),
    logins: logins,
    login: new Map(logins.map((x) => [x.name, x])),
    runs,
  };
  data.states = new Map(data.workers.map((w) => [w.name, workerState(w, data)]));
  return data;
}

export function workerLogins(worker, data) {
  const spec = worker.spec;
  const harness = data.harnesses.get(spec.harness);
  const names = [spec.github, harness && harness.spec.login, ...(spec.ssh || []),
    spec.git && spec.git.signingKey, ...(spec.homeFiles || []).map((f) => f.login)];
  return [...new Set(names.filter(Boolean))];
}

export function usersOf(login, data) {
  return data.workers.filter((w) => workerLogins(w, data).includes(login)).map((w) => w.name);
}

const time = (t) => (t ? new Date(t).getTime() : 0);

// loginHealth says only what the API knows: an expiry, a refusal by a run,
// or a use.
export function loginHealth(login, used) {
  const now = Date.now();
  const expires = time(login.expiresAt);
  // A login file refreshes itself: a use after the expiry shows it still
  // works, unless a run was refused.
  if (expires && expires <= now && (login.kind === "codex-credentials" || login.lastFailure || !(time(login.lastUsedAt) > expires))) {
    return { key: "expired", tone: "err", text: "Expired " + ago(login.expiresAt), bad: true };
  }
  if (login.lastFailure) {
    return { key: "rejected", tone: "err", text: "Refused " + ago(login.lastFailure.at), bad: true };
  }
  if (expires > now) {
    const soon = expires - now < PERIOD;
    return { key: soon ? "expiring" : "ok", tone: soon ? "warn" : "ok", text: "Expires " + until(login.expiresAt) };
  }
  if (login.lastUsedAt) {
    return { key: "ok", tone: "ok", text: "Used " + ago(login.lastUsedAt) };
  }
  if (used && !used.length) {
    return { key: "unused", tone: "idle", text: "Not in use" };
  }
  return { key: "never", tone: "idle", text: "Never used" };
}

const policyProblem = (p) => p.field === "policy" || /\bpolicy\b/i.test(p.reason);

export function workerState(worker, data) {
  const problems = worker.problems || [];
  if (problems.some(policyProblem)) {
    return { key: "blocked", label: "Blocked by policy", tone: "err", icon: "shield" };
  }
  const broken = workerLogins(worker, data).map((n) => data.login.get(n)).find((l) => l && loginHealth(l).bad);
  if (problems.length || broken) {
    return { key: "cannot", label: "Cannot run", tone: "err", icon: "alert", login: broken };
  }
  if (!worker.approved) {
    return { key: "approve", label: "Needs your approval", tone: "warn", icon: "shield" };
  }
  if (data.runs.some((r) => r.spec.profile === worker.name && active(r))) {
    return { key: "running", label: "Running", tone: "info", icon: "spinner" };
  }
  return { key: "ready", label: "Ready", tone: "ok", icon: "check-circle" };
}

export const needsYou = (state) => ["blocked", "cannot", "approve"].includes(state.key);
export const canRun = (state) => state.key === "ready" || state.key === "running";

export function runsOf(name, data) {
  return data.runs.filter((r) => r.spec.profile === name);
}

export function modelName(harness) {
  if (!harness) {
    return "unknown model";
  }
  const spec = harness.spec || harness;
  if (spec.harness === "opencode") {
    const label = PROVIDERS[spec.config?.provider]?.label;
    return ["OpenCode", label, spec.model].filter(Boolean).join(" · ");
  }
  if (spec.harness === "codex") {
    return "Codex · " + spec.model;
  }
  const alias = { sonnet: "Claude Sonnet", opus: "Claude Opus", haiku: "Claude Haiku" };
  return (spec.harness === "claude-code" && alias[spec.model]) || spec.model;
}

export function hostOf(url) {
  try {
    return new URL(url).host;
  } catch {
    return url;
  }
}

export function hostPort(url) {
  try {
    const u = new URL(url);
    return u.hostname + ":" + (u.port || (u.protocol === "http:" ? "80" : "443"));
  } catch {
    return "";
  }
}

const plural = (n, word) => n + " " + word + (n === 1 ? "" : "s");
export { plural };

function span(ms) {
  const minutes = Math.round(ms / 60000);
  if (minutes < 1) {
    return "";
  }
  if (minutes < 60) {
    return plural(minutes, "minute");
  }
  const hours = Math.round(minutes / 60);
  if (hours < 36) {
    return plural(hours, "hour");
  }
  const days = Math.round(hours / 24);
  if (days < 61) {
    return plural(days, "day");
  }
  return plural(Math.round(days / 30), "month");
}

export function ago(t) {
  const s = span(Date.now() - time(t));
  return s ? s + " ago" : "just now";
}

export function until(t) {
  const ms = time(t) - Date.now();
  const days = Math.round(ms / 86400000);
  if (days >= 2 && days < 400) {
    return "in " + days + " days";
  }
  return "in " + (span(ms) || "a moment");
}

export function day(t) {
  const d = new Date(t);
  const opts = { day: "numeric", month: "long" };
  if (d.getFullYear() !== new Date().getFullYear()) {
    opts.year = "numeric";
  }
  return d.toLocaleDateString("en-GB", opts);
}

export function clock(t, seconds) {
  return new Date(t).toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit", second: seconds ? "2-digit" : undefined });
}

// when is a short moment: 09:14, yesterday 06:00, 3 December.
export function when(t) {
  const d = new Date(t);
  const today = new Date();
  const yesterday = new Date(today.getTime() - 86400000);
  if (d.toDateString() === today.toDateString()) {
    return clock(t);
  }
  if (d.toDateString() === yesterday.toDateString()) {
    return "yesterday " + clock(t);
  }
  return day(t);
}

export function duration(seconds) {
  if (seconds < 90) {
    return plural(Math.max(0, Math.round(seconds)), "second");
  }
  if (seconds % 3600 === 0) {
    return plural(seconds / 3600, "hour");
  }
  return Math.round(seconds / 60) + " min";
}

export function took(run) {
  if (!run.status.startTime) {
    return "";
  }
  const end = run.status.completionTime ? time(run.status.completionTime) : Date.now();
  return duration((end - time(run.status.startTime)) / 1000);
}

export const started = (run) => run.status.startTime || run.createdAt;

export const shortRun = (name) => "run " + name.slice(name.lastIndexOf("-") + 1);

// taskOf is the title of a run: its task, or what started it.
export function taskOf(run) {
  if (run.spec.task) {
    return run.spec.task;
  }
  return run.spec.trigger === "schedule" ? "Scheduled run" : "Standing instructions only";
}

const DAYS = ["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"];

// cronText reads the simple schedules the page can write. Anything else is
// shown as it is.
export function cronText(schedule) {
  if (!schedule) {
    return "When started";
  }
  const m = /^(\d{1,2}) (\d{1,2}) \* \* (\*|1-5|[0-6])$/.exec(schedule.cron);
  let text = "cron " + schedule.cron;
  if (m) {
    const at = m[2].padStart(2, "0") + ":" + m[1].padStart(2, "0");
    text = (m[3] === "*" ? "Daily" : m[3] === "1-5" ? "Weekdays" : DAYS[Number(m[3])] + "s") + " at " + at;
  }
  return text + (schedule.suspend ? " (suspended)" : "");
}

// policyLines is the part of the AgentPolicy that is missing for a worker, as
// YAML for the person who keeps the policy in Git.
export function policyLines(policy, harness, spec) {
  if (!policy) {
    return "";
  }
  const out = [];
  // The values can come from an agent: anything unusual is quoted and escaped,
  // so that it stays one value when pasted.
  const escape = (c) => "\\u" + c.charCodeAt(0).toString(16).padStart(4, "0");
  const quote = (v) => (/^[A-Za-z0-9._:/@-]+$/.test(v) ? v : JSON.stringify(v).replace(/[^\x20-\x7e]/g, escape));
  const list = (indent, values) => values.map((v) => indent + "- " + quote(v));
  if (harness && !(policy.harnesses || []).includes(harness.harness)) {
    out.push("harnesses:", ...list("  ", [harness.harness]));
  }
  const hosts = [];
  const address = harness && modelAddress(harness);
  if (address && !(policy.modelEndpoints || []).includes(address)) {
    out.push("modelEndpoints:", ...list("  ", [address]));
  }
  const egress = (policy.egress && policy.egress.hosts) || [];
  const all = spec && spec.egress && spec.egress.mode === "all";
  if (!all || (harness && (harness.harness === "opencode" || (harness.harness === "codex" && !harness.endpoint)))) {
    const extra = (!all && spec && spec.egress && spec.egress.extraHosts) || [];
    const wanted = [address && hostPort(address), ...extra];
    hosts.push(...new Set(wanted.filter((x) => x && !egress.includes(x))));
  }
  const open = all && !(policy.egress && policy.egress.allowAll);
  if (hosts.length || open) {
    out.push("egress:");
    if (open) {
      out.push("  allowAll: true");
    }
    if (hosts.length) {
      out.push("  hosts:", ...list("    ", hosts));
    }
  }
  if (!out.length) {
    return "";
  }
  return ['# In the AgentPolicy "default", in Git. It applies to every worker.', ...out].join("\n");
}

export const usesAccess = (spec) => Boolean((spec.ssh && spec.ssh.length) || spec.git || (spec.homeFiles && spec.homeFiles.length) || (spec.services && spec.services.length));

// persistence says when an approval ends, which depends on the access.
export function persistence(spec) {
  return usesAccess(spec)
    ? "This worker has SSH, git identity, home file or private service access, so the approval holds for exactly this version: any change pauses it."
    : "A later change of the instructions, model, limits or schedule keeps the approval. A change of the repository, logins, network or model setup pauses it until you approve again.";
}

// parallelOf counts the runs of one worker and of the cluster. A run that is
// starting or running holds a slot; a queued run waits for one.
export function parallelOf(name, data) {
  const limits = (data.policy && data.policy.limits) || {};
  const worker = data.workers.find((w) => w.name === name);
  const own = data.runs.filter((r) => r.spec.profile === name);
  const waiting = own.filter((r) => r.status.phase === "Queued")
    .sort((a, b) => String(a.createdAt).localeCompare(String(b.createdAt)) || a.name.localeCompare(b.name));
  const busy = data.runs.filter(active);
  const elsewhere = new Map();
  for (const r of busy.filter((x) => x.spec.profile !== name)) {
    elsewhere.set(r.spec.profile, (elsewhere.get(r.spec.profile) || 0) + 1);
  }
  return {
    cap: worker ? worker.spec.maxParallel : 0,
    running: own.filter(active).length,
    waiting: waiting.map((r) => r.name),
    clusterCap: limits.globalSlots || 0,
    clusterBusy: busy.length,
    elsewhere,
  };
}

// otherRuns says in words which workers hold the other slots.
export function otherRuns(elsewhere) {
  const names = [...elsewhere.keys()];
  const n = [...elsewhere.values()].reduce((a, b) => a + b, 0);
  return n === 0 ? "" : names.length === 1 ? n + " by " + names[0] : n + " by " + plural(names.length, "other worker");
}

// waitReason says why a queued run of a worker has not started, in the
// order the controller checks: the worker first, then the cluster.
export function waitReason(info, runName) {
  const place = info.waiting.indexOf(runName) + 1;
  const first = place > 0 ? "Waiting for a slot, " + (place === 1 ? "first in line" : "number " + place + " in line") + ". " : "Waiting for a slot. ";
  if (info.cap && info.running >= info.cap) {
    return first + info.running + " of " + info.cap + " runs of this worker are going.";
  }
  if (info.clusterCap && info.clusterBusy >= info.clusterCap) {
    return first + "All " + info.clusterCap + " slots of the cluster are in use.";
  }
  return first;
}

// parallelError checks a Runs-at-the-same-time value against the policy
// bound. The server checks it too; this only tells the person sooner.
export function parallelError(text, max) {
  const value = Number(String(text).trim());
  if (String(text).trim() === "" || !Number.isInteger(value) || value < 1) {
    return "Runs at the same time must be a whole number, 1 or more.";
  }
  if (max && value > max) {
    return "Your policy allows up to " + max + " runs at the same time for one worker.";
  }
  return "";
}

// parallelHelp is the help under the field.
export function parallelHelp(policy, current) {
  const max = policy && policy.limits && policy.limits.maxParallelPerProfile;
  const out = ["How many runs of this worker may go at once."];
  if (max) {
    out.push("Your policy allows up to " + max + ".");
  }
  out.push("Extra runs wait for a free slot.");
  if (max && current > max) {
    out.push("It is set above that now, so the worker cannot run until you lower it.");
  }
  return out.join(" ");
}

// approvalKept mirrors the server: what a save does to an approval. A
// worker with SSH, a git identity, home files or private services is approved as exactly one
// version, so every change ends it. A worker without that access loses it
// only for a new repository, GitHub login, network or model setup.
// A limit such as the number of runs at the same time is not a permission.
export function saveEffect(before, after) {
  const same = (a, b) => JSON.stringify(a === undefined ? null : a) === JSON.stringify(b === undefined ? null : b);
  const strip = (s) => ({ ...s, validated: undefined });
  const changed = !same(strip(before), strip(after));
  if (!changed) {
    return { changed: false, pauses: false, access: usesAccess(before) };
  }
  if (usesAccess(before) || usesAccess(after)) {
    return { changed, pauses: true, access: true };
  }
  const pauses = ["repos", "github", "egress", "harness", "ssh", "git", "homeFiles", "services"].some((k) => !same(before[k], after[k]));
  const onlyParallel = same({ ...strip(before), maxParallel: 0 }, { ...strip(after), maxParallel: 0 });
  return { changed, pauses, access: false, onlyParallel };
}

// slug turns a repository or a word into a valid object name.
export function slug(text, max = 40) {
  const s = String(text).toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^[^a-z]+/, "").slice(0, max).replace(/-+$/, "");
  return s || "worker";
}

export function freeName(base, taken, max = 40) {
  let name = slug(base, max);
  for (let i = 2; taken.has(name); i += 1) {
    name = slug(base, max - 3) + "-" + i;
  }
  return name;
}

export const SLUG = /^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/;
export const validSlug = (s) => SLUG.test(s) && !s.split("/").some((p) => p === "." || p === "..");
export const NAME = /^[a-z]([-a-z0-9]*[a-z0-9])?$/;
