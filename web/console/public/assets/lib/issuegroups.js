// The groups of a view's issues, as the issues table (lib/issuetable.js) and the issues board (lib/issueboard.js) show
// them: how they are read, followed, placed and selected, whatever draws them. A layout reads how many issues each
// group holds first, then each group's issues as it scrolls into sight, a page at a time. It follows those counts, and
// the pages of the groups in sight, and once one changes it puts the issues of that group in their new order, drawing
// again only those that changed, so the viewer's selection, scroll and focus stay. A group that comes back into sight
// asks with the ETags it read, so it shows what changed meanwhile. A change waits while a menu or a dialog is open, or
// while the layout is busy, as with a card being dragged.
//
// A layout is an object t that createGroups makes. It holds the layout's options, what it shows and its groups
// (leaves), and what the layout alone knows how to do: sync(t, first) draws the groups that the counts name, box()
// makes the element that holds a group's issues, and itemOf(t, issue) draws one, an element that carries the issue's
// number as data-number.

import { api, apiPage } from "./api.js";
import { groupsPath, leafPath, selectedAfter } from "./issueviews.js";
import { burstMillis } from "./listchange.js";
import { pause, readTagged, watchLists } from "./live.js";
import { config, follows } from "./state.js";

// pageSize is how many issues a layout reads of a group at a time.
const pageSize = 50;
// firstLeafCount is how many groups a layout reads before it first shows, so it shows with issues rather than empty.
const firstLeafCount = 4;

// createGroups makes a layout's object of its options and of what it does (above). scroller is the element its groups
// scroll in, null for the page. selection holds the numbers of the issues selected, as text, and the one a range
// starts at (anchor); onSelect hears that the viewer changed it. followKind is the kind of what the page follows that
// the groups are (lib/state.js follows). selectedClass is the class of a selected issue's
// element.
export function createGroups({ scroller = null, selection = { numbers: new Set(), anchor: null }, onSelect = () => null, followKind = "lists", ...options }) {
  const t = { ...options, selection, onSelect, followKind, leaves: new Map(), closed: new Set(), stop: null, shown: null, q: "", answer: null, busyCount: 0, targets: new WeakMap() };
  // The observer watches each group's box, to read and follow the group while it is in sight, and its last issue, to
  // read its next page.
  t.observer = new IntersectionObserver((entries) => entries.forEach((e) => {
    const leaf = t.targets.get(e.target);
    if (!leaf) return;
    if (e.target === leaf.box) {
      leaf.inSight = e.isIntersecting;
      tend(t, leaf);
    } else if (e.isIntersecting) loadMore(t, leaf);
  }), { root: scroller, rootMargin: "600px" });
  return t;
}

// optionsOf are the API's options of a layout's reads: the search text, the repository its tab is about, and the epic its
// page is.
const optionsOf = (t) => ({ q: t.q, repository: t.repository?.id || "", epicNumber: t.epic?.number });

// showGroups draws t for a definition shown and the search text q from its counts, dropping what it showed before, and
// follows its counts until it shows another or the Console another page. A read the API refuses, such as of a filter
// that isn't one, leaves the layout empty and says why.
export async function showGroups(t, shown, q) {
  t.stop?.abort();
  const stop = new AbortController();
  t.stop = stop;
  follows(stop, t.followKind);
  t.shown = shown;
  t.q = q;
  t.leaves = new Map();
  const path = groupsPath(t.org, shown, optionsOf(t));
  let answer;
  try {
    answer = await readTagged(path);
  } catch (err) {
    if (stop.signal.aborted) return;
    t.root.replaceChildren();
    t.onCount(null);
    t.fail(err);
    return;
  }
  if (stop.signal.aborted) return;
  t.answer = answer.data;
  await t.sync(t, true);
  followGroups(t, path, answer.tag, stop.signal);
}

// followGroups follows a layout's counts, and draws its groups again once they change. It starts a task later, once
// the page that awaits the layout's first draw has put it in the page.
async function followGroups(t, path, tag, signal) {
  await new Promise((resolve) => setTimeout(resolve));
  let delay = 1000;
  while (!signal.aborted && await watchLists([[path, tag]], () => t.root.isConnected, signal)) {
    await settled(t, signal);
    try {
      const answer = await readTagged(path);
      await idle(t, signal);
      if (signal.aborted) return;
      tag = answer.tag;
      t.answer = answer.data;
      t.sync(t);
      delay = 1000;
    } catch {
      delay = await pause(delay);
    }
  }
}

