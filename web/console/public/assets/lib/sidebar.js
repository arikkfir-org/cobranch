// The app shell's sidebar (App/Sidebar): the logo, which opens the Console's home, the organization's
// places, the switcher between the viewer's organizations, and Settings at its foot. No list here names a page: each
// place is an organization page whose module's nav puts it there (lib/assets.js), and a section's five sub items are
// those the viewer opened last in this browser, topped up from the section's own items, in the order its nav names
// (itemOrder) when it names one, unless its nav names a
// windowItemCount: then it shows its items in their own order, that many around the one the page shows, with More...
// rows (lib/subwindow.js). The sidebar follows the lists its sections read, across pages, and draws a section again
// once its list changes (lib/live.js).

import { orgPages } from "./assets.js";
import { logo, mark } from "./brand.js";
import { h } from "./dom.js";
import { avatar, icon } from "./icons.js";
import { watchLists } from "./live.js";
import { popover } from "./menu.js";
import { busyUntil, readStore } from "./reads.js";
import { go } from "./router.js";
import { base, me, orgs } from "./state.js";
import { statusIcon } from "./statusicons.js";
import { plainSubject, subjectLine } from "./subjectline.js";
import { revealedRange, shownRange } from "./subwindow.js";

// subItemCount is how many sub items a section shows.
const subItemCount = 5;
// freshMillis is how long a section's items stay as the sidebar last read them, in milliseconds, before a page that draws it
// reads them again.
const freshMillis = 60000;
// sections holds each section's items as last read, with the lists they came from, by the organization's slug and the
// section's part.
const sections = readStore(freshMillis);
// watching stops the followers of the sections the sidebar follows, by the organization's slug and the section's part.
const watching = new Map();
// shownRanges holds the part of its items each section that shows a window of them showed last, { start, end }, by
// the organization's slug and the section's part, so opening one of them, or another page, keeps the window in place.
const shownRanges = new Map();
// drawn is the slug of the organization whose sidebar was drawn last, so a section read for another starts no follower,
// and drawnCan what the viewer may do there.
let drawn = "";
let drawnCan = () => false;
// railKey is where this browser keeps whether the viewer collapsed the sidebar to its rail: "collapsed" or "expanded".
const railKey = "cobranch.sidebar";

// recentKey is where this browser keeps the sub items of an organization's section the viewer opened last.
const recentKey = (org, part) => "cobranch.recent." + org.id + "." + part;

// recent is the items of an organization's section the viewer opened last in this browser, the last first.
function recent(org, part) {
  try {
    const list = JSON.parse(localStorage.getItem(recentKey(org, part)) || "[]");
    return Array.isArray(list) ? list.filter((i) => i && typeof i.key === "string" && typeof i.href === "string") : [];
  } catch {
    return [];
  }
}

// remember puts item, a sub item of an organization's section (the page part that opens the section: "issues",
// "agents"), first among those its viewer opened last, as a page that shows the item does: an issue's, an agent's. An
// item is { key, label, href, code, icon }, with avatar "agent" for an agent's, or with statusIcon, a status to lead
// with as its Status icon (lib/statusicons.js), for an issue's. The sidebar draws it again at once when it shows the
// section.
export function remember(org, part, item) {
  const list = [item, ...recent(org, part).filter((i) => i.key !== item.key)].slice(0, subItemCount * 2);
  try {
    localStorage.setItem(recentKey(org, part), JSON.stringify(list));
  } catch { /* a convenience: the section shows its own items instead */ }
  const section = document.querySelector('.app-sidebar [data-section="' + part + '"]');
  if (section && section.dataset.org === org.slug) drawItems(org, part, section);
}

// subItems are the five sub items a section shows (subItemsOf).
const subItems = (org, part) => subItemsOf(sections.entry(org.slug + "/" + part)?.value, recent(org, part));

