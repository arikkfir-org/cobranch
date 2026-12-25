// Tests of the Description field of an issue's editor (pages/org/issues.js): Write and Preview, which shows the draft
// as the issue's page will show it once saved. Preview asks the API to render the draft and shows only the latest
// answer: Markdown as the API rendered it, MDX through the browser's renderer, a note for an empty draft, and why a
// draft can't be shown. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { registerHooks } from "node:module";
import { test } from "node:test";

// The image's build adds the Console's DOMPurify, so a test run has none. This stand-in keeps an MDX page's HTML as
// it is.
registerHooks({ resolve: (specifier, context, next) => specifier.endsWith("/vendor/mdx/dompurify.js")
  ? { url: "data:text/javascript,export default { sanitize: (html) => ({ innerHTML: html, querySelectorAll: () => [] }) }", shortCircuit: true }
  : next(specifier, context) });

// Element is as much of a DOM element as the editor, its dialog and the renderer frame use. Its value lives where
// HTMLTextAreaElement below keeps it, because lib/codemarks.js reads a textarea's value through that class.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName: tagName.toUpperCase(), className: "", hidden: false, textContent: "", children: [], parent: null, attributes: new Map(),
      listeners: {}, dataset: {}, isConnected: false, style: { setProperty() {}, removeProperty() {} } });
    this.classList = { add() {}, remove() {}, toggle() {}, contains: () => false };
    if (this.tagName === "IFRAME") this.contentWindow = { postMessage: (message) => posted.push(message) };
  }
  get value() { return this.text ?? ""; }
  set value(v) { this.text = v; }
  get parentElement() { return this.parent; }
  // outerHTML is the element as HTML, without its attributes. The page needs it only for elements of text.
  get outerHTML() {
    const tag = this.tagName.toLowerCase();
    return "<" + tag + ">" + this.children.map((c) => (c instanceof Element ? c.outerHTML : escaped(c))).join("") + "</" + tag + ">";
  }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.get(k) ?? null; }
  removeAttribute(k) { this.attributes.delete(k); }
  addEventListener(type, fn) { this.listeners[type] = fn; }
  append(...children) { for (const c of children) { if (c instanceof Element) c.parent = this; this.children.push(c); } }
  replaceChildren(...children) { this.children = []; this.append(...children); }
  remove() { if (this.parent) this.parent.children = this.parent.children.filter((c) => c !== this); }
  querySelectorAll(tag) { return all(this).filter((x) => x !== this && x.tagName === tag.toUpperCase()); }
  closest() { return null; }
  showModal() {}
  close() { this.listeners.close?.(); }
  focus() { focused.push(this); }
}
const escaped = (text) => String(text).replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;");
// all are an element and every element under it.
const all = (el) => (el instanceof Element ? [el, ...el.children.flatMap(all)] : []);
// textOf is what an element says: its text and its children's, in order.
const textOf = (el) => (el instanceof Element ? el.textContent + el.children.map(textOf).join("") : String(el));
const byClass = (el, name) => all(el).filter((x) => x.className.split(" ").includes(name));
const buttonNamed = (el, word) => all(el).find((x) => x.tagName === "BUTTON" && textOf(x).trim() === word);
const click = (button) => button.listeners.click({ currentTarget: button, target: button });

let calls = []; // the REST API's calls: their methods, paths and bodies
let answers = []; // what the REST API answers to the next calls, in order: a promise of a response each
let posted = []; // what the page posted to its frames
let focused = []; // the elements focused, in order
const messageListeners = new Set();
globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), createElementNS: (_, tag) => new Element(tag),
  addEventListener() {}, querySelector: () => null, querySelectorAll: () => [], styleSheets: [], documentElement: new Element("html"), body: new Element("body") };
