// Tests of how the Console links a commit's short SHA in running text: a task's transcript names the commit a job's
// task works at, an environment's status lines name the commits its deliveries take, and an archived branch's
// conversation links its commits only for a viewer who reads its code. Each SHA links the commit's page, or stays
// plain where the viewer may not read the commit. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/dom.js's h, lib/icons.js's icon, lib/statusicons.js and the cards drawn
// here use.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName: tagName.toUpperCase(), className: "", title: "", innerHTML: "", children: [], attributes: new Map(), dataset: {}, style: { setProperty() {} } });
    this.classList = { add: (...names) => { this.className = [this.className, ...names].join(" ").trim(); } };
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.has(k) ? this.attributes.get(k) : null; }
  addEventListener() {}
  append(...children) {
    for (const c of children) if (typeof c !== "string") c.parent = this;
    this.children.push(...children);
  }
  replaceChildren(...children) {
    this.children = [];
    this.append(...children);
  }
  replaceWith(other) {
    other.parent = this.parent;
    this.parent.children[this.parent.children.indexOf(this)] = other;
  }
}

globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), addEventListener() {}, querySelector: () => null, querySelectorAll: () => [] };
globalThis.window = globalThis;
globalThis.location = { href: "https://console.test/", pathname: "/", search: "", hash: "" };
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;
const { transcriptCard } = await import("../public/assets/lib/task.js");
const { environmentCard, environmentsCard } = await import("../public/assets/lib/environments.js");
const { branchIcon } = await import("../public/assets/lib/statusicons.js");
const { subject } = await import("../public/assets/pages/repo/archived.js");
const { setConfig } = await import("../public/assets/lib/state.js");
setConfig({ restURL: "https://api.test" });

// answers are what the stubbed API answers, by the path after /v1, without its query.
let answers = {};
globalThis.fetch = async (url) => {
  const path = new URL(url).pathname.replace(/^\/v1/, "");
  const data = answers[path];
  return data ? new Response(JSON.stringify(data), { status: 200, headers: { "Content-Type": "application/json", ETag: '"1"' } })
    : new Response(JSON.stringify({ status: 404, title: "Not found" }), { status: 404, headers: { "Content-Type": "application/problem+json" } });
};

// textOf is what an element says: its text and its children's, in order.
const textOf = (el) => (typeof el === "string" ? el : el.children.map(textOf).join(""));
// all are an element and every element under it.
const all = (el) => (typeof el === "string" ? [] : [el, ...el.children.flatMap(all)]);
// commitHrefs are where the commit links under an element go.
const commitHrefs = (el) => all(el).filter((x) => x.className === "commit-link").map((x) => x.getAttribute("href"));

const sha = "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678";
const other = "0123456789abcdef0123456789abcdef01234567";

test("a task's transcript says where it started, linking a job's commit", async (t) => {
  const org = { slug: "acme", name: "Acme", viewerPermissions: ["org.read"] };
  const task = { number: 7, kind: "job", state: "succeeded", repositorySlug: "web", agent: { id: "ag", displayName: "Builder" }, createdAt: "2026-12-25T10:00:00Z", startedAt: "2026-12-25T10:00:00Z", spentUSD: 0 };
  const cases = [
    { name: "a job's run, for a viewer of the organization", org, task: { sha }, text: "Started on web at a1b2c3d", hrefs: ["/acme/web/commit/" + sha] },
    { name: "a job's run, without the organization's links", org: null, task: { sha }, text: "Started on web at a1b2c3d", hrefs: [] },
    { name: "a chat's task, on its branch", org, task: { kind: "chat", branch: "fix/x" }, text: "Started on web · fix/x", hrefs: [] },
    { name: "a task on its repository alone", org, task: { kind: "chat" }, text: "Started on web", hrefs: [] },
  ];
  answers = { "/orgs/acme/tasks/7/transcript": { entries: [{ seq: 1, kind: "state", createdAt: "2026-12-25T10:00:01Z", body: { state: "running" } }] } };
  for (const c of cases) {
    await t.test(c.name, async () => {
      const card = transcriptCard({ ...task, ...c.task }, c.org);
      await card.read("/orgs/acme/tasks/7");
      card.redraw({ ...task, ...c.task });
      const step = all(card.el).find((el) => el.className === "task-step-body");
      assert.equal(textOf(step), c.text);
      assert.deepEqual(commitHrefs(step), c.hrefs);
    });
  }
  // The step's look is its place as text, so a task whose commit changed draws the step again with the new commit.
  await t.test("a job's run whose commit changed", async () => {
    const card = transcriptCard({ ...task, sha }, org);
    await card.read("/orgs/acme/tasks/7");
    card.redraw({ ...task, sha });
    card.redraw({ ...task, sha: other });
    const step = all(card.el).find((el) => el.className === "task-step-body");
    assert.equal(textOf(step), "Started on web at 0123456");
    assert.deepEqual(commitHrefs(step), ["/acme/web/commit/" + other]);
  });
});

