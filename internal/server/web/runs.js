// Runs: the list, and one run with why it ended and its log.

import { api, logs, path } from "./api.js";
import { block, h, icon, inline, quoted, visible } from "./dom.js";
import { modelAddress, ago, clock, duration, finished, KINDS, modelName, phaseOf, policyLines, shortRun, started, taskOf, took, when } from "./model.js";
import { button, buttonLink, callout, card, chip, copyable, definitions, disclosure, empty, errorText, header, link, nav, route, table, writtenNote } from "./ui.js";

const SHORT = {
  ProfileNotFound: "the worker no longer exists", PolicyRefused: "not allowed by the policy", NotApproved: "not approved",
  NoCapacity: "no room in the cluster", OutOfTime: "out of time", NoResult: "no result", LauncherLost: "the launcher disappeared",
  LauncherFailed: "the launcher failed", HarnessFailed: "the agent stopped with an error", RunCheckFailed: "failed the launcher’s check",
  SandboxFailed: "the sandbox did not start", LoginUnavailable: "a login could not be read", ModelLoginRejected: "model login refused",
  GitHubAuthFailed: "GitHub refused the token", CloneFailed: "could not fetch the repository", BranchMismatch: "not the default branch",
  SSHHostKeyMismatch: "SSH host key changed",
};

export const reasonShort = (run) => SHORT[run.status.reason] || "";

// BEFORE_WORK are the reasons that end a run before the agent starts.
const BEFORE_WORK = ["ProfileNotFound", "PolicyRefused", "NotApproved", "NoCapacity", "RunCheckFailed", "SandboxFailed",
  "LoginUnavailable", "GitHubAuthFailed", "CloneFailed", "BranchMismatch"];

export async function runsView(ctx) {
  const data = await ctx.data();
  const rows = data.runs.slice(0, 200).map((run) => {
    const phase = phaseOf(run);
    return [
      chip(phase.tone, phase.icon, phase.label),
      link(route("runs", run.name), { class: "cell-main" }, h("span", { class: "clamp" }, quoted(taskOf(run))), h("span", { class: "muted small" }, run.spec.profile)),
      h("span", { class: "small" }, when(started(run)) + " by ", inline(run.spec.trigger === "schedule" ? "schedule" : run.spec.requestedBy)),
      h("span", { class: "small nowrap" }, took(run)),
      h("span", { class: "small muted" }, reasonShort(run)),
    ];
  });
  return h("div", { class: "page", "data-title": "Runs" },
    header("Runs", { sub: "What the workers did, newest first.", actions: button("Refresh", { kind: "quiet", iconName: "refresh", onPress: () => nav.reload() }) }),
    rows.length ? card({ class: "flush" }, table(["", "Task", "Started", "Took", "Why it ended"], rows, "stack"))
      : empty("play", "No runs yet", "A run starts from a worker’s page, from its schedule or from an agent through MCP."));
}