// subItemsOf are the five sub items of a section whose read entry holds, where the viewer opened visited last, the
// last first: those visited, as the section's items have them now, then the section's items. A section whose nav
// orders its items (itemOrder) sorts them all that way, and the order of visits breaks a tie. A section whose items
// are all of them (whole), or that looked for those visited (sought), drops what the viewer opened that is gone; one
// that reads only its newest keeps them.
export function subItemsOf(entry, visited) {
  const items = entry ? entry.items : [];
  const byKey = new Map(items.map((i) => [i.key, i]));
  const gone = (i) => !!entry && (entry.whole || !!entry.sought?.includes(i.key)) && !byKey.has(i.key);
  const recentItems = visited.filter((i) => !gone(i)).map((i) => byKey.get(i.key) || i);
  const keys = new Set(recentItems.map((i) => i.key));
  const listed = [...recentItems, ...items.filter((i) => !keys.has(i.key))];
  return (entry?.itemOrder ? listed.toSorted(entry.itemOrder) : listed).slice(0, subItemCount);
}

// visitsChanged is whether the viewer opened an item of a section that its last read didn't look for, in a section
// that looks for those the viewer opened (sought). The sidebar reads it again then, and follows it anew.
function visitsChanged(org, part) {
  const sought = sections.entry(org.slug + "/" + part)?.value?.sought;
  if (!sought) return false;
  const keys = recent(org, part).map((i) => i.key);
  return keys.length !== sought.length || keys.some((k) => !sought.includes(k));
}

// current is whether a link's path is the page shown, or a page under it unless exact, with every parameter its query
// names.
function current(href, exact = false) {
  const link = new URL(href, location.origin);
  const params = new URLSearchParams(location.search);
  return (location.pathname === link.pathname || (!exact && location.pathname.startsWith(link.pathname + "/"))) && [...link.searchParams].every(([k, v]) => params.get(k) === v);
}

// subItem is a section's row (Nav/Sub item): its leading icon, Status icon or an agent's avatar, its label, its
// status dot, and a small icon after the dot for an item with a badge (a repository's visibility, which badgeLabel
// names). The dot pulses while what the row names is working (Pulsing). An issue's label holds its subject line,
// which renders.
export function subItem(i) {
  const glyph = i.avatar === "agent" ? avatar(i.label, true) : i.statusIcon ? statusIcon(i.statusIcon) : icon(i.icon || "circle");
  const label = i.subject ? subjectLine(i.label, "small") : i.label;
  return h("a", { class: "nav-sub-item", href: i.href, "data-nav": "", "aria-current": current(i.href, i.exact) ? "page" : null, title: i.title || (i.subject ? plainSubject(i.label) : i.label) },
    glyph, h(i.code ? "code" : "span", { class: "nav-sub-item-label" }, label),
    i.dot ? h("span", { class: "nav-sub-item-dot tone-" + i.dot + (i.pulsing ? " nav-sub-item-dot-pulsing" : ""), role: "img", "aria-label": i.dotLabel || null }) : null,
    i.badge ? h("span", { class: "nav-sub-item-badge", role: "img", "aria-label": i.badgeLabel || null }, icon(i.badge)) : null);
}

// moreItem is the row at either end of a section's window (Nav/Sub item, State=More) that shows more of its items.
const moreItem = (onclick) => h("button", { class: "nav-sub-item", type: "button", onclick },
  icon("ellipsis"), h("span", { class: "nav-sub-item-label" }, "More..."));

// windowItems are the rows of a section that shows a window of its items, as many as entry's windowItemCount: those of
// its shownRange, between a More... row at each end beyond which there are more, which reveals more of them that way
// and moves the focus to the one it reveals next to the row.
function windowItems(org, part, section, entry) {
  const key = org.slug + "/" + part;
  const items = entry.items;
  const range = shownRange(items.length, items.findIndex((i) => current(i.href)), shownRanges.get(key), entry.windowItemCount);
  shownRanges.set(key, range);
  const reveal = (before) => () => {
    shownRanges.set(key, revealedRange(items.length, range, entry.windowItemCount, before));
    drawItems(org, part, section);
    const first = items[before ? range.start - 1 : range.end];
    [...section.querySelectorAll("a.nav-sub-item")].find((a) => a.getAttribute("href") === first.href)?.focus();
  };
  return [range.start > 0 ? moreItem(reveal(true)) : null, ...items.slice(range.start, range.end).map(subItem),
    range.end < items.length ? moreItem(reveal(false)) : null].filter(Boolean);
}

