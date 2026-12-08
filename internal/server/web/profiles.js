// Profiles page: list, review and approve. The token stays in a variable for
// this page only. Every value from the API may have been written by an agent:
// it is only ever added as text, and characters that hide or imitate others
// are marked.
"use strict";

let token = "";
// The review on screen. Approve sends exactly its digest.
let shown = null;
// Counts loads, so that a late answer never replaces a newer one.
let generation = 0;
let counts = { hidden: 0, foreign: 0 };

const $ = (id) => document.getElementById(id);

// Invisible, reordering, control, combining and unusual space characters.
const HIDDEN = /[\p{Cc}\p{Cf}\p{Co}\p{Cn}\p{Cs}\p{Zl}\p{Zp}\p{M}\p{Default_Ignorable_Code_Point}⠀]|(?! )\p{Zs}/u;

function span(className, text) {
  const s = document.createElement("span");
  s.className = className;
  s.textContent = text;
  return s;
}

function code(ch) {
  return "U+" + ch.codePointAt(0).toString(16).toUpperCase().padStart(4, "0");
}

// visible returns the nodes that show a value as text.
function visible(value) {
  const out = document.createDocumentFragment();
  const text = String(value == null ? "" : value);
  let plain = "";
  const flush = () => {
    if (plain) {
      out.append(document.createTextNode(plain));
      plain = "";
    }
  };
  // Long runs of blank lines or spaces can push content out of sight.
  const parts = text.split(/(\n{6,}| {24,})/);
  parts.forEach((part, index) => {
    if (index % 2 === 1) {
      flush();
      counts.hidden += 1;
      const what = part[0] === "\n" ? part.length - 1 + " empty lines" : part.length + " spaces";
      out.append(span("hidden-char", "[" + what + "]"), document.createTextNode(part[0] === "\n" ? "\n" : " "));
      return;
    }
    for (const ch of part) {
      if (ch !== "\n" && ch !== "\t" && HIDDEN.test(ch)) {
        flush();
        counts.hidden += 1;
        out.append(span("hidden-char", "[" + code(ch) + "]"));
      } else if (ch.codePointAt(0) > 126) {
        flush();
        counts.foreign += 1;
        const s = span("foreign-char", ch);
        s.title = code(ch);
        out.append(s);
      } else {
        plain += ch;
      }
    }
  });
  flush();
  return out;
}

function el(tag, text) {
  const e = document.createElement(tag);
  if (text !== undefined) {
    e.textContent = text;
  }
  return e;
}

function inline(value) {
  const s = el("span");
  s.className = "text";
  s.append(visible(value));
  return s;
}

function block(value) {
  const pre = el("pre");
  pre.className = "text";
  pre.append(visible(value));
  return pre;
}

function setStatus(text) {
  $("status").textContent = text;
}

