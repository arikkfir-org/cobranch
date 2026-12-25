// Tests of how a repository's pages show what changes elsewhere: the shell (lib/repository.js) follows what a page
// read together with the mirrors its heading counts, and draws again once either changes; and of how a number alone
// opens the page of the branch that has it. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as the shell and the repository's pages use to draw.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName: tagName.toUpperCase(), nodeName: tagName.toUpperCase(), nodeType: 1, className: "", innerHTML: "", textContent: "", value: "", childNodes: [], attributes: new Map(),
      dataset: {}, ownerDocument: globalThis.document, style: { setProperty() {}, removeProperty() {} }, classList: { add() {}, remove() {}, toggle() {}, contains: () => false } });
  }
  get children() { return this.childNodes.filter((c) => c instanceof Element); }
  get childElementCount() { return this.children.length; }
  get lastElementChild() { return this.children.at(-1) || null; }
  get isConnected() { return this === document.body || !!this.parentNode?.isConnected; }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.get(k) ?? null; }
  removeAttribute(k) { this.attributes.delete(k); }
  addEventListener() {}
  append(...children) { for (const c of children) { if (c instanceof Element) { c.remove(); c.parentNode = this; } this.childNodes.push(c); } }
  after() {}
  replaceChildren(...children) { this.children.forEach((c) => c.remove()); this.childNodes = []; this.append(...children); }
  remove() { if (this.parentNode) this.parentNode.childNodes = this.parentNode.childNodes.filter((c) => c !== this); this.parentNode = null; }
  // querySelector finds the descendant whose classes hold the last class its selector names.
  querySelector(selector) {
    const name = selector.split(".").pop();
    for (const c of this.children) {
      const found = c.className.split(" ").includes(name) ? c : c.querySelector(selector);
      if (found) return found;
    }
    return null;
  }
  querySelectorAll() { return []; }
}

globalThis.document = { addEventListener() {}, querySelector: () => null, querySelectorAll: () => [], createTextNode: (text) => text };
Object.assign(document, { createElement: (tag) => new Element(tag), createElementNS: (_, tag) => new Element(tag), documentElement: new Element("html"), body: new Element("body"), head: new Element("head") });
const app = new Element("div");
document.getElementById = (id) => id === "app" ? app : null;
document.body.append(app);
globalThis.window = globalThis;
globalThis.location = { href: "http://console.test/", pathname: "/", search: "", hash: "" };
globalThis.history = { state: null, replaceState() {}, pushState() {} };
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
globalThis.requestAnimationFrame = () => 0;
globalThis.MutationObserver = class { observe() {} disconnect() {} };
// lib/router.js reports page views every 30 seconds, and the timer would keep this test running.
globalThis.setInterval = () => 0;

const org = { id: "o1", slug: "acme", name: "Acme", visibility: "private", viewerPermissions: ["org.read"] };
const repo = { id: "r1", slug: "web", name: "Website", description: "", visibility: "private", viewerPermissions: ["repo.read", "repo.manage"] };
const answers = { "/orgs/acme/repos/web": repo, "/orgs/acme/repos/web/mirrors": { mirrors: [] }, "/orgs/acme/agents": { agents: [] },
  "/orgs/acme/spend": { agents: [] }, "/installation": { publicAccess: "allowed" } };
let reads = []; // the API paths read outright, in order
let waits = []; // the reads that wait for a change, each { path, change } until the page abandons it
globalThis.fetch = (url, { headers = {}, signal } = {}) => {
  const path = new URL(url, "http://console.test").pathname.replace(/^\/v1/, "");
  const answer = { status: 200, ok: true, headers: { get: (k) => k === "ETag" ? '"e1"' : null }, json: async () => answers[path] };
  if (!headers["If-None-Match"]) {
    reads.push(path);
    return answers[path] ? Promise.resolve(answer) : new Promise(() => {});
  }
  return new Promise((resolve, reject) => {
    const wait = { path, query: new URL(url, "http://console.test").search, change: () => resolve(answer) };
    waits.push(wait);
    signal.addEventListener("abort", () => { waits = waits.filter((w) => w !== wait); reject(signal.reason); });
  });
};
const { repoPages, tabPages } = await import("../public/assets/lib/assets.js");
const { unfollow } = await import("../public/assets/lib/state.js");
repoPages.set("agents", await import("../public/assets/pages/repo/agents.js"));
repoPages.set("settings", await import("../public/assets/pages/repo/settings.js"));
tabPages.set("repo/settings", new Map([["", await import("../public/assets/pages/repo/settings/index.js")]]));
const { showRepository } = await import("../public/assets/lib/repository.js");

