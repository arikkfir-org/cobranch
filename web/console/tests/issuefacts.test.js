// Tests of an issue's properties as its page shows them (lib/issue.js issueFacts): each value beside its icon, for a
// viewer who may change it and for a reader, and the icons of its menu's choices; of moving an issue to another repository; of the same menus in the issues
// table's cells (lib/issuetable.js cellOf); of the icons of the values a view's filter offers (lib/viewbar.js
// valueChoices), and of the button that picks the view (viewsButton) with its menu; and of where a table's row and a board's card link to, and the branches a card names. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as the properties and their menus (lib/menu.js) use.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName: tagName.toUpperCase(), className: "", innerHTML: "", textContent: "", children: [], attributes: new Map(), listeners: {},
      dataset: {}, style: { setProperty() {} } });
    this.classList = { add: (...names) => { this.className += " " + names.join(" "); }, contains: () => false };
  }
  get childNodes() { return this.children; }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.get(k) ?? null; }
  addEventListener(type, fn) { this.listeners[type] = fn; }
  append(...children) { this.children.push(...children); }
  replaceChildren(...children) { this.children = children; }
  remove() {}
  contains() { return false; }
  querySelectorAll() { return []; }
  showModal() {}
  close() {}
  getBoundingClientRect() { return { top: 0, bottom: 0, left: 0, right: 0 }; }
}
// all are an element and every element under it, textOf what it says, in order.
const all = (el) => (el instanceof Element ? [el, ...el.children.flatMap(all)] : []);
const textOf = (el) => (el instanceof Element ? el.textContent + el.children.map(textOf).join("") : String(el));

const body = new Element("body");
globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), addEventListener() {}, removeEventListener() {},
  documentElement: new Element("html"), body };
globalThis.window = globalThis;
globalThis.innerHeight = 900;
globalThis.location = new URL("http://console.test/acme/issues/ACME-2");
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds, and the timer would keep this test running.
globalThis.setInterval = () => 0;
// The status icons of a card's branches read their statuses (lib/statusicons.js). Those reads aren't found here.
let artifacts = null; // what the API lists of the files of an issue, null for a list it doesn't answer
globalThis.fetch = async (url) => ({ ok: !!artifacts && String(url).endsWith("/issues/2/artifacts"), status: artifacts ? 200 : 404, headers: { get: () => null }, json: async () => ({ artifacts }) });
const { issueFacts } = await import("../public/assets/lib/issue.js");
const { issueCan } = await import("../public/assets/lib/issues.js");
const { cellOf, issueRow } = await import("../public/assets/lib/issuetable.js");
const { issueCard } = await import("../public/assets/lib/issueboard.js");
const { valueChoices, viewsButton } = await import("../public/assets/lib/viewbar.js");
const { icon } = await import("../public/assets/lib/icons.js");
const { setMe } = await import("../public/assets/lib/state.js");
setMe({ id: "u1" });

const choices = { members: [{ userID: "u1", displayName: "Alice" }], agents: [], labels: [],
  epics: [{ number: 7, identifier: "ACME-7", title: "Billing", open: true }, { number: 3, identifier: "ACME-3", title: "Dark mode", open: false }],
  repositories: [{ id: "r1", slug: "website", viewerPermissions: [], summary: { icon: "app-window" } }, { id: "r2", slug: "infra", viewerPermissions: [], summary: {} }] };
const org = { id: "o1", slug: "acme" };
const issue = { id: "i2", identifier: "ACME-2", number: 2, kind: "issue", title: "Fix the footer", status: "in_review", priority: "high", estimate: "m", assignee: null,
  repository: null, labels: [], createdAt: "2026-12-01T10:00:00Z", version: 1 };
// factsOf are the issue's Fact rows by their label, for a viewer who holds permissions.
const factsOf = (permissions, changes = {}, { repositories = choices.repositories } = {}) => {
  const saved = [];
  const shown = { ...issue, ...changes };
  const can = issueCan((p) => permissions.includes(p), repositories);
  const page = { org, issue: shown, can: (p, other = shown) => can(p, other), choices: { ...choices, repositories }, save: async (patch) => { saved.push(patch); }, path: "/orgs/acme/issues/2", refresh() {} };
  return { saved, rows: new Map(issueFacts(page).filter(Boolean).map((row) => [textOf(row.children[0]), row.children[1]])) };
};
// drawing is an icon's strokes, which tell it from the others.
const drawing = (name) => icon(name).innerHTML;
const leadOf = (el) => all(el).find((x) => x.innerHTML)?.innerHTML;