globalThis.window = globalThis;
globalThis.location = { href: "http://console.test/acme/issues/ACME-2", origin: "http://console.test", pathname: "/acme/issues/ACME-2", search: "", hash: "" };
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.getComputedStyle = () => ({ getPropertyValue: () => "", colorScheme: "light" });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = (type, fn) => { if (type === "message") messageListeners.add(fn); };
globalThis.removeEventListener = (type, fn) => messageListeners.delete(fn);
globalThis.requestAnimationFrame = () => 0;
globalThis.ResizeObserver = class { observe() {} };
globalThis.HTMLTextAreaElement = class { get value() { return this.text ?? ""; } set value(v) { this.text = v; } setRangeText() {} };
// lib/router.js reports page views every 30 seconds, and the timer would keep this test running.
globalThis.setInterval = () => 0;
globalThis.fetch = (url, { method = "GET", body } = {}) => {
  calls.push([method, new URL(url, "http://console.test").pathname, body && JSON.parse(body)]);
  return answers.shift();
};
const { issueHeader } = await import("../public/assets/pages/org/issues.js");

// response is what the REST API answers: status, with body as its JSON.
const response = (status, body) => ({ status, ok: status < 300, headers: { get: () => null }, json: async () => body });
// settled waits for the promises the clicks started.
const settled = () => new Promise((resolve) => setTimeout(resolve, 0));

const org = { id: "o1", slug: "acme", name: "Acme", viewerPermissions: ["org.read", "issues.read", "issues.write"] };
const issue = { id: "i2", identifier: "ACME-2", number: 2, title: "Fix the footer", status: "todo", blocked: false, labels: [], version: 1,
  description: "Saved", descriptionFormat: "markdown", descriptionHTML: "<p>Saved</p>" };

// editor opens the issue's Edit dialog, and answers its Description: its text box, its views and what Preview shows.
function editor() {
  click(buttonNamed(issueHeader({ org, issue, can: () => true, save() {}, fail: (err) => { throw err; }, path: "/orgs/acme/issues/2", tag: '"1"' }), "Edit"));
  const dialog = document.body.children.at(-1);
  const [box] = byClass(dialog, "code-marks-box");
  return { dialog, box, text: all(box).find((x) => x.tagName === "TEXTAREA"), write: buttonNamed(dialog, "Write"), preview: buttonNamed(dialog, "Preview"),
    shown: byClass(dialog, "issue-description").at(-1) };
}
// rendererFrame is the frame that renders an MDX draft, which starts hidden in the page.
const rendererFrame = () => document.body.children.findLast((x) => x.tagName === "IFRAME");
// fromFrame hands the page a message from frame, as its window would.
const fromFrame = (frame, data) => messageListeners.forEach((fn) => fn({ source: frame.contentWindow, data }));

test("Write and Preview switch between the text box and the draft as it will show", async () => {
  const e = editor();
  assert.equal(e.text.value, "Saved");
  assert.deepEqual([e.write.getAttribute("aria-pressed"), e.preview.getAttribute("aria-pressed"), e.box.hidden, e.shown.hidden], ["true", "false", false, true]);
  answers = [Promise.resolve(response(200, { descriptionFormat: "markdown", descriptionHTML: "<p>Saved</p>" }))];
  click(e.preview);
  assert.deepEqual([e.write.getAttribute("aria-pressed"), e.preview.getAttribute("aria-pressed"), e.box.hidden, e.shown.hidden], ["false", "true", true, false]);
  assert.equal(textOf(e.shown), "Rendering…");
  await settled();
  focused = [];
  click(e.write);
  assert.deepEqual([e.write.getAttribute("aria-pressed"), e.preview.getAttribute("aria-pressed"), e.box.hidden, e.shown.hidden], ["true", "false", false, true]);
  assert.deepEqual(focused, [e.text]);
});

