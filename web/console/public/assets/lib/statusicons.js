// Status icons (Status icon): the status of an issue or a branch beside each link to it, with the status's word on
// hover (docs/cobranch/designs/issue-management.mdx, "Status icons"). An issue's is an icon of its status, in its
// tone's solid colour. A branch's is its branch icon in the colour of its status, as a branch cited in a text shows it
// (lib/branchlinks.js). An icon that issueIcon or branchIcon draws stays current. The page follows the statuses of the
// issues and branches it shows icons of: one list for an organization's issues and one for a repository's branches.
// It draws an icon again in place once its status changes.

import { branchLinkStatus, branchStatuses } from "./branchdata.js";
import { h } from "./dom.js";
import { icon } from "./icons.js";
import { pause, readTagged, untilShown } from "./live.js";
import { shownStatus } from "./mergequeue.js";

// The issue statuses as the design system draws them, in the order the side column offers them (Issue · Status menu):
// Delivered, Canceled and Duplicate close an issue. Merged is still open: its work waits for its delivery. An issue
// becomes a Duplicate only by duplicating another, which the menu asks for.
export const issueStatuses = {
  backlog: { word: "Backlog", icon: "circle-dashed", tone: "neutral" },
  todo: { word: "Todo", icon: "circle", tone: "neutral" },
  in_progress: { word: "In progress", icon: "loader-circle", tone: "info" },
  blocked: { word: "Blocked", icon: "octagon-alert", tone: "danger" },
  in_review: { word: "In review", icon: "eye", tone: "warning" },
  merged: { word: "Merged", icon: "git-merge", tone: "success" },
  delivered: { word: "Delivered", icon: "circle-check", tone: "success" },
  canceled: { word: "Canceled", icon: "circle-slash", tone: "neutral" },
  duplicate: { word: "Duplicate", icon: "copy", tone: "neutral" },
};

// branchStatusOf is how a branch's icon shows b, live or archived: the tone Branch link gives it, and its status in a
// word, which main, with no status, lacks.
export function branchStatusOf(b) {
  const word = b.archived ? "Archived" : b.status ? branchStatuses[shownStatus(b)].word : null;
  return { word, tone: branchLinkStatus(b).tone };
}

// archivedBranch is how a branch's icon shows a branch that has left its repository's live branches.
export const archivedBranch = branchStatusOf({ archived: true });

// statusIcon is an issue's status as a Status icon, from issueStatuses: its icon in its tone's solid colour, named by
// its word.
export function statusIcon(s) {
  const el = icon(s.icon, s.word);
  el.classList.add("status-icon", "tone-" + s.tone);
  return el;
}

// branchStatusIcon is a branch's status as a Status icon, from branchStatusOf: its branch icon in its tone, named by its
// word when it has one.
export function branchStatusIcon(s) {
  const el = icon("git-branch", s.word || undefined);
  el.classList.add("tone-" + s.tone);
  return el;
}

// blank is the room of an issue's Status icon whose status the page hasn't read yet, so the link beside it doesn't move
// once it has.
function blank() {
  const el = h("span", { class: "icon status-icon", "aria-hidden": "true" });
  el.innerHTML = '<svg viewBox="0 0 24 24"></svg>';
  return el;
}

// shownStatuses holds each status the page read of an issue or a branch it shows a live icon of, by the icon's key.
// An issue the list doesn't hold, gone or hidden from the viewer, holds null. A branch it doesn't hold holds
// archivedBranch, since a branch leaves the list once it is archived.
const shownStatuses = new Map();
// followers are the followers of the lists the page follows statuses with, by the list's path: each with its scope,
// the keys of the icons it holds, what stops it, and the list as it read it last.
const followers = new Map();
// syncing is whether a sync of the followers is due, once the draw that drew an icon is over.
let syncing = false;
// drawnIcons are the live icons the page drew, each with when, in milliseconds, and whether it was ever on the page.
const drawnIcons = new Set();
// lateMillis is how long, in milliseconds, an icon may take to enter the page after it was drawn: a page draws its
// parts, then shows them once it read everything.
const lateMillis = 60000;

// issueKey and branchKey name a live icon's subject: an organization's issue by its number, a repository's branch by
// its name.
const issueKey = (org, number) => "issue " + org + " " + number;
const branchKey = (scope, name) => "branch " + scope + " " + name;

