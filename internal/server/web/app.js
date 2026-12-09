// The router and the frame around every page.

import { api, endSession, lastAnswer, onApi, restoreSession, setToken, signedIn, startSession } from "./api.js";
import { h, icon, resetMarks } from "./dom.js";
import { loadAll, needsYou, loginHealth, usersOf, ago } from "./model.js";
import { badge, button, card, dialog, link, nav } from "./ui.js";
import { home } from "./home.js";
import { approveView, workersView, workerView } from "./workers.js";
import { runsView, runView } from "./runs.js";
import { addLoginView, loginsView } from "./logins.js";
import { wizardView, newDraft } from "./wizard.js";
import { objectsView, policyView } from "./advanced.js";

const root = document.getElementById("app");
const state = { me: null, theme: "", generation: 0, leave: [], badges: { workers: 0, logins: 0 }, ended: false };

// The wizard keeps its answers, secrets included, in memory while the owner
// moves between its steps. Leaving the wizard forgets them.
let draft = null;

const ROUTES = [
  [/^\/$/, () => ["Home", home]],
  [/^\/workers$/, () => ["Workers", workersView]],
  [/^\/workers\/([^/]+)\/approve$/, () => ["Workers", approveView]],
  [/^\/workers\/([^/]+)(?:\/(settings|history|advanced))?$/, () => ["Workers", workerView]],
  [/^\/add-worker$/, () => ["Workers", wizardView]],
  [/^\/runs$/, () => ["Runs", runsView]],
  [/^\/runs\/([^/]+)$/, () => ["Runs", runView]],
  [/^\/logins$/, () => ["Logins", loginsView]],
  [/^\/add-login(?:\/([a-z-]+))?$/, () => ["Logins", addLoginView]],
  [/^\/policy$/, () => ["Policy", policyView]],
  [/^\/objects$/, () => ["Objects", objectsView]],
];

const NAV = [["Home", "/", "home"], ["Workers", "/workers", "bot"], ["Runs", "/runs", "play"], ["Logins", "/logins", "key"]];
const ADVANCED = [["Policy", "/policy", "shield"], ["Objects", "/objects", "code"]];

const can = (scope) => Boolean(state.me && state.me.scopes.includes(scope));
const isOwner = () => can("logins:write") && can("profiles:validate");

function sentence(me) {
  const words = [["runs:read", "read"], ["runs:write", "start runs"], ["profiles:write", "edit workers"],
    ["profiles:validate", "approve workers"], ["logins:write", "change logins"]].filter(([s]) => me.scopes.includes(s)).map(([, w]) => w);
  const missing = [["profiles:validate", "approve"], ["logins:write", "change logins"]].filter(([s]) => !me.scopes.includes(s)).map(([, w]) => w);
  const list = (items) => items.length > 1 ? items.slice(0, -1).join(", ") + " and " + items[items.length - 1] : items.join("");
  if (!words.length) {
    return "This token can do nothing here.";
  }
  const text = "Can " + list(words) + ".";
  return missing.length ? text + " Cannot " + missing.join(" or ") + "." : text;
}

const insecure = () => window.location.protocol === "http:" && !["localhost", "127.0.0.1", "[::1]"].includes(window.location.hostname);

function applyTheme() {
  if (state.theme) {
    document.documentElement.dataset.theme = state.theme;
  }
}

const dark = () => state.theme ? state.theme === "dark" : window.matchMedia("(prefers-color-scheme: dark)").matches;

function themeButton() {
  return button(dark() ? "Light theme" : "Dark theme", {
    kind: "quiet", iconName: dark() ? "sun" : "moon", cls: "theme",
    onPress: () => {
      state.theme = dark() ? "light" : "dark";
      applyTheme();
      render();
    },
  });
}

const wordmark = () => h("div", { class: "wordmark" }, h("span", { class: "mark" }, icon("box")), h("span", null, "agent-controller"));

async function signOut() {
  await endSession();
  state.me = null;
  state.ended = false;
  draft = null;
  render();
}

function navLink([label, to, iconName], on, count, cls) {
  return link(to, { class: cls + (on ? " on" : ""), "aria-current": on ? "page" : undefined },
    icon(iconName), h("span", { class: "label" }, label), badge(count));
}