test("each property's value follows its icon", async (t) => {
  const cases = [
    { name: "status", label: "Status", icon: "eye", text: "In review" },
    { name: "priority", label: "Priority", icon: "signal-high", text: "High" },
    { name: "no priority", label: "Priority", changes: { priority: "none" }, icon: "minus", text: "No priority" },
    { name: "estimate", label: "Estimate", icon: "ruler", text: "M" },
    { name: "no estimate", label: "Estimate", changes: { estimate: "none" }, icon: "ruler", text: "No estimate" },
    { name: "assignee", label: "Assignee", changes: { assignee: { id: "u1", displayName: "Alice" } }, icon: "user", text: "Alice", avatar: "avatar avatar-16" },
    { name: "nobody", label: "Assignee", icon: "user", text: "Nobody yet", avatar: "avatar avatar-16 avatar-unclaimed" },
    { name: "an epic", label: "Epic", changes: { epic: { number: 7, identifier: "ACME-7", title: "Billing" } }, icon: "boxes", text: "Billing" },
    { name: "no epic", label: "Epic", icon: "boxes", text: "No epic" },
    { name: "a repository with an icon of its own", label: "Repository", changes: { repository: { id: "r1", slug: "website" } }, icon: "app-window", text: "website" },
    { name: "a repository with none", label: "Repository", changes: { repository: { id: "r2", slug: "infra" } }, icon: "folder-git-2", text: "infra" },
    { name: "a repository they can’t read", label: "Repository", icon: "folder-git-2", text: "One you can’t read" },
  ];
  for (const c of cases) {
    for (const [viewer, permissions] of [["a writer", ["issues.read", "issues.write"]], ["a reader", ["issues.read"]]]) {
      await t.test(c.name + ", for " + viewer, () => {
        const value = factsOf(permissions, c.changes).rows.get(c.label);
        assert.equal(textOf(value), c.text);
        assert.equal(leadOf(value), drawing(c.icon));
        assert.equal(all(value).filter((x) => x.className.startsWith("avatar")).map((x) => x.className)[0], c.avatar);
        assert.equal(all(value).some((x) => x.tagName === "BUTTON"), viewer === "a writer");
      });
    }
  }
});

test("a property's menu offers each choice with its icon, and shows the one picked saving with its icon", async (t) => {
  const cases = [
    { label: "Status", icons: ["circle-dashed", "circle", "loader-circle", "octagon-alert", "eye", "git-merge", "circle-check", "circle-slash", "copy"], pick: 1, patch: { status: "todo" } },
    { label: "Priority", icons: ["triangle-alert", "signal-high", "signal-medium", "signal-low", "minus"], pick: 0, patch: { priority: "urgent" } },
    { label: "Estimate", icons: ["ruler", "ruler", "ruler", "ruler", "ruler", "ruler"], pick: 5, patch: { estimate: "xl" } },
    { label: "Assignee", icons: ["user", "user"], pick: 1, patch: { assigneeID: "u1" } },
    { label: "Epic", icons: ["boxes", "boxes"], pick: 1, patch: { epicNumber: 7 } },
  ];
  for (const c of cases) {
    await t.test(c.label, () => {
      const { rows, saved } = factsOf(["issues.read", "issues.write"]);
      const button = rows.get(c.label).children[0];
      button.listeners.click();
      const items = body.children.at(-1).children;
      assert.deepEqual(items.map(leadOf), c.icons.map(drawing));
      items[c.pick].listeners.click();
      assert.deepEqual(saved, [c.patch]);
      assert.equal(leadOf(button), drawing(c.icons[c.pick]));
      assert.equal(button.ariaBusy, "true");
    });
  }
});