// placeFlyout keeps the top of the section an event reached, as the window shows it, for the section's menu on the rail.
const placeFlyout = (e) => e.currentTarget.style.setProperty("--nav-flyout-top", e.currentTarget.getBoundingClientRect().top + "px");

// working says whether any of a section's items, as its entry holds them, is working, which shows its Working dot.
export const working = (entry) => !!entry && entry.items.some((i) => i.pulsing);

// drawItems draws a section's sub items, and its count when its items know it. On the rail, the section's icon carries
// a pulsing dot while any of its items is working.
function drawItems(org, part, section) {
  const entry = sections.entry(org.slug + "/" + part)?.value;
  for (const count of section.querySelectorAll(".nav-item-count")) {
    count.textContent = entry && entry.count !== undefined && entry.count !== null ? String(entry.count) : "";
  }
  const dot = section.querySelector(".nav-item-dot");
  if (dot) dot.hidden = !working(entry);
  const rows = entry && entry.windowItemCount ? windowItems(org, part, section, entry) : subItems(org, part).map(subItem);
  section.querySelector(".nav-sub-items").replaceChildren(...(entry?.leading || []).map(subItem), ...rows);
}

// readItems reads a section's items from its module's nav.items, unless the sidebar read them less than a minute ago
// and again is false, and draws them again once they arrive where the section shows; a section that fails to read
// keeps those it showed, and stops following its lists. It answers once they arrived, or the read failed, the read
// started before included. nav.items takes the keys of the items the viewer opened last (visited), and answers the
// items, their count, whether they are all of them (whole), the keys of those visited it looked for (sought), when it
// looks for them, and the lists they came from (follow), each an API path and the ETag of what it read, and the items
// it always shows before the five (leading), such as the views of Issues;
// nav.windowItemCount, when there is one, how many of them the section shows around the one the page shows, and
// nav.itemOrder, when there is one, how it orders its sub items, as a comparison of two.
function readItems(org, can, part, m, again = false) {
  const load = async () => {
    const r = await m.nav.items({ org, can, visited: recent(org, part).map((i) => i.key) });
    return { items: r.items, leading: r.leading || [], count: r.count, whole: !!r.whole, sought: r.sought, follow: r.follow || [], windowItemCount: m.nav.windowItemCount,
      itemOrder: m.nav.itemOrder };
  };
  return sections.read(org.slug + "/" + part, load, again, () => {
    const section = document.querySelector('.app-sidebar [data-section="' + part + '"]');
    if (section && section.dataset.org === org.slug) drawItems(org, part, section);
  });
}

// readSectionAgain reads an organization's section again and draws it, as a page does once the viewer changed what
// it lists, such as the views they pinned under Issues.
export function readSectionAgain(org, part) {
  const m = orgPages.get(part);
  if (m?.nav?.items && drawn === org.slug) readItems(org, drawnCan, part, m, true);
}
// followed is the lists a section read, none once its read failed: the next page reads and follows it again.
function followed(key) {
  const entry = sections.entry(key);
  return entry && !entry.failed && entry.value ? entry.value.follow : [];
}

// stopWatching stops following the sections of every organization but the one whose slug is kept.
function stopWatching(keptOrgSlug) {
  for (const [key, stop] of watching) {
    if (key.startsWith(keptOrgSlug + "/")) continue;
    stop.abort();
    watching.delete(key);
  }
}

// watch follows the lists a section of org's sidebar read, across pages, and reads the section again once one of them
// changes, until the sidebar draws another organization; a section whose lists the viewer may no longer read, or that
// read none it can follow, stops, and the next page that draws it follows it anew. With anew, it stops following the
// lists the section read before, and follows those it read last.
async function watch(org, can, part, m, anew = false) {
  const key = org.slug + "/" + part;
  stopWatching(org.slug);
  if (watching.has(key) && !anew) return;
  watching.get(key)?.abort();
  const stop = new AbortController();
  watching.set(key, stop);
  while (!stop.signal.aborted && await watchLists(followed(key), () => true, stop.signal)) await readItems(org, can, part, m, true);
  if (watching.get(key) === stop) watching.delete(key);
}