// settled waits for the burst of changes a change came in to end, then until the layout is idle.
export async function settled(t, signal) {
  await new Promise((resolve) => setTimeout(resolve, burstMillis));
  await idle(t, signal);
}

// idle waits while the viewer has a menu or a dialog open, since what it opened from may redraw, and while the layout is
// busy. What a read answered waits too, since the viewer may have opened one, or begun a drag, while it was read.
async function idle(t, signal) {
  while (!signal.aborted && (t.busyCount || document.querySelector("dialog[open], .app-popover"))) await new Promise((resolve) => setTimeout(resolve, 200));
}

// stopGroups stops following a layout's groups, once another layout takes its place.
export const stopGroups = (t) => t.stop?.abort();

// placeLeaves makes wanted, by key, the groups t shows, once their boxes are drawn: it drops the others and reads and
// follows those in sight. With first, it answers once the first groups' issues have shown.
export async function placeLeaves(t, wanted, first) {
  for (const [key, leaf] of t.leaves) if (!wanted.has(key)) leaf.stop.abort();
  t.leaves = wanted;
  for (const leaf of wanted.values()) {
    showItems(t, leaf);
    observe(t, leaf);
    tend(t, leaf);
  }
  markSelection(t);
  if (first) await Promise.all([...wanted.values()].filter((leaf) => isOpen(t, leaf)).slice(0, firstLeafCount).map((leaf) => loadMore(t, leaf)));
}

// isOpen is whether a group shows its issues: it holds some, and the viewer didn't close it, nor the group it is in.
export const isOpen = (t, leaf) => leaf.count > 0 && !t.closed.has(leaf.key) && !(leaf.values.length > 1 && t.closed.has(leaf.values[0]));

// showItems shows a group's issues, or hides them while it is closed.
const showItems = (t, leaf) => { for (const { el } of leaf.items.values()) el.hidden = !isOpen(t, leaf); };

// leafOf is the group of issues at values, one value for each level of the grouping, as t shows it: the one it shows
// already, or a new one, holding count issues. It joins wanted, by its key.
export function leafOf(t, wanted, values, count) {
  const key = values.join(",");
  let leaf = t.leaves.get(key);
  if (!leaf) {
    leaf = { key, values, box: t.box(), head: null, items: new Map(), pages: [], next: null, loaded: false, loading: null, paused: null, delay: 1000, follow: null,
      inSight: false, more: null, stop: new AbortController() };
    const { box, stop } = leaf;
    t.stop.signal.addEventListener("abort", () => stop.abort(), { once: true });
    stop.signal.addEventListener("abort", () => {
      leaf.follow?.abort();
      t.observer.unobserve(box);
    }, { once: true });
    t.targets.set(box, leaf);
    t.observer.observe(box);
  }
  leaf.count = count;
  wanted.set(key, leaf);
  return leaf;
}

// observe watches for a group's last issue to come into sight, to read its next page, while it has one to read.
function observe(t, leaf) {
  if (leaf.more) t.observer.unobserve(leaf.more);
  leaf.more = isOpen(t, leaf) && leaf.loaded && leaf.next && !leaf.paused && !leaf.stop.signal.aborted ? leaf.box.lastElementChild : null;
  if (!leaf.more) return;
  t.targets.set(leaf.more, leaf);
  t.observer.observe(leaf.more);
}

// tend reads a group's first page once its box comes into sight, and follows the pages it read while it stays there
// and the group is open. Out of sight, or closed, it stops following them: a view of many groups then waits only on
// those the viewer looks at.
function tend(t, leaf) {
  if (leaf.stop.signal.aborted) return;
  if (!leaf.inSight || !isOpen(t, leaf)) {
    leaf.follow?.abort();
    leaf.follow = null;
  } else if (!leaf.loaded) loadMore(t, leaf);
  else if (!leaf.follow) followLeaf(t, leaf);
}

