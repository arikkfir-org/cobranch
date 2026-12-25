// Tests of lib/mdx.js and frames/mdx-modules.js, which render an MDX page in the browser: how the renderer's worker
// finds and rewrites the modules a page imports, how the Console points the page's links and images, an issue
// description's too, how it waits for the renderer, and how a rendered document's tabs switch. Run with
// `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";
import { frontmatterTitle, importsOf, isFileSpecifier, kindOf, reasonOf, resolve, specifierPath, standIn, waitLoop, withImports } from "../public/assets/frames/mdx-modules.js";
import { image, limits, link, organizationLinks, renderer, rewrite, selectTab, sentence } from "../public/assets/lib/mdx.js";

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

// fakeRenderer starts one renderer that keeps what it was sent: its posted messages, whether it was stopped, and
// receive, which answers as its frame would.
function fakeRenderer() {
  const renderer = { posted: [], stopped: false, receive: null };
  renderer.start = (receive) => {
    renderer.receive = receive;
    return { post: (message) => renderer.posted.push(message), stop: () => { renderer.stopped = true; } };
  };
  return renderer;
}

// settled lets pending promises run, as a read the Console answers does.
const settled = () => new Promise((done) => setImmediate(done));

const links = { blob: (p) => "/acme/site/blob/main/" + p, tree: (p) => "/acme/site/tree/main/" + p, raw: (p) => "https://api.test/raw?path=" + p };

test("resolve", async (t) => {
  const cases = [
    { name: "beside the file", path: "docs/a.mdx", ref: "./b.js", want: "docs/b.js" },
    { name: "without a dot", path: "docs/a.mdx", ref: "components/index.js", want: "docs/components/index.js" },
    { name: "up a directory", path: "docs/designs/a.mdx", ref: "../b.css", want: "docs/b.css" },
    { name: "from the root", path: "docs/a.mdx", ref: "/web/x.js", want: "web/x.js" },
    { name: "a file at the root", path: "a.mdx", ref: "./b.js", want: "b.js" },
    { name: "the root itself", path: "docs/a.mdx", ref: "..", want: "" },
    { name: "above the root", path: "docs/a.mdx", ref: "../../x.js", want: null },
    { name: "above the root from the root", path: "a.mdx", ref: "../x.js", want: null },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(resolve(c.path, c.ref), c.want));
});

test("kindOf", async (t) => {
  const cases = [["components/index.js", "script"], ["a.mjs", "script"], ["page.MDX", "mdx"], ["notes.md", "markdown"],
    ["style.css", "style"], ["data.json", "json"], ["logo.PNG", "image"], ["d.svg", "image"], ["Card.astro", "other"],
    ["Card.tsx", "other"], ["Makefile", "other"], ["dir.js/file", "other"], [".css", "other"]];
  for (const [path, want] of cases) await t.test(path, () => assert.equal(kindOf(path), want));
});

test("specifiers", async (t) => {
  const cases = [
    { specifier: "./a.js", file: true, path: "./a.js" },
    { specifier: "../a.css?inline", file: true, path: "../a.css" },
    { specifier: "/root.js#x", file: true, path: "/root.js" },
    { specifier: "react", file: false, path: "react" },
    { specifier: "@astrojs/starlight/components", file: false, path: "@astrojs/starlight/components" },
    { specifier: "https://esm.sh/react", file: false, path: "https://esm.sh/react" },
  ];
  for (const c of cases) {
    await t.test(c.specifier, () => {
      assert.equal(isFileSpecifier(c.specifier), c.file);
      assert.equal(specifierPath(c.specifier), c.path);
    });
  }
});

// literal is a string literal of a syntax tree, as acorn reads one, at start in code.
const literal = (code, value) => {
  const start = code.indexOf(JSON.stringify(value).slice(1, -1)) - 1;
  return { type: "Literal", value, start, end: start + value.length + 2 };
};
const id = (name) => ({ type: "Identifier", name });

