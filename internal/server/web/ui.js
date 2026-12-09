// Parts that more than one page uses.

import { h, icon, append, inline, visible } from "./dom.js";

// The router is set by app.js.
export const nav = { go: () => {}, reload: () => {} };

// link is an anchor that stays in this page, so that the token is kept.
export function link(to, props, ...kids) {
  const on = {
    click: (event) => {
      if (event.button === 0 && !event.ctrlKey && !event.metaKey && !event.shiftKey && !event.altKey) {
        event.preventDefault();
        nav.go(to);
      }
    },
  };
  return h("a", { ...(props || {}), href: to, on }, ...kids);
}

export const route = (...parts) => "/" + parts.map(encodeURIComponent).join("/");

export function button(label, { kind = "default", size, iconName, after, disabled, title, onPress, type = "button", cls } = {}) {
  return h("button", {
    type, disabled, title,
    class: "btn " + kind + (size ? " " + size : "") + (cls ? " " + cls : ""),
    on: onPress ? { click: onPress } : undefined,
  }, iconName && icon(iconName), h("span", null, label), after && icon(after));
}

export function buttonLink(label, to, { kind = "default", size, iconName, after, cls } = {}) {
  return link(to, { class: "btn " + kind + (size ? " " + size : "") + (cls ? " " + cls : "") },
    iconName && icon(iconName), h("span", null, label), after && icon(after));
}

export function chip(tone, iconName, label) {
  return h("span", { class: "chip " + tone }, iconName && icon(iconName), label);
}

export function badge(n, tone = "warn") {
  return n ? h("span", { class: "badge " + tone }, String(n)) : null;
}

export function card(props, ...kids) {
  return h("section", { ...(props || {}), class: "card " + ((props && props.class) || "") }, ...kids);
}

export function header(title, { sub, actions, crumbs, chips } = {}) {
  return h("header", { class: "page-head" },
    crumbs && h("nav", { class: "crumbs", "aria-label": "Breadcrumb" },
      crumbs.map(([label, to], i) => [i > 0 && icon("right"), to ? link(to, null, label) : h("span", null, label)])),
    h("div", { class: "page-title" },
      h("div", { class: "grow" },
        h("div", { class: "title-row" }, h("h1", null, title), chips),
        sub && h("p", { class: "sub" }, sub)),
      actions && h("div", { class: "actions" }, actions)));
}

export function callout(tone, iconName, ...kids) {
  return h("div", { class: "callout " + tone, role: tone === "err" ? "alert" : undefined }, icon(iconName), h("div", { class: "grow" }, ...kids));
}

// notice is a one-line note about where text comes from.
export function writtenNote(...kids) {
  return h("p", { class: "note" }, icon("eye-off"), h("span", null, ...kids));
}

export function copyable(text, ...more) {
  const done = h("span", { class: "muted small", role: "status" });
  const pre = h("pre", { class: "code text" }, visible(text));
  const copy = button("Copy", {
    size: "sm", iconName: "copy",
    onPress: async () => {
      try {
        await navigator.clipboard.writeText(text);
        done.textContent = "Copied";
      } catch {
        // Without HTTPS a browser has no clipboard: select it instead.
        window.getSelection().selectAllChildren(pre);
        done.textContent = "Selected: press Ctrl+C";
      }
    },
  });
  return h("div", { class: "copyable" }, pre, h("div", { class: "row" }, copy, more, done));
}

let ids = 0;
export const nextID = () => "f" + (ids += 1);

// field is a labelled control with a hint.
export function field(label, control, hint, cls) {
  const target = control.matches("input,textarea,select") ? control : control.querySelector("input,textarea,select");
  if (target && !target.id) {
    target.id = nextID();
  }
  return h("div", { class: "field " + (cls || "") },
    h("label", { for: target && target.id }, label), control, hint && h("p", { class: "hint" }, hint));
}

export function input(props) {
  return h("input", { type: "text", autocomplete: "off", spellcheck: "false", ...props });
}

// secret is an input whose value is sent and never read back.
export function secret(props) {
  return h("input", { type: "password", autocomplete: "off", spellcheck: "false", class: "mono", ...props });
}