// apiPathOf is the API's path of a page's address, as a layout follows it.
const apiPathOf = (at) => (at.startsWith("/") ? at : at.slice(new URL(config.restURL + "/v1", location.href).href.length));

// loadMore reads a group's next page, its first while it has none, adds its issues, and follows every page it read. A
// read that fails says why, and the group reads again after a pause that grows, while it is open and in sight.
function loadMore(t, leaf) {
  if (leaf.loading || leaf.paused || (leaf.loaded && !leaf.next) || leaf.stop.signal.aborted) return leaf.loading;
  const at = leaf.next || leafPath(t.org, t.shown, leaf.values, optionsOf(t), pageSize);
  leaf.loading = apiPage(at).then((page) => {
    if (leaf.stop.signal.aborted) return;
    leaf.pages.push([apiPathOf(at), page.tag]);
    leaf.next = page.next;
    leaf.loaded = true;
    leaf.delay = 1000;
    placeItems(t, leaf, [...[...leaf.items.values()].map((item) => item.issue), ...page.data.issues]);
    followLeaf(t, leaf);
  }).catch((err) => {
    if (leaf.stop.signal.aborted) return;
    t.fail(err);
    leaf.paused = pause(leaf.delay).then((delay) => {
      leaf.delay = delay;
      leaf.paused = null;
      observe(t, leaf);
      tend(t, leaf);
    });
  }).finally(() => {
    leaf.loading = null;
    observe(t, leaf);
  });
  return leaf.loading;
}

// followLeaf follows the pages a group read, while it is in sight and open (tend), and reads them again once one
// changes.
async function followLeaf(t, leaf) {
  leaf.follow?.abort();
  leaf.follow = null;
  if (!leaf.inSight || !isOpen(t, leaf) || leaf.stop.signal.aborted) return;
  const stop = new AbortController();
  leaf.follow = stop;
  if (!await watchLists(leaf.pages, () => t.root.isConnected, stop.signal)) return;
  await settled(t, stop.signal);
  if (!stop.signal.aborted) refreshLeaf(t, leaf, 1000, stop.signal);
}

// refreshLeaf reads again the pages a group shows, as many as it read, puts its issues in their new order, and follows
// the pages anew. A read that fails is tried again later, after delay. It stops once signal aborts: the group closed or
// left the viewer's sight, and asks again with the ETags it holds once it is back (tend).
async function refreshLeaf(t, leaf, delay, signal) {
  const pages = [];
  const issues = [];
  let at = leafPath(t.org, t.shown, leaf.values, optionsOf(t), pageSize);
  let next = null;
  try {
    for (let n = 0; n < Math.max(1, leaf.pages.length) && at; n++) {
      const page = await apiPage(at);
      pages.push([apiPathOf(at), page.tag]);
      issues.push(...page.data.issues);
      at = next = page.next;
    }
  } catch {
    if (signal.aborted) return;
    const longer = await pause(delay);
    return signal.aborted ? undefined : refreshLeaf(t, leaf, longer, signal);
  }
  await idle(t, signal);
  if (signal.aborted) return;
  leaf.pages = pages;
  leaf.next = next;
  placeItems(t, leaf, issues);
  observe(t, leaf);
  followLeaf(t, leaf);
}

// sameIssue is whether two answers of the API say the same of an issue.
const sameIssue = (a, b) => JSON.stringify(a) === JSON.stringify(b);

// putChildren makes nodes the children of el, in their order, leaving in place each that is there already, so that it
// keeps its focus, its scroll and the drag it is in. Those gone go first, or one that stays would move past them.
export function putChildren(el, nodes) {
  const kept = new Set(nodes);
  for (let child = el.firstChild; child;) {
    const next = child.nextSibling;
    if (!kept.has(child)) child.remove();
    child = next;
  }
  let at = el.firstChild;
  for (const node of nodes) {
    if (node === at) at = at.nextSibling; else el.insertBefore(node, at);
  }
}