// drawn is the icon that status s draws for a subject of scope: an issue's, or blank while s is null, or a branch's,
// grey and without a word while s is null.
const drawn = (scope, s) => scope.startsWith("issues ") ? (s ? statusIcon(s) : blank()) : branchStatusIcon(s || { word: null, tone: "neutral" });

// shownAs says what an icon shows, so that a new read draws again only the icons whose status changed.
const shownAs = (s) => (s ? s.word + " " + s.tone : "");

// liveIcon is the icon of the subject key names, which the list of scope holds: as the page read it last, or as
// status says until it has.
function liveIcon(scope, key, status, data = {}) {
  const s = shownStatuses.has(key) ? shownStatuses.get(key) : status;
  const el = drawn(scope, s);
  Object.assign(el.dataset, { statusScope: scope, statusKey: key, statusShown: shownAs(s), ...data });
  drawnIcons.add({ el, drawnAt: Date.now(), entered: false });
  syncSoon();
  return el;
}

// issueIcon is the live icon of an issue of the organization of slug org: i holds its number or its identifier, such
// as ACME-42, and its status when the page read one.
export function issueIcon(org, i) {
  const number = i.number ?? Number(/(\d+)$/.exec(i.identifier)?.[1]);
  // A number past what an issue may have names none: the list would refuse it.
  if (!(number >= 1 && number < 2 ** 31)) return blank();
  return liveIcon("issues " + org, issueKey(org, number), issueStatuses[i.status], { statusNumber: String(number) });
}

// branchIcon is the icon of a branch of repository repo of the organization of slug org: b holds its name, and its
// status when the page read one. An archived branch's icon stays as it is. A live branch's icon is live.
export function branchIcon(org, repo, b) {
  if (b.archived) return branchStatusIcon(archivedBranch);
  const scope = "branches " + org + "/" + repo;
  return liveIcon(scope, branchKey(scope, b.name), b.status ? branchStatusOf(b) : null);
}

// onPage is whether drawnIcon is on the page, or may yet enter it. One that was there and left was replaced, or its
// page was. The document of a frame that left the page, which has no window, still holds its icons.
function onPage(drawnIcon) {
  const { el } = drawnIcon;
  const connected = el.isConnected && el.ownerDocument?.defaultView !== null;
  drawnIcon.entered ||= connected;
  return connected || (!drawnIcon.entered && Date.now() - drawnIcon.drawnAt < lateMillis);
}

// shownIcons are the live icons on the page, or about to enter it. It forgets the others.
function shownIcons() {
  for (const drawnIcon of drawnIcons) if (!onPage(drawnIcon)) drawnIcons.delete(drawnIcon);
  return [...drawnIcons].map((drawnIcon) => drawnIcon.el);
}

// listsOf are the paths of the lists the icons of scope are read from, each with the keys of the icons it holds,
// given those keys and, for issues, their numbers: an organization's issues by their numbers, a hundred at a time, as
// a filter takes at most, or a repository's branches.
export function listsOf(scope, keys, numbers) {
  const [kind, where] = scope.split(" ");
  if (kind === "branches") {
    const [org, repo] = where.split("/");
    return [["/orgs/" + org + "/repos/" + repo + "/branches", [...new Set(keys)]]];
  }
  const sorted = [...new Set(numbers)].sort((a, b) => a - b);
  const lists = [];
  for (let n = 0; n < sorted.length; n += 100) {
    const values = sorted.slice(n, n + 100);
    const filter = { conditions: [{ property: "identifier", operator: "any_of", values }] };
    lists.push(["/orgs/" + where + "/issues?" + new URLSearchParams({ filter: JSON.stringify(filter), limit: String(values.length) }),
      values.map((number) => issueKey(where, number))]);
  }
  return lists;
}

// syncSoon syncs the followers once the draw that called it is over, unless a sync is due already.
function syncSoon() {
  if (syncing) return;
  syncing = true;
  setTimeout(sync, 0);
}

