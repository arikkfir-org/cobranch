// Tests of the links that cite a branch by its number or an issue by its key (lib/branchdata.js, lib/branchlinks.js):
// which links cite one, the tone and words of each status, and that a link on the page follows its branch, or its
// issue, as its status changes. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// The page, as much of it as lib/branchlinks.js uses, and an API whose repository acme/web answers with its branches
// at once, then once they change.
class Element {
  constructor() { Object.assign(this, { className: "", title: "", children: [], dataset: {}, isConnected: true, style: { setProperty() {}, getPropertyValue: () => "" } }); }
  get classList() { return { add: (...names) => { this.className = [this.className, ...names].filter(Boolean).join(" "); } }; }
  setAttribute() {}
  getAttribute() { return null; }
  removeAttribute() {}
  addEventListener() {}
  append(...children) { this.children.push(...children); }
  prepend(...children) { this.children.unshift(...children); }
  querySelector() { return this.children.find((c) => c.className.split(" ").includes("icon")); }
}
globalThis.document = { hidden: false, createElement: () => new Element(), addEventListener() {}, documentElement: new Element(), querySelector: () => null, getElementById: () => new Element() };
globalThis.window = globalThis;
globalThis.addEventListener = () => {};
globalThis.localStorage = globalThis.sessionStorage = { getItem: () => null, setItem() {}, removeItem() {} };
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.setInterval = () => 0; // the router reports page views on one, which would keep the test running
globalThis.location = { origin: "https://console.test", href: "https://console.test/", pathname: "/", search: "", hash: "" };
let branches, version = 1, changed = () => {}, closed = () => {};
const asked = [];
const json = (status, data, etag) => ({ ok: status < 300, status, headers: { get: (k) => k === "ETag" ? etag : null }, json: async () => data });
globalThis.fetch = async (url, { headers }) => {
  const path = url.split("/v1")[1].split("?")[0];
  asked.push(path);
  if (path === "/orgs/acme/repos/web/branch-numbers/7") return json(200, { number: 7, name: "old", archived: true });
  if (path === "/orgs/acme/repos/web/branch-numbers/412") return json(200, { number: 412, name: "fix", archived: true });
  if (path === "/orgs/acme/repos/untagged/branches") return json(200, { branches: [{ number: 5, name: "five", status: "ready" }] }, null);
  if (path === "/orgs/acme/repos/closed/branches") {
    if (headers["If-None-Match"]) await new Promise((resolve) => { closed = resolve; });
    return headers["If-None-Match"] ? json(404, { title: "Not Found" }) : json(200, { branches: [{ number: 8, name: "eight", status: "ready" }] }, "1");
  }
  if (path === "/orgs/acme/issues") return json(200, { issues: [{ number: 42, status: "delivered" }] }, null);
  if (path !== "/orgs/acme/repos/web/branches") return json(404, { title: "Not Found" });
  if (headers["If-None-Match"] === String(version)) await new Promise((resolve) => { changed = resolve; });
  return json(200, { branches }, String(version));
};
const { setBase, setConfig } = await import("../public/assets/lib/state.js");
setBase("/");
setConfig({ restURL: "https://api.test" });
const { branchLinkStatus, citedBranch, citedIssue } = await import("../public/assets/lib/branchdata.js");
const { branchLink, citationLink } = await import("../public/assets/lib/branchlinks.js");

test("a link cites a branch when it leads to its number and reads as its citation", () => {
  const web = { org: "acme", repo: "web", number: 412 };
  const cases = [
    { name: "the number alone", path: "/acme/web/412", text: "#412", want: web },
    { name: "the repository's place too", path: "/acme/web/412", text: "acme/web#412", want: web },
    { name: "a Console under a path", root: "/console/", path: "/console/acme/web/412", text: "#412", want: web },
    { name: "outside the Console's root", root: "/console/", path: "/acme/web/412", text: "#412", want: null },
    { name: "words of its writer's", path: "/acme/web/412", text: "the fix", want: null },
    { name: "another number than its address", path: "/acme/web/412", text: "#41", want: null },
    { name: "another repository than its address", path: "/acme/web/412", text: "acme/api#412", want: null },
    { name: "a page of the branch", path: "/acme/web/412/files", text: "#412", want: null },
    { name: "a page that is no number", path: "/acme/web/runs", text: "#412", want: null },
    { name: "a repository whose name has a dot", path: "/acme/web.io/412", text: "acme/web.io#412", want: { org: "acme", repo: "web.io", number: 412 } },
    { name: "a repository that is another path, escaped", path: "/acme/..%2F..%2Fusers/412", text: "#412", want: null },
    { name: "an organization's page", path: "/acme", text: "#412", want: null },
  ];
  for (const c of cases) assert.deepEqual(citedBranch(c.path, c.root || "/", c.text), c.want, c.name);
});

test("a link cites an issue when it leads to the issue's page and reads as its key", () => {
  const issue = { org: "acme", number: 42 };
  const cases = [
    { name: "its key", path: "/acme/issues/ACME-42", text: "ACME-42", want: issue },
    { name: "a Console under a path", root: "/console/", path: "/console/acme/issues/ACME-42", text: "ACME-42", want: issue },
    { name: "outside the Console's root", root: "/console/", path: "/acme/issues/ACME-42", text: "ACME-42", want: null },
    { name: "words of its writer's", path: "/acme/issues/ACME-42", text: "the bug", want: null },
    { name: "another key than its address", path: "/acme/issues/ACME-42", text: "ACME-4", want: null },
    { name: "a page of the issue", path: "/acme/issues/ACME-42/chat", text: "ACME-42", want: null },
    { name: "a number without a key", path: "/acme/issues/42", text: "42", want: null },
    { name: "a branch of a repository named issues", path: "/acme/issues/412", text: "#412", want: null },
    { name: "the list of issues", path: "/acme/issues", text: "ACME-42", want: null },
  ];
  for (const c of cases) assert.deepEqual(citedIssue(c.path, c.root || "/", c.text), c.want, c.name);
});

