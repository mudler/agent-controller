// DOM helpers. Nothing here parses markup: every string becomes a text node.
// Text that a token or a run wrote goes through inline() or block(), which
// mark the characters that hide or imitate others.

// Invisible, reordering, control, combining and unusual space characters.
const HIDDEN = /[\p{Cc}\p{Cf}\p{Co}\p{Cn}\p{Cs}\p{Zl}\p{Zp}\p{M}\p{Default_Ignorable_Code_Point}⠀]|(?! )\p{Zs}/u;

// h makes an element. Props: class, on (event listeners), and attributes.
export function h(tag, props, ...kids) {
  const el = document.createElement(tag);
  for (const [key, value] of Object.entries(props || {})) {
    if (value === undefined || value === null || value === false) {
      continue;
    }
    if (key === "class") {
      el.className = value;
    } else if (key === "on") {
      for (const [type, listener] of Object.entries(value)) {
        el.addEventListener(type, listener);
      }
    } else if (key === "value" || key === "checked" || key === "disabled" || key === "open") {
      el[key] = value;
    } else {
      el.setAttribute(key, value === true ? "" : String(value));
    }
  }
  append(el, kids);
  return el;
}

export function append(el, kids) {
  for (const kid of kids) {
    if (Array.isArray(kid)) {
      append(el, kid);
    } else if (kid !== undefined && kid !== null && kid !== false && kid !== "") {
      el.append(kid instanceof Node ? kid : document.createTextNode(String(kid)));
    }
  }
  return el;
}

// Marked characters since the last resetMarks().
export const marks = { hidden: 0, foreign: 0 };

export function resetMarks() {
  marks.hidden = 0;
  marks.foreign = 0;
}

function code(ch) {
  return "U+" + ch.codePointAt(0).toString(16).toUpperCase().padStart(4, "0");
}

// visible returns the nodes that show a value as text.
export function visible(value, oneLine) {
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
  const parts = text.split(/((?:\n[ \t]*){6,}| {24,})/);
  parts.forEach((part, index) => {
    if (index % 2 === 1) {
      flush();
      marks.hidden += 1;
      const what = part[0] === "\n" ? part.split("\n").length - 2 + " empty lines" : part.length + " spaces";
      out.append(h("span", { class: "hidden-char" }, "[" + what + "]"), document.createTextNode(part[0] === "\n" ? "\n" : " "));
      return;
    }
    for (const ch of part) {
      // In a value shown inside a sentence, a line break could pass for a
      // line of the page.
      if (ch === "\n" || ch === "\t" ? oneLine : HIDDEN.test(ch)) {
        flush();
        marks.hidden += 1;
        out.append(h("span", { class: "hidden-char" }, "[" + code(ch) + "]"));
      } else if (ch.codePointAt(0) > 126) {
        flush();
        marks.foreign += 1;
        out.append(h("span", { class: "foreign-char", title: code(ch) }, ch));
      } else {
        plain += ch;
      }
    }
  });
  flush();
  return out;
}

export function inline(value, cls) {
  return h("span", { class: "text" + (cls ? " " + cls : "") }, visible(value, true));
}

export function block(value, cls) {
  return h("pre", { class: "text" + (cls ? " " + cls : "") }, visible(value));
}

// quoted shows a written value inside quotation marks, as in a sentence.
export function quoted(value) {
  return h("span", null, "“", inline(value), "”");
}

// Icons: path data on a 24 grid, drawn with a stroke.
const circle = (cx, cy, r) => `M${cx - r} ${cy}a${r} ${r} 0 1 0 ${2 * r} 0a${r} ${r} 0 1 0 ${-2 * r} 0`;
const ICONS = {
  home: "m3 9 9-7 9 7v11a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2zM9 22V12h6v10",
  bot: "M5 8h14a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-8a2 2 0 0 1 2-2zM12 8V4H8M2 14h1M21 14h1M9 13v2M15 13v2",
  play: "m6 3 14 9-14 9z",
  key: circle(7.5, 15.5, 5.5) + "M11.4 11.6 21 2M15.500 7.5l3 3L22 7l-3-3",
  shield: "M20 13c0 5-3.500 7.5-7.7 9a1 1 0 0 1-.6 0C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.500-1.2 6.2-2.7a1.2 1.2 0 0 1 1.600 0C14.5 3.8 17 5 19 5a1 1 0 0 1 1 1z",
  code: "m16 18 6-6-6-6M8 6l-6 6 6 6",
  box: "M21 8a2 2 0 0 0-1-1.7l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.7l7 4a2 2 0 0 0 2 0l7-4a2 2 0 0 0 1-1.7zM3.3 7l8.7 5 8.7-5M12 22V12",
  lock: "M5 11h14a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-7a2 2 0 0 1 2-2zM7 11V7a5 5 0 0 1 10 0v4",
  logout: "M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4M16 17l5-5-5-5M21 12H9",
  moon: "M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9z",
  sun: circle(12, 12, 4) + "M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4",
  plus: "M12 5v14M5 12h14",
  minus: "M5 12h14",
  check: "M20 6 9 17l-5-5",
  "check-circle": circle(12, 12, 10) + "M9 12l2 2 4-4",
  x: "M18 6 6 18M6 6l12 12",
  warning: "m21.7 18-8-14a2 2 0 0 0-3.500 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.7-3zM12 9v4M12 17h.01",
  alert: circle(12, 12, 10) + "M12 8v4M12 16h.01",
  info: circle(12, 12, 10) + "M12 16v-4M12 8h.01",
  clock: circle(12, 12, 10) + "M12 6v6l4 2",
  spinner: "M21 12a9 9 0 1 1-6.2-8.6",
  stop: "M6 6h12v12H6z",
  refresh: "M3 12a9 9 0 0 1 15-6.7L21 8M21 3v5h-5M21 12a9 9 0 0 1-15 6.7L3 16M3 21v-5h5",
  right: "m9 18 6-6-6-6",
  down: "m6 9 6 6 6-6",
  arrow: "M5 12h14M12 5l7 7-7 7",
  external: "M15 3h6v6M10 14 21 3M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6",
  "eye-off": "M10.7 5.1A10 10 0 0 1 22 12a11 11 0 0 1-1.700 2.6M6.600 6.6A11 11 0 0 0 2 12a10 10 0 0 0 14.5 5M14.100 14.2a3 3 0 0 1-4.2-4.2M2 2l20 20",
  pencil: "M12 20h9M16.5 3.500a2.100 2.100 0 0 1 3 3L7 19l-4 1 1-4z",
  list: "M8 6h13M8 12h13M8 18h13M3 6h.01M3 12h.01M3 18h.01",
  copy: "M10 8h10a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H10a2 2 0 0 1-2-2V10a2 2 0 0 1 2-2zM4 16a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2",
  upload: "M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4M17 8l-5-5-5 5M12 3v12",
};

export function icon(name, cls) {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("class", "icon" + (cls ? " " + cls : ""));
  svg.setAttribute("aria-hidden", "true");
  const path = document.createElementNS(ns, "path");
  path.setAttribute("d", ICONS[name] || ICONS.info);
  svg.append(path);
  return svg;
}