test("importsOf and withImports", async (t) => {
  const code = 'import React, { useState as use } from "react";\nimport * as all from "./all.js";\nexport { x } from "./x.js";\n' +
    'export * from "./star.js";\nconst lazy = () => import("./lazy.js");\nexport const y = 1;\nimport "./style.css";';
  const program = { type: "Program", body: [
    { type: "ImportDeclaration", specifiers: [{ type: "ImportDefaultSpecifier", local: id("React") },
      { type: "ImportSpecifier", imported: id("useState"), local: id("use") }], source: literal(code, "react") },
    { type: "ImportDeclaration", specifiers: [{ type: "ImportNamespaceSpecifier", local: id("all") }], source: literal(code, "./all.js") },
    { type: "ExportNamedDeclaration", declaration: null, specifiers: [{ type: "ExportSpecifier", local: id("x"), exported: id("x") }], source: literal(code, "./x.js") },
    { type: "ExportAllDeclaration", exported: null, source: literal(code, "./star.js") },
    { type: "VariableDeclaration", declarations: [{ type: "VariableDeclarator", id: id("lazy"),
      init: { type: "ArrowFunctionExpression", params: [], body: { type: "ImportExpression", source: literal(code, "./lazy.js") } } }] },
    { type: "ExportNamedDeclaration", declaration: { type: "VariableDeclaration", declarations: [] }, specifiers: [], source: null },
    { type: "ImportDeclaration", specifiers: [], source: literal(code, "./style.css") },
  ] };
  const imports = importsOf(program);
  await t.test("lists each import, with the names it takes", () => {
    assert.deepEqual(imports.map(({ specifier, names }) => [specifier, names]),
      [["react", ["default", "useState"]], ["./all.js", []], ["./x.js", ["x"]], ["./star.js", []], ["./lazy.js", []], ["./style.css", []]]);
  });
  await t.test("rewrites each import's specifier in place", () => {
    const urls = imports.map((_, i) => "blob:null/" + i);
    const rewritten = withImports(code, imports, urls);
    assert.equal(rewritten, 'import React, { useState as use } from "blob:null/0";\nimport * as all from "blob:null/1";\nexport { x } from "blob:null/2";\n' +
      'export * from "blob:null/3";\nconst lazy = () => import("blob:null/4");\nexport const y = 1;\nimport "blob:null/5";');
  });
  await t.test("leaves code without imports as it is", () => assert.equal(withImports(code, [], []), code));
});

test("waitLoop", async (t) => {
  const cases = [
    { name: "nothing waits", waits: {}, path: "a.js", file: "b.js", want: null },
    { name: "the file waits for the importer", waits: { "b.js": ["a.js"] }, path: "a.js", file: "b.js", want: ["a.js", "b.js", "a.js"] },
    { name: "through another file", waits: { "b.js": ["c.js"], "c.js": ["a.js"] }, path: "a.js", file: "b.js", want: ["a.js", "b.js", "c.js", "a.js"] },
    { name: "branches that don't come back", waits: { "b.js": ["c.js", "d.js"], "d.js": ["e.js"] }, path: "a.js", file: "b.js", want: null },
    { name: "a loop that doesn't hold the importer", waits: { "b.js": ["c.js"], "c.js": ["b.js"] }, path: "a.js", file: "b.js", want: null },
    { name: "a file that imports itself", waits: {}, path: "a.js", file: "a.js", want: ["a.js", "a.js"] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => assert.deepEqual(waitLoop(new Map(Object.entries(c.waits).map(([k, v]) => [k, new Set(v)])), c.path, c.file), c.want));
  }
});