// counter is a whole-number input with one fewer and one more buttons. It
// stops at min and max; typing any other text is left for the caller to check.
export function counter(value, { min = 1, max = 0, label, onChange } = {}) {
  const box = input({ value: String(value), inputmode: "numeric", class: "counter-value", "aria-label": label });
  const less = button("", { size: "sm", kind: "quiet", iconName: "minus", title: "One fewer" });
  const more = button("", { size: "sm", kind: "quiet", iconName: "plus", title: "One more" });
  less.setAttribute("aria-label", "One fewer");
  more.setAttribute("aria-label", "One more");
  const sync = (notify) => {
    const n = Number(box.value.trim());
    less.disabled = !(Number.isInteger(n) && n > min);
    more.disabled = Boolean(max) && Number.isInteger(n) && n >= max;
    box.classList.toggle("bad", box.value.trim() !== "" && (!Number.isInteger(n) || n < min || (Boolean(max) && n > max)));
    if (notify && onChange) {
      onChange(box.value);
    }
  };
  const step = (by) => () => {
    const n = Number(box.value.trim());
    const base = Number.isInteger(n) ? n : min;
    box.value = String(Math.max(min, max ? Math.min(max, base + by) : base + by));
    sync(true);
  };
  less.addEventListener("click", step(-1));
  more.addEventListener("click", step(1));
  box.addEventListener("input", () => sync(true));
  sync(false);
  return { node: h("div", { class: "counter" }, less, box, more), input: box, value: () => box.value };
}

export function textarea(props) {
  return h("textarea", { autocomplete: "off", spellcheck: "false", rows: 4, ...props });
}

export function select(options, value, props) {
  const el = h("select", props || null, options.map(([v, label]) => h("option", { value: v }, label)));
  el.value = value;
  return el;
}

export function radio(name, value, checked, label, hint, onPick) {
  return h("label", { class: "choice" },
    h("input", { type: "radio", name, value, checked, on: { change: () => onPick(value) } }),
    h("span", null, h("span", { class: "choice-label" }, label), hint && h("span", { class: "hint" }, hint)));
}

export function checkbox(checked, label, hint, onChange) {
  return h("label", { class: "choice" },
    h("input", { type: "checkbox", checked, on: { change: (e) => onChange(e.target.checked) } }),
    h("span", null, h("span", { class: "choice-label" }, label), hint && h("span", { class: "hint" }, hint)));
}

// disclosure is a closed part that opens in place.
export function disclosure(iconName, title, summary, body, { open, onToggle } = {}) {
  const el = h("details", { class: "disclosure", open: Boolean(open) },
    h("summary", null, icon(iconName), h("span", { class: "grow" }, h("span", { class: "d-title" }, title), summary && h("span", { class: "d-sub" }, summary)), icon("right", "turn")),
    h("div", { class: "d-body" }, body));
  if (onToggle) {
    // At the click, not at the later "toggle" event: a repaint can come first.
    el.firstChild.addEventListener("click", () => onToggle(!el.open, el));
  }
  return el;
}

export function definitions(pairs, cls) {
  return h("dl", { class: "defs " + (cls || "") },
    pairs.filter(Boolean).map(([k, v]) => h("div", null, h("dt", null, k), h("dd", null, v))));
}

export function table(headings, rows, cls) {
  return h("div", { class: "table-wrap" },
    h("table", { class: cls },
      h("thead", null, h("tr", null, headings.map((x) => h("th", { scope: "col" }, x)))),
      h("tbody", null, rows.map((cells) => h("tr", null, cells.map((c, i) => h("td", { "data-label": headings[i] || undefined }, c)))))));
}

// dialog shows a modal and returns a function that closes it.
export function dialog(title, body, actions) {
  const el = h("dialog", { class: "dialog" });
  const close = () => {
    el.close();
    el.remove();
  };
  const heading = h("h2", { id: nextID() }, title);
  el.setAttribute("aria-labelledby", heading.id);
  append(el, [heading, body, h("div", { class: "dialog-actions" }, typeof actions === "function" ? actions(close) : actions)]);
  el.addEventListener("cancel", (e) => {
    e.preventDefault();
    close();
  });
  document.body.append(el);
  el.showModal();
  return close;
}

export function empty(iconName, title, text, ...actions) {
  return card({ class: "empty" }, h("span", { class: "tile info" }, icon(iconName)), h("h2", null, title), h("p", { class: "muted" }, text),
    actions.length ? h("div", { class: "row center" }, actions) : null);
}

export function errorText(err) {
  return h("p", { class: "error-text", role: "alert" }, icon("alert"), inline(err.message || String(err)));
}
