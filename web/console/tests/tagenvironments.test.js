// Tests of how the Console shows an environment of tags: its row on the Delivery page, a delivery's page, the
// repository's overview and the activity feed name the tag it runs where a branch's environment names the branch, and
// name neither before its first tag; the Targets card says what each target delivers. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as lib/dom.js's h, lib/icons.js's icon and lib/statusicons.js use.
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
const { environmentsCard, targetsCard } = await import("../public/assets/lib/environments.js");
const { icon } = await import("../public/assets/lib/icons.js");
const { metaLine } = await import("../public/assets/lib/delivery.js");
const { deliveryPhrase } = await import("../public/assets/pages/org/activity.js");
const { environmentsCard: overviewCard } = await import("../public/assets/pages/repo/index.js");
const { branchLives } = await import("../public/assets/pages/repo/environments.js");
const { setConfig } = await import("../public/assets/lib/state.js");
const { branchIcon } = await import("../public/assets/lib/statusicons.js");

// textOf is what an element says: its text and its children's, in order.
const textOf = (el) => (typeof el === "string" ? el : el.children.map(textOf).join(""));
// all are an element and every element under it.
const all = (el) => (typeof el === "string" ? [] : [el, ...el.children.flatMap(all)]);
// at makes the links the cards draw.
const at = { environment: (id) => "/environments/" + id, delivery: (id, n) => "/environments/" + id + "/" + n, commit: (sha) => "/commit/" + sha,
  branchPage: (name, tab) => "/branches/" + name + (tab ? "?tab=" + tab : ""), history: (ref) => "/commits/" + ref, blob: (ref, path) => "/blob/" + ref + "/" + path,
  branchIcon: (b) => branchIcon("acme", "web", b) };

// copyLabels are the Copy buttons' labels under an element.
const copyLabels = (el) => all(el).map((x) => x.getAttribute("aria-label")).filter((label) => label && label.startsWith("Copy"));
// glyphs are the globe, branch and tag icons under an element, by the icon each draws, and "status" for a branch's
// live status icon.
const glyphs = (el) => all(el).map((x) => (x.className === "icon" ? ["git-branch", "tag", "globe"].find((name) => icon(name).innerHTML === x.innerHTML)
  : x.dataset?.statusKey ? "status" : null)).filter(Boolean);

test("an environment's row names its branch, or the tag it runs, or neither before its first tag", async (t) => {
  const cases = [
    { name: "a branch's environment", env: { branch: "main" }, glyph: ["globe", "status"], text: "main", href: "/branches/main?tab=environment", copy: ["Copy branch name main"] },
    { name: "an environment of tags", env: { tag: "v1.2.0" }, glyph: ["globe", "tag"], text: "v1.2.0", href: "/commits/v1.2.0", copy: ["Copy tag name v1.2.0"] },
    { name: "an environment of tags before its first tag", env: {}, glyph: ["globe"], copy: [] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const e = { id: "env-1", target: { id: "t-1", displayName: "release" }, health: "healthy", sync: "synced", ...c.env };
      const row = all(environmentsCard(at, [e])).find((el) => el.tagName === "LI");
      assert.deepEqual(glyphs(row), c.glyph);
      assert.deepEqual(copyLabels(row), c.copy);
      assert.doesNotMatch(textOf(row), /undefined/);
      const link = all(row).find((el) => el.className === "environment-branch");
      assert.equal(link && textOf(link), c.text);
      assert.equal(link && link.getAttribute("href"), c.href);
    });
  }
});

test("a delivery's page names its branch, or the tag it delivers, or neither", async (t) => {
  const delivery = { number: 3, kind: "deliver", trigger: "push", state: "succeeded", subject: "Release 1.2.0", queuedAt: "2026-12-22T10:00:00Z" };
  const cases = [
    { name: "a branch's delivery", d: { branch: "main", sha: "a".repeat(40) }, glyph: ["status"], text: /^main/, copy: ["Copy branch name main"] },
    { name: "a tag's delivery", d: { tag: "v1.2.0", sha: "a".repeat(40) }, glyph: ["tag"], text: /^v1\.2\.0/, copy: ["Copy tag name v1.2.0"] },
    { name: "the teardown of an environment no tag reached", d: { kind: "teardown" }, glyph: [], text: /^· tears down/, copy: [] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const line = metaLine(at, { ...delivery, ...c.d }, null);
      assert.deepEqual(glyphs(line), c.glyph);
      assert.deepEqual(copyLabels(line), c.copy);
      assert.match(textOf(line), c.text);
      assert.doesNotMatch(textOf(line), /undefined/);
    });
  }
});

