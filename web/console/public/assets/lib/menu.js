// Menus the shell opens from a button: the avatar menu, the organization switcher, the conversation's mode. One is
// open at a time; it closes on a choice, a click outside, Escape, or a move to another page. A check menu (checkMenu,
// opened by checkButton) stays open through its choices and saves them as it closes, unless Escape closed it.

import { h } from "./dom.js";
import { icon } from "./icons.js";

let open = null; // the menu open now: { el, anchor, close }

// closeMenu closes the menu open now, if any.
export function closeMenu() {
  if (open) open.close();
}

// popover opens a menu (B's .menu) under anchor, its start or end edge aligned with the anchor's (align "start" or
// "end"), or above it, aligned with its start (align "above"), holding what build(close) returns, with the shell's
// class for it, if any, and answers it; the anchor's button opens it again once closed, and a second click on it
// closes it (answering null). It reports itself to assistive technology through the anchor's aria-expanded. closed,
// when given, runs once the menu closes, however it does, told whether Escape closed it.
export function popover(anchor, align, build, kind = "", onClose = null) {
  const again = open && open.anchor === anchor;
  closeMenu();
  if (again) return null;
  const el = h("div", { class: ("menu app-popover " + kind).trim(), role: "menu" });
  const close = (escaped = false) => {
    if (!open || open.el !== el) return;
    open = null;
    el.remove();
    anchor.setAttribute("aria-expanded", "false");
    document.removeEventListener("pointerdown", outside, true);
    document.removeEventListener("keydown", keys, true);
    if (onClose) onClose(escaped === true);
  };
  const outside = (e) => { if (!el.contains(e.target) && !anchor.contains(e.target)) close(); };
  const items = () => [...el.querySelectorAll(".menu-item:not([disabled]), .segmented button")];
  const keys = (e) => {
    if (e.key === "Escape") {
      close(true);
      anchor.focus();
    } else if ((e.key === "ArrowDown" || e.key === "ArrowUp") && !document.activeElement?.closest("select, input, textarea")) {
      // A panel's field keeps its arrows, which pick its option or move in its text.
      e.preventDefault();
      const all = items();
      const at = all.indexOf(document.activeElement);
      all[(at + (e.key === "ArrowDown" ? 1 : all.length - 1)) % all.length]?.focus();
    }
  };
  el.append(...build(close).flat(Infinity).filter(Boolean));
  document.body.append(el);
  const r = anchor.getBoundingClientRect();
  el.style.top = Math.round(r.bottom + 4) + "px";
  if (align === "end") el.style.right = Math.round(document.documentElement.clientWidth - r.right) + "px";
  else el.style.left = Math.round(r.left) + "px";
  // A menu that would leave the window on the right stops short of its edge, as the page's own content does.
  if (align !== "end" && el.getBoundingClientRect().right > document.documentElement.clientWidth) el.style.left = Math.max(4, Math.round(document.documentElement.clientWidth - 24 - el.offsetWidth)) + "px";
  // A menu that would leave the window opens above its button instead.
  if (align === "above" || el.getBoundingClientRect().bottom > window.innerHeight) el.style.top = Math.max(4, Math.round(r.top - 4 - el.offsetHeight)) + "px";
  open = { el, anchor, close };
  anchor.setAttribute("aria-expanded", "true");
  document.addEventListener("pointerdown", outside, true);
  document.addEventListener("keydown", keys, true);
  // A panel focuses its first field, a menu its first item.
  (el.classList.contains("menu-panel") ? el.querySelector("select, input, button") : items()[0])?.focus();
  return el;
}