function sidebar(active) {
  const counts = { Workers: state.badges.workers, Logins: state.badges.logins };
  return h("aside", { class: "sidebar" },
    h("div", { class: "brand" }, wordmark(), h("div", { class: "instance" }, window.location.host)),
    h("nav", null,
      NAV.map((n) => navLink(n, n[0] === active, counts[n[0]], "side")),
      h("div", { class: "section" }, "Advanced"),
      ADVANCED.map((n) => navLink(n, n[0] === active, 0, "side"))),
    h("div", { class: "spacer" }),
    h("div", { class: "session" },
      h("div", { class: "who" }, icon("lock"), h("strong", { class: "grow" }, isOwner() ? "Owner token" : "Token “" + state.me.name + "”"),
        h("button", { type: "button", class: "icon-button", "aria-label": "Sign out", title: "Sign out", on: { click: signOut } }, icon("logout"))),
      h("p", null, isOwner() ? "Can approve workers, change logins and start runs." : sentence(state.me)),
      h("p", null, "Kept for 12 hours of inactivity. Sign out ends it."),
      insecure() && h("p", { class: "warn-line" }, icon("warning"), h("span", null, "Plain HTTP: the token is not encrypted on the network."))),
    themeButton());
}

function topbar() {
  return h("div", { class: "topbar" }, wordmark(),
    h("button", { type: "button", class: "pill " + (insecure() ? "warn" : "idle"), title: "Signed in. Tap for session options.", on: { click: sessionMenu } },
      icon("lock"), (isOwner() ? "Owner" : state.me.name) + (insecure() ? " · HTTP" : "")));
}

function sessionMenu() {
    dialog(isOwner() ? "Owner token" : "Token “" + state.me.name + "”",
      h("div", null, h("p", null, sentence(state.me)), h("p", { class: "muted" }, "Kept for 12 hours of inactivity. Sign out ends it."),
        insecure() && h("p", { class: "warn-line" }, icon("warning"), h("span", null, "Plain HTTP: the token is not encrypted on the network.")),
        h("p", null, link("/policy", null, "Policy"), " · ", link("/objects", null, "Objects"))),
      (close) => [button("Close", { onPress: close }), button(dark() ? "Light theme" : "Dark theme", {
        onPress: () => {
          state.theme = dark() ? "light" : "dark";
          applyTheme();
          close();
        },
      }), button("Sign out", { kind: "primary", onPress: () => {
        close();
        signOut();
      } })]);
}

function tabbar(active) {
  const counts = { Workers: state.badges.workers, Logins: state.badges.logins };
  return h("nav", { class: "tabbar" }, NAV.map((n) => navLink(n, n[0] === active, counts[n[0]], "tab")));
}

function frame(active, content) {
  return h("div", { class: "shell" }, sidebar(active), topbar(),
    h("main", { id: "main", tabindex: "-1" }, h("div", { class: "down-slot" }), content), tabbar(active));
}

function signInPage(problem) {
  const token = h("input", { type: "password", id: "token", class: "mono", autocomplete: "off", spellcheck: "false" });
  const message = h("p", { class: "error-text", role: "alert" }, problem || "");
  const enter = async () => {
    const value = token.value.trim();
    if (!value) {
      message.textContent = "Enter your token.";
      return;
    }
    message.textContent = "";
    try {
      state.me = await startSession(value);
      state.ended = false;
      token.value = "";
      render();
    } catch (err) {
      message.textContent = err.status === 401 ? "That token was not accepted." : "Cannot sign in: " + err.message;
    }
  };
  token.addEventListener("keydown", (e) => {
    if (e.key === "Enter") {
      enter();
    }
  });
  return h("main", { class: "signin" },
    wordmark(),
    card(null,
      h("h1", null, "Sign in"),
      h("p", { class: "muted" }, "to " + window.location.host),
      h("div", { class: "field" }, h("label", { for: "token" }, "Access token"), token),
      h("ul", { class: "token-kinds" },
        h("li", null, h("strong", null, "Owner token: "), "approve workers, add and rotate logins, start runs. Use this one to set things up."),
        h("li", null, h("strong", null, "Agent token: "), "read and start runs, edit workers. You can look around, but not approve.")),
      button("Sign in", { kind: "primary", size: "lg", cls: "wide", onPress: enter }),
      message,
      h("p", { class: "hint" }, "The browser keeps a session for 12 hours of inactivity. The token itself is never stored in the browser. Sign out ends the session. Values you save are never shown again.")),
    insecure() && h("div", { class: "callout warn" }, icon("warning"), h("div", null,
      h("strong", null, "This address uses plain HTTP."), " The token and every value you save cross the network unencrypted. Sign in only on a network you trust, or put the server behind HTTPS.")));
}

function endedPage() {
  return h("main", { class: "signin" }, wordmark(),
    card({ class: "empty" }, h("span", { class: "tile err" }, icon("lock")), h("h2", null, "Your token was not accepted"),
      h("p", { class: "muted" }, "It may have been removed or replaced on the server. Nothing you typed on this page was saved."),
      button("Sign in again", { kind: "primary", onPress: signOut })));
}

let retry = null;