// explain turns a reason code into what happened and what to do.
function explain(ctx, run, data) {
  const reason = run.status.reason;
  const name = run.spec.profile;
  const worker = data.workers.find((w) => w.name === name);
  const harness = worker && data.harnesses.get(worker.spec.harness);
  const used = run.status.logins || {};
  const repo = worker && (worker.spec.repos[0] || {}).slug;
  const untouched = BEFORE_WORK.includes(reason) && repo ? [" Nothing was changed in ", inline(repo), "."] : null;
  const owner = ctx.can("logins:write");
  const rotate = (login) => login && owner && buttonLink("Rotate " + login, "/logins?rotate=" + encodeURIComponent(login), { kind: "primary", iconName: "key" });
  const settings = worker && ctx.can("profiles:write") && buttonLink("Open settings", route("workers", name, "settings"), { iconName: "pencil" });
  const out = { tone: "err", iconName: "alert", actions: [] };
  const set = (title, text, ...actions) => Object.assign(out, { title, text, actions: actions.filter(Boolean) });

  switch (reason) {
    case "ModelLoginRejected": {
      const login = data.login.get(used.model);
      const codex = login && login.kind === "codex-credentials";
      const claude = login && login.kind.startsWith("claude");
      const expired = login && login.expiresAt && new Date(login.expiresAt) < new Date(run.status.completionTime || Date.now());
      out.iconName = "key";
      set(codex ? "Codex did not accept the login" : claude ? "Claude did not accept the login" : "The model server did not accept the key",
        ["The " + (login ? KINDS[login.kind].label : "login") + " ", quoted(used.model), expired ? " expired " + ago(login.expiresAt) + ". " : " was refused. ",
          codex ? "Sign in to Codex locally and rotate this login with the current auth.json." : name + " cannot run until you replace it."], rotate(used.model));
      // Said from inside the sandbox, where the code of the run also runs.
      out.tip = "The run itself reported this. If you do not trust its task or repository, check the login before you replace it." +
        (login && login.kind === "claude-credentials" ? " Tip: a Claude subscription token lasts about a year; login files expire in hours or days." : "");
      break;
    }
    case "GitHubAuthFailed":
      out.iconName = "key";
      set("GitHub did not accept the token", ["GitHub refused the token ", quoted(used.github), "."], rotate(used.github));
      break;
    case "CloneFailed":
      set("The repository could not be fetched", ["GitHub did not deliver ", inline(repo || "the repository"),
        ". Check that it exists and that the token ", quoted(used.github), " may see it. It can also be a rate limit or a passing network problem."]);
      break;
    case "BranchMismatch":
      set("The worker does not start from the default branch", ["It starts from ", inline(worker ? (worker.spec.repos[0] || {}).branch : "its branch"),
        ", but GitHub has another default branch for the repository. A run stops here until the two agree."], settings);
      break;
    case "SSHHostKeyMismatch":
      out.iconName = "key";
      set("A machine showed a different host key", ["The run reported that the key pinned in ", quoted((used.access || []).join(", ")),
        " does not match. Check on the machine itself why it changed before you save the new host key."]);
      break;
    case "PolicyRefused": {
      const lines = worker ? policyLines(data.policy, harness && harness.spec, worker.spec) : "";
      const noEndpoint = harness && data.policy && !(data.policy.modelEndpoints || []).includes(modelAddress(harness.spec));
      out.iconName = "shield";
      set(noEndpoint ? name + " may not use its model address" : name + " may not run with its settings",
        noEndpoint ? ["The run was not started. The policy does not list ", inline(modelAddress(harness.spec)), ". Ask whoever manages the cluster to add it in Git."]
          : ["The run was not started. ", inline(run.status.message || "")]);
      out.lines = lines;
      break;
    }
    case "NotApproved":
      out.iconName = "shield";
      out.tone = "warn";
      set(name + " was not approved", ["The run was not started."], ctx.can("profiles:validate") && buttonLink("Review and approve", route("workers", name, "approve"), { kind: "primary" }));
      break;
    case "ProfileNotFound":
      set("The worker does not exist", ["The run was not started: there is no worker named ", quoted(name), "."]);
      break;
    case "RunCheckFailed":
      set("The launcher refused the run", ["Its last check of the settings against the policy and the logins failed before anything started."], settings);
      break;
    case "SandboxFailed":
      set("The sandbox did not start", ["The cluster could not start or isolate the sandbox. Whoever manages the cluster can see why."]);
      break;
    case "LoginUnavailable":
      out.iconName = "key";
      set("A saved login value could not be read", ["Save the value of the worker’s logins again, then run it."], buttonLink("Open logins", "/logins", { iconName: "key" }));
      break;
    case "NoCapacity":
      set("The cluster had no room", ["The run was not scheduled in time. Run it again later, or ask for less CPU and memory."], settings);
      break;
    case "OutOfTime":
      out.tone = "warn";
      out.iconName = "clock";
      set("The run ran out of time", ["It was stopped" + (worker ? " after " + duration(worker.spec.budget.sessionSeconds) : "") + ". It may have changed ",
        inline(repo || "the repository"), " before that."], settings);
      break;
    case "HarnessFailed":
      set("The agent stopped with an error", ["The log below shows what it did last."]);
      break;
    case "NoResult":
    case "LauncherLost":
    case "LauncherFailed":
      set("The run stopped without a result", ["Something failed around the agent. The log and the technical detail say more."]);
      break;
    default:
      set(run.status.phase === "Rejected" ? "The run was refused" : run.status.phase === "TimedOut" ? "The run ran out of time" : "The run failed",
        [inline(run.status.message || "No reason was recorded.")]);
  }
  if (untouched) {
    out.text = [...out.text, ...untouched];
  }
  return out;
}