// sync follows the lists the page's live icons are read from, once a draw drew one: it starts a follower for each list
// it doesn't follow yet, and stops those of lists it no longer needs. An icon of a list it follows already gets the
// status that list held at its last read. When that read is older than the icon's subject, the list is read again.
function sync() {
  syncing = false;
  const byScope = new Map();
  for (const el of shownIcons()) byScope.set(el.dataset.statusScope, [...(byScope.get(el.dataset.statusScope) || []), el]);
  const lists = new Map([...byScope].flatMap(([scope, icons]) => listsOf(scope, icons.map((el) => el.dataset.statusKey), icons.map((el) => el.dataset.statusNumber))
    .map(([path, keys]) => [path, { scope, keys }])));
  for (const [path, f] of followers) {
    if (lists.has(path)) continue;
    f.stop.abort();
    followers.delete(path);
  }
  for (const [path, list] of lists) {
    const f = followers.get(path);
    if (f && !readBefore(f, list.keys)) {
      f.keys = list.keys;
      if (f.data) recordStatuses(f.scope, f.keys, f.data);
      continue;
    }
    f?.stop.abort();
    const added = { ...list, stop: new AbortController(), data: null };
    followers.set(path, added);
    follow(path, added);
  }
}

// readBefore is whether follower f read its list before one of keys had a subject: a key it didn't follow, which the
// list didn't hold, such as that of a branch pushed since.
function readBefore(f, keys) {
  if (!f.data) return false;
  const held = heldStatuses(f.scope, f.data);
  return keys.some((key) => !f.keys.includes(key) && !held.has(key));
}

// follow reads the list at path, then asks for it again each time it changes, while the page shows an icon of the
// follower's keys and until it stops. Each read records the statuses of the follower's keys and draws their icons
// again. A list the viewer may not read stops being asked for, and its icons stay as they are.
async function follow(path, f) {
  const { signal } = f.stop;
  let tag = null;
  let delay = 1000;
  while (!signal.aborted) {
    await untilShown();
    if (signal.aborted) return;
    if (!shownIcons().some((el) => f.keys.includes(el.dataset.statusKey))) break;
    try {
      const answer = await readTagged(path, tag, tag ? 15 : 0, signal);
      if (answer) {
        f.data = answer.data;
        tag = answer.tag;
        recordStatuses(f.scope, f.keys, f.data);
      }
      // Without an ETag a read can't wait for a change. An icon drawn later reads the list again.
      if (!tag) break;
      delay = 1000;
    } catch (err) {
      if (signal.aborted || [400, 401, 403, 404].includes(err.status)) return;
      delay = await pause(delay);
    }
  }
  if (followers.get(path) === f) followers.delete(path);
}

// heldStatuses are the statuses that data, a read of scope's list, says of each subject it holds, by key.
function heldStatuses(scope, data) {
  const held = new Map();
  if (data.issues) {
    const org = scope.split(" ")[1];
    for (const i of data.issues) held.set(issueKey(org, i.number), issueStatuses[i.status] || null);
  } else {
    for (const b of data.branches || []) held.set(branchKey(scope, b.name), branchStatusOf(b));
  }
  return held;
}

// statusesOf are the statuses that data, a read of scope's list, says of each subject it holds and of each of keys
// it doesn't: null for an issue, which is gone or hidden from the viewer, and archivedBranch for a branch.
export function statusesOf(scope, keys, data) {
  const found = heldStatuses(scope, data);
  for (const key of keys) if (!found.has(key)) found.set(key, data.issues ? null : archivedBranch);
  return found;
}

// recordStatuses holds the statuses a read of scope's list answered (statusesOf), and draws each icon of keys whose
// status changed again, in place.
function recordStatuses(scope, keys, data) {
  for (const [key, s] of statusesOf(scope, keys, data)) shownStatuses.set(key, s);
  for (const el of shownIcons()) {
    if (el.dataset.statusScope !== scope || !keys.includes(el.dataset.statusKey)) continue;
    const s = shownStatuses.get(el.dataset.statusKey);
    if (shownAs(s) === el.dataset.statusShown) continue;
    redraw(el, drawn(scope, s));
    el.dataset.statusShown = shownAs(s);
  }
}

// redraw makes el look as next does. It changes el itself, so an icon that a page drew and puts in place later shows
// the new status too.
function redraw(el, next) {
  el.className = next.className;
  el.innerHTML = next.innerHTML;
  for (const name of ["role", "aria-label", "aria-hidden", "title"]) {
    const value = next.getAttribute(name);
    if (value === null) el.removeAttribute(name);
    else el.setAttribute(name, value);
  }
  el.style.setProperty("--spin-phase", next.style.getPropertyValue("--spin-phase"));
}