test("standIn", async (t) => {
  await t.test("renders only the children of each name it takes", async () => {
    const m = await import("data:text/javascript," + encodeURIComponent(standIn(["Chart", "default", "odd name"])));
    for (const name of ["Chart", "default", "odd name"]) {
      assert.equal(m[name]({ children: "text" }), "text");
      assert.equal(m[name]({}), null);
    }
  });
  await t.test("takes Starlight's names from Cobranch's components", () => {
    const source = standIn(["Badge", "Steps"], { url: "https://console.test/assets/frames/starlight.js", names: ["Badge", "Aside"] });
    assert.match(source, /^export \{ Badge \} from "https:\/\/console\.test\/assets\/frames\/starlight\.js";$/m);
    assert.match(source, /export \{ standIn as "Steps", standIn as "default" \};/);
  });
});

test("frontmatterTitle", async (t) => {
  const cases = [
    { name: "plain", yaml: "title: Merge queue\ndescription: Branches", want: "Merge queue" },
    { name: "double quotes", yaml: 'title: "Probe: what \\"it\\" reaches"', want: 'Probe: what "it" reaches' },
    { name: "single quotes", yaml: "title: 'It''s here' # a comment", want: "It's here" },
    { name: "a comment after it", yaml: "title: Backups # ENG-420", want: "Backups" },
    { name: "folded", yaml: "title: >\n  MDX pages\n  in the Console\ndescription: x", want: "MDX pages in the Console" },
    { name: "literal, kept to one line", yaml: "title: |-\n  MDX pages\n\n  in the Console", want: "MDX pages in the Console" },
    { name: "a block with nothing in it", yaml: "title: >\ndescription: x", want: "" },
    { name: "not at the top level", yaml: "meta:\n  title: Nested", want: "" },
    { name: "none", yaml: "description: only", want: "" },
    { name: "no front matter", yaml: undefined, want: "" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(frontmatterTitle(c.yaml), c.want));
});

test("reasonOf", async (t) => {
  const cases = [
    { name: "MDX's message, at its line", err: { reason: "Unexpected end of file in name", place: { line: 5, column: 4 } }, want: "line 5: Unexpected end of file in name" },
    { name: "MDX's message, at its span", err: { reason: "Could not parse expression", place: { start: { line: 3 } } }, want: "line 3: Could not parse expression" },
    { name: "MDX's message, naming a span inside it", err: { reason: "Expected a closing tag for `<Aside>` (7:17-7:24) before the end of `paragraph`", place: { start: { line: 7 } } },
      want: "line 7: Expected a closing tag for `<Aside>` before the end of `paragraph`" },
    { name: "MDX's message, naming its place only inside it", err: { reason: "Expected a closing tag for `<Aside>` (3:1-3:8)" },
      want: "line 3: Expected a closing tag for `<Aside>`" },
    { name: "acorn's message, in an imported file", err: Object.assign(new SyntaxError("Unexpected token (3:4)"), { loc: { line: 3 }, path: "components/index.js" }),
      want: "components/index.js, line 3: Unexpected token" },
    { name: "the page's own code", err: new Error("Expected component `Foo` to be defined: you likely forgot to import it.\nMore"),
      want: "Expected component `Foo` to be defined: you likely forgot to import it" },
    { name: "anything thrown", err: "nope", want: "nope" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(reasonOf(c.err), c.want));
});

test("link", async (t) => {
  const cases = [
    { name: "a page beside", href: "./merge-queue.mdx", want: "/acme/site/blob/main/docs/merge-queue.mdx" },
    { name: "a page beside, at its anchor", href: "./branch-status.mdx#merging", want: "/acme/site/blob/main/docs/branch-status.mdx#user-content-merging" },
    { name: "an anchor of the page", href: "#scope", want: "#user-content-scope" },
    { name: "an anchor already prefixed", href: "#user-content-scope", want: "#user-content-scope" },
    { name: "a directory", href: "../web/", want: "/acme/site/tree/main/web" },
    { name: "the root", href: "..", want: "/acme/site/tree/main/" },
    { name: "from the root, without its query", href: "/README.md?plain=1", want: "/acme/site/blob/main/README.md" },
    { name: "an escaped path", href: "./a%20b.mdx", want: "/acme/site/blob/main/docs/a b.mdx" },
    { name: "a web address", href: " https://example.com/x ", want: "https://example.com/x" },
    { name: "a mail address", href: "mailto:a@example.com", want: "mailto:a@example.com" },
    { name: "a host alone", href: "//example.com/x", want: "https://example.com/x" },
    { name: "a third slash starts a path, not a host", href: "///README.md", want: "/acme/site/blob/main/README.md" },
    { name: "script", href: "javascript:alert(1)", want: null },
    { name: "data", href: "data:text/html,x", want: null },
    { name: "above the root", href: "../../x.md", want: null },
    { name: "nothing", href: "", want: null },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(link(c.href, "docs/page.mdx", links), c.want));
});

test("link, of an issue's description", async (t) => {
  const consoleURL = "https://console.example";
  const cases = [
    { name: "an issue beside", href: "ACME-4", want: consoleURL + "/acme/issues/ACME-4" },
    { name: "the issues, with a query", href: "../issues?status=todo#list", want: consoleURL + "/acme/issues?status=todo#user-content-list" },
    { name: "a question mark in the fragment is no query", href: "ACME-4#plan?x", want: consoleURL + "/acme/issues/ACME-4#user-content-plan%3Fx" },
    { name: "a repository of the organization", href: "../site/tree/main/docs/", want: consoleURL + "/acme/site/tree/main/docs" },
    { name: "from the root, as it is written", href: "/beta/issues/", want: consoleURL + "/beta/issues/" },
    { name: "an escaped slash stays in its segment", href: "/%2F%2Fexample.com", want: consoleURL + "/%2F%2Fexample.com" },
    { name: "a third slash starts a path, not a host", href: "///example.com", want: consoleURL + "///example.com" },
    { name: "an anchor of the description", href: "#plan", want: "#user-content-plan" },
    { name: "a web address", href: "https://example.com/x", want: "https://example.com/x" },
    { name: "a host alone", href: "//example.com/x", want: "https://example.com/x" },
    { name: "above the organization", href: "../../x", want: null },
    { name: "script", href: "javascript:alert(1)", want: null },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(link(c.href, "issues/ACME-1", organizationLinks("acme", consoleURL)), c.want));
});

test("image", async (t) => {
  const png = "data:image/png;base64,iVBORw0KGgo=";
  const cases = [
    { name: "a file beside", src: "./logo.png", want: "https://api.test/raw?path=docs/logo.png" },
    { name: "a file from the root", src: "/img/a.svg", want: "https://api.test/raw?path=img/a.svg" },
    { name: "an inline PNG", src: png, want: png },
    { name: "an inline SVG", src: "data:image/svg+xml;base64,PHN2Zz4=", want: null },
    { name: "a web address", src: "https://example.com/a.png", want: "https://example.com/a.png" },
    { name: "a host alone", src: "//example.com/a.png", want: "https://example.com/a.png" },
    { name: "a third slash starts a path, not a host", src: "///img/a.svg", want: "https://api.test/raw?path=img/a.svg" },
    { name: "another scheme", src: "file:///etc/passwd", want: null },
    { name: "the root", src: "..", want: null },
    { name: "nothing", src: " ", want: null },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(image(c.src, "docs/page.mdx", links), c.want));
  await t.test("a file, in an issue's description, which has none", () => assert.equal(image("./logo.png", "issues/ACME-1", organizationLinks("acme", "https://console.example")), null));
  await t.test("a web address, in an issue's description", () =>
    assert.equal(image("https://example.com/a.png", "issues/ACME-1", organizationLinks("acme", "https://console.example")), "https://example.com/a.png"));
});

// element is an element of a page's HTML, as rewrite reads and changes it: its name and its attributes, and whether
// it was removed.
class element {
  constructor(localName, attributes = {}) {
    this.localName = localName;
    this.attrs = new Map(Object.entries(attributes));
    this.removed = false;
    this.classList = { remove: (name) => this.attrs.has("class") && this.attrs.set("class", this.attrs.get("class").split(" ").filter((c) => c !== name).join(" ")) };
  }
  get attributes() { return [...this.attrs].map(([name, value]) => ({ name, value })); }
  hasAttribute(name) { return this.attrs.has(name); }
  getAttribute(name) { return this.attrs.get(name) ?? null; }
  setAttribute(name, value) { this.attrs.set(name, value); }
  removeAttribute(name) { this.attrs.delete(name); }
  remove() { this.removed = true; }
}

test("rewrite", async (t) => {
  const cases = [
    { name: "a heading's id", tag: "h2", attrs: { id: "the-screen" }, want: { id: "user-content-the-screen" } },
    { name: "an id already prefixed", tag: "h2", attrs: { id: "user-content-x" }, want: { id: "user-content-x" } },
    { name: "a list of ids", tag: "svg", attrs: { "aria-labelledby": "title desc" }, want: { "aria-labelledby": "user-content-title user-content-desc" } },
    { name: "a fill from a gradient", tag: "path", attrs: { fill: "url(#grad)" }, want: { fill: "url(#user-content-grad)" } },
    { name: "a marker, quoted", tag: "path", attrs: { "marker-end": "url('#arrow')" }, want: { "marker-end": "url('#user-content-arrow')" } },
    { name: "a link beside", tag: "a", attrs: { href: "./merge-queue.mdx" }, want: { href: "/acme/site/blob/main/docs/merge-queue.mdx" } },
    { name: "a script link", tag: "a", attrs: { href: "javascript:alert(1)" }, want: {} },
    { name: "an SVG use of a part of the page", tag: "use", attrs: { href: "#icon" }, want: { href: "#user-content-icon" } },
    { name: "an SVG use of another file", tag: "use", attrs: { "xlink:href": "https://example.com/s.svg#a" }, want: {} },
    { name: "an SVG image", tag: "image", attrs: { href: "./logo.png" }, want: { href: "https://api.test/raw?path=docs/logo.png" } },
    { name: "an image beside, without its srcset", tag: "img", attrs: { src: "./logo.png", srcset: "big.png 2x" }, want: { src: "https://api.test/raw?path=docs/logo.png" } },
    { name: "an image of another scheme", tag: "img", attrs: { src: "file:///etc/passwd" }, want: null },
    { name: "a checkbox", tag: "input", attrs: { type: "checkbox" }, want: { type: "checkbox", disabled: "" } },
    { name: "a text input", tag: "input", attrs: { type: "text" }, want: null },
    { name: "a mention", tag: "span", attrs: { class: "tag mention" }, want: { class: "tag" } },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const el = new element(c.tag, c.attrs);
      rewrite(el, "docs/page.mdx", links);
      assert.deepEqual(el.removed ? null : Object.fromEntries(el.attrs), c.want);
    });
  }
});

