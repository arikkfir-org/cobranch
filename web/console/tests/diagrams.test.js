// Tests of lib/diagrams.js, which draws the Mermaid diagrams of a rendered document. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { clean, diagramSource, drawer, drawingWidth, look, markShrunk, markShrunkDiagrams, reason, shrunkDiagram } from "../public/assets/lib/diagrams.js";

// fakeTimers are timers a test fires by hand: fire(ms) runs the pending timeout that waits ms.
function fakeTimers() {
  const pending = new Map();
  let lastID = 0;
  return {
    setTimeout: (run, ms) => { pending.set(++lastID, { run, ms }); return lastID; },
    clearTimeout: (id) => { pending.delete(id); },
    fire: (ms) => {
      for (const [id, timeout] of pending) {
        if (timeout.ms === ms) { pending.delete(id); timeout.run(); return; }
      }
      throw new Error("no timeout of " + ms + " ms is pending");
    },
    pendingCount: () => pending.size,
  };
}

// fakeRenderers start renderers that keep what they were sent: started lists them, each with its posted messages,
// whether it was stopped, and receive, which answers as its frame would.
function fakeRenderers() {
  const started = [];
  const start = (receive) => {
    const renderer = { posted: [], stopped: false, receive, post: (message) => renderer.posted.push(message), stop: () => { renderer.stopped = true; } };
    started.push(renderer);
    return renderer;
  };
  return { started, start };
}

test("drawer", async (t) => {
  await t.test("starts no renderer until a diagram asks, then draws one at a time", async () => {
    const timers = fakeTimers(), renderers = fakeRenderers();
    const draw = drawer(renderers.start, { timers });
    assert.equal(renderers.started.length, 0);
    const first = draw({ source: "a" }), second = draw({ source: "b" });
    const [renderer] = renderers.started;
    assert.deepEqual(renderer.posted, [], "nothing is sent before the renderer is ready");
    renderer.receive({ ready: true });
    assert.deepEqual(renderer.posted, [{ source: "a", id: "diagram-1" }]);
    renderer.receive({ id: "diagram-1", svg: "<svg>a</svg>" });
    assert.deepEqual(await first, { svg: "<svg>a</svg>" });
    assert.deepEqual(renderer.posted[1], { source: "b", id: "diagram-2" });
    renderer.receive({ id: "diagram-2", error: "Parse error on line 2:" });
    assert.deepEqual(await second, { error: "Parse error on line 2:" });
    assert.equal(renderers.started.length, 1);
    assert.equal(timers.pendingCount(), 0);
  });

  await t.test("ignores an answer to another diagram, and one with neither drawing nor error fails", async () => {
    const timers = fakeTimers(), renderers = fakeRenderers();
    const draw = drawer(renderers.start, { timers });
    const answer = draw({ source: "a" });
    const [renderer] = renderers.started;
    renderer.receive({ ready: true });
    renderer.receive({ id: "diagram-7", svg: "<svg>other</svg>" });
    renderer.receive(null);
    renderer.receive({ id: "diagram-1" });
    assert.deepEqual(await answer, { error: "Mermaid gave no drawing" });
  });

  await t.test("gives up a diagram that takes too long, and the next starts another renderer", async () => {
    const timers = fakeTimers(), renderers = fakeRenderers();
    const draw = drawer(renderers.start, { timers, drawTimeoutMs: 10, loadTimeoutMs: 30 });
    const slow = draw({ source: "slow" }), quick = draw({ source: "quick" });
    renderers.started[0].receive({ ready: true });
    timers.fire(10);
    assert.deepEqual(await slow, { error: "it took too long to draw" });
    assert.equal(renderers.started[0].stopped, true);
    assert.equal(renderers.started.length, 2);
    renderers.started[0].receive({ id: "diagram-2", svg: "<svg>late</svg>" });
    renderers.started[1].receive({ ready: true });
    renderers.started[1].receive({ id: "diagram-2", svg: "<svg>quick</svg>" });
    assert.deepEqual(await quick, { svg: "<svg>quick</svg>" });
  });

  await t.test("fails every diagram once the renderer couldn't load", async () => {
    const timers = fakeTimers(), renderers = fakeRenderers();
    const draw = drawer(renderers.start, { timers, drawTimeoutMs: 10, loadTimeoutMs: 30 });
    const first = draw({ source: "a" }), second = draw({ source: "b" });
    timers.fire(30);
    assert.deepEqual(await first, { error: "Mermaid couldn't be loaded" });
    assert.deepEqual(await second, { error: "Mermaid couldn't be loaded" });
    assert.deepEqual(await draw({ source: "c" }), { error: "Mermaid couldn't be loaded" });
    assert.equal(renderers.started.length, 1);
    assert.equal(renderers.started[0].stopped, true);
    assert.equal(timers.pendingCount(), 0);
  });
});