test("Preview asks the API to render the draft and shows its answer", async (t) => {
  const cases = [
    { name: "Markdown, as the API rendered it", draft: "Hi @ada", answer: response(200, { descriptionFormat: "markdown", descriptionHTML: "<p>Hi <a class=\"mention\">Ada</a></p>" }),
      check: (shown) => assert.match(byClass(shown, "markdown")[0].getAttribute("srcdoc"), /<body><p>Hi <a class="mention">Ada<\/a><\/p>$/) },
    { name: "an empty draft", draft: "", answer: response(200, { descriptionFormat: "markdown" }),
      check: (shown) => assert.equal(textOf(shown), "Nothing to preview yet.") },
    { name: "a draft the API refuses", draft: "x".repeat(10), answer: response(400, { title: "Bad Request", detail: "the description is too long" }),
      check: (shown) => {
        const [banner] = byClass(shown, "banner-danger");
        assert.equal(textOf(banner), "This draft can't be previewedthe description is too long");
      } },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      const e = editor();
      e.text.value = c.draft;
      calls = [];
      answers = [Promise.resolve(c.answer)];
      click(e.preview);
      await settled();
      assert.deepEqual(calls, [["POST", "/v1/orgs/acme/issues/preview", { description: c.draft }]]);
      c.check(e.shown);
    });
  }
});

test("an MDX draft renders in the browser, as the issue's page renders it", async (t) => {
  const cases = [
    { name: "a draft that renders", answer: { html: "<p>Built</p>", css: "" },
      check: (shown) => assert.match(byClass(shown, "markdown")[0].getAttribute("srcdoc"), /<body><p>Built<\/p>$/) },
    { name: "a draft that can't be shown", answer: { error: "unexpected character at 1:3" },
      check: (shown) => {
        assert.equal(textOf(byClass(shown, "banner-danger")[0]), "This description can't be shownUnexpected character at 1:3.");
        assert.match(byClass(shown, "markdown")[0].getAttribute("srcdoc"), /<pre><code>&lt;Aside type="tip"&gt;Built&lt;\/Aside&gt;<\/code><\/pre>$/);
      } },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      const draft = '<Aside type="tip">Built</Aside>';
      const e = editor();
      e.text.value = draft;
      answers = [Promise.resolve(response(200, { descriptionFormat: "mdx" }))];
      click(e.preview);
      await settled();
      assert.equal(textOf(e.shown), "Rendering…");
      posted = [];
      fromFrame(rendererFrame(), { ready: true });
      assert.deepEqual(posted.map(({ id, description }) => ({ id, description })), [{ id: "description", description: draft }]);
      fromFrame(rendererFrame(), c.answer);
      await settled();
      await settled();
      c.check(e.shown);
    });
  }
});

test("Preview shows the latest draft's answer, whichever answer comes last", async () => {
  const e = editor();
  const resolvers = [];
  answers = [0, 1].map(() => new Promise((resolve) => resolvers.push(resolve)));
  e.text.value = "first";
  click(e.preview);
  click(e.write);
  e.text.value = "second";
  click(e.preview);
  resolvers[1](response(200, { descriptionFormat: "markdown", descriptionHTML: "<p>second</p>" }));
  await settled();
  resolvers[0](response(200, { descriptionFormat: "markdown", descriptionHTML: "<p>first</p>" }));
  await settled();
  assert.match(byClass(e.shown, "markdown")[0].getAttribute("srcdoc"), /<body><p>second<\/p>$/);
});

test("an answer to an earlier Preview renders nothing", async () => {
  const e = editor();
  const resolvers = [];
  answers = [0, 1].map(() => new Promise((resolve) => resolvers.push(resolve)));
  e.text.value = "<Aside>first</Aside>";
  click(e.preview);
  click(e.write);
  e.text.value = "second";
  click(e.preview);
  resolvers[1](response(200, { descriptionFormat: "markdown", descriptionHTML: "<p>second</p>" }));
  await settled();
  const frames = document.body.children.filter((x) => x.tagName === "IFRAME").length;
  resolvers[0](response(200, { descriptionFormat: "mdx" }));
  await settled();
  assert.equal(document.body.children.filter((x) => x.tagName === "IFRAME").length, frames);
  assert.match(byClass(e.shown, "markdown")[0].getAttribute("srcdoc"), /<body><p>second<\/p>$/);
});