test("each status has its tone, and is said in words", () => {
  const cases = [
    { name: "archived", b: { archived: true }, want: ["merged", "fix · Archived"] },
    { name: "merged", b: { status: "merged" }, want: ["merged", "fix · Merged"] },
    { name: "ready", b: { status: "ready" }, want: ["success", "fix · Ready"] },
    { name: "ready, waiting in the merge queue", b: { status: "ready", autoMerge: { queue: { position: 1 } } }, want: ["info", "fix · In queue"] },
    { name: "blocked", b: { status: "blocked" }, want: ["danger", "fix · Blocked"] },
    { name: "processing", b: { status: "processing" }, want: ["info", "fix · Processing"] },
    { name: "empty", b: { status: "empty" }, want: ["neutral", "fix · Empty"] },
    { name: "main, which has no status", b: {}, want: ["neutral", "fix"] },
  ];
  for (const c of cases) {
    const { tone, title } = branchLinkStatus({ name: "fix", ...c.b });
    assert.deepEqual([tone, title], c.want, c.name);
  }
});

const drawn = [];
const link = (pathname, textContent) => {
  const a = branchLink(Object.assign(new Element(), { origin: location.origin, pathname, textContent }));
  drawn.push(a);
  return a;
};
const shown = (a) => [a.querySelector(".icon")?.className, a.title];
const settled = () => new Promise((resolve) => setTimeout(resolve, 20));
const change = (next) => {
  branches = next;
  version++;
  changed();
  return settled();
};

test("a link follows its branch as its status changes", async () => {
  branches = [{ number: 1, name: "main" }, { number: 412, name: "fix", status: "processing" }];
  const fix = link("/acme/web/412", "#412"), old = link("/acme/web/7", "acme/web#7"), none = link("/acme/web/999", "acme/web#999");
  assert.deepEqual(shown(fix), ["icon tone-neutral", ""], "before the API answers");
  await settled();
  assert.deepEqual(shown(fix), ["icon tone-info", "fix · Processing"]);
  assert.deepEqual(shown(old), ["icon tone-merged", "old · Archived"]);
  assert.deepEqual(shown(none), ["icon tone-neutral", ""], "a number no branch has");
  await change([{ number: 412, name: "fix", status: "ready" }]);
  assert.deepEqual(shown(fix), ["icon tone-success", "fix · Ready"]);
  assert.deepEqual(shown(link("/acme/web/412", "#412")), ["icon tone-success", "fix · Ready"], "a link drawn later, at once");
  await change([]);
  assert.deepEqual(shown(fix), ["icon tone-merged", "fix · Archived"]);
  await change([{ number: 412, name: "fix-again", status: "blocked" }]);
  assert.deepEqual(shown(fix), ["icon tone-danger", "fix-again · Blocked"], "restored under another name");
  assert.equal(asked.filter((path) => path.endsWith("/7")).length, 1, "an archived branch is read once");
});

test("a branch of a repository the viewer may not read stays grey", async () => {
  const a = link("/acme/secret/3", "acme/secret#3");
  await settled();
  assert.deepEqual(shown(a), ["icon tone-neutral", ""]);
  const count = asked.length;
  await settled();
  assert.equal(asked.length, count, "it isn't asked about again");
});

test("a repository that closes to the viewer takes its statuses back", async () => {
  const a = link("/acme/closed/8", "acme/closed#8");
  await settled();
  assert.deepEqual(shown(a), ["icon tone-success", "eight · Ready"]);
  closed();
  await settled();
  assert.deepEqual(shown(a), ["icon tone-neutral", ""]);
});

test("a list without an ETag is read once, since it can't be waited on", async () => {
  const a = link("/acme/untagged/5", "acme/untagged#5");
  await settled();
  assert.deepEqual(shown(a), ["icon tone-success", "five · Ready"]);
  assert.equal(asked.filter((path) => path.includes("/untagged/")).length, 1);
});

test("a repository is no longer asked about once its links left the page", async () => {
  const count = () => asked.filter((path) => path === "/orgs/acme/repos/web/branches").length;
  drawn.forEach((a) => { a.isConnected = false; });
  await change(branches);
  const before = count();
  await change(branches);
  assert.equal(count(), before);
});

test("a link that cites no branch stays as it is", () => {
  assert.deepEqual(shown(link("/acme/web/412", "the fix")), [undefined, ""]);
});

test("a link to an issue shows the issue's status, and any other link shows its branch's", async () => {
  const cite = (pathname, textContent) => citationLink(Object.assign(new Element(), { origin: location.origin, pathname, textContent }));
  const issue = cite("/acme/issues/ACME-42", "ACME-42"), hidden = cite("/acme/issues/ACME-7", "ACME-7");
  const branch = cite("/acme/web/412", "#412"), other = cite("/acme/issues/ACME-42", "the bug");
  await settled();
  assert.match(issue.querySelector(".icon").className, /tone-success/);
  assert.doesNotMatch(hidden.querySelector(".icon").className, /tone-/, "an issue the viewer may not read says nothing");
  assert.match(branch.querySelector(".icon").className, /tone-danger/);
  assert.equal(other.querySelector(".icon"), undefined, "a link in its writer's words stays plain");
  for (const a of [issue, hidden]) a.querySelector(".icon").isConnected = false;
});