async function api(method, path, body) {
  const opts = { method, headers: { Authorization: "Bearer " + token }, cache: "no-store" };
  if (body !== undefined) {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const resp = await fetch(path, opts);
  const data = await resp.json().catch(() => ({}));
  if (!resp.ok) {
    const e = data.error || {};
    const err = new Error((e.field ? e.field + ": " : "") + (e.reason || resp.statusText));
    err.status = resp.status;
    throw err;
  }
  return data;
}

// The profile named in the address, or "" for the list.
function route() {
  const match = /^\/profiles\/([a-z0-9]([-a-z0-9.]*[a-z0-9])?)$/.exec(window.location.pathname);
  return match ? match[1] : "";
}

function clear() {
  shown = null;
  $("approve").disabled = true;
  $("review").hidden = true;
  $("list").replaceChildren();
  for (const id of ["state", "warnings", "body"]) {
    $(id).replaceChildren();
  }
}

async function show() {
  const mine = ++generation;
  const name = route();
  clear();
  $("result").textContent = "";
  $("title").textContent = name ? "Profile " + name : "Profiles";
  document.title = $("title").textContent;
  if (!token) {
    setStatus("Enter your token to read " + (name ? "this profile." : "the profiles."));
    return;
  }
  setStatus("Loading...");
  try {
    if (name) {
      const review = await api("GET", "/v1/profiles/" + encodeURIComponent(name) + "/review");
      if (mine === generation) {
        render(review);
        setStatus("");
      }
    } else {
      const profiles = await api("GET", "/v1/profiles");
      if (mine === generation) {
        renderList(profiles);
        setStatus(profiles.length + " profiles");
      }
    }
  } catch (err) {
    if (mine === generation) {
      setStatus("Error: " + err.message);
    }
  }
}

function navigate(path) {
  window.history.pushState(null, "", path);
  show();
}

function link(a, path) {
  a.href = path;
  a.addEventListener("click", (event) => {
    if (event.button === 0 && !event.ctrlKey && !event.metaKey && !event.shiftKey) {
      event.preventDefault();
      navigate(path);
    }
  });
  return a;
}

function renderList(profiles) {
  // What waits for the owner comes first.
  const sorted = [...profiles].sort((a, b) => Number(a.approved) - Number(b.approved) || a.name.localeCompare(b.name));
  for (const p of sorted) {
    const li = el("li");
    const state = p.approved ? "Approved" : p.spec.validated ? "Approval out of date" : "Needs approval";
    const invalid = (p.status.conditions || []).find((c) => c.type === "Valid" && c.status === "False");
    li.append(link(el("a", p.name), "/profiles/" + encodeURIComponent(p.name)), span("tag " + (p.approved ? "ok" : "wait"), state));
    if (invalid) {
      li.append(span("tag bad", "Not valid"));
    }
    const detail = el("div");
    detail.className = "label";
    const has = [p.spec.ssh && "SSH", p.spec.git && "git identity", p.spec.homeFiles && "home files"].filter(Boolean);
    detail.append(inline((p.spec.repos || []).map((r) => r.slug).join(", ") + " with " + p.spec.harness +
      (has.length ? ", gives " + has.join(", ") : "")));
    li.append(detail);
    $("list").append(li);
  }
}

function section(title, ...nodes) {
  const s = el("section");
  s.append(el("h2", title), ...nodes);
  $("body").append(s);
  return s;
}

function terms(pairs) {
  const dl = el("dl");
  for (const [name, value] of pairs) {
    const dd = el("dd");
    dd.append(value instanceof Node ? value : inline(value));
    dl.append(el("dt", name), dd);
  }
  return dl;
}

function bullets(values, empty) {
  if (!values.length) {
    return el("p", empty);
  }
  const ul = el("ul");
  for (const v of values) {
    const li = el("li");
    li.append(v instanceof Node ? v : inline(v));
    ul.append(li);
  }
  return ul;
}

function size(text) {
  const note = el("div", (text.replace(/\n$/, "").split("\n").length) + " lines, " + text.length + " characters");
  note.className = "label";
  return note;
}

function duration(seconds) {
  return seconds >= 120 ? Math.round(seconds / 60) + " minutes" : seconds + " seconds";
}

function renderChanges(r) {
  if (!r.lastApproval) {
    section("Changes since the last approval", el("p", "No earlier approval is recorded. Read the whole profile."));
    return;
  }
  const head = el("p");
  head.append("Last approved on " + r.lastApproval.at + " by ", inline(r.lastApproval.by), ".");
  const s = section("Changes since the last approval", head);
  const list = r.changes || [];
  if (!list.length) {
    s.append(el("p", "Nothing shown on this page changed since then."));
  }
  for (const c of list) {
    const h = el("h3");
    h.append(inline(c.field));
    const was = el("div", c.before ? "Before" : "Added");
    was.className = "label";
    s.append(h, was);
    if (c.before) {
      const before = block(c.before);
      before.classList.add("before");
      const now = el("div", c.after ? "Now" : "Removed");
      now.className = "label";
      s.append(before, now);
    }
    if (c.after) {
      s.append(block(c.after));
    }
  }
}

function render(r) {
  const spec = r.spec;
  counts = { hidden: 0, foreign: 0 };
  const problems = r.problems || [];

  const state = $("state");
  let text = "Needs your approval. Runs of this profile are refused until you approve it.";
  let kind = "wait";
  if (problems.length) {
    text = "Not valid. It cannot be approved until this is fixed.";
    kind = "bad";
  } else if (r.approved) {
    text = "Approved. Runs can use this profile as it is now.";
    kind = "ok";
  } else if (spec.validated) {
    text = "The approval is out of date. Runs are refused until you approve it again.";
  }
  state.className = "banner " + kind;
  state.append(text);
  if (problems.length) {
    state.append(bullets(problems.map((p) => p.field + ": " + p.reason), ""));
  }
  if (r.lastChangedBy) {
    const by = el("div");
    by.className = "label";
    by.append("Last changed by token ", inline(r.lastChangedBy));
    state.append(by);
  }

  const logins = new Map((r.logins || []).map((l) => [l.name, l]));
  const destinations = [];
  for (const name of spec.ssh || []) {
    const login = logins.get(name);
    for (const d of (login && login.destinations) || []) {
      destinations.push(d + " (key of login " + name + ")");
    }
    if (!login) {
      destinations.push("unknown: login " + name + " does not exist");
    }
  }
  const anyHost = spec.egress.mode === "all";
  const signing = spec.git && spec.git.signingKey;
  const files = spec.homeFiles || [];

  const can = [
    "Work on " + (spec.repos || []).map((x) => x.slug + " (branch " + x.branch + ")").join(", ") + " with the GitHub token of login " + spec.github + ".",
    anyHost ? "Send data to ANY public HTTPS host." : "Send data to these hosts: " + (r.hosts.join(", ") || "none") + ".",
  ];
  if (destinations.length) {
    can.push("Log in over SSH and run any command that the account allows: " + destinations.join("; ") + ".");
  }
  if (signing) {
    can.push("Sign commits and tags with the key of login " + signing + ".");
  }
  for (const f of files.filter((x) => x.login)) {
    can.push("Read the secret of login " + f.login + " (as the file " + f.path + ").");
  }
  const allows = section("What an approval allows", bullets(can, ""));
  const guarded = Boolean((spec.ssh && spec.ssh.length) || spec.git || files.length);
  allows.append(el("p", guarded
    ? "This profile has access. The approval holds for exactly this version: any change to the prompt, budget, schedule, resources, harness, model or logins removes it."
    : "Later changes of the prompt, model, budget or schedule keep the approval. Changes of the repository, logins, network or harness remove it."));

  renderChanges(r);

  section("Prompt", block(spec.prompt), size(spec.prompt));

  section("Repository", terms((spec.repos || []).flatMap((x) => [["Repository", x.slug], ["Branch", x.branch]]).concat([["GitHub login", spec.github]])));

  section("Harness and model", terms([
    ["Harness profile", spec.harness],
    ["Harness", r.harness.harness + " " + r.harness.version],
    ["Model", r.harness.model],
    ["Model endpoint", r.harness.endpoint],
    ["Model login", r.harness.login],
    ["Harness settings", r.harness.config ? block(JSON.stringify(r.harness.config, null, 2)) : "none"],
  ]));

  section("Network", el("p", anyHost ? "Open egress: any public HTTPS host on port 443." : "Only these HTTPS hosts:"),
    bullets(anyHost ? [] : r.hosts, ""));

  section("SSH destinations", bullets(destinations, "None."));

  section("Git identity", spec.git ? terms([
    ["Name", spec.git.name],
    ["Email", spec.git.email],
    ["Commit signing", signing ? "with the key of login " + signing : "off"],
  ]) : el("p", "None set: the launcher uses its own default."));

  const home = section("Home files");
  if (!files.length) {
    home.append(el("p", "None."));
  } else {
    home.append(el("p", "A file can make a tool or shell run commands. Read each one."));
  }
  for (const f of files) {
    const h = el("h3");
    h.append(inline("~/" + f.path), " (mode " + (f.mode || "0600") + ")");
    home.append(h);
    if (f.login) {
      const p = el("p");
      p.append("Secret file from login ", inline(f.login), ". Its content is not shown.");
      home.append(p);
    } else {
      home.append(block(f.content || ""), size(f.content || ""));
    }
  }

  section("Budget and schedule", terms([
    ["One session", duration(spec.budget.sessionSeconds) + ", at most " + spec.budget.iterations + " iterations"],
    ["Parallel runs", String(spec.maxParallel)],
    ["Resources", "CPU " + spec.resources.cpu + ", memory " + spec.resources.memory + ", workspace " + spec.resources.workspace + ", tmp " + spec.resources.tmp],
    ["Schedule", spec.schedule ? spec.schedule.cron + " " + (spec.schedule.timeZone || "UTC") + (spec.schedule.suspend ? " (suspended)" : "") : "none: runs start only when someone asks"],
    ["Memory between runs", spec.memory + (spec.memory === "enabled" ? ": a later run can read what an earlier one saved" : "")],
  ]));

  section("Logins used", bullets((r.logins || []).map((l) =>
    l.name + ": " + l.kind + (l.destinations ? ", " + l.destinations.join(", ") : "") +
    (l.repos && l.repos.length ? (l.repos.includes("*") ? ", all repositories" : ", repositories " + l.repos.join(", ")) : "") + (l.description ? ", " + l.description : "")), "None."));

  const raw = el("details");
  raw.append(el("summary", "The profile as stored (JSON)"), block(JSON.stringify(spec, null, 2)));
  $("body").append(raw);

  if (counts.hidden) {
    const w = el("p", "Warning: this profile contains hidden or layout characters. They are marked in red below. They can make text read differently from what it does.");
    w.className = "warning";
    $("warnings").append(w);
  }
  if (counts.foreign) {
    const w = el("p", "Note: some characters are not plain ASCII. They are highlighted: check that none imitates another letter.");
    w.className = "label";
    $("warnings").append(w);
  }

  shown = { name: r.name, digest: r.digest };
  $("approve").disabled = problems.length > 0;
  $("review").hidden = false;
}

async function approve() {
  const review = shown;
  if (!review || !window.confirm("Approve profile " + review.name + " as shown?")) {
    return;
  }
  $("approve").disabled = true;
  $("result").textContent = "Approving...";
  try {
    await api("POST", "/v1/profiles/" + encodeURIComponent(review.name) + "/validate", { digest: review.digest });
    await show();
    $("result").textContent = "Approved.";
  } catch (err) {
    if (err.status === 409) {
      // Show the new version. Approving it takes a new click.
      await show();
      $("result").textContent = "Not approved: the profile or its logins changed while you were reading. This is the new version. Read it again.";
      setStatus($("result").textContent);
      return;
    }
    $("approve").disabled = false;
    $("result").textContent = err.status === 403
      ? "Not approved: this token cannot approve profiles. Use the owner token."
      : "Not approved: " + err.message;
  }
}

function load() {
  token = $("token").value.trim();
  show();
}

document.addEventListener("DOMContentLoaded", () => {
  $("load").addEventListener("click", load);
  $("token").addEventListener("keydown", (event) => {
    if (event.key === "Enter") {
      load();
    }
  });
  link($("all"), "/profiles");
  $("approve").addEventListener("click", approve);
  $("refresh").addEventListener("click", show);
  window.addEventListener("popstate", show);
  show();
});
