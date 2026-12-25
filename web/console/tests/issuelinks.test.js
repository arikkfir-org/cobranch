// Tests of the words for a branch's links to issues (lib/issues.js): the branch page's meta line, what made each link
// in its link dialog, and the issue's activity. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/dom.js's h and lib/statusicons.js use.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName: tagName.toUpperCase(), className: "", title: "", innerHTML: "", children: [], attributes: new Map(), dataset: {}, style: { setProperty() {} } });
    this.classList = { add: (...names) => { this.className += " " + names.join(" "); } };
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.has(k) ? this.attributes.get(k) : null; }
  addEventListener() {}
  append(...children) { this.children.push(...children); }
  replaceChildren(...children) { this.children = children; }
}

globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), addEventListener() {}, querySelectorAll: () => [] };
globalThis.window = globalThis;
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;
// The status icons read the statuses of the issues they show (lib/statusicons.js). Those reads aren't found here.
globalThis.fetch = async () => ({ ok: false, status: 404, headers: { get: () => null }, json: async () => ({}) });
const { branchIssueLinks, causeWords, linkEventWords, linkHow } = await import("../public/assets/lib/issues.js");

// shown is what parts read as text: each status icon as its word in brackets, each link as its text, then where it
// leads.
const shown = (parts) => [parts].flat(Infinity).filter((p) => p != null).map((p) => (typeof p === "string" ? p
  : p.className.includes("status-icon") ? "[" + p.attributes.get("aria-label") + "]" : p.children.join("") + " <" + p.attributes.get("href") + ">")).join("");

test("branchIssueLinks", () => {
  const org = { slug: "acme" };
  const issue = (number, verb, status = "todo") => ({ number, identifier: "ACME-" + number, title: "Issue " + number, verb, status });
  const tt = [
    { name: "no issue", issues: [], want: "" },
    { name: "one it fixes", issues: [issue(42, "fixes", "in_progress")], want: " · fixes [In progress]\u00a0ACME-42 </acme/issues/ACME-42>" },
    { name: "those it fixes, then those it is part of", issues: [issue(42, "fixes"), issue(43, "fixes", "in_review"), issue(30, "part-of", "merged")],
      want: " · fixes [Todo]\u00a0ACME-42 </acme/issues/ACME-42>, [In review]\u00a0ACME-43 </acme/issues/ACME-43> · part of [Merged]\u00a0ACME-30 </acme/issues/ACME-30>" },
    { name: "only one it is part of", issues: [issue(30, "part-of", "delivered")], want: " · part of [Delivered]\u00a0ACME-30 </acme/issues/ACME-30>" },
  ];
  for (const { name, issues, want } of tt) assert.equal(shown(branchIssueLinks(org, issues)), want, name);
});

test("linkHow", () => {
  const tt = [
    { name: "by its name", link: { linkOrigin: "name", verb: "fixes", verbOrigin: "text" }, want: "Linked by its name" },
    { name: "by its name, the description saying part of", link: { linkOrigin: "name", verb: "part-of", verbOrigin: "text" },
      want: "Linked by its name, and its description says part of" },
    { name: "by its description, as part of it", link: { linkOrigin: "description", verb: "part-of", verbOrigin: "text" },
      want: "Linked by its description, which says part of" },
    { name: "by its description, as fixing it", link: { linkOrigin: "description", verb: "fixes", verbOrigin: "text" }, want: "Linked by its description" },
    { name: "by its name, its verb set by hand", link: { linkOrigin: "name", verb: "part-of", verbOrigin: "hand" }, want: "Linked by its name, its verb set by hand" },
    { name: "by hand, with its verb", link: { linkOrigin: "hand", verb: "part-of", verbOrigin: "hand" }, want: "Linked by hand" },
    { name: "by hand, the description saying part of", link: { linkOrigin: "hand", verb: "part-of", verbOrigin: "text" },
      want: "Linked by hand, and its description says part of" },
  ];
  for (const { name, link, want } of tt) assert.equal(linkHow(link), want, name);
});

test("linkEventWords", () => {
  const branch = (fields) => ({ repository: "website", name: "feature", ...fields });
  const tt = [
    { name: "linked by its name", e: { kind: "issue.branch_linked", branch: branch({ origin: "name", verb: "fixes" }) },
      want: "linked website/feature, which fixes it, by its name" },
    { name: "linked by its description as part of it", e: { kind: "issue.branch_linked", branch: branch({ origin: "description", verb: "part-of" }) },
      want: "linked website/feature, which is part of it, by its description" },
    { name: "linked by hand", e: { kind: "issue.branch_linked", branch: branch({ origin: "hand", verb: "fixes" }) }, want: "linked website/feature, which fixes it, by hand" },
    { name: "its verb changed by hand", e: { kind: "issue.branch_linked", branch: branch({ origin: "hand", verb: "fixes", previousVerb: "part-of" }) },
      want: "changed website/feature from part of to fixes, by hand" },
    { name: "its verb changed by its description", e: { kind: "issue.branch_linked", branch: branch({ origin: "description", verb: "part-of", previousVerb: "fixes" }) },
      want: "changed website/feature from fixes to part of, by its description" },
    { name: "linked by its name before verbs", e: { kind: "issue.branch_linked", branch: branch({ origin: "name" }) }, want: "linked website/feature by its name" },
    { name: "linked by hand before verbs", e: { kind: "issue.branch_linked", branch: branch({ origin: "hand" }) }, want: "linked website/feature" },
    { name: "unlinked by hand", e: { kind: "issue.branch_unlinked", branch: branch({ origin: "hand" }) }, want: "unlinked website/feature" },
    { name: "unlinked by its description", e: { kind: "issue.branch_unlinked", branch: branch({ origin: "description" }) },
      want: "unlinked website/feature, whose description no longer names it" },
    { name: "a branch the viewer can't read", e: { kind: "issue.branch_linked", branch: { origin: "name", verb: "fixes" } },
      want: "linked a branch of a repository you don't read, which fixes it, by its name" },
  ];
  for (const { name, e, want } of tt) assert.equal(linkEventWords(e), want, name);
});

test("causeWords", () => {
  const tt = [
    { name: "a review", cause: { repository: "website", branch: "feature", event: "reviewed" }, want: "website/feature got a review" },
    { name: "a merge", cause: { repository: "website", branch: "feature", event: "merged" }, want: "website/feature was merged" },
    { name: "a delivery", cause: { repository: "website", branch: "feature", event: "delivered" }, want: "website/feature was delivered" },
    { name: "new commits after a merge", cause: { repository: "website", branch: "feature", event: "pushed" }, want: "website/feature got new commits" },
    { name: "a change of the verb", cause: { repository: "website", branch: "feature", event: "verb_changed" }, want: "website/feature changed its verb" },
    { name: "a branch the viewer can't read", cause: { event: "archived" }, want: "a branch of a repository you don't read was archived" },
    { name: "an issue that joined an epic", cause: { issue: "ACME-5", event: "joined" }, want: "ACME-5 joined it" },
    { name: "an issue that left an epic", cause: { issue: "ACME-5", event: "left" }, want: "ACME-5 left it" },
    { name: "an epic's issue, deleted", cause: { event: "deleted" }, want: "an issue you don't read was deleted" },
    { name: "an epic's issue of another status", cause: { issue: "ACME-5", event: "status_changed" }, want: "ACME-5 changed status" },
  ];
  for (const { name, cause, want } of tt) assert.equal(causeWords(cause), want, name);
});