// links are the links the environment cards draw, and their branch's icon, with a commit's page or, for a viewer who
// may not read the repository's code, without one.
const links = { environment: (id) => "/environments/" + id, delivery: (id, n) => "/environments/" + id + "/" + n, commit: (s) => "/commit/" + s,
  branchPage: (name, tab) => "/branches/" + name + (tab ? "?tab=" + tab : ""), history: (ref) => "/commits/" + ref, blob: (ref, path) => "/blob/" + ref + "/" + path,
  branchIcon: (b) => branchIcon("acme", "web", b) };
const plainLinks = { ...links, commit: null };

// deliveries are an environment's deliveries in each state its status line tells apart.
const now = Date.now();
const minutesAgo = (n) => new Date(now - n * 60000).toISOString();
const deliveries = {
  succeeded: { number: 4, kind: "deliver", state: "succeeded", sha: other, queuedAt: minutesAgo(10), startedAt: minutesAgo(10), endedAt: minutesAgo(8) },
  queued: { number: 5, kind: "deliver", state: "queued", sha, queuedAt: minutesAgo(1) },
  running: { number: 5, kind: "deliver", state: "applying", sha, queuedAt: minutesAgo(2), startedAt: minutesAgo(2) },
  failed: { number: 5, kind: "deliver", state: "failed", sha, reason: "apply failed", queuedAt: minutesAgo(3), startedAt: minutesAgo(3), endedAt: minutesAgo(1) },
};
const environment = { id: "env-1", target: { id: "t-1", displayName: "preview" }, branch: "fix/x", health: "healthy", sync: "synced", revision: other,
  namespace: "web-fix-x", renders: [] };

