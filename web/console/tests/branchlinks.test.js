// Tests of the links that cite a branch by its number (lib/branchdata.js, lib/branchlinks.js): which links cite one, the
// tone and words of each status, and that a link on the page follows its branch as its status changes. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// The page, as much of it as lib/branchlinks.js uses, and an API whose repository acme/web answers with its branches
// at once, then once they change.
class Element {
  constructor() { Object.assign(this, { className: "", title: "", children: [], isConnected: true, style: { setProperty() {} } }); }
  get classList() { return { add: (name) => { this.className += (this.className && " ") + name; } }; }
  setAttribute() {}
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
let branches, version = 1, changed = () => {};
const asked = [];
const json = (status, data, etag) => ({ ok: status < 300, status, headers: { get: (k) => k === "ETag" ? etag : null }, json: async () => data });
globalThis.fetch = async (url, { headers }) => {
  const path = url.split("/v1")[1].split("?")[0];
  asked.push(path);
  if (path === "/orgs/acme/repos/web/branch-numbers/7") return json(200, { number: 7, name: "old", archived: true });
  if (path === "/orgs/acme/repos/web/branch-numbers/412") return json(200, { number: 412, name: "fix", archived: true });
  if (path !== "/orgs/acme/repos/web/branches") return json(404, { title: "Not Found" });
  if (headers["If-None-Match"] === String(version)) await new Promise((resolve) => { changed = resolve; });
  return json(200, { branches }, String(version));
};
const { setBase, setConfig } = await import("../public/assets/lib/state.js");
setBase("/");
setConfig({ restURL: "https://api.test" });
const { branchLinkStatus, citedBranch } = await import("../public/assets/lib/branchdata.js");
const { branchLink } = await import("../public/assets/lib/branchlinks.js");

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
    { name: "an organization's page", path: "/acme", text: "#412", want: null },
  ];
  for (const c of cases) assert.deepEqual(citedBranch(c.path, c.root || "/", c.text), c.want, c.name);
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

const link = (pathname, textContent) => branchLink(Object.assign(new Element(), { origin: location.origin, pathname, textContent }));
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

test("a link that cites no branch stays as it is", () => {
  assert.deepEqual(shown(link("/acme/web/412", "the fix")), [undefined, ""]);
});