// within waits for holds to answer true, a second at most, which is longer than a page waits out a burst of changes.
const within = async (holds) => {
  for (let i = 0; i < 100 && !holds(); i++) await new Promise((resolve) => setTimeout(resolve, 10));
  return holds();
};

test("a repository's page draws again once what it shows changes elsewhere", async (t) => {
  const root = "/orgs/acme/repos/web";
  const cases = [
    { name: "General, the repository: the whole route, its heading with it", page: "settings", changed: root, want: "/orgs/acme" },
    { name: "General, the mirrors its heading counts", page: "settings", changed: root + "/mirrors", want: "/orgs/acme" },
    { name: "Agents, the organization's agents", page: "agents", changed: "/orgs/acme/agents", want: "/orgs/acme/agents" },
    { name: "Agents, the mirrors its heading counts", page: "agents", changed: root + "/mirrors", want: root + "/mirrors" },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      location.pathname = "/acme/web/" + c.page;
      await showRepository(org, (p) => org.viewerPermissions.includes(p), { label: "Acme" }, {}, "web", c.page, []);
      // What the page follows settles once the shell follows its lists, a task after it drew.
      await new Promise((resolve) => setTimeout(resolve, 50));
      reads = [];
      const wait = waits.find((w) => w.path === c.changed);
      assert.ok(wait, "the page doesn't follow " + c.changed);
      wait.change();
      assert.ok(await within(() => reads.includes(c.want)), "the page didn't read " + c.want + " again");
      unfollow();
    });
  }
});

// A branch's page follows two queries of the runs while the merge queue tests it: its Jobs tab's runs of the branch,
// and its merge card's runs of the candidate. One with a key of its own takes no other's place.
test("a page follows two queries of one list when one names a key", async (t) => {
  const runs = "/orgs/acme/repos/web/runs";
  const cases = [
    { name: "without a key, the later query takes the earlier's place", key: undefined, want: ["?branch=b&waitSeconds=15"] },
    { name: "with a key, both are followed", key: runs + "?sha=c", want: ["?branch=b&waitSeconds=15", "?sha=c&waitSeconds=15"] },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      repoPages.set("twice", { under: "agents", heading: false, default: async ({ follow }) => {
        follow(runs + "?sha=c", '"t1"', null, c.key);
        follow(runs + "?branch=b", '"t2"');
        return [document.createElement("p")];
      } });
      location.pathname = "/acme/web/twice";
      await showRepository(org, (p) => org.viewerPermissions.includes(p), { label: "Acme" }, {}, "web", "twice", []);
      await new Promise((resolve) => setTimeout(resolve, 50));
      assert.deepEqual(waits.filter((w) => w.path === runs).map((w) => w.query).sort(), c.want);
      unfollow();
    });
  }
});

test("a number alone opens the page of the branch that has it", async (t) => {
  const numbers = "/orgs/acme/repos/web/branch-numbers/";
  answers[numbers + "412"] = { number: 412, id: "b412", name: "feature/push worker", archived: false };
  answers[numbers + "7"] = { number: 7, id: "b7", name: "fix/one", archived: true };
  const cases = [
    { name: "a live branch's, by its name", number: "412", want: "/acme/web/branches/feature/push%20worker" },
    { name: "a live branch's, at the tab and message the address names", number: "412", search: "?tab=changes", hash: "#m1",
      want: "/acme/web/branches/feature/push%20worker?tab=changes#m1" },
    { name: "an archived branch's, by its ID", number: "7", want: "/acme/web/archived/b7" },
    { name: "the repository's branches, for a number none has", number: "99", status: 404, want: "/acme/web" },
  ];
  const { fetch } = globalThis;
  for (const c of cases) {
    await t.test(c.name, async () => {
      Object.assign(location, { pathname: "/acme/web/" + c.number, search: c.search || "", hash: c.hash || "" });
      if (c.status) {
        globalThis.fetch = (url, init) => url.endsWith(numbers + c.number)
          ? Promise.resolve({ status: c.status, ok: false, headers: { get: () => null }, json: async () => ({ code: "branch.not_found" }) }) : fetch(url, init);
      }
      let opened = null;
      history.replaceState = (_, __, url) => { opened ??= url; };
      await showRepository(org, (p) => org.viewerPermissions.includes(p), { label: "Acme" }, {}, "web", c.number, []);
      Object.assign(globalThis, { fetch });
      assert.equal(opened, c.want);
      unfollow();
    });
  }
});
