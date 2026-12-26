// What the Console says of a branch's status, and which branch or issue a link cites (lib/branchlinks.js).

import { shownStatus } from "./mergequeue.js";

// The branch statuses as the design system draws them, the same way.
export const branchStatuses = {
  processing: { word: "Processing", icon: "loader-circle", tone: "info" },
  blocked: { word: "Blocked", icon: "octagon-alert", tone: "danger" },
  empty: { word: "Empty", icon: "circle-dashed", tone: "neutral" },
  merged: { word: "Merged", icon: "git-merge", tone: "inverse" },
  ready: { word: "Ready", icon: "circle-check", tone: "success" },
  // Not a status of its own: a Ready branch in its base's merge queue, as lib/mergequeue.js's shownStatus says it.
  queued: { word: "In queue", icon: "list-ordered", tone: "info" },
};

// citedBranch is the branch that a link cites, as { org, repo, number }: the link leads to the address of the branch's
// number, /<org>/<repo>/<number> under the Console's root, and reads as people cite a branch, #412 or
// acme/website#412. Any other link, such as one on words of its writer's, cites none, and it is null.
export function citedBranch(path, root, text) {
  if (!path.startsWith(root)) return null;
  const [org, repo, number, ...rest] = path.slice(root.length).split("/");
  if (rest.length || !/^[a-z0-9][a-z0-9-]*$/.test(org) || !/^[a-z0-9][a-z0-9._-]*$/.test(repo) || !/^[1-9]\d*$/.test(number)) return null;
  return text === "#" + number || text === org + "/" + repo + "#" + number ? { org, repo, number: Number(number) } : null;
}

// citedIssue is the issue that a link cites, as { org, number }: the link leads to the issue's page,
// /<org>/issues/<key> under the Console's root, and reads as that key, such as ACME-42. Any other link cites none, and
// it is null.
export function citedIssue(path, root, text) {
  if (!path.startsWith(root)) return null;
  const [org, page, key, ...rest] = path.slice(root.length).split("/");
  const number = /^[A-Z][A-Z0-9]{0,9}-([1-9]\d*)$/.exec(key)?.[1];
  if (rest.length || page !== "issues" || !/^[a-z0-9][a-z0-9-]*$/.test(org) || !number || text !== key) return null;
  return { org, number: Number(number) };
}

// branchLinkStatus is how the link to branch b, live or archived, shows its status: its icon's tone, and what hovering
// the link says, which is its name and, but for main, which has no status, the status in a word. Merged and archived
// share a tone, since either is done.
export function branchLinkStatus(b) {
  if (b.archived) return { tone: "merged", title: b.name + " · Archived" };
  if (!b.status) return { tone: "neutral", title: b.name };
  const s = branchStatuses[shownStatus(b)];
  return { tone: b.status === "merged" ? "merged" : s.tone, title: b.name + " · " + s.word };
}