test("the activity feed names a delivery's environment by its branch, or its tag, or neither", async (t) => {
  const cases = [
    { name: "a branch's delivery", d: { kind: "deliver", state: "succeeded", environmentBranch: "main" }, want: "synced environment main to aaaaaaa" },
    { name: "a tag's delivery", d: { kind: "deliver", state: "failed", tag: "v1.2.0" }, want: "failed to sync the environment of tag v1.2.0 to aaaaaaa" },
    { name: "a tag's teardown", d: { kind: "teardown", state: "succeeded", tag: "v1.2.0" }, want: "tore down the environment of tag v1.2.0" },
    { name: "the teardown of an environment no tag reached", d: { kind: "teardown", state: "succeeded" }, want: "tore down an environment of tags" },
  ];
  // phraseText is what a phrase says: its text and its links', in order.
  const phraseText = (parts) => [parts].flat(Infinity).map(textOf).join("");
  for (const c of cases) await t.test(c.name, () => assert.equal(phraseText(deliveryPhrase(at, c.d, c.d.kind === "teardown" ? "" : "a".repeat(40))), c.want));
});

test("the activity feed links the commit a delivery synced its environment to", () => {
  const sha = "a".repeat(40);
  const cases = [
    { name: "a member, who reads the commit", at, want: ["/commit/" + sha] },
    { name: "no commit links", at: null, want: [] },
  ];
  for (const c of cases) {
    const links = [deliveryPhrase(c.at, { kind: "deliver", state: "succeeded", environmentBranch: "main" }, sha)].flat(Infinity)
      .filter((p) => typeof p !== "string").map((p) => p.getAttribute("href"));
    assert.deepEqual(links, c.want, c.name);
  }
});

test("the overview's Environments card names each by its branch, or its tag, or its target alone", async (t) => {
  const cases = [
    { name: "a branch's environment", env: { branch: "main" }, want: "main", copy: ["Copy branch name main"] },
    { name: "an environment of tags", env: { tag: "v1.2.0" }, want: "v1.2.0", copy: ["Copy tag name v1.2.0"] },
    { name: "an environment of tags before its first tag", env: {}, want: "release", copy: [] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const e = { id: "env-1", target: { id: "t-1", displayName: "release" }, health: "healthy", sync: "synced", state: "sync", ...c.env };
      const name = all(overviewCard(at, "/acme/shop", [e])).find((el) => el.className === "row-name");
      assert.equal(textOf(name.children[0]), c.want);
      assert.deepEqual(copyLabels(name), c.copy);
    });
  }
});

test("an environment's page asks whether its branch still is, and an environment of tags asks nothing", async (t) => {
  setConfig({ restURL: "https://api.test" });
  const cases = [
    { name: "an environment of tags", env: { tag: "v1.2.0" }, status: 200, want: true, asked: [] },
    { name: "a live branch's environment", env: { branch: "fix/x" }, status: 200, want: true, asked: ["https://api.test/v1/acme/shop/branches/fix%2Fx"] },
    { name: "a deleted branch's environment", env: { branch: "fix/x" }, status: 404, want: false, asked: ["https://api.test/v1/acme/shop/branches/fix%2Fx"] },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      const asked = [];
      globalThis.fetch = async (url) => {
        asked.push(url);
        return new Response(JSON.stringify(c.status === 200 ? { name: "fix/x" } : { status: 404, title: "Not found" }),
          { status: c.status, headers: { "Content-Type": c.status === 200 ? "application/json" : "application/problem+json" } });
      };
      assert.equal(await branchLives("/acme/shop", c.env), c.want);
      assert.deepEqual(asked, c.asked);
    });
  }
});

test("the Targets card says what each target delivers", async (t) => {
  const target = { name: "release", branches: [], tags: [], namespace: "shop", url: "" };
  const cases = [
    { name: "branches", target: { ...target, branches: ["feature/**", "fix/**"] }, want: "feature/**, fix/**" },
    { name: "tags", target: { ...target, tags: ["v*.*.*", "!v*-*"] }, want: "tags v*.*.*, !v*-*" },
    { name: "tags of commits a branch reaches", target: { ...target, tags: ["v*"], reachableFrom: "main" }, want: "tags v* on main" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const els = all(targetsCard(at, [c.target], true));
      assert.deepEqual(els.filter((el) => el.tagName === "TH").map(textOf), ["Target", "Delivers", "Namespace", "URL"]);
      assert.equal(textOf(els.filter((el) => el.tagName === "TD")[1]), c.want);
    });
  }
});