test("the Repository menu offers those where the viewer writes issues, and moves the issue once they agree", async (t) => {
  const plain = "Whoever may read the issues of infra reads it from then on. ";
  const open = (files) => "Anyone will read ACME-2 with its comments" + files + ", signed in or not.";
  const toPublic = { from: "r2", writes: ["r1", "r2"], offers: ["website", "infra"], pick: 0, title: "Move ACME-2 to website", action: "Move issue", patch: { repositoryID: "r1" }, warns: true };
  const cases = [
    { name: "to a private repository", from: "r1", writes: ["r1", "r2"], offers: ["website", "infra"], pick: 1, title: "Move ACME-2 to infra", says: [plain + "Whoever reads only those of website no longer does, unless it is shared with them. It stays ACME-2."],
      action: "Move issue", patch: { repositoryID: "r2" } },
    { name: "from none, which takes issues.write at the organization", permissions: ["issues.write"], writes: [], offers: ["website", "infra"], pick: 1, title: "Move ACME-2 to infra", says: [plain + "It stays ACME-2."], action: "Move issue", patch: { repositoryID: "r2" } },
    { name: "to a public one", ...toPublic, artifacts: [], says: ["website is public", open(" and activity"), "It leaves infra, and stays ACME-2."] },
    { name: "to a public one, with a closed file", ...toPublic, artifacts: [{ openToReaders: false }], says: [open(" and activity")] },
    { name: "to a public one, with an open file", ...toPublic, artifacts: [{ openToReaders: false }, { openToReaders: true }], says: [open(", activity and 1 open file")] },
    { name: "to a public one, whose files can't be read", ...toPublic, says: [open(", activity and open files")] },
    { name: "an epic", kind: "epic", from: "r1", writes: ["r1", "r2"], offers: ["website", "infra"], pick: 1, title: "Move ACME-2 to infra", says: ["It stays ACME-2. Its issues stay in their own repositories."],
      action: "Move epic", patch: { repositoryID: "r2" } },
    { name: "with nowhere else to move it", from: "r1", writes: ["r1"] },
    { name: "for who writes elsewhere alone", from: "r1", writes: ["r2"] },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      artifacts = c.artifacts || null;
      const repositories = choices.repositories.map((r) => ({ ...r, visibility: r.id === "r1" ? "public" : "private", viewerPermissions: c.writes.includes(r.id) ? ["issues.read", "issues.write"] : ["issues.read"] }));
      const { rows, saved } = factsOf(c.permissions || [], { kind: c.kind || "issue", repository: repositories.find((r) => r.id === c.from) || null }, { repositories });
      const button = all(rows.get("Repository")).find((x) => x.tagName === "BUTTON");
      assert.equal(Boolean(button), Boolean(c.offers));
      if (!button) return;
      button.listeners.click();
      const items = body.children.at(-1).children;
      assert.deepEqual(items.map(textOf), c.offers);
      items[c.pick].listeners.click();
      assert.deepEqual(saved, []);
      const dialog = body.children.at(-1);
      await new Promise((resolve) => setTimeout(resolve, 0));
      for (const words of [c.title, ...c.says, c.action]) assert.ok(textOf(dialog).includes(words), textOf(dialog));
      assert.equal(textOf(dialog).includes("is public"), Boolean(c.warns));
      await all(dialog).find((x) => x.tagName === "FORM").listeners.submit({ preventDefault() {} });
      assert.deepEqual(saved, [c.patch]);
    });
  }
});

test("a table cell's menu offers the choices of the issue's page", async (t) => {
  for (const p of ["status", "priority", "estimate", "assignee", "epic"]) {
    await t.test(p, () => {
      const permissions = ["issues.read", "issues.write"];
      const choicesOf = (button) => {
        button.listeners.click();
        return body.children.at(-1).children.map((item) => [textOf(item), leadOf(item), item.getAttribute("aria-checked")]);
      };
      const cell = cellOf({ org, choices, can: (permission) => permissions.includes(permission) }, issue, p);
      const label = p[0].toUpperCase() + p.slice(1);
      assert.deepEqual(choicesOf(cell.children[0]), choicesOf(factsOf(permissions).rows.get(label).children[0]));
    });
  }
});

test("a filter's values each lead with their icon", async (t) => {
  const cases = [
    { property: "status", icons: ["circle-dashed", "circle", "loader-circle", "octagon-alert", "eye", "git-merge", "circle-check", "circle-slash", "copy"] },
    { property: "priority", icons: ["triangle-alert", "signal-high", "signal-medium", "signal-low", "minus"] },
    { property: "estimate", icons: ["ruler", "ruler", "ruler", "ruler", "ruler", "ruler"] },
    { property: "repository", icons: ["app-window", "folder-git-2"] },
    { property: "kind", icons: ["circle-dot", "boxes"] },
    { property: "epic", icons: ["boxes", "boxes"] },
  ];
  for (const c of cases) {
    await t.test(c.property, () => {
      assert.deepEqual(valueChoices({ choices }, c.property).map((choice) => leadOf(choice.lead)), c.icons.map(drawing));
    });
  }
});

