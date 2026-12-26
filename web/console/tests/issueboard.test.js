// Tests of lib/issueboard.js and lib/issuedrag.js: a card dropped on another cell, and a card or a table's row dropped on
// another place of its epic, and where each ends when the API refuses the change. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { isDeepStrictEqual } from "node:util";

// Element is as much of a DOM element as the board uses. Its selectors are a class, a tag and the number of a card's
// issue.
class Element {
  constructor(tag) {
    Object.assign(this, { tag, attributes: {}, dataset: {}, childNodes: [], parentElement: null, hidden: false, listeners: {}, style: { setProperty() {} } });
    const classes = () => (this.className || "").split(" ").filter(Boolean);
    const toggle = (c, on = !classes().includes(c)) => { this.className = [...classes().filter((k) => k !== c), ...(on ? [c] : [])].join(" "); };
    this.classList = { add: (c) => toggle(c, true), remove: (c) => toggle(c, false), toggle, contains: (c) => classes().includes(c) };
  }
  get children() { return this.childNodes.filter((c) => c instanceof Element); }
  get firstChild() { return this.childNodes[0] || null; }
  get lastElementChild() { return this.children.at(-1) || null; }
  get nextSibling() { return this.parentElement?.childNodes[this.parentElement.childNodes.indexOf(this) + 1] || null; }
  get isConnected() { return true; }
  get draggable() { return this.attributes.draggable === "true"; }
  // Every element is 10px high, under the one before it.
  getBoundingClientRect() {
    const top = 10 * (this.parentElement?.children.indexOf(this) ?? 0);
    return { top, bottom: top + 10 };
  }
  get textContent() { return this.childNodes.map((c) => c.textContent ?? c).join(""); }
  setAttribute(name, value) {
    this.attributes[name] = value;
    if (name === "data-number") this.dataset.number = value;
  }
  addEventListener(name, listener) { this.listeners[name] = listener; }
  insertBefore(node, at) {
    node.remove?.();
    this.childNodes.splice(at ? this.childNodes.indexOf(at) : this.childNodes.length, 0, node);
    if (node instanceof Element) node.parentElement = this;
  }
  append(...nodes) { nodes.forEach((node) => this.insertBefore(node, null)); }
  prepend(node) { this.insertBefore(node, this.firstChild); }
  replaceChildren(...nodes) {
    this.children.forEach((c) => c.remove());
    this.append(...nodes);
  }
  replaceWith(node) {
    this.parentElement.insertBefore(node, this);
    this.remove();
  }
  remove() {
    this.parentElement?.childNodes.splice(this.parentElement.childNodes.indexOf(this), 1);
    this.parentElement = null;
  }
  showModal() {}
  close() { this.remove(); }
  contains(el) { return el === this || this.children.some((c) => c.contains(el)); }
  matches(selector) {
    if (selector.startsWith("[data-number]")) return "number" in this.dataset && !(selector.endsWith(":not([hidden])") && this.hidden);
    return selector.startsWith(".") ? this.classList.contains(selector.slice(1)) : this.tag === selector;
  }
  closest(selector) { return this.matches(selector) ? this : this.parentElement?.closest(selector) || null; }
  querySelectorAll(selector) { return this.children.flatMap((c) => [...(c.matches(selector) ? [c] : []), ...c.querySelectorAll(selector)]); }
}

globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), createElementNS: (_, tag) => new Element(tag), addEventListener() {},
  querySelector: () => null, body: new Element("body"), hidden: false, activeElement: null };
globalThis.window = globalThis;
globalThis.location = new URL("https://cobranch.test/acme/issues");
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds. This test shows no pages, and the timer would keep it running.
globalThis.setInterval = () => 0;
globalThis.ResizeObserver = class { observe() {} };
// Every cell is in sight as soon as the board shows it.
globalThis.IntersectionObserver = class {
  constructor(callback) { this.callback = callback; }
  observe(target) { queueMicrotask(() => this.callback([{ target, isIntersecting: true }])); }
  unobserve() {}
};