const TITLES = { Queued: "Run waiting", Starting: "Run starting", Running: "Running", Succeeded: "Run succeeded",
  Failed: "Run failed", TimedOut: "Run out of time", Cancelled: "Run cancelled", Rejected: "Run refused" };

const STEPS = { admitted: "Checked and admitted", "sandbox-ready": "Sandbox started", "gate-passed": "Network limits verified",
  "credentials-sent": "Logins handed over", "harness-started": "Agent started", "cleanup-done": "Cleaned up" };

function timeline(run, harness) {
  const s = run.status;
  const rows = [];
  const row = (label, at, tone, iconName) => rows.push(h("li", { class: tone }, icon(iconName || "check-circle"), h("span", { class: "grow" }, label), h("span", { class: "muted small" }, at ? clock(at, true) : "")));
  row("Queued", run.createdAt, "ok");
  // The launcher marks the agent as started when it hands over to the
  // sandbox, which can still fail before the agent runs.
  for (const step of (s.steps || []).filter((x) => !(x.name === "harness-started" && BEFORE_WORK.includes(s.reason)))) {
    const label = step.name === "harness-started" && harness ? (harness.spec.harness === "codex" ? "Codex started" : harness.spec.harness === "claude-code" ? "Claude Code started" : "Agent started") : STEPS[step.name] || step.name;
    row(label, step.at, "ok");
  }
  if (finished(run)) {
    const phase = phaseOf(run);
    row(phase.label + (took(run) && s.phase !== "Succeeded" ? " after " + took(run) : ""), s.completionTime, phase.tone, phase.icon);
  } else {
    row(s.phase === "Queued" ? "Waiting for a slot" + (s.queuePosition ? ", position " + s.queuePosition : "") : "Working", null, "info", "spinner");
  }
  return h("ul", { class: "timeline" }, rows);
}

// logCard shows the log of a run as plain text.
function logCard(ctx, run) {
  let tail = 200;
  let abort = null;
  const view = h("pre", { class: "log text", tabindex: "0", "aria-label": "Log" });
  const size = h("span", { class: "muted small grow" });
  const note = h("p", { class: "muted small" });
  const stop = () => {
    if (abort) {
      abort.abort();
      abort = null;
    }
  };
  ctx.onLeave(stop);
  const load = async (follow) => {
    stop();
    const mine = new AbortController();
    abort = mine;
    view.replaceChildren();
    note.textContent = "";
    size.textContent = "last " + tail + " lines";
    followButton.querySelector("span").textContent = follow ? "Stop following" : "Follow";
    let lines = 0;
    try {
      await logs(run.name, {
        tail, follow, signal: mine.signal,
        onText: (text) => {
          if (abort !== mine) {
            return;
          }
          const end = view.scrollTop + view.clientHeight >= view.scrollHeight - 4;
          view.append(visible(text));
          lines += text.length;
          // A long-lived follow keeps a bounded page.
          while (view.childNodes.length > 20000) {
            view.firstChild.remove();
          }
          if (end) {
            view.scrollTop = view.scrollHeight;
          }
        },
      });
      if (abort === mine && !lines) {
        note.textContent = "The log is empty.";
      }
      if (abort === mine && follow) {
        followButton.querySelector("span").textContent = "Follow";
        abort = null;
        nav.reload();
      }
    } catch (err) {
      if (!mine.signal.aborted) {
        note.textContent = err.status === 409 ? "There is no log: the run has no launcher pod, or it is already gone." : "Cannot read the log: " + err.message;
      }
    }
  };
  const followButton = button("Follow", {
    kind: "quiet", size: "sm", iconName: "play", disabled: finished(run),
    onPress: () => {
      if (followButton.querySelector("span").textContent === "Follow") {
        load(true);
      } else {
        stop();
        followButton.querySelector("span").textContent = "Follow";
      }
    },
  });
  const more = button("More lines", {
    kind: "quiet", size: "sm",
    onPress: () => {
      tail = Math.min(5000, tail * 5);
      more.disabled = tail >= 5000;
      load(false);
    },
  });
  load(false);
  return card({ class: "log-card" }, h("div", { class: "card-head" }, h("h2", null, "Log"), size, followButton, more),
    writtenNote("Written by the run. Shown as plain text, never as a link or formatting. Known secret values are replaced with [REDACTED]."),
    view, note);
}