test("the views button and its menu say what a view is", async (t) => {
  const builtIn = { id: "epics", name: "Epics", builtIn: true };
  const shared = { id: "v1", name: "Bugs this week", builtIn: false, shared: true };
  const personal = { id: "v2", name: "Agent work", builtIn: false, shared: false };
  const note = "A view sets which issues show and how they are laid out.";
  const cases = [
    { name: "a built-in view", view: builtIn, views: [builtIn], label: "View: Epics", menu: ["Built in", "Epics", "", note] },
    { name: "a saved view", view: personal, views: [builtIn, shared, personal], label: "View: Agent work",
      menu: ["Built in", "Epics", "Shared with Acme", "Bugs this week", "Yours", "Agent work", "", note] },
    { name: "a view whose list can't be read", view: shared, views: [], label: "View: Bugs this week", menu: ["Shared with Acme", "Bugs this week", "", note] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const button = viewsButton({ org: { ...org, name: "Acme" }, repository: null, view: c.view, views: c.views });
      assert.equal(textOf(button), c.label);
      button.listeners.click();
      assert.deepEqual(body.children.at(-1).children.map(textOf), c.menu);
    });
  }
});

test("an issue's key opens its page, and nothing else of its row or card does", async (t) => {
  const layouts = { "table's row": issueRow, "board's card": issueCard };
  const cases = [
    { name: "with its key", properties: ["identifier", "priority"], want: [["ACME-2", "/acme/issues/ACME-2"]] },
    { name: "without its key", properties: ["priority"], want: [] },
  ];
  for (const c of cases) {
    for (const [layout, draw] of Object.entries(layouts)) {
      await t.test(layout + " " + c.name, () => {
        const el = draw({ org, choices, shown: { properties: c.properties }, can: () => true }, issue);
        assert.deepEqual(all(el).filter((x) => x.tagName === "A").map((x) => [textOf(x), x.getAttribute("href")]), c.want);
        assert.match(textOf(el), /Fix the footer/);
      });
    }
  }
});

test("a board's card names three branches, then says how many more there are", async (t) => {
  for (const c of [{ count: 3, want: "" }, { count: 4, want: "+1 more branch" }, { count: 5, want: "+2 more branches" }]) {
    await t.test(String(c.count), () => {
      const branches = Array.from({ length: c.count }, (_, n) => ({ name: "b" + n, repository: { slug: "website" }, stage: "active", deleted: false }));
      const card = issueCard({ org, choices, shown: { properties: ["branches"] }, can: () => true }, { ...issue, branches });
      assert.equal(all(card).filter((x) => x.className === "issue-card-branch").length, 3);
      assert.equal(all(card).filter((x) => x.className === "issue-card-properties").map(textOf).join(), c.want);
    });
  }
});

test("an epic shows its icon and its progress where an issue shows its epic", async (t) => {
  const billing = { ...issue, epic: { number: 7, identifier: "ACME-7", title: "Billing" } };
  const epic = { ...issue, kind: "epic", progress: { deliveredCount: 2, issueCount: 5 } };
  const layouts = { "table's row": issueRow, "board's card": issueCard };
  const cases = [
    { name: "an issue in an epic", of: billing, icon: false, says: "Billing", width: undefined },
    { name: "an epic", of: epic, icon: true, says: "2 of 5", width: "width: 40.0%" },
    { name: "an epic without issues", of: { ...epic, progress: undefined }, icon: true, width: undefined },
  ];
  for (const c of cases) {
    for (const [layout, draw] of Object.entries(layouts)) {
      await t.test(c.name + ", in a " + layout, () => {
        const els = all(draw({ org, choices, shown: { properties: ["identifier", "epic", "progress"] }, can: () => true }, c.of));
        assert.equal(els.some((x) => x.className.includes("epic-icon")), c.icon);
        assert.equal(els.find((x) => x.className === "meter-bar")?.getAttribute("style"), c.width);
        if (c.says) assert.ok(textOf(els[0]).includes(c.says), textOf(els[0]));
      });
    }
  }
  await t.test("an epic is in none, so its properties say no epic", () => assert.equal(factsOf(["issues.write"], epic).rows.has("Epic"), false));
});