// navItem is one of the sidebar's places (Nav item): its icon, its label and, for a section, its count. On the rail
// (Nav/Rail item) it shows its icon alone, and a section's carries its Working dot, in the tone its nav names (info
// unless it names another), while one of its items is working.
export const navItem = (org, part, m, selected) => h("a", { class: "nav-item", href: base + org.slug + (part ? "/" + part : ""), "data-nav": "", "aria-current": selected ? "page" : null, title: m.nav.label },
  icon(m.nav.icon || "circle"), h("span", { class: "nav-item-label" }, m.nav.label), m.nav.items ? h("span", { class: "nav-item-count" }) : null,
  m.nav.items ? h("span", { class: "nav-item-dot nav-sub-item-dot nav-sub-item-dot-pulsing tone-" + (m.nav.workingTone || "info"), hidden: true, role: "img", "aria-label": "Working" }) : null);

// railed is whether the viewer collapsed the sidebar to its rail in this browser.
export function railed() {
  try {
    return localStorage.getItem(railKey) === "collapsed";
  } catch {
    return false;
  }
}

// logoRow is the sidebar's top row: the logo, which opens the Console's home, and Collapse sidebar after it. On the
// rail it shows the mark alone, and hovering the row shows Expand sidebar in the mark's place. Both buttons set
// whether aside, the sidebar, shows as its rail, and this browser keeps which.
export function logoRow(aside) {
  const set = (collapsed, focus) => () => {
    aside.classList.toggle("app-sidebar-rail", collapsed);
    try {
      localStorage.setItem(railKey, collapsed ? "collapsed" : "expanded");
    } catch { /* a convenience: the next page shows the sidebar whole */ }
    // The button that undoes it takes the focus, so the keyboard stays where it was.
    focus().focus();
  };
  const collapse = h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm app-sidebar-collapse", type: "button", "aria-label": "Collapse sidebar", title: "Collapse sidebar",
    onclick: set(true, () => expand) }, icon("panel-left-close"));
  const expand = h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm app-sidebar-expand", type: "button", "aria-label": "Expand sidebar", title: "Expand sidebar",
    onclick: set(false, () => collapse) }, icon("panel-left-open"));
  return h("div", { class: "app-sidebar-logo-row" },
    h("a", { class: "app-sidebar-logo", href: base, "data-nav": "", "aria-label": "Cobranch: home" },
      h("span", { class: "app-sidebar-logo-full" }, logo()), h("span", { class: "app-sidebar-logo-mark" }, mark())),
    collapse, expand);
}

// orgMark is an organization's mark: the first letter of its name, on ink.
export const orgMark = (org) => h("span", { class: "app-org-mark", "aria-hidden": "true" }, (org.name.trim()[0] || "?").toUpperCase());

// switcher opens a menu above it of the viewer's organizations, under its caption, the one shown checked, and the
// page that creates or joins one. A signed-out visitor has none of their own: the organization they visit shows in its
// place, as a row that opens nothing.
function switcher(org) {
  if (!me) return h("div", { class: "app-org-switcher app-org-visited", title: org.name }, orgMark(org), h("span", { class: "app-org-name" }, org.name));
  const button = h("button", { class: "app-org-switcher", type: "button", "aria-haspopup": "menu", "aria-label": "Switch organization", title: org.name },
    orgMark(org), h("span", { class: "app-org-name" }, org.name), icon("chevron-down"));
  button.addEventListener("click", () => popover(button, "above", (close) => [
    h("div", { class: "app-org-menu-heading", "aria-hidden": "true" }, "Switch organization"),
    ...orgs.map((o) => h("button", { class: "menu-item", type: "button", role: "menuitemradio", "aria-checked": String(o.slug === org.slug),
      onclick: () => { close(); if (o.slug !== org.slug) go("/" + o.slug); } }, h("span", {}, o.name))),
    h("hr", { class: "menu-divider" }),
    h("button", { class: "menu-item", type: "button", role: "menuitem", onclick: () => { close(); go("/new"); } }, icon("plus"), h("span", {}, "Create or join an organization")),
  ], "app-org-menu"));
  return button;
}