export async function runView(ctx) {
  const [name] = ctx.params;
  const data = await ctx.data();
  const run = await api("GET", path("runs", name));
  const worker = data.workers.find((w) => w.name === run.spec.profile);
  const harness = worker && data.harnesses.get(worker.spec.harness);
  const phase = phaseOf(run);
  const message = h("div");
  const act = (label, request, iconName) => button(label, {
    iconName, disabled: !ctx.can("runs:write"),
    onPress: async (e) => {
      const target = e.currentTarget;
      target.disabled = true;
      try {
        const out = await request();
        if (out.name === name) {
          nav.reload();
        } else {
          nav.go(route("runs", out.name));
        }
      } catch (err) {
        target.disabled = false;
        message.replaceChildren(errorText(err));
      }
    },
  });
  const again = () => act("Run again", () => api("POST", "/v1/runs", { profile: run.spec.profile, task: run.spec.task || "", memory: run.spec.memory }), "refresh");
  const action = finished(run) ? (worker ? again() : null) : act("Stop run", () => api("POST", path("runs", name, "cancel")), "stop");

  let outcome = null;
  if (["Failed", "TimedOut", "Rejected"].includes(run.status.phase)) {
    const why = explain(ctx, run, data);
    outcome = card({ class: "outcome " + why.tone },
      h("span", { class: "tile " + why.tone }, icon(why.iconName)),
      h("div", { class: "grow" }, h("h2", null, why.title), h("p", null, why.text), why.lines && copyable(why.lines),
        h("div", { class: "row" }, why.actions, worker && run.status.phase !== "Rejected" ? again() : null, why.tip && h("span", { class: "muted small" }, why.tip))));
  }

  const by = run.spec.trigger === "schedule" ? ["its schedule"] : ["token ", quoted(run.spec.requestedBy), ", by hand"];
  const side = card({ class: "side-card" }, h("h2", null, "Run"), timeline(run, harness),
    definitions([
      ["Started by", by],
      run.status.profileVersion && ["Worker version", String(run.status.profileVersion)],
      harness && ["Model", inline(modelName(harness))],
    ]),
    disclosure("code", "Technical detail", phase.label + (run.status.exitCode !== undefined && run.status.exitCode !== null ? " · exit code " + run.status.exitCode : ""),
      definitions([
        ["Name", inline(run.name)], ["Phase", run.status.phase || "none"],
        run.status.reason && ["Reason", inline(run.status.reason)],
        run.status.message && ["Message", inline(run.status.message)],
        run.status.jobName && ["Job", inline(run.status.jobName)],
        run.status.podName && ["Pod", inline(run.status.podName)],
      ])));

  if (!finished(run)) {
    const timer = window.setInterval(async () => {
      const now = await api("GET", path("runs", name)).catch(() => null);
      if (now && ctx.current() && (now.status.phase !== run.status.phase || (now.status.steps || []).length !== (run.status.steps || []).length)) {
        nav.reload();
      }
    }, 5000);
    ctx.onLeave(() => window.clearInterval(timer));
  }

  const log = run.status.jobName ? logCard(ctx, run) : card(null, h("h2", null, "Log"), h("p", { class: "muted small" }, "No log: the run did not start."));
  return h("div", { class: "page", "data-title": TITLES[run.status.phase] || "Run" },
    header(TITLES[run.status.phase] || "Run", {
      crumbs: [["Workers", "/workers"], [run.spec.profile, worker ? route("workers", run.spec.profile) : null], [shortRun(name)]],
      chips: chip(phase.tone, phase.icon, phase.label),
      sub: [run.spec.profile + " · " + ago(started(run)) + (took(run) ? " · " + (finished(run) ? "took " : "running for ") + took(run) : "")],
      actions: action,
    }),
    run.spec.cancel && !finished(run) && callout("info", "info", "Stopping the run."),
    outcome, message,
    h("div", { class: "split run-split" },
      h("div", { class: "column" },
        card(null, h("h2", null, "Task"),
          run.spec.task ? [writtenNote("Written by the token ", quoted(run.spec.requestedBy), ". Shown as plain text, never as a link or formatting."), block(run.spec.task, "quote")]
            : h("p", { class: "muted small" }, "No task of its own: the run followed the standing instructions.")),
        log),
      side));
}