test("reason", async (t) => {
  const cases = [
    { name: "a parse error loses its colon and the lines it quoted", error: "Parse error on line 3:\n...A --> \n-------^\nExpecting 'NODE'", want: "parse error on line 3" },
    { name: "an error object reads as its message", error: new Error("No diagram type detected matching given configuration for text: hello"), want: "no diagram type detected matching given configuration for text: hello" },
    { name: "Mermaid's name keeps its capital", error: "Mermaid couldn't be loaded", want: "Mermaid couldn't be loaded" },
    { name: "a sentence loses its period", error: "Maximum text size in diagram exceeded.", want: "maximum text size in diagram exceeded" },
    { name: "an error's type goes", error: "UnknownDiagramError: Nope", want: "nope" },
    { name: "an acronym keeps its capitals", error: "SVG is too large", want: "SVG is too large" },
    { name: "our own reasons stay as they are", error: "it took too long to draw", want: "it took too long to draw" },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(reason(c.error), c.want));
  }
});

test("look", async (t) => {
  const token = (name) => "<" + name + ">";
  const cases = [
    { name: "light", dark: false },
    { name: "dark", dark: true },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const drawn = look(token, c.dark);
      assert.equal(drawn.dark, c.dark);
      assert.equal(drawn.fontFamily, "<--font-sans>");
      assert.equal(drawn.variables.background, "<--color-bg-surface>");
      assert.equal(drawn.variables.primaryTextColor, "<--color-fg-default>");
      assert.equal(drawn.variables.lineColor, "<--color-fg-muted>");
      for (const [name, value] of Object.entries(drawn.variables)) {
        assert.ok(value === "14px" || /^<--[a-z-]+>$/.test(value), name + " is a token's value, not a colour of its own: " + value);
      }
      assert.ok(drawn.css.includes("<--color-bg-surface>"));
    });
  }
});

// element is a stand-in for a DOM element with what clean reads: its name, attributes and children. removed says
// whether clean took it out, and unwrapped whether its children took its place.
function element(localName, attributes = {}, children = []) {
  const el = {
    localName, children, removed: false, unwrapped: false,
    attributeMap: new Map(Object.entries(attributes)),
    get attributes() { return [...el.attributeMap].map(([name, value]) => ({ name, value })); },
    removeAttribute: (name) => { el.attributeMap.delete(name); },
    remove: () => { el.removed = true; },
    replaceWith: () => { el.unwrapped = true; },
    get childNodes() { return el.children; },
    descendants: () => el.children.flatMap((child) => [child, ...child.descendants()]),
    querySelectorAll: (selector) => {
      const names = selector === "*" ? null : selector.split(",").map((name) => name.trim());
      return el.descendants().filter((child) => !names || names.includes(child.localName));
    },
  };
  return el;
}

