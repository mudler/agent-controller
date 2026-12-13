// Run with node --experimental-default-type=module --test internal/server/ui_*_test.mjs
import assert from "node:assert/strict";
import test from "node:test";
import { modelAddress, modelName, policyLines, workerLogins } from "./web/model.js";
import { newDraft, openCodeEndpoint, plan } from "./web/wizard.js";

function setup(provider, login, address, harnesses = new Map()) {
  const draft = newDraft();
  draft.github.login = "github";
  draft.repos = [{ slug: "example/repo", branch: "main" }];
  Object.assign(draft.model, { kind: "opencode", name: "test-model", provider, login, address, key: "ignored" });
  return plan(draft, { logins: [], workers: [], harnesses }, { opencode: ["other", "1.19.6"] });
}

test("OpenCode uses saved logins and sends addresses only for custom endpoints", () => {
  for (const [provider, login, endpoint] of [
    ["localai", "", "http://local.example.com:8080/v1"],
    ["localai", "local-key", "https://local.example.com/v1"],
    ["openai-compatible", "api-key", "https://example.com/v1"],
    ["chatgpt", "codex-file"],
    ["go", "go-key"],
    ["free", ""],
  ]) {
    const p = setup(provider, login || (provider === "free" ? "stale-key" : ""), endpoint || "https://ignored.example.com");
    const spec = { harness: "opencode", config: { provider }, version: "1.19.6", model: "test-model" };
    if (login) spec.login = login;
    if (endpoint) spec.endpoint = endpoint;
    assert.deepEqual(p.harness, spec);
    assert.deepEqual(p.logins, []);
    assert.match(modelName(spec), /OpenCode .*test-model/);
    const harnesses = new Map([[p.harnessName, p.newHarness]]);
    assert.deepEqual(workerLogins(p.workers[0], { harnesses }), login ? ["github", login] : ["github"]);
    assert.equal(setup(provider, login, endpoint || "", harnesses).newHarness, null);
    const address = endpoint || (provider === "chatgpt" ? "https://chatgpt.com" : "https://opencode.ai");
    assert.equal(modelAddress(spec), address);
    const lines = policyLines({}, spec, { egress: { mode: "all" } });
    assert.ok(lines.includes(address));
    assert.ok(lines.includes(new URL(address).hostname + ":" + (new URL(address).port || "443")));
  }
});

test("OpenCode keeps a custom model ID and sanitizes the setup name", () => {
  const draft = newDraft();
  draft.github.login = "github";
  Object.assign(draft.model, { kind: "opencode", name: "Team/My.Model:1", provider: "localai", address: "https://example.com/v1" });
  const result = plan(draft, { logins: [], workers: [], harnesses: new Map() }, { opencode: ["1.19.6"] });
  assert.equal(result.harness.model, "Team/My.Model:1");
  assert.equal(result.harnessName, "opencode-team-my-model-1");
});

test("OpenCode excludes subscription hosts from custom endpoints", () => {
  for (const host of ["ChatGPT.com", "OpenCode.AI"]) {
    assert.equal(openCodeEndpoint("https://" + host + ".:443/v1", false), false);
    assert.equal(openCodeEndpoint("http://" + host + ":8080/models", true), false);
  }
  assert.equal(openCodeEndpoint("https://api.openai.com/v1", false), true);
  assert.equal(openCodeEndpoint("http://local.example.com:8080/v1", false), false);
  assert.equal(openCodeEndpoint("http://local.example.com:8080/v1", true), true);
});
