// Run with node --experimental-default-type=module --test internal/server/ui_codex_test.mjs
import assert from "node:assert/strict";
import test from "node:test";
import { codexValue } from "./web/secrets.js";
import { loginHealth, policyLines } from "./web/model.js";
import { newDraft, plan } from "./web/wizard.js";

const versions = { codex: ["0.177.4", "other"], nib: ["n"], "claude-code": ["c"] };
function setup(model, harnesses = new Map()) {
  const draft = newDraft();
  draft.github.login = "github";
  draft.repos = [{ slug: "example/repo", branch: "main" }];
  Object.assign(draft.model, { name: "test-model", ...model });
  return plan(draft, { logins: [], workers: [], harnesses }, versions);
}

test("Codex import keeps only the account and short-lived token", async () => {
  const tokens = { access_token: "access", account_id: "account" };
  const file = new Blob([JSON.stringify({ OPENAI_API_KEY: "unused", tokens: { ...tokens, refresh_token: "local", id_token: "unused" } })]);
  const { valueBase64 } = await codexValue(file);
  assert.deepEqual(JSON.parse(atob(valueBase64)), { tokens });
  for (const invalid of ["invalid", '{"tokens":{"access_token":"access"}}', '{"tokens":{"access_token":{},"account_id":"a"}}']) {
    await assert.rejects(codexValue(new Blob([invalid])), /^Error: Choose auth.json from a Codex CLI signed in with ChatGPT\.$/);
  }
  const p = setup({ kind: "codex", file: { base64: valueBase64 }, address: "ignored", key: "ignored" });
  assert.deepEqual(p.logins, [{ name: "codex-file", body: { kind: "codex-credentials", valueBase64 } }]);
  assert.deepEqual(p.harness, { harness: "codex", version: "0.177.4", model: "test-model", login: "codex-file" });
  assert.ok(!JSON.stringify(p.workers).includes(valueBase64));
  assert.match(policyLines({}, p.harness, { egress: { mode: "all" } }), /chatgpt\.com:443/);
  assert.match(policyLines({}, p.harness), /https:\/\/chatgpt\.com[\s\S]+chatgpt\.com:443/);
});

test("Codex reuses saved logins and model setups", () => {
  const spec = { harness: "codex", version: "other", model: "test-model", login: "saved", endpoint: "" };
  const p = setup({ kind: "codex", login: "saved", codexVersion: "other" }, new Map([["existing", { name: "existing", spec }]]));
  assert.deepEqual(p.logins, []);
  assert.equal(p.newHarness, null);
  assert.equal(p.workers[0].spec.harness, "existing");
  assert.equal(loginHealth({ kind: "codex-credentials", expiresAt: "2000-01-01", lastUsedAt: "2000-01-02" }).key, "expired");
});

test("Codex and nib use the selected endpoint and API key", () => {
  const address = "https://api.openai.com/v1";
  for (const [kind, harness] of [["codex-key", "codex"], ["own", "nib"]]) {
    const p = setup({ kind, address, key: "new" });
    assert.equal(p.harness.harness, harness);
    assert.equal(p.harness.endpoint, address);
    assert.deepEqual(p.logins[0].body, { kind: "model-api-key", value: "new" });
    const saved = setup({ kind, address, login: "saved" });
    assert.equal(saved.harness.login, "saved");
    assert.deepEqual(saved.logins, []);
  }
  assert.equal(setup({ kind: "claude", token: "test" }).harness.harness, "claude-code");
});