test("clean", async (t) => {
  const cases = [
    { name: "a script goes", el: element("script"), removed: true },
    { name: "embedded HTML goes", el: element("foreignObject"), removed: true },
    { name: "an animation goes", el: element("animate", { attributeName: "href" }), removed: true },
    { name: "a set goes", el: element("set"), removed: true },
    { name: "an event handler goes", el: element("rect", { onclick: "alert(1)", width: "10" }), attributes: { width: "10" } },
    { name: "a handler goes whatever its case", el: element("rect", { ONLOAD: "x()" }), attributes: {} },
    { name: "a link's address goes and its content stays", el: element("a", { href: "https://example.com", "xlink:href": "javascript:alert(1)" }), attributes: {}, unwrapped: true },
    { name: "a reference to another document goes", el: element("use", { href: "https://example.com/sprite.svg#x" }), attributes: {} },
    { name: "a reference to a part of the drawing stays", el: element("use", { "xlink:href": "#arrowhead" }), attributes: { "xlink:href": "#arrowhead" } },
    { name: "a shape stays as it is", el: element("path", { d: "M0 0L1 1", class: "edge" }), attributes: { d: "M0 0L1 1", class: "edge" } },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const svg = element("svg", { onload: "x()", viewBox: "0 0 1 1" }, [element("g", {}, [c.el])]);
      assert.equal(clean(svg), svg);
      assert.deepEqual(Object.fromEntries(svg.attributeMap), { viewBox: "0 0 1 1" });
      assert.equal(c.el.removed, Boolean(c.removed));
      assert.equal(c.el.unwrapped, Boolean(c.unwrapped));
      if (c.attributes) assert.deepEqual(Object.fromEntries(c.el.attributeMap), c.attributes);
    });
  }
});

test("drawingWidth", async (t) => {
  const cases = [
    { name: "a viewBox's third number", viewBox: "0 0 823.5 402", want: 823.5 },
    { name: "commas and an offset", viewBox: "-8,-8,1200,640", want: 1200 },
    { name: "spaces around it", viewBox: "  0 0 300 200 ", want: 300 },
    { name: "none", viewBox: null, want: 0 },
    { name: "too few numbers", viewBox: "0 0 300", want: 0 },
    { name: "not numbers", viewBox: "0 0 wide 200", want: 0 },
    { name: "no width", viewBox: "0 0 0 200", want: 0 },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(drawingWidth(c.viewBox), c.want));
  }
});

test("shrunkDiagram", async (t) => {
  const figure = { closest: (selector) => (selector === "figure.diagram-shrunk" ? figure : null) };
  const inside = { closest: figure.closest };
  const elsewhere = { closest: () => null };
  const cases = [
    { name: "a click on a shrunk diagram", e: { type: "click", target: inside }, want: figure },
    { name: "a click elsewhere", e: { type: "click", target: elsewhere }, want: null },
    { name: "a click on text, which has no closest", e: { type: "click", target: {} }, want: null },
    { name: "Enter on a focused diagram", e: { type: "keydown", key: "Enter", target: figure }, want: figure },
    { name: "Space on a focused diagram", e: { type: "keydown", key: " ", target: figure }, want: figure },
    { name: "another key", e: { type: "keydown", key: "a", target: figure }, want: null },
    { name: "Enter inside a diagram that hasn't the focus", e: { type: "keydown", key: "Enter", target: inside }, want: null },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.equal(shrunkDiagram(c.e), c.want));
  }
});

// fakeFigure is a diagram's figure as markShrunk reads and marks it: clientWidth wide, holding a drawing whose viewBox
// is viewBox (none when null), with the classes and attributes it was given.
function fakeFigure(clientWidth, viewBox, shrunkBefore = false) {
  const classes = new Set(shrunkBefore ? ["diagram", "diagram-shrunk"] : ["diagram"]);
  const attributes = new Map(shrunkBefore ? [["tabindex", "0"], ["role", "button"], ["aria-label", "Diagram. Open it at full size"]] : []);
  return {
    clientWidth, classes, attributes,
    querySelector: (selector) => (selector === "svg" && viewBox !== null ? { getAttribute: (name) => (name === "viewBox" ? viewBox : null) } : null),
    classList: { toggle: (name, on) => { if (on) classes.add(name); else classes.delete(name); } },
    set tabIndex(index) { attributes.set("tabindex", String(index)); },
    setAttribute: (name, value) => { attributes.set(name, value); },
    removeAttribute: (name) => { attributes.delete(name); },
  };
}

