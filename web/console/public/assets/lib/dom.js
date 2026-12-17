const byID = (id) => document.getElementById(id);
export const app = byID("app");
export const h = (tag, attrs = {}, ...children) => {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k === "class") el.className = v;
    else if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "hidden" || k === "disabled" || k === "checked" || k === "selected") el[k] = v;
    else if (v !== undefined && v !== null) el.setAttribute(k, v);
  }
  el.append(...children.flat(Infinity).filter((c) => c !== null && c !== undefined && c !== false));
  return el;
};

// replaceKeepingScroll replaces an element's children and keeps one part of them scrolled where it was. The part is
// the first descendant that selector finds, before and after. A page that draws a scrolled list again calls it, so the
// list doesn't jump back to its top.
export const replaceKeepingScroll = (el, selector, ...children) => {
  const before = el.querySelector(selector);
  const top = before ? before.scrollTop : 0;
  el.replaceChildren(...children);
  const after = el.querySelector(selector);
  if (after) after.scrollTop = top;
};