test("sentence", async (t) => {
  const cases = [
    { name: "at a line", reason: "line 7: Expected a closing tag", want: "Line 7: Expected a closing tag." },
    { name: "in an imported file", reason: "components/index.js, line 3: Unexpected token", want: "components/index.js, line 3: Unexpected token." },
    { name: "in a file at the root", reason: "index.js, line 3: Unexpected token", want: "index.js, line 3: Unexpected token." },
    { name: "a file that can't be read", reason: "docs/a.mdx can't be read: it is over 1 MiB", want: "docs/a.mdx can't be read: it is over 1 MiB." },
    { name: "a word alone", reason: "timeout", want: "Timeout." },
    { name: "already a sentence", reason: "It is too long.", want: "It is too long." },
    { name: "a question", reason: "line 2: Did you mean Card?", want: "Line 2: Did you mean Card?" },
    { name: "an exclamation", reason: "No!", want: "No!" },
    { name: "a colon", reason: "it failed:", want: "It failed." },
    { name: "a colon alone", reason: ":", want: "It failed." },
    { name: "nothing", reason: "", want: "It failed." },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(sentence(c.reason), c.want));
});

test("renderer", async (t) => {
  const request = { id: "page", source: "# Hi", path: "docs/page.mdx" };
  const options = { ...limits, readCount: 2, importLength: 1 << 20, htmlLength: 1 << 20 };

  await t.test("sends the page once the renderer is ready, and answers its document", async () => {
    const timers = fakeTimers(), r = fakeRenderer();
    const answer = renderer(r.start, request, () => assert.fail("no read"), options, timers);
    assert.deepEqual(r.posted, []);
    r.receive({ ready: true });
    assert.deepEqual(r.posted, [{ ...request, htmlLength: options.htmlLength }]);
    r.receive({ id: "page", html: "<p>Hi</p>", css: ".a{}", title: "Hi" });
    assert.deepEqual(await answer, { html: "<p>Hi</p>", css: ".a{}", title: "Hi" });
    assert.equal(r.stopped, true);
    assert.equal(timers.pendingCount(), 0);
  });

  await t.test("sends the page once, however often the renderer says it is ready", async () => {
    const timers = fakeTimers(), r = fakeRenderer();
    const answer = renderer(r.start, request, () => assert.fail("no read"), options, timers);
    r.receive({ ready: true });
    r.receive({ ready: true });
    r.receive({ ready: true });
    assert.equal(r.posted.length, 1);
    assert.equal(timers.pendingCount(), 1, "the quiet clock runs once, from the first ready");
    timers.fire(options.quietTimeoutMs);
    assert.deepEqual(await answer, { error: "it took too long to render" });
  });

  await t.test("answers the files the page reads, and stops the clock while they are read", async () => {
    const timers = fakeTimers(), r = fakeRenderer();
    let readDone;
    const answer = renderer(r.start, request, (path, as) => new Promise((done) => { readDone = () => done({ text: path + " as " + as }); }), options, timers);
    r.receive({ ready: true });
    r.receive({ read: "docs/a.js", as: "text", readID: 1 });
    assert.equal(timers.pendingCount(), 1, "only the read's own clock runs");
    assert.throws(() => timers.fire(options.quietTimeoutMs));
    readDone();
    await settled();
    assert.deepEqual(r.posted[1], { readID: 1, text: "docs/a.js as text" });
    assert.equal(timers.pendingCount(), 1);
    r.receive({ id: "page", error: "line 1: no" });
    assert.deepEqual(await answer, { error: "line 1: no" });
  });

  await t.test("passes on why a file can't be read", async () => {
    const timers = fakeTimers(), r = fakeRenderer();
    renderer(r.start, request, async () => { throw new Error("not found"); }, options, timers);
    r.receive({ ready: true });
    r.receive({ read: "docs/gone.js", readID: 7 });
    await settled();
    assert.deepEqual(r.posted[1], { readID: 7, error: "not found" });
  });

  await t.test("says a file couldn't be read when its read answers nothing, and goes on", async () => {
    const timers = fakeTimers(), r = fakeRenderer();
    const answer = renderer(r.start, request, async () => undefined, options, timers);
    r.receive({ ready: true });
    r.receive({ read: "docs/a.js", readID: 3 });
    await settled();
    assert.deepEqual(r.posted[1], { readID: 3, error: "docs/a.js couldn't be read" });
    timers.fire(options.quietTimeoutMs);
    assert.deepEqual(await answer, { error: "it took too long to render" });
  });

  const failures = [
    { name: "a renderer that doesn't load", act: (r, timers) => timers.fire(options.loadTimeoutMs), want: "the renderer couldn't be loaded" },
    { name: "a page that never finishes", act: (r, timers) => { r.receive({ ready: true }); timers.fire(options.quietTimeoutMs); }, want: "it took too long to render" },
    { name: "a worker that fails", act: (r) => r.receive({ failed: "Failed to fetch dynamically imported module" }), want: "Failed to fetch dynamically imported module" },
    { name: "a page that reads too many files", act: async (r) => {
      r.receive({ ready: true });
      for (let readID = 1; readID <= 3; readID++) r.receive({ read: "f" + readID + ".js", readID });
    }, want: "it imports more than 2 files" },
    { name: "a page whose imports are too long together", read: async () => ({ text: "x".repeat(600 << 10) }), act: async (r) => {
      r.receive({ ready: true });
      r.receive({ read: "docs/a.js", readID: 1 });
      await settled();
      r.receive({ read: "docs/b.js", readID: 2 });
    }, want: "its imports are more than 1 MiB together" },
    { name: "a page that renders too much", act: (r) => { r.receive({ ready: true }); r.receive({ id: "page", html: "x".repeat(1 << 20), css: "y" }); }, want: "it renders to more than 1 MiB" },
    { name: "a read that never ends", read: () => new Promise(() => {}), act: (r, timers) => {
      r.receive({ ready: true });
      r.receive({ read: "docs/a.js", readID: 1 });
      timers.fire(options.readTimeoutMs);
    }, want: "docs/a.js took too long to read" },
  ];
  for (const c of failures) {
    await t.test(c.name, async () => {
      const timers = fakeTimers(), r = fakeRenderer();
      const answer = renderer(r.start, request, c.read ?? (async () => ({ text: "" })), options, timers);
      await c.act(r, timers);
      assert.deepEqual(await answer, { error: c.want });
      assert.equal(r.stopped, true);
      assert.equal(timers.pendingCount(), 0, "no clock runs on");
      r.receive({ id: "page", html: "late" });
      assert.deepEqual(await answer, { error: c.want }, "a later word changes nothing");
    });
  }
});