test("markShrunk", async (t) => {
  const button = { tabindex: "0", role: "button", "aria-label": "Diagram. Open it at full size" };
  const cases = [
    { name: "a drawing wider than its figure is shrunk", figure: fakeFigure(800, "0 0 1512 200"), shrunk: true },
    { name: "a drawing two pixels wider is shrunk", figure: fakeFigure(800, "0 0 802 200"), shrunk: true },
    { name: "a drawing one pixel wider fits, as rounding makes it", figure: fakeFigure(800, "0 0 801 200"), shrunk: false },
    { name: "a drawing as wide as its figure fits", figure: fakeFigure(800, "0 0 800 200"), shrunk: false },
    { name: "a narrower drawing fits", figure: fakeFigure(800, "0 0 300 200"), shrunk: false },
    { name: "a figure that widened stops being a button", figure: fakeFigure(1600, "0 0 1512 200", true), shrunk: false },
    { name: "a figure that stays shrunk stays a button", figure: fakeFigure(800, "0 0 1512 200", true), shrunk: true },
    { name: "a figure without a drawing isn't shrunk", figure: fakeFigure(800, null, true), shrunk: false },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      markShrunk(c.figure);
      assert.equal(c.figure.classes.has("diagram-shrunk"), c.shrunk);
      assert.equal(c.figure.classes.has("diagram"), true);
      assert.deepEqual(Object.fromEntries(c.figure.attributes), c.shrunk ? button : {});
    });
  }
});

test("markShrunkDiagrams marks every diagram of a frame's document, and nothing of a frame without one", () => {
  const figures = [fakeFigure(800, "0 0 1512 200"), fakeFigure(800, "0 0 300 200", true)];
  markShrunkDiagrams({ contentDocument: { querySelectorAll: (selector) => (selector === "figure.diagram" ? figures : []) } });
  assert.deepEqual(figures.map((figure) => figure.classes.has("diagram-shrunk")), [true, false]);
  markShrunkDiagrams({ contentDocument: null });
});

test("diagramSource reads a mermaid block's source and nothing else's", () => {
  const element = (tagName, className, textContent, children = []) => ({ tagName, className, textContent, children });
  const cases = [
    { name: "a mermaid block", node: element("PRE", "", "", [element("CODE", "language-mermaid", "flowchart LR\n  A --> B\n")]), source: "flowchart LR\n  A --> B\n" },
    { name: "an empty mermaid block", node: element("PRE", "", "", [element("CODE", "language-mermaid", "")]), source: "" },
    { name: "a block of another language", node: element("PRE", "", "", [element("CODE", "language-go", "package main")]), source: null },
    { name: "a block of no language", node: element("PRE", "", "", [element("CODE", "", "flowchart LR")]), source: null },
    { name: "inline code marked mermaid", node: element("CODE", "language-mermaid", "flowchart LR"), source: null },
    { name: "a pre without code", node: element("PRE", "", "flowchart LR"), source: null },
    { name: "a pre with two children", node: element("PRE", "", "", [element("CODE", "language-mermaid", "a"), element("CODE", "language-mermaid", "b")]), source: null },
    { name: "a paragraph", node: element("P", "", "flowchart LR", [element("CODE", "language-mermaid", "flowchart LR")]), source: null },
  ];
  for (const c of cases) assert.equal(diagramSource(c.node), c.source, c.name);
});