function showDown() {
  const slot = root.querySelector(".down-slot");
  if (!slot || retry) {
    return;
  }
  let left = 20;
  const count = h("span", { class: "muted small" }, "Trying again in " + left + " s");
  const again = () => {
    stopRetry();
    render();
  };
  slot.replaceChildren(card({ class: "empty", role: "alert" }, h("span", { class: "tile err" }, icon("alert")),
    h("h2", null, "agent-controller is not answering"),
    h("p", { class: "muted" }, (lastAnswer ? "Last answer " + ago(lastAnswer) + ". " : "") + "Runs keep going on the cluster; this page shows them again when it reconnects."),
    h("div", { class: "row center" }, button("Try again", { kind: "primary", iconName: "refresh", onPress: again }), count)));
  retry = window.setInterval(() => {
    left -= 1;
    count.textContent = "Trying again in " + left + " s";
    if (left <= 0) {
      again();
    }
  }, 1000);
}

function stopRetry() {
  if (retry) {
    window.clearInterval(retry);
    retry = null;
  }
}

function leave() {
  for (const fn of state.leave.splice(0)) {
    fn();
  }
  stopRetry();
  for (const d of document.querySelectorAll("dialog")) {
    d.remove();
  }
}

function setBadges(data) {
  state.badges = {
    workers: data.workers.filter((w) => needsYou(data.states.get(w.name))).length,
    logins: data.logins.filter((l) => ["rejected", "expired", "expiring"].includes(loginHealth(l, usersOf(l.name, data)).key)).length,
  };
}

async function render(opts) {
  const mine = ++state.generation;
  leave();
  if (state.ended) {
    root.replaceChildren(endedPage());
    return;
  }
  if (!signedIn() || !state.me) {
    document.title = "Sign in · agent-controller";
    root.replaceChildren(signInPage());
    root.querySelector("#token").focus();
    return;
  }
  const pathname = window.location.pathname.replace(/(.)\/+$/, "$1");
  let match = null;
  let found = null;
  for (const [pattern, view] of ROUTES) {
    match = pattern.exec(pathname);
    if (match) {
      found = view();
      break;
    }
  }
  if (!found) {
    window.history.replaceState(null, "", "/");
    render();
    return;
  }
  const [active, view] = found;
  if (view !== wizardView) {
    draft = null;
  }
  if (!root.querySelector("main#main")) {
    root.replaceChildren(frame(active, h("p", { class: "muted" }, "Loading…")));
  }
  const current = () => mine === state.generation;
  let cache = null;
  const ctx = {
    me: state.me,
    can,
    isOwner,
    params: match.slice(1).map((p) => (p === undefined ? "" : decodeURIComponent(p))),
    query: new URLSearchParams(window.location.search),
    current,
    keep: opts && opts.keep,
    onLeave: (fn) => state.leave.push(fn),
    signOut,
    data: async () => {
      if (!cache) {
        cache = await loadAll();
        if (current()) {
          setBadges(cache);
        }
      }
      return cache;
    },
    draft: () => {
      draft = draft || newDraft();
      return draft;
    },
    dropDraft: () => {
      draft = null;
    },
  };
  try {
    await ctx.data();
    resetMarks();
    const content = await view(ctx);
    if (!current()) {
      return;
    }
    document.title = (content.dataset.title || active) + " · agent-controller";
    root.replaceChildren(frame(active, content));
  } catch (err) {
    if (!current() || state.ended) {
      return;
    }
    if (err.status === 0 || err.status >= 502) {
      // The failed requests already drew the notice in the frame that goes.
      stopRetry();
      root.replaceChildren(frame(active, h("div")));
      showDown();
      return;
    }
    const message = err.status === 403 ? "This token cannot read this page." : err.status === 404 ? "It does not exist, or it was deleted." : err.message;
    root.replaceChildren(frame(active, card({ class: "empty" }, h("span", { class: "tile err" }, icon("alert")),
      h("h2", null, err.status === 404 ? "Not found" : "Cannot show this page"), h("p", { class: "muted text" }, message),
      button("Try again", { onPress: () => render() }))));
  }
}

nav.go = (to, replace) => {
  window.history[replace ? "replaceState" : "pushState"](null, "", to);
  window.scrollTo(0, 0);
  render();
};
nav.reload = (opts) => render(opts);

onApi({
  unauthorized: () => {
    if (state.me) {
      state.ended = true;
      setToken("");
      render();
    }
  },
  down: () => showDown(),
  up: () => {
    if (retry) {
      stopRetry();
      const slot = root.querySelector(".down-slot");
      if (slot) {
        slot.replaceChildren();
      }
    }
  },
});

window.addEventListener("popstate", () => render());
restoreSession().then((me) => {
  state.me = me;
  render();
});