// tabsDocument is a rendered document with Tabs of two tabs, as frames/starlight.js draws them, the first selected:
// its tabs, by their ids, and its panels, by theirs.
function tabsDocument() {
  const ids = new Map(), tabs = [], panels = [];
  const doc = { getElementById: (id) => ids.get(id) ?? null };
  const bar = { children: tabs };
  for (const i of [0, 1]) {
    const attrs = new Map([["aria-selected", String(i === 0)], ["aria-controls", "user-content-tab-panel-1-" + i]]);
    const tab = { ownerDocument: doc, parentElement: bar, getAttribute: (n) => attrs.get(n) ?? null, setAttribute: (n, v) => attrs.set(n, v) };
    tab.closest = (selector) => (selector === '[role="tab"]' ? tab : null);
    const panel = { hidden: i !== 0 };
    ids.set("user-content-tab-panel-1-" + i, panel);
    tabs.push(tab);
    panels.push(panel);
  }
  return { tabs, panels };
}

test("selectTab", async (t) => {
  const event = (target, type = "click", key = undefined) => ({ target, type, key, prevented: false, preventDefault() { this.prevented = true; } });
  const selected = ({ tabs, panels }) => [tabs.map((tab) => tab.getAttribute("aria-selected")), panels.map((panel) => panel.hidden)];
  await t.test("a click on a tab selects it and shows its panel", () => {
    const doc = tabsDocument(), e = event(doc.tabs[1]);
    assert.equal(selectTab(e), true);
    assert.equal(e.prevented, true);
    assert.deepEqual(selected(doc), [["false", "true"], [true, false]]);
  });
  await t.test("Enter and Space select a tab", () => {
    for (const key of ["Enter", " "]) {
      const doc = tabsDocument();
      assert.equal(selectTab(event(doc.tabs[1], "keydown", key)), true);
      assert.deepEqual(selected(doc), [["false", "true"], [true, false]]);
    }
  });
  await t.test("another key does nothing", () => {
    const doc = tabsDocument();
    assert.equal(selectTab(event(doc.tabs[1], "keydown", "a")), false);
    assert.deepEqual(selected(doc), [["true", "false"], [false, true]]);
  });
  await t.test("a click elsewhere does nothing", () => assert.equal(selectTab(event({ closest: () => null })), false));
});