// moveItem puts the issue of number at index among a group's, and its element with it. The element that held the focus
// keeps it.
export function moveItem(leaf, number, index) {
  const focused = leaf.box.contains(document.activeElement) ? document.activeElement : null;
  const others = [...leaf.items].filter(([other]) => other !== number);
  leaf.items = new Map(others.toSpliced(index, 0, [number, leaf.items.get(number)]));
  putChildren(leaf.box, [...(leaf.head ? [leaf.head] : []), ...[...leaf.items.values()].map(({ el }) => el)]);
  focused?.focus({ preventScroll: true });
}

// placeItems puts a group's issues in the order of issues, under its head: the element of an issue it shows already as
// it is stays, an issue that changed gets a new one in place of its old one, and the elements of issues gone go. A
// change of its branches, its labels or its assignee's name leaves its version as it was, so the whole issue compares.
// An issue that a page repeats shows once. The element that held the focus keeps it.
function placeItems(t, leaf, issues) {
  const focused = leaf.box.contains(document.activeElement) ? document.activeElement.closest("[data-number]")?.dataset.number : null;
  const items = new Map();
  for (const issue of issues) {
    if (items.has(issue.number)) continue;
    const old = leaf.items.get(issue.number);
    items.set(issue.number, old && sameIssue(old.issue, issue) ? old : { issue, el: t.itemOf(t, issue) });
  }
  putChildren(leaf.box, [...(leaf.head ? [leaf.head] : []), ...[...items.values()].map(({ el }) => el)]);
  leaf.items = items;
  showItems(t, leaf);
  if (focused && items.has(Number(focused))) items.get(Number(focused)).el.focus({ preventScroll: true });
  markSelection(t);
}

// issueAPIPath is an issue's path in the API.
export const issueAPIPath = (t, i) => "/orgs/" + t.org.slug + "/issues/" + i.number;

// changeIssue changes issue i as patch, from the version the layout shows, and answers it as it then is.
export const changeIssue = (t, i, patch) => api("PATCH", issueAPIPath(t, i), patch,
  { "Content-Type": "application/merge-patch+json", "If-Match": '"' + i.version + '"' });

// shownNumbers are the numbers of the issues under el that show, in their order, each once.
export const shownNumbers = (el) => [...new Set([...el.querySelectorAll("[data-number]:not([hidden])")].map((item) => item.dataset.number))];

// issueOf is the issue that el, an issue's element, shows, or null once the layout holds it no more.
export function issueOf(t, el) {
  const number = Number(el.dataset.number);
  return [...t.leaves.values()].find((leaf) => leaf.items.has(number))?.items.get(number).issue ?? null;
}

// markSelection shows the issues selected as selected, and the others as not.
export function markSelection(t) {
  for (const el of t.root.querySelectorAll("[data-number]")) el.classList.toggle(t.selectedClass, t.selection.numbers.has(el.dataset.number));
}

// selectIssue selects the issue of number as a click with modifiers does (selectedAfter), focuses el, the one of its
// elements the viewer is at, or its first, and tells onSelect.
export function selectIssue(t, number, modifiers = {}, el = null) {
  const next = selectedAfter(shownNumbers(t.root), t.selection.numbers, t.selection.anchor, number, modifiers);
  t.selection.numbers = next.selected;
  t.selection.anchor = next.anchor;
  markSelection(t);
  (el || t.root.querySelector('[data-number="' + number + '"]:not([hidden])'))?.focus({ preventScroll: false });
  t.onSelect();
}

// selectNone drops the selection, and tells onSelect.
export function selectNone(t) {
  t.selection.numbers = new Set();
  t.selection.anchor = null;
  markSelection(t);
  t.onSelect();
}

// controls are what a click or a key on an issue leaves alone, since they act on their own.
const controls = "a, button, input, select";

// clickedIssue selects the issue a click lands on, unless it lands on a link, a button or a field of it.
export function clickedIssue(t, e) {
  const el = e.target.closest("[data-number]");
  if (!el || e.target.closest(controls)) return;
  selectIssue(t, el.dataset.number, { range: e.shiftKey, toggle: e.metaKey || e.ctrlKey }, el);
}

// keyedIssue is the element of the issue a key was pressed on, undefined for a key pressed on a control of an issue,
// which acts on its own, and null for a key pressed on none.
export function keyedIssue(e) {
  const el = e.target.closest("[data-number]");
  return e.target !== el && e.target.closest(controls) ? undefined : el;
}
