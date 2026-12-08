// The same things in the words of the API, for people who use kubectl.

import { api } from "./api.js";
import { block, h, inline } from "./dom.js";
import { policyTiles } from "./home.js";
import { usersOf } from "./model.js";
import { card, copyable, definitions, empty, header, link, route, table } from "./ui.js";

// yaml writes a value of the API as YAML. Strings that could be read as
// something else are quoted as JSON, which YAML accepts.
export function yaml(value, indent = "") {
  const scalar = (v) => {
    if (typeof v !== "string") {
      return JSON.stringify(v);
    }
    return /^[A-Za-z_./~][A-Za-z0-9 _./:@~-]*$/.test(v) && !/^(true|false|null|yes|no|on|off|y|n|~)$/i.test(v) && !/: |:$| $/.test(v) ? v : JSON.stringify(v);
  };
  const nested = (v) => v !== null && typeof v === "object" && Object.keys(v).length > 0;
  const leaf = (v) => (v !== null && typeof v === "object" ? (Array.isArray(v) ? "[]" : "{}") : scalar(v));
  if (!nested(value)) {
    return indent + leaf(value);
  }
  if (Array.isArray(value)) {
    return value.map((v) => nested(v) ? indent + "- " + yaml(v, indent + "  ").slice(indent.length + 2) : indent + "- " + leaf(v)).join("\n");
  }
  return Object.entries(value).filter(([, v]) => v !== undefined).map(([k, v]) =>
    nested(v) ? indent + scalar(k) + ":\n" + yaml(v, indent + "  ") : indent + scalar(k) + ": " + leaf(v)).join("\n");
}

export async function advancedBody(data, worker) {
  const spec = worker.spec;
  const harness = data.harnesses.get(spec.harness);
  const names = [spec.github, harness && harness.spec.login, ...(spec.ssh || []), spec.git && spec.git.signingKey, ...(spec.homeFiles || []).map((f) => f.login)];
  const logins = [...new Set(names.filter(Boolean))].map((n) => data.login.get(n)).filter(Boolean);
  const rows = [
    ["AgentProfile", inline(worker.name), "the worker"],
    harness && ["HarnessProfile", inline(harness.name), ["the model setup: ", inline(harness.spec.harness + " " + harness.spec.version + ", model " + harness.spec.model + ", endpoint " + harness.spec.endpoint)]],
    ...logins.map((l) => ["Login", inline(l.name), inline(l.kind + (l.repos && l.repos.length ? ", repos " + l.repos.join(", ") : "") + (l.destinations ? ", " + l.destinations.join(", ") : ""))]),
  ].filter(Boolean);
  const status = { version: worker.status.version, conditions: (worker.status.conditions || []).map((c) => ({ type: c.type, status: c.status, reason: c.reason, message: c.message || undefined })) };
  const text = "# AgentProfile " + worker.name + " (read-only here; edit with the API or kubectl)\n" + yaml({ spec, status });
  return h("div", { class: "column" },
    card(null, h("h2", null, "Objects behind this worker"),
      h("p", { class: "muted small" }, "The same worker in the API’s own words, for people who use kubectl or the API."),
      table(["Kind", "Name", "What it is"], rows, "stack"),
      h("p", { class: "muted small" }, "AgentPolicy “default” is in Git and sets the ceiling for all of them.")),
    card(null, h("h2", null, "As YAML"), copyable(text)));
}

export async function policyView(ctx) {
  const data = await ctx.data();
  return h("div", { class: "page", "data-title": "Policy" },
    header("Policy", { sub: "The ceiling for every worker. It is kept in Git by whoever runs the cluster; this page only reads it." }),
    data.policy ? [
      card(null, h("h2", null, "What it allows"), policyTiles(data.policy)),
      card(null, h("h2", null, "As YAML"), copyable("# AgentPolicy \"default\"\n" + yaml({ spec: data.policy }))),
    ] : empty("shield", "There is no policy yet", "Nothing can run until whoever runs the cluster adds an AgentPolicy named default."));
}

export async function objectsView(ctx) {
  const data = await ctx.data();
  const versions = await api("GET", "/v1/harness-versions");
  const harnesses = [...data.harnesses.values()];
  const used = (name) => data.workers.filter((w) => w.spec.harness === name).map((w) => w.name).join(", ") || "nothing";
  return h("div", { class: "page", "data-title": "Objects" },
    header("Objects", { sub: "The Kubernetes objects behind the pages, with their own names." }),
    card(null, h("h2", null, "AgentProfile (workers)"),
      data.workers.length ? table(["Name", "Harness profile", "GitHub login"], data.workers.map((w) =>
        [link(route("workers", w.name, "advanced"), null, w.name), inline(w.spec.harness), inline(w.spec.github)]), "stack")
        : h("p", { class: "muted small" }, "None.")),
    card(null, h("h2", null, "HarnessProfile (model setups)"),
      harnesses.length ? harnesses.map((x) => h("div", { class: "object" },
        h("h3", null, inline(x.name)), h("p", { class: "muted small" }, "Used by ", inline(used(x.name))),
        block(yaml({ spec: x.spec }), "code"))) : h("p", { class: "muted small" }, "None.")),
    card(null, h("h2", null, "Login"),
      data.logins.length ? table(["Name", "Kind", "Used by"], data.logins.map((l) => [inline(l.name), l.kind, inline(usersOf(l.name, data).join(", ") || "nothing")]), "stack")
        : h("p", { class: "muted small" }, "None.")),
    card(null, h("h2", null, "Installed harness versions"),
      definitions(Object.entries(versions).map(([k, v]) => [k, inline((v || []).join(", "))]))),
    );
}