const { setConfig } = await import("../public/assets/lib/state.js");
const { issueCan } = await import("../public/assets/lib/issues.js");
const { issueBoard } = await import("../public/assets/lib/issueboard.js");
const { issueTable } = await import("../public/assets/lib/issuetable.js");
setConfig({ restURL: "https://api.cobranch.test" });

// until waits for done to answer true, and fails after three seconds.
async function until(done, what) {
  for (let n = 0; !done(); n++) {
    if (n > 300) assert.fail("never happened: " + what);
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
}

const [ui, api] = ["ui", "api"].map((name) => ({ id: name, name, color: "gray" }));
const al = { id: "al", displayName: "Al" };
const issue = (number, more) => ({ number, version: 1, identifier: "ACME-" + number, title: "Issue " + number, status: "todo", priority: "none", estimate: "none",
  assignee: null, repository: null, labels: [], branches: [], ...more });
// groupsOfIssue are the groups an issue is in, by the property of a grouping.
const groupsOfIssue = {
  status: (i) => [{ value: i.status }], priority: (i) => [{ value: i.priority }],
  assignee: (i) => [{ value: i.assignee?.id || "none", principal: i.assignee }],
  repository: (i) => [{ value: i.repository.id, repository: i.repository }],
  labels: (i) => (i.labels.length ? i.labels.map((label) => ({ value: label.id, label })) : [{ value: "none" }]),
};

// countsOf are the API's groups of issues by each property of groupBy.
function countsOf(issues, [property, ...inner]) {
  if (!property) return undefined;
  const groups = new Map();
  for (const i of issues) for (const g of groupsOfIssue[property](i)) groups.set(g.value, { ...g, issues: [...(groups.get(g.value)?.issues || []), i] });
  return [...groups.values()].map(({ issues: held, ...g }) => ({ ...g, count: held.length, groups: countsOf(held, inner) }));
}

// serveIssues answers the board's reads with issues, holds those that wait for a change, and holds each change until
// the function it answers is called with the status to answer it with.
function serveIssues(issues, groupBy) {
  let answerChange;
  globalThis.fetch = async (address, { method, body, signal }) => {
    const url = new URL(address);
    if (method === "PATCH") {
      const status = await new Promise((resolve) => { answerChange = resolve; });
      const changed = issues.find((i) => url.pathname.endsWith("/" + i.number));
      return status === 200 ? Response.json({ ...changed, ...JSON.parse(body) }) : Response.json({ detail: "refused" }, { status });
    }
    if (url.searchParams.get("waitSeconds")) await new Promise((_, reject) => { signal.addEventListener("abort", () => reject(new Error("abandoned")), { once: true }); });
    const values = url.searchParams.get("group")?.split(",") || [];
    const answer = url.pathname.endsWith("/groups") ? { count: issues.length, groups: countsOf(issues, groupBy) }
      : { issues: issues.filter((i) => values.every((value, n) => groupsOfIssue[groupBy[n]](i).some((g) => g.value === value))) };
    return Response.json(answer, { headers: { ETag: '"1"' } });
  };
  return (status) => answerChange(status);
}

// cardsOf are the numbers of the cards in each cell of a board that holds some, by the cell's name, one being saved with
// an ellipsis after it.
const cardsOf = (board) => Object.fromEntries(board.querySelectorAll(".board-cell").filter((box) => box.children.length)
  .map((box) => [box.attributes["aria-label"], box.children.map((el) => el.dataset.number + (el.attributes["aria-busy"] ? "…" : "")).join(" ")]));
// countsShown are the counts in the headers of a board's groups that hold cards, by the group's name.
const countsShown = (board) => Object.fromEntries(board.querySelectorAll(".table-group-header")
  .map((el) => [el.querySelectorAll(".table-group-label")[0].textContent, el.querySelectorAll(".table-group-count")[0].textContent]).filter(([, count]) => count !== "0"));

test("a dropped card moves at once, and goes back when the API refuses the change", async (t) => {
  const cases = [
    { name: "from a cell that holds others", groupBy: ["status"], issues: [issue(1), issue(2), issue(3, { status: "merged" })], from: "Todo", to: "Merged",
      wantMoved: { cards: { Todo: "2", Merged: "1… 3" }, counts: { Todo: "1", Merged: "2" } } },
    { name: "the only card of its lane", groupBy: ["status", "priority"], issues: [issue(1, { priority: "high" }), issue(2, { status: "merged", priority: "low" })],
      from: "Todo, High", to: "Merged, Low", wantMoved: { cards: { "Merged, Low": "1… 2" }, counts: { Merged: "2", Low: "2" } } },
    { name: "the only card of someone who left", groupBy: ["assignee"], issues: [issue(1, { assignee: al }), issue(2)], from: "Al", to: "Unassigned",
      wantMoved: { cards: { "Unassigned": "1… 2" }, counts: { "Unassigned": "2" } } },
    { name: "onto a label the issue has too", groupBy: ["labels"], issues: [issue(1, { labels: [ui, api] }), issue(2, { labels: [api] }), issue(3, { labels: [ui] })],
      from: "ui", to: "api", wantMoved: { cards: { ui: "3", api: "1… 2" }, counts: { ui: "1", api: "2" } } },
  ];
  for (const c of cases) {
    for (const status of [200, 412]) {
      await t.test(`${c.name}, answered ${status}`, async () => {
        const answerChange = serveIssues(c.issues, c.groupBy);
        const failures = [];
        const board = issueBoard({ org: { slug: "acme" }, choices: { members: [], agents: [], labels: [], repositories: [] }, can: () => true, onCount() {},
          empty: () => new Element("p"), fail: (err) => failures.push(err) });
        await board.show({ filter: { match: "all", conditions: [] }, groupBy: c.groupBy, sort: [], properties: [] }, "");
        const box = (name) => board.el.querySelectorAll(".board-cell").find((b) => b.attributes["aria-label"] === name);
        await until(() => box(c.from)?.children.length && box(c.to)?.children.length, "the cards show");
        const before = { cards: cardsOf(board.el), counts: countsShown(board.el) };

        const { listeners } = board.el;
        const event = (target) => ({ target, preventDefault() {}, dataTransfer: { setData() {} } });
        listeners.dragstart(event(box(c.from).children[0]));
        listeners.drop(event(box(c.to)));
        assert.deepEqual({ cards: cardsOf(board.el), counts: countsShown(board.el) }, c.wantMoved);

        answerChange(status);
        await until(() => failures.length || !JSON.stringify(cardsOf(board.el)).includes("…"), "the change is answered");
        const want = status === 200 ? { ...c.wantMoved, cards: JSON.parse(JSON.stringify(c.wantMoved.cards).replace("…", "")) } : before;
        await until(() => isDeepStrictEqual(cardsOf(board.el), want.cards), "the cards are " + JSON.stringify(want.cards));
        assert.deepEqual(countsShown(board.el), want.counts);
        assert.equal(failures.length, status === 200 ? 0 : 1);
        board.stop();
      });
    }
  }
});

// serveEpic answers the reads of an epic's issues by status, as serveIssues does, and each change at once with status,
// keeping in writes what each asked for.
function serveEpic(issues, statuses) {
  const writes = [];
  serveIssues(issues, ["status"]);
  const read = globalThis.fetch;
  globalThis.fetch = async (address, options) => {
    if (!["PATCH", "PUT"].includes(options.method)) return read(address, options);
    const { pathname } = new URL(address);
    writes.push([options.method, pathname.replace("/v1/orgs/acme/issues/", ""), JSON.parse(options.body)]);
    const status = statuses[options.method] || 200;
    if (status >= 400) return Response.json({ detail: "refused" }, { status });
    return options.method === "PUT" ? new Response(null, { status: 204 }) : Response.json({ ...issues.find((i) => pathname.endsWith("/" + i.number)), ...JSON.parse(options.body) });
  };
  return writes;
}

test("an issue dropped beside another of its epic takes its place there", async (t) => {
  const issues = [issue(1), issue(2), issue(3), issue(8, { status: "merged" }), issue(9, { status: "merged" })];
  const place = (number, more) => ["PUT", "70/order/" + number, more];
  const cases = [
    { name: "up", drag: 3, to: "Todo", y: 2, want: { Todo: "3 1 2" }, writes: [place(3, { beforeNumber: 1 })] },
    { name: "to the end", drag: 1, to: "Todo", y: 99, want: { Todo: "2 3 1" }, writes: [place(1, { afterNumber: 3 })] },
    { name: "where it stands", drag: 2, to: "Todo", y: 12, want: {}, writes: [] },
    { name: "refused", drag: 3, to: "Todo", y: 2, statuses: { PUT: 422 }, want: {}, writes: [place(3, { beforeNumber: 1 })], failureCount: 1 },
    { name: "under a sort", drag: 3, to: "Todo", y: 2, shown: { sort: ["priority"] }, want: {}, writes: [] },
    { name: "by a reader", drag: 3, to: "Todo", y: 2, writable: [], want: {}, writes: [] },
    { name: "by who may change the issue and not the epic", drag: 3, to: "Todo", y: 2, writable: [3], want: {}, writes: [] },
    { name: "by who may change the epic and not the issue", drag: 3, to: "Todo", y: 2, writable: [70], want: { Todo: "3 1 2" }, writes: [place(3, { beforeNumber: 1 })] },
    { name: "in another group, by who may not change the issue", layouts: ["board"], drag: 3, to: "Merged", y: 12, writable: [70], want: {}, writes: [] },
    { name: "in another group, by who may not change the epic", layouts: ["board"], drag: 3, to: "Merged", y: 12, writable: [3], want: { Todo: "1 2", Merged: "3 8 9" },
      writes: [["PATCH", "3", { status: "merged" }]] },
    { name: "in no epic", drag: 3, to: "Todo", y: 2, epic: null, want: {}, writes: [] },
    { name: "in another group", layouts: ["board"], drag: 3, to: "Merged", y: 12, want: { Todo: "1 2", Merged: "8 3 9" }, writes: [["PATCH", "3", { status: "merged" }], place(3, { beforeNumber: 9 })] },
    { name: "in another group, its place refused", layouts: ["board"], drag: 3, to: "Merged", y: 12, statuses: { PUT: 422 }, want: { Todo: "1 2", Merged: "8 3 9" },
      writes: [["PATCH", "3", { status: "merged" }], place(3, { beforeNumber: 9 })], failureCount: 1 },
    { name: "in another group of a table, which takes none", layouts: ["table"], drag: 3, to: "Merged", y: 12, want: {}, writes: [] },
  ];
  for (const c of cases) {
    for (const layout of c.layouts || ["table", "board"]) {
      await t.test(c.name + ", on a " + layout, async () => {
        const writes = serveEpic(issues, c.statuses || {});
        const failures = [];
        const view = { table: issueTable, board: issueBoard }[layout]({ org: { id: "o1", slug: "acme" }, viewID: "all", epic: c.epic === undefined ? { number: 70 } : c.epic,
          choices: { members: [], agents: [], labels: [], epics: [], repositories: [] }, can: (p, i) => p === "issues.write" && (c.writable || [70, 1, 2, 3, 8, 9]).includes(i?.number), onCount() {},
          empty: () => new Element("p"), fail: (err) => failures.push(err) });
        await view.show({ filter: { match: "all", conditions: [] }, groupBy: ["status"], groupLayout: "grids", sort: [], properties: [], ...c.shown }, "");
        // The groups' boxes by their names, and the issues in each.
        const boxes = () => Object.fromEntries((layout === "board" ? view.el.querySelectorAll(".board-cell").map((el) => [el.attributes["aria-label"], el])
          : view.el.querySelectorAll(".issues-group").map((el) => [el.querySelectorAll(".table-group-label")[0].textContent, el.querySelectorAll("tbody")[0]]))
          .filter(([, el]) => el.children.length));
        const shownIssues = () => Object.fromEntries(Object.entries(boxes()).map(([name, el]) => [name, el.children.map((x) => x.dataset.number).join(" ")]));
        await until(() => Object.keys(shownIssues()).length === 2, "the issues show");
        const before = shownIssues();

        const event = (target) => ({ target, clientY: c.y, preventDefault() {}, dataTransfer: { setData() {} } });
        const dragged = view.el.querySelectorAll("[data-number]").find((el) => el.dataset.number === String(c.drag));
        const lines = () => ["drop-line-before", "drop-line-after"].flatMap((name) => view.el.querySelectorAll("." + name).map((el) => [name, Number(el.dataset.number)]));
        view.el.listeners.dragstart(event(dragged));
        view.el.listeners.dragover(event(boxes()[c.to]));
        const { beforeNumber, afterNumber } = c.writes.at(-1)?.[2] || {};
        assert.deepEqual(lines(), beforeNumber ? [["drop-line-before", beforeNumber]] : afterNumber ? [["drop-line-after", afterNumber]] : [], "the line shows the place");
        view.el.listeners.drop(event(boxes()[c.to]));
        view.el.listeners.dragend(event(dragged));
        assert.deepEqual(lines(), [], "the line goes");
        await until(() => writes.length === c.writes.length && failures.length === (c.failureCount || 0), "the drop is saved");
        assert.deepEqual(writes, c.writes);
        await until(() => isDeepStrictEqual(shownIssues(), { ...before, ...c.want }), "the issues are " + JSON.stringify({ ...before, ...c.want }) + ", not " + JSON.stringify(shownIssues()));
        view.stop();
      });
    }
  }
});

test("a card dropped on another repository moves once the viewer agrees, and only where they write issues", async (t) => {
  const repositories = ["web", "api", "docs"].map((slug) => ({ id: slug, slug, name: slug, visibility: "private", viewerPermissions: slug === "docs" ? [] : ["issues.write"] }));
  const [web, shared, docs] = repositories;
  for (const c of [{ to: "api", asks: true }, { to: "docs", asks: false }]) {
    await t.test(c.to, async () => {
      const answerChange = serveIssues([issue(1, { repository: web }), issue(2, { repository: shared }), issue(3, { repository: docs })], ["repository"]);
      const board = issueBoard({ org: { slug: "acme" }, choices: { members: [], agents: [], labels: [], repositories }, can: issueCan(() => false, repositories), onCount() {},
        empty: () => new Element("p"), fail: (err) => assert.fail(err) });
      await board.show({ filter: { match: "all", conditions: [] }, groupBy: ["repository"], sort: [], properties: [] }, "");
      const box = (name) => board.el.querySelectorAll(".board-cell").find((b) => b.attributes["aria-label"] === name);
      await until(() => ["web", "api", "docs"].every((name) => box(name)?.children.length), "the cards show");
      const event = (target) => ({ target, preventDefault() {}, dataTransfer: { setData() {} } });
      const dialogs = () => document.body.children.filter((el) => el.tag === "dialog");
      board.el.listeners.dragstart(event(box("web").children[0]));
      board.el.listeners.drop(event(box(c.to)));
      assert.deepEqual(cardsOf(board.el), { web: "1", api: "2", docs: "3" });
      assert.equal(dialogs().length, c.asks ? 1 : 0);
      if (!c.asks) return board.stop();
      await dialogs()[0].querySelectorAll("form")[0].listeners.submit({ preventDefault() {} });
      assert.deepEqual(cardsOf(board.el), { api: "1… 2", docs: "3" });
      answerChange(200);
      await until(() => cardsOf(board.el).api === "1 2", "the change is answered");
      board.stop();
    });
  }
});