test("an environment's row says how its newest delivery stands, linking the commit it takes", async (t) => {
  const cases = [
    { name: "a delivery that succeeded", d: "succeeded", text: "#4 delivered 8 minutes ago · waited 0 s · ran 2 min", hrefs: [] },
    { name: "a queued delivery", d: "queued", text: /^#5 queued for a1b2c3d/, hrefs: ["/commit/" + sha] },
    { name: "a queued delivery, without commit links", d: "queued", at: plainLinks, text: /^#5 queued for a1b2c3d/, hrefs: [] },
    { name: "a running delivery", d: "running", text: /^#5 applying a1b2c3d · /, hrefs: ["/commit/" + sha] },
    { name: "a failed delivery", d: "failed", text: "#5 failed 1 minute ago: apply failed", hrefs: [] },
    { name: "a paused environment behind its branch", d: "succeeded", e: { paused: true, sync: "out_of_sync" },
      text: "#4 delivered 8 minutes ago · waited 0 s · ran 2 min · a push since waits until resumed", hrefs: [] },
    { name: "an environment nothing delivered", e: { revision: "" }, text: "nothing delivered yet", hrefs: [] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const e = { ...environment, latestDelivery: c.d ? deliveries[c.d] : null, ...c.e };
      const meta = all(environmentsCard(c.at || links, [e])).find((el) => el.className === "card-row-meta environment-meta");
      const standing = meta.children[meta.children.length - 1];
      if (typeof c.text === "string") assert.equal(textOf(standing), c.text);
      else assert.match(textOf(standing), c.text);
      assert.deepEqual(commitHrefs(standing), c.hrefs);
    });
  }
});

test("an environment's status line says how its deliveries stand, linking the commits they take", async (t) => {
  const base = "/orgs/acme/repos/web/environments/env-1";
  const cases = [
    { name: "a delivery that succeeded", list: ["succeeded"], text: /^· #4 delivered 8 minutes ago · waited 0 s · ran 2 min$/, hrefs: [] },
    { name: "a queued delivery", list: ["queued", "succeeded"], text: /^· #5 queued for a1b2c3d/, hrefs: ["/commit/" + sha] },
    { name: "a queued delivery, without commit links", list: ["queued", "succeeded"], at: plainLinks, text: /^· #5 queued for a1b2c3d/, hrefs: [] },
    { name: "a running delivery", list: ["running", "succeeded"], text: /^· #5 applying a1b2c3d · /, hrefs: ["/commit/" + sha] },
    { name: "a failed delivery", list: ["failed", "succeeded"], e: { latestDelivery: deliveries.failed }, text: /^· #5 failed 1 minute ago: apply failed/, hrefs: [] },
    { name: "a paused environment its branch's head passed", list: ["succeeded"], e: { paused: true, sync: "out_of_sync" }, head: sha,
      text: /^· #4 delivered 8 minutes ago · waited 0 s · ran 2 min · a1b2c3d was pushed since and waits until the environment resumes$/, hrefs: ["/commit/" + sha] },
    { name: "a paused environment its branch's head passed, without commit links", list: ["succeeded"], at: plainLinks, e: { paused: true, sync: "out_of_sync" }, head: sha,
      text: /· a1b2c3d was pushed since and waits until the environment resumes$/, hrefs: [] },
    { name: "a paused environment behind a push it didn't read", list: ["succeeded"], e: { paused: true, sync: "out_of_sync" },
      text: /· a push since waits until the environment resumes$/, hrefs: [] },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      answers = { [base + "/objects"]: { objects: [] }, [base + "/releases"]: { releases: [] }, [base + "/deliveries"]: { deliveries: c.list.map((d) => deliveries[d]) } };
      const ctx = { path: "/orgs/acme/repos/web", at: c.at || links, follow() {}, orgCan: () => true, can: () => false, fail() {} };
      const card = await environmentCard(ctx, { ...environment, ...c.e }, { head: c.head || "" });
      const line = all(card).find((el) => el.className.startsWith("environment-text"));
      assert.match(textOf(line), c.text);
      assert.deepEqual(commitHrefs(line), c.hrefs);
    });
  }
});

test("an archived branch's conversation links its commits only for a viewer who reads its code", async (t) => {
  const repo = { slug: "web" };
  const member = { slug: "acme", viewerPermissions: ["org.read"] };
  const visitor = { slug: "acme", viewerPermissions: [] };
  const at = { commit: (s) => "/acme/web/commit/" + s, blob: (ref, path) => "/acme/web/blob/" + ref + "/" + path };
  const cases = [
    { name: "a member, on a branch that never merged", org: member, b: { merged: false, aheadCount: 2 }, linked: true },
    { name: "a visitor, on a branch that merged", org: visitor, b: { merged: true, aheadCount: 2 }, linked: true },
    { name: "a visitor, on a branch main holds all of", org: visitor, b: { merged: false, aheadCount: 0 }, linked: true },
    { name: "a visitor, on a branch whose commits no branch holds", org: visitor, b: { merged: false, aheadCount: 2 }, linked: false },
  ];
  for (const [i, c] of cases.entries()) {
    await t.test(c.name, async () => {
      // Each case reads a branch of its own, since the page keeps what it read for two seconds.
      const id = "b" + i;
      answers = { ["/orgs/acme/repos/web/archived-branches/" + id]: { id, name: "fix/x", head: sha, ...c.b } };
      const s = await subject({ org: c.org, repo, path: "/orgs/acme/repos/web", at, rest: [id], can: () => false });
      assert.equal(s.at.commit === at.commit, c.linked);
      if (!c.linked) assert.equal(s.at.commit, null);
    });
  }
});