// checkMenu opens a menu of choices (each { id, name, title, lead, checked, mixed }, lead an element before the name)
// under anchor, as popover does, that stays open while they are checked and unchecked, and on closing (a click outside,
// the anchor again, or focus moving out of it) calls save(added, removed) with the choices whose check changed, if any;
// Escape closes it without saving. A choice that holds for only some of what the menu is about is mixed: it stays as it
// is until the viewer checks it, for all, or then unchecks it, for none. With keepOne, the last choice still checked
// can't be unchecked, and says why in why.
export function checkMenu(anchor, align, choices, save, { keepOne = false, why = "" } = {}) {
  const checkedIDs = new Set(choices.filter((c) => c.checked).map((c) => c.id));
  const mixedIDs = new Set(choices.filter((c) => c.mixed).map((c) => c.id));
  const items = choices.map((c) => h("button", { class: "menu-item", type: "button", role: "menuitemcheckbox", title: c.title || null,
    onclick: () => { mixedIDs.delete(c.id); checkedIDs.has(c.id) ? checkedIDs.delete(c.id) : checkedIDs.add(c.id); mark(); } }, c.lead || null, h("span", {}, c.name)));
  // mark shows each choice as it stands, and locks the last one checked when one must stay.
  const mark = () => items.forEach((item, i) => {
    const on = checkedIDs.has(choices[i].id);
    const locked = keepOne && on && checkedIDs.size === 1;
    item.setAttribute("aria-checked", mixedIDs.has(choices[i].id) ? "mixed" : String(on));
    item.disabled = locked;
    item.title = locked ? why : choices[i].title || "";
  });
  mark();
  const el = popover(anchor, align, () => items, "", (escaped) => {
    const addedChoices = choices.filter((c) => !c.checked && checkedIDs.has(c.id));
    const removedChoices = choices.filter((c) => (c.checked || c.mixed) && !checkedIDs.has(c.id) && !mixedIDs.has(c.id));
    if (!escaped && (addedChoices.length || removedChoices.length)) save(addedChoices, removedChoices, choices.filter((c) => checkedIDs.has(c.id)));
  });
  // Focus leaving it closes it too. Tab hands focus back to the anchor first, so the browser moves on from there, as
  // from the button that opened it; focus that moves elsewhere on the page closes it as it goes, while a click inside
  // that takes no focus moves it nowhere.
  el?.addEventListener("keydown", (e) => { if (e.key === "Tab") { closeMenu(); anchor.focus(); } });
  el?.addEventListener("focusout", (e) => { if (e.relatedTarget && !el.contains(e.relatedTarget) && e.relatedTarget !== anchor) closeMenu(); });
  return el;
}

// showSaving shows that a change a standalone control made on its own is saving: its button holds content (what the
// value will be) with a spinning loader-circle (icon/loader-circle) in place of its chevron, busy and not opening,
// until done settles; a page that draws itself again then replaces it, and one that doesn't gets it back as it was.
// Every menu that saves its pick by itself shows it, as Menu says; one inside a form that saves as a whole doesn't,
// as the form's action saves it.
export function showSaving(button, content, done) {
  const buttonNodes = [...button.childNodes];
  button.replaceChildren(...[content].flat(), icon("loader-circle", "Saving"));
  button.ariaBusy = "true";
  Promise.resolve(done).catch(() => null).finally(() => {
    if (!button.isConnected) return;
    button.replaceChildren(...buttonNodes);
    button.ariaBusy = null;
  });
}

// saving reports whether button shows a change saving (showSaving), when it doesn't open its menu.
export const saving = (button) => button.ariaBusy === "true";

// checkButton is a value of several choices (each as checkMenu takes it) shown as a small ghost button, the names of
// those checked or empty when none is, that opens them as a check menu. Once the menu closes with a change, it shows
// the choices now checked saving (showSaving) until save(added, removed) settles. It is the Console's control for any
// value that holds several choices and saves by itself: roles, labels.
export function checkButton({ choices, save, empty, align = "start", keepOne = false, why = "", ...attrs }) {
  const names = (picked) => picked.map((c) => c.name).join(", ") || empty;
  const button = h("button", { class: "btn btn-ghost btn-sm", type: "button", "aria-haspopup": "menu", ...attrs },
    names(choices.filter((c) => c.checked)), icon("chevron-down"));
  button.addEventListener("click", () => saving(button) || checkMenu(button, align, choices,
    (added, removed, picked) => showSaving(button, names(picked), save(added, removed)), { keepOne, why }));
  return button;
}
