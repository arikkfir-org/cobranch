// The links that cite a branch or an issue in what people and agents write. A branch is cited by its number, #412 or
// acme/website#412: a small branch icon in the colour of the branch's status stands before each, and follows the status
// while the link is on the page (docs/cobranch/designs/branch-numbers.mdx). An issue is cited by its key, ACME-42: its
// live status icon stands before it (lib/statusicons.js).
//
// A branch's status comes from the repository's branches, which the viewer reads as themself. So a branch they may not read,
// like one that isn't there, keeps the icon grey and says nothing else.

import { api } from "./api.js";
import { branchLinkStatus, citedBranch, citedIssue } from "./branchdata.js";
import { icon } from "./icons.js";
import { pause, readTagged, untilShown } from "./live.js";
import { base } from "./state.js";
import { issueIcon } from "./statusicons.js";

// lateMillis is how long, in milliseconds, a link may take to enter the page after it was drawn: a page draws its
// parts, then shows them once it read everything.
const lateMillis = 60000;

// followed are the repositories the page's links cite, by their API path, each with its links; its live branches by
// their number, once read; and its archived ones among those cited, by their number, null for a number no branch has.
const followed = new Map();

// citationLink makes a, a link in rendered text, show the status of the issue or the branch it cites, if it cites one,
// and answers a. A link in a rendered document's frame (lib/markdown.js) names its frame.
export function citationLink(a, frame = null) {
  const cited = a.origin === location.origin ? citedIssue(a.pathname, base, a.textContent) : null;
  if (!cited) return branchLink(a, frame);
  a.classList.add("branch-link");
  a.prepend(issueIcon(cited.org, cited));
  return a;
}

// branchLink makes a, a link in rendered text, show the status of the branch it cites, if it cites one, and answers a.
// A link in a rendered document's frame (lib/markdown.js) names its frame.
export function branchLink(a, frame = null) {
  const cited = a.origin === location.origin ? citedBranch(a.pathname, base, a.textContent) : null;
  if (!cited) return a;
  a.classList.add("branch-link");
  const mark = icon("git-branch");
  mark.classList.add("tone-neutral");
  a.prepend(frame ? a.ownerDocument.importNode(mark, true) : mark);
  const path = "/orgs/" + cited.org + "/repos/" + cited.repo;
  const link = { a, frame, number: cited.number, drawnAt: Date.now() };
  const repository = followed.get(path);
  if (repository) {
    repository.links.add(link);
    if (repository.live) show(path, repository, link);
  } else {
    followed.set(path, { links: new Set([link]), live: null, archived: new Map() });
    follow(path, followed.get(path));
  }
  return a;
}

// citationLinksIn makes the links in a rendered document's frame show the status of the issues and branches they cite.
export const citationLinksIn = (frame) => frame.contentDocument.querySelectorAll("a[href]").forEach((a) => citationLink(a, frame));

// onPage is whether link is on the page, or may yet enter it: one that was there and left was replaced, or its page
// was. The document of a frame that left the page, or loaded anew, still holds its links.
function onPage(link) {
  const { a, frame, drawnAt } = link;
  const connected = frame ? frame.isConnected && frame.contentDocument === a.ownerDocument : a.isConnected;
  link.entered ||= connected;
  return connected || (!link.entered && Date.now() - drawnAt < lateMillis);
}

// follow shows the statuses of the branches that repository's links cite, and again each time its branches change,
// until none of the links is on the page, or the viewer may not read the repository. The links say how long, not the
// page that drew them, since the conversation pane keeps its own from page to page.
async function follow(path, repository) {
  let tag = null, delay = 1000;
  for (;;) {
    await untilShown();
    repository.links.forEach((link) => { if (!onPage(link)) repository.links.delete(link); });
    if (!repository.links.size) return void followed.delete(path);
    try {
      const answer = await readTagged(path + "/branches", tag, 15);
      if (answer) {
        tag = answer.tag;
        repository.live = new Map(answer.data.branches.map((b) => [b.number, b]));
        repository.live.forEach((_, number) => repository.archived.delete(number));
      }
      repository.links.forEach((link) => show(path, repository, link));
      if (!tag) return void followed.delete(path); // without an ETag a read can't wait for a change
      delay = 1000;
    } catch (err) {
      // A link drawn later asks again, since the viewer may read it by then.
      if ([401, 403, 404].includes(err.status)) {
        repository.links.forEach((link) => draw(link, null));
        return void followed.delete(path);
      }
      delay = await pause(delay);
    }
  }
}

// show draws the status of the branch that link cites: a live one's at once, and that of any other number once the API
// says whether an archived branch has it. A read that fails is tried again when the repository's branches are next read.
async function show(path, repository, link) {
  let b = repository.live.get(link.number);
  if (!b) {
    if (!repository.archived.has(link.number)) repository.archived.set(link.number, archivedBranch(path, link.number));
    try {
      b = await repository.archived.get(link.number);
    } catch {
      return void repository.archived.delete(link.number);
    }
    b = repository.live.get(link.number) || b;
  }
  draw(link, b);
}

// draw draws the status of branch b on link, or a grey icon and no words when there is none to say: b is null.
function draw(link, b) {
  const { tone, title } = b ? branchLinkStatus(b) : { tone: "neutral", title: "" };
  link.a.querySelector(".icon").className = "icon tone-" + tone;
  link.a.title = title;
}

// archivedBranch reads the archived branch of a number, or null when none has it.
async function archivedBranch(path, number) {
  try {
    const b = await api("GET", path + "/branch-numbers/" + number);
    return b.archived ? b : null;
  } catch (err) {
    if (err.status === 404) return null;
    throw err;
  }
}
