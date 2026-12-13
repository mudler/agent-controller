// Inputs for secret values, and the GitHub check. A value is sent to the API
// and never read back.

import { api } from "./api.js";
import { h, icon, inline } from "./dom.js";
import { day, validSlug } from "./model.js";
import { button, field, secret, textarea } from "./ui.js";

export const PERMISSIONS = [
  ["Contents", "Read and write", "clone the code and push branches"],
  ["Pull requests", "Read and write", "open and update pull requests"],
  ["Metadata", "Read-only", "GitHub turns this on by itself"],
];
export const MORE_PERMISSIONS = "Add only if the worker needs it: Issues, read and write, to comment on issues · " +
  "Actions and Commit statuses, read-only, to read CI results · Workflows, read and write, to change files in .github/workflows.";

function base64(file) {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result).split(",", 2)[1] || "");
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(file);
  });
}

// Only send the short-lived ChatGPT session. The refresh token stays local.
export async function codexValue(file) {
  try {
    const { access_token, account_id } = JSON.parse(await file.text()).tokens;
    if (typeof access_token === "string" && access_token.trim() && typeof account_id === "string" && account_id.trim()) {
      return { valueBase64: btoa(JSON.stringify({ tokens: { access_token, account_id } })) };
    }
  } catch {
    // Parser errors can include the original credentials.
  }
  throw new Error("Choose auth.json from a Codex CLI signed in with ChatGPT.");
}

// valueInput returns the control for the value of one kind of login. read()
// resolves to the fields to send, empty when nothing was given.
export function valueInput(kind, { label, onInput } = {}) {
  const parts = [];
  let box = null;
  let file = null;
  if (kind === "github-token" || kind === "claude-setup-token" || kind === "model-api-key") {
    box = secret({ on: { input: () => onInput && onInput() } });
    const names = { "github-token": "Token", "claude-setup-token": "Token", "model-api-key": "Key" };
    const hints = {
      "github-token": "Saved as a secret. Nobody can read it back from this page, the API or an agent.",
      "claude-setup-token": "Run claude setup-token on a computer you trust and paste what it prints. Saved as a secret, never shown again.",
      "model-api-key": "Saved as a secret and never shown again.",
    };
    parts.push(field(label || names[kind], box, hints[kind]));
  } else {
    file = h("input", { type: "file", on: { change: () => onInput && onInput() } });
    const hints = {
      "codex-credentials": "Choose auth.json from a Codex CLI signed in with ChatGPT. Only the access token and account ID leave this browser. When access expires, rotate this login with a fresh file.",
      "claude-credentials": "The file ~/.claude/.credentials.json of a computer where Claude Code is logged in.",
      "ssh-key": "A new key just for this, without a passphrase.",
      "ssh-signing-key": "A new key just for signing, without a passphrase.",
      files: "The content of the secret file.",
    };
    if (kind === "claude-credentials" || kind === "codex-credentials") {
      parts.push(field(label || "Login file", file, hints[kind]));
    } else {
      box = textarea({ rows: 4, class: "mono secret-area", on: { input: () => onInput && onInput() }, placeholder: kind === "files" ? "" : "-----BEGIN OPENSSH PRIVATE KEY-----" });
      parts.push(field(label || (kind === "files" ? "Content" : "Private key"), box, hints[kind] + " Paste it, or choose or drop the file below."),
        field("Or a file", file));
    }
  }
  return {
    node: h("div", { class: "value-input" }, parts),
    text: () => (box ? box.value : ""),
    read: async () => {
      if (file && file.files[0]) {
        if (kind === "codex-credentials") {
          return codexValue(file.files[0]);
        }
        return { valueBase64: await base64(file.files[0]) };
      }
      if (box && box.value !== "") {
        // A pasted key needs the newline that ssh expects at its end.
        const isKey = kind === "ssh-key" || kind === "ssh-signing-key";
        return { value: isKey && !box.value.endsWith("\n") ? box.value + "\n" : box.value };
      }
      return {};
    },
    has: () => Boolean((file && file.files[0]) || (box && box.value !== "")),
    clear: () => {
      if (box) {
        box.value = "";
      }
      if (file) {
        file.value = "";
      }
    },
  };
}

// checkText says what GitHub answered, and what it does not prove.
export function checkText(c) {
  if (!c.ok) {
    if (c.reason === "rejected") {
      return "GitHub does not accept this token.";
    }
    if (c.reason === "no-access") {
      return "The token cannot see " + c.repository + ".";
    }
    return "The server could not ask GitHub. You can still save the token.";
  }
  let text = "GitHub accepts it for " + c.repository + ": it can " + (c.readsCode ? "read the code" : "NOT read the code") +
    (c.readsPullRequests ? " and pull requests." : " but NOT pull requests.");
  if (!c.private) {
    text += " The repository is public, so reading proves little.";
  }
  text += " Write access cannot be tested without writing.";
  if (c.classic) {
    text += " This is a classic token" + (c.scopes ? " with scopes " + c.scopes.join(", ") : "") + ": a fine-grained one can be limited to the repository.";
  }
  return text + (c.expiresAt ? " Expires " + day(c.expiresAt) + "." : "");
}

// githubCheck asks the server to ask GitHub about the typed token. result()
// is the answer for the value that is still in the box, or null.
export function githubCheck(getToken, getRepo, onResult) {
  const out = h("div", { class: "check-result", role: "status" });
  let last = null;
  const check = button("Check with GitHub", {
    iconName: "refresh",
    onPress: async () => {
      const value = getToken().trim();
      const repository = getRepo().trim();
      if (!value || !validSlug(repository)) {
        out.replaceChildren(icon("info"), h("span", null, value ? "Name one repository to check, as owner/name." : "Paste the token first."));
        return;
      }
      check.disabled = true;
      out.replaceChildren(h("span", { class: "muted" }, "Asking GitHub…"));
      try {
        const result = await api("POST", "/v1/logins/check", { value, repository });
        last = { value, result };
        const good = result.ok && result.readsCode;
        out.replaceChildren(icon(good ? "check-circle" : "alert", good ? "ok" : "err"), inline(checkText(result)));
        if (onResult) {
          onResult(result);
        }
      } catch (err) {
        out.replaceChildren(icon("alert", "err"), inline(err.message));
      }
      check.disabled = false;
    },
  });
  return {
    node: h("div", { class: "check-row" }, check, out),
    result: () => (last && last.value === getToken().trim() ? last.result : null),
  };
}

