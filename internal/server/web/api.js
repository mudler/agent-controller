// The API client. Signing in trades the token for a session cookie that the
// browser keeps but scripts cannot read, so a reload does not ask again. The
// token is never in storage or the address. A client without the cookie can
// still send the token as a bearer header with setToken.

let token = "";
let cookie = false;
let epoch = 0;
const listeners = { unauthorized: () => {}, down: () => {}, up: () => {} };
export let lastAnswer = null;

export function setToken(value) {
  token = value;
  cookie = false;
  epoch++;
}

export function signedIn() {
  return token !== "" || cookie;
}

// restoreSession asks who the session cookie is. It returns null when there
// is no session.
export async function restoreSession() {
  try {
    const resp = await fetch("/ui/session", { cache: "no-store", redirect: "error", credentials: "same-origin" });
    if (!resp.ok) {
      return null;
    }
    const me = await resp.json();
    cookie = true;
    epoch++;
    return me;
  } catch {
    return null;
  }
}

// startSession signs in with a token. The server answers with a session
// cookie, and the token is not kept here. An older server without sessions
// gets the token as a bearer header instead.
export async function startSession(value) {
  let resp;
  try {
    resp = await fetch("/ui/session", {
      method: "POST", cache: "no-store", redirect: "error", credentials: "same-origin",
      headers: { Authorization: "Bearer " + value, "X-Requested-With": REQUESTED_WITH },
    });
  } catch {
    throw new ApiError(0, null, "the server is not answering");
  }
  if (resp.status === 404 || resp.status === 405) {
    setToken(value);
    return api("GET", "/v1/whoami");
  }
  const data = await resp.json().catch(() => null);
  if (!resp.ok) {
    throw new ApiError(resp.status, data, resp.statusText);
  }
  token = "";
  cookie = true;
  epoch++;
  return data;
}

// endSession ends the session on the server and forgets it here.
export async function endSession() {
  try {
    await fetch("/ui/session", {
      method: "DELETE", cache: "no-store", redirect: "error", credentials: "same-origin",
      headers: { "X-Requested-With": REQUESTED_WITH },
    });
  } catch {
    // The cookie ends by itself after 12 hours without use.
  }
  setToken("");
}

export function onApi(handlers) {
  Object.assign(listeners, handlers);
}

const REQUESTED_WITH = "agent-controller";

export class ApiError extends Error {
  constructor(status, body, fallback) {
    const e = (body && body.error) || {};
    super((e.field ? e.field + ": " : "") + (e.reason || fallback || "request failed"));
    this.status = status;
    this.field = e.field || "";
    this.reason = e.reason || fallback || "";
    this.errors = (body && body.errors) || [];
  }
}

async function send(method, path, body, signal) {
  const headers = { "X-Requested-With": REQUESTED_WITH };
  if (token !== "") {
    headers.Authorization = "Bearer " + token;
  }
  const opts = { method, headers, cache: "no-store", signal, redirect: "error", credentials: "same-origin" };
  if (body !== undefined) {
    headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const used = epoch;
  let resp;
  try {
    resp = await fetch(path, opts);
  } catch (err) {
    if (err.name !== "AbortError") {
      listeners.down();
    }
    throw new ApiError(0, null, "the server is not answering");
  }
  if (resp.status === 502 || resp.status === 503 || resp.status === 504) {
    listeners.down();
    throw new ApiError(resp.status, null, "the server is not answering");
  }
  lastAnswer = new Date();
  listeners.up();
  // A late 401 of an old sign-in must not end the session of a new one.
  if (resp.status === 401 && used === epoch && signedIn()) {
    listeners.unauthorized();
  }
  return resp;
}

export async function api(method, path, body) {
  const resp = await send(method, path, body);
  const data = await resp.json().catch(() => null);
  if (!resp.ok) {
    throw new ApiError(resp.status, data, resp.statusText);
  }
  return data;
}

// logs reads the log of a run. With follow it calls onText with whole lines
// as they arrive, until the run ends or the signal aborts.
export async function logs(run, { tail, follow, signal, onText }) {
  const query = "?tail=" + tail + (follow ? "&follow=true" : "");
  const resp = await send("GET", "/v1/runs/" + encodeURIComponent(run) + "/logs" + query, undefined, signal);
  if (!resp.ok) {
    throw new ApiError(resp.status, await resp.json().catch(() => null), resp.statusText);
  }
  if (!follow) {
    onText(await resp.text());
    return;
  }
  const reader = resp.body.getReader();
  const decoder = new TextDecoder();
  let rest = "";
  for (;;) {
    const { done, value } = await reader.read();
    rest += done ? decoder.decode() : decoder.decode(value, { stream: true });
    const end = done ? rest.length : rest.lastIndexOf("\n") + 1;
    if (end > 0) {
      onText(rest.slice(0, end));
      rest = rest.slice(end);
    }
    if (done) {
      return;
    }
  }
}

export const path = (...parts) => "/v1/" + parts.map(encodeURIComponent).join("/");