// sidebar draws the sidebar of org, which the viewer may act in with can, where the page shown is the organization's
// part (its page part, or the part of the page it shows under; "repos" for a repository's): the places its pages'
// modules name, in their order, each section with a divider before the first and its sub items, then the switcher and
// the places at the foot.
export function sidebar(org, can, part) {
  drawn = org.slug;
  drawnCan = can;
  const places = [...orgPages].filter(([, m]) => m.nav && !m.nav.under && (!m.allowed || m.allowed(can, "", org))).sort(([, a], [, b]) => a.nav.order - b.nav.order);
  const nav = h("nav", { class: "app-sidebar-nav", "aria-label": org.name });
  let divided = false;
  const reads = [];
  let settled = true;
  for (const [p, m] of places.filter(([, m]) => m.nav.place !== "foot")) {
    if (m.nav.items && !divided) {
      nav.append(h("hr", { class: "app-sidebar-divider" }));
      divided = true;
    }
    if (!m.nav.items) {
      nav.append(navItem(org, p, m, p === part));
      continue;
    }
    // On the rail, hovering the section, or moving the focus into it, opens its rows beside it: the section's Nav item,
    // then its sub items. The menu is fixed, so it takes the section's top from where the rail has scrolled it.
    const section = h("div", { class: "app-sidebar-section", "data-section": p, "data-org": org.slug, onmouseenter: placeFlyout, onfocusin: placeFlyout },
      navItem(org, p, m, p === part),
      h("div", { class: "nav-flyout" }, h("div", { class: "nav-flyout-menu" }, h("div", { class: "nav-flyout-heading" }, navItem(org, p, m, false)),
        h("div", { class: "nav-sub-items" }))));
    nav.append(section);
    settled &&= sections.settled(org.slug + "/" + p);
    drawItems(org, p, section);
    const anew = visitsChanged(org, p);
    const reading = readItems(org, can, p, m, anew);
    reads.push(reading);
    reading.then(() => drawn === org.slug && watch(org, can, p, m, anew));
  }
  // Until every section settled once, the sidebar hides its places, so it draws them once, as they are, rather
  // than one set of items and then another.
  busyUntil(nav, settled, reads);
  const foot = places.filter(([, m]) => m.nav.place === "foot").map(([p, m]) => navItem(org, p, m, p === part));
  const aside = h("aside", { class: "app-sidebar" + (railed() ? " app-sidebar-rail" : "") });
  aside.append(logoRow(aside), h("hr", { class: "app-sidebar-divider" }), nav, h("div", { class: "app-sidebar-flex" }),
    h("hr", { class: "app-sidebar-divider" }), switcher(org), h("hr", { class: "app-sidebar-divider" }), ...foot,
    h("p", { class: "app-sidebar-credit" }, "Cobranch is a Kfirs project"));
  return aside;
}

// bareSidebar is the sidebar of a viewer in no organization yet: the logo, and the page that creates or joins one, for
// a viewer who signed in.
export function bareSidebar() {
  drawn = "";
  stopWatching("");
  return h("aside", { class: "app-sidebar" },
    h("div", { class: "app-sidebar-logo-row" }, h("a", { class: "app-sidebar-logo", href: base, "data-nav": "", "aria-label": "Cobranch: home" }, logo())),
    h("hr", { class: "app-sidebar-divider" }),
    me ? h("nav", { class: "app-sidebar-nav", "aria-label": "Cobranch" }, h("a", { class: "nav-item", href: base + "new", "data-nav": "" }, icon("plus"), h("span", { class: "nav-item-label" }, "Create or join an organization"))) : null,
    h("div", { class: "app-sidebar-flex" }), h("p", { class: "app-sidebar-credit" }, "Cobranch is a Kfirs project"));
}
