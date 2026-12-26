// Tests of an issue's files in the Console (lib/issuefiles.js): the Files card and what each viewer may do from it, the
// question that comes with a file and what is sent once it is answered, and the files a text takes from a paste or a
// drop. Run with `node --test web/console/tests/`.
import assert from "node:assert/strict";
import { test } from "node:test";

// Element is as much of a DOM element as the card, its menus (lib/menu.js) and its dialogs (lib/dialog.js) use.
class Element {
  constructor(tagName) {
    Object.assign(this, { tagName: tagName.toUpperCase(), className: "", innerHTML: "", textContent: "", children: [], attributes: new Map(), listeners: {},
      dataset: {}, style: { setProperty() {} } });
    this.classList = { add() {}, remove() {}, toggle() {}, contains: () => false };
  }
  get firstChild() { return this.children[0]; }
  replaceWith(el) { this.parent.children[this.parent.children.indexOf(this)] = el; }
  // A select answers its first option's value until one is picked.
  get value() { return this.picked ?? this.children[0]?.getAttribute("value") ?? ""; }
  set value(v) { this.picked = v; }
  setAttribute(k, v) { this.attributes.set(k, String(v)); }
  getAttribute(k) { return this.attributes.get(k) ?? null; }
  addEventListener(type, fn) { (this.listeners[type] ??= []).push(fn); }
  dispatchEvent(e) { for (const fn of this.listeners[e.type] || []) fn(e); }
  append(...children) { for (const c of children) { if (c instanceof Element) c.parent = this; this.children.push(c); } }
  replaceChildren(...children) { this.children = []; this.append(...children); }
  remove() { if (this.parent) this.parent.children = this.parent.children.filter((c) => c !== this); }
  contains(el) { return all(this).includes(el); }
  querySelectorAll() { return []; }
  querySelector(tag) { return all(this).find((x) => x !== this && x.tagName === tag.toUpperCase()) || null; }
  getBoundingClientRect() { return { top: 0, bottom: 0, left: 0, right: 0 }; }
  showModal() {}
  close() { this.dispatchEvent({ type: "close" }); }
  focus() {}
}
// all are an element and every element under it, textOf what it says, in order.
const all = (el) => (el instanceof Element ? [el, ...el.children.flatMap(all)] : []);
const textOf = (el) => (el instanceof Element ? el.textContent + el.children.map(textOf).join("") : String(el));
const byClass = (el, name) => all(el).filter((x) => x.className.split(" ").includes(name));
const buttonNamed = (el, word) => all(el).find((x) => x.tagName === "BUTTON" && (textOf(x) === word || x.getAttribute("aria-label") === word));
const click = (el) => el.dispatchEvent({ type: "click" });

const body = new Element("body");
globalThis.document = { getElementById: () => null, createElement: (tag) => new Element(tag), createElementNS: (_, tag) => new Element(tag),
  addEventListener() {}, removeEventListener() {}, querySelector: () => null, querySelectorAll: () => [], documentElement: new Element("html"), body };
globalThis.window = globalThis;
globalThis.location = { href: "http://console.test/acme/issues/ACME-2", origin: "http://console.test", pathname: "/acme/issues/ACME-2", search: "", hash: "" };
globalThis.matchMedia = () => ({ matches: false, addEventListener() {} });
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.addEventListener = () => {};
// lib/router.js reports page views every 30 seconds, and the timer would keep this test running.
globalThis.setInterval = () => 0;

let calls = []; // the REST API's calls that change something: their methods, paths, bodies and If-Match
let answers = {}; // what the API answers a call, by its method and path: a value, or a problem with its status
globalThis.fetch = async (url, { method = "GET", body: sent, headers = {} } = {}) => {
  const { pathname, search } = new URL(url, "http://console.test");
  if (method !== "GET") calls.push([method, pathname + search, sent instanceof Blob ? await sent.text() : sent && JSON.parse(sent), headers["If-Match"]].filter((x) => x !== undefined));
  const answer = answers[method + " " + pathname + search] ?? answers[method + " " + pathname];
  const status = answer?.status || (answer === undefined ? 404 : 200);
  return { status, ok: status < 400, statusText: "Not Found", headers: { get: () => null }, json: async () => answer };
};
const { config } = await import("../public/assets/lib/state.js");
config.restURL = "/api";
const { addFiles, fileMarkdown, filesCard, takeFiles } = await import("../public/assets/lib/issuefiles.js");

const org = { id: "o1", slug: "acme", name: "Acme" };
const issue = { id: "i2", identifier: "ACME-2", number: 2, repository: { id: "r1", slug: "website" } };
const repositories = (visibility) => [{ id: "r1", slug: "website", visibility }];
const file = (changes = {}) => ({ id: "a1", title: "crash.log", kind: "file", head: 1, mediaType: "text/plain", size: 2048, openToReaders: false, readable: true, manageable: true,
  attachedBy: { id: "u1", displayName: "Alice" }, attachedAt: new Date().toISOString(), version: 3, ...changes });
const page = (permissions, visibility = "private") => {
  const refreshed = [];
  return { org, issue, choices: { repositories: repositories(visibility) }, can: (p) => permissions.includes(p), path: "/orgs/acme/issues/2", refreshed,
    refresh: (message) => refreshed.push(message || ""), fail: (err) => { throw err; } };
};
const settled = () => new Promise((resolve) => setTimeout(resolve, 5));
const reader = ["issues.read"], writer = ["issues.read", "issues.write"];
const api = "/api/v1/orgs/acme/issues/2";
const readable = (visibility) => ({ ["GET " + api]: issue, "GET /api/v1/orgs/acme/repos": { repositories: repositories(visibility) } });
// pick checks the answer of the dialog's question, and submit sends its form.
const pick = (dialog, value) => { all(dialog).find((x) => x.tagName === "INPUT" && x.getAttribute("value") === value).checked = true; };
const submit = (dialog) => Promise.all((all(dialog).find((x) => x.tagName === "FORM").listeners.submit).map((fn) => fn({ preventDefault() {} })));

test("the Files card shows each file, who may open it and what the viewer may do", async (t) => {
  const closed = "Its own access", open = "Everyone who reads this issue";
  const cases = [
    { name: "a writer's own closed log", permissions: writer, file: file(), says: "Text · 2.0 KiB · Alice, just now", access: closed, opens: true, menu: ["Download", "Remove from issue"] },
    { name: "a writer's own open picture", permissions: writer, file: file({ title: "a.png", mediaType: "image/png", openToReaders: true }), says: "Picture · 2.0 KiB · Alice, just now",
      access: open, picture: true, menu: ["Download", "Close to readers", "Remove from issue"] },
    { name: "someone else's closed picture, for a writer", permissions: writer, file: file({ mediaType: "image/png", readable: false, manageable: false }), says: "Picture · 2.0 KiB · Alice, just now",
      access: closed, unlinked: true, menu: ["Remove from issue"] },
    { name: "someone else's open file, for a reader", permissions: reader, file: file({ mediaType: "application/octet-stream", openToReaders: true, manageable: false }), says: "File · 2.0 KiB · Alice, just now",
      access: open, menu: ["Download"] },
    { name: "a closed file, for a reader", permissions: reader, file: file({ readable: false, manageable: false }), says: "Text · 2.0 KiB · Alice, just now", access: closed, unlinked: true, menu: null },
    { name: "a report whose sender is gone", permissions: reader, file: file({ kind: "report", mediaType: "text/markdown", openToReaders: true, manageable: false, attachedBy: undefined }),
      says: "Report · 2.0 KiB · added just now", access: open, menu: ["Download"] },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const card = filesCard(page(c.permissions), [c.file]);
      const [row] = byClass(card, "file-row");
      const [name] = byClass(row, "file-row-name");
      assert.equal(textOf(byClass(card, "card-meta")[0]), "1 file");
      assert.equal(textOf(name), c.file.title);
      assert.equal(name.getAttribute("href"), c.unlinked ? null : "/acme/artifacts/a1");
      assert.equal(textOf(byClass(row, "file-row-meta")[0]), c.says);
      assert.equal(textOf(byClass(row, "tag")[0]), c.access);
      assert.equal(all(row).find((x) => x.tagName === "IMG")?.getAttribute("src"), c.picture ? "http://console.test/api/v1/orgs/acme/artifacts/a1/versions/1/raw" : undefined);
      assert.equal(!!buttonNamed(row, "Open to readers"), !!c.opens);
      const more = buttonNamed(row, "More for " + c.file.title);
      assert.equal(!!more, !!c.menu);
      if (!more) return;
      click(more);
      assert.deepEqual(byClass(body.children.at(-1), "menu-item").map(textOf), c.menu);
      click(more);
    });
  }
  await t.test("with no file, a writer adds one and a reader sees no card", () => {
    assert.equal(filesCard(page(reader), []), null);
    const card = filesCard(page(writer), []);
    assert.ok(buttonNamed(card, "Add files"));
    assert.equal(byClass(card, "card-note").length, 1);
  });
});

test("a file's row changes it from the version it shows", async (t) => {
  const place = api + "/artifacts/a1";
  const cases = [
    { name: "closes it", item: "Close to readers", call: ["PATCH", place, { openToReaders: false }, '"3"'] },
    { name: "takes it off", item: "Remove from issue", call: ["DELETE", place, '"3"'] },
    { name: "one someone changed meanwhile", item: "Remove from issue", status: 412, call: ["DELETE", place, '"3"'], notice: "Someone changed crash.log meanwhile: here it is as they left it." },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      calls = [];
      answers = { ["PATCH " + place]: {}, ["DELETE " + place]: { status: c.status || 204 } };
      const p = page(writer);
      click(buttonNamed(filesCard(p, [file({ openToReaders: true })]), "More for crash.log"));
      click(buttonNamed(body.children.at(-1), c.item));
      await settled();
      assert.deepEqual(calls, [c.call]);
      assert.deepEqual(p.refreshed, [c.notice || ""]);
    });
  }
  for (const [visibility, says] of [["private", "Whoever may read the issues of website opens it from then on."], ["public", "website is publicAnyone will open it, signed in or not."]]) {
    await t.test("opens it once the viewer agreed, on an issue of a " + visibility + " repository", async () => {
      calls = [];
      answers = { ["PATCH " + place]: {} };
      const p = page(writer, visibility);
      click(buttonNamed(filesCard(p, [file()]), "Open to readers"));
      const dialog = body.children.at(-1);
      assert.ok(textOf(dialog).includes(says), textOf(dialog));
      assert.deepEqual(calls, []);
      await submit(dialog);
      assert.deepEqual(calls, [["PATCH", place, { openToReaders: true }, '"3"']]);
      assert.equal(p.refreshed.length, 1);
    });
  }
});

const png = new File(["png"], "a.png"), log = new File(["log"], "b.log");
const added = (name, id) => file({ id, title: name });

test("files are added once the viewer says who may open them", async (t) => {
  const cases = [
    { name: "one, private", visibility: "private", files: [png], says: ["Add 1 file to ACME-2", "Who may open it?", "Whoever may read the issues of website. They lose it when it leaves ACME-2.",
      "Everyone else who reads ACME-2 sees its name, and can’t open it."] },
    { name: "two, public", visibility: "public", files: [png, log], says: ["Add 2 files to ACME-2", "a.png and b.log", "Who may open them?", "website is public, so this is anyone on the internet, signed in or not.",
      "Other members who read ACME-2 see the files’ names, and can’t open them. Visitors see nothing."] },
  ];
  for (const c of cases) {
    for (const open of [true, false]) {
      await t.test(c.name + ", " + (open ? "open" : "closed"), async () => {
        calls = [];
        answers = { ...readable(c.visibility), ["POST " + api + "/files"]: added("x", "a9") };
        const adding = addFiles(org, 2, c.files);
        await settled();
        const dialog = body.children.at(-1);
        for (const words of c.says) assert.ok(textOf(dialog).includes(words), textOf(dialog));
        const radios = all(dialog).filter((x) => x.tagName === "INPUT");
        assert.deepEqual(radios.map((r) => [!!r.checked, r.required]), [[false, true], [false, true]], "neither answer is picked, and one must be");
        assert.deepEqual(calls, []);
        pick(dialog, String(open));
        await submit(dialog);
        assert.equal((await adding).length, c.files.length);
        assert.deepEqual(calls, c.files.map((f) => ["POST", api + "/files?name=" + f.name + "&openToReaders=" + open, f.name.slice(2)]));
        assert.equal(body.children.includes(dialog), false);
      });
    }
  }
  await t.test("one is refused, and the next try sends what is left", async () => {
    calls = [];
    const refused = { ...readable("private"), ["POST " + api + "/files?name=a.png&openToReaders=true"]: added("a.png", "a1"), ["POST " + api + "/files?name=b.log&openToReaders=true"]: { status: 413, detail: "it is too large" } };
    answers = refused;
    const adding = addFiles(org, 2, [png, log]);
    await settled();
    const dialog = body.children.at(-1);
    pick(dialog, "true");
    await submit(dialog);
    assert.ok(textOf(dialog).includes("b.log wasn’t added: it is too large"), textOf(dialog));
    assert.equal(body.children.includes(dialog), true);
    answers = { ...refused, ["POST " + api + "/files?name=b.log&openToReaders=true"]: added("b.log", "a2") };
    await submit(dialog);
    assert.deepEqual((await adding).map((a) => a.title), ["a.png", "b.log"]);
    assert.equal(calls.length, 3);
  });
  await t.test("cancel adds nothing", async () => {
    calls = [];
    answers = readable("private");
    const adding = addFiles(org, 2, [png]);
    await settled();
    click(buttonNamed(body.children.at(-1), "Cancel"));
    assert.deepEqual(await adding, []);
    assert.deepEqual(calls, []);
  });
});

test("an artifact that exists is found by a search, and only who manages it opens it", async (t) => {
  const noa = { id: "u2", displayName: "Noa", username: "noa" };
  const artifact = (id, title, changes = {}) => ({ id, title, owner: noa, audience: "private", publicAccess: "none", updatedAt: new Date().toISOString(), permissions: ["artifacts.read"], ...changes });
  const artifacts = [artifact("a1", "On it already"), artifact("a2", "Push design"), { id: "a3", title: "Only listed", owner: noa, permissions: ["artifacts.list"] }, artifact("a4", "Notes"),
    artifact("a5", "Costs", { summary: "What a push costs" }), ...["b1", "b2", "b3", "b4"].map((id) => artifact(id, "Report " + id))];
  const start = async (files, { visibility = "private", listed = artifacts, read = { permissions: ["artifacts.read", "artifacts.manage"] } } = {}) => {
    calls = [];
    answers = { ...readable(visibility), "GET /api/v1/orgs/acme/artifacts": { artifacts: listed }, "GET /api/v1/orgs/acme/artifacts/a2": read, ["POST " + api + "/artifacts"]: {} };
    const p = page(writer, visibility);
    click(buttonNamed(filesCard(p, files), "Add files"));
    click(buttonNamed(body.children.at(-1), "Existing artifact"));
    await settled();
    return { p, dialog: body.children.at(-1) };
  };
  const radios = (dialog, name) => all(dialog).filter((x) => x.tagName === "INPUT" && x.getAttribute("name") === name);
  const shown = (dialog) => radios(dialog, "artifactID").map((r) => r.getAttribute("value"));
  const type = (dialog, text) => {
    const input = all(dialog).find((x) => x.getAttribute("type") === "search");
    input.value = text;
    input.dispatchEvent({ type: "input" });
  };
  const choose = async (dialog, id) => {
    const radio = radios(dialog, "artifactID").find((r) => r.getAttribute("value") === id);
    radio.checked = true;
    radio.dispatchEvent({ type: "change" });
    await settled();
  };
  await t.test("the newest that match", async () => {
    const { dialog } = await start([file()]);
    assert.deepEqual(shown(dialog), ["a2", "a4", "a5", "b1", "b2"]);
    assert.ok(textOf(dialog).includes("Noa · just now"));
    assert.ok(textOf(dialog).includes("5 of 7 artifacts. Type to find another."), textOf(dialog));
    for (const [text, ids, says] of [["PUSH", ["a2", "a5"], "2 of 7 artifacts"], ["report b4", ["b4"], "1 of 7 artifacts"], ["nothing", [], "No artifact matches."]]) {
      type(dialog, text);
      assert.deepEqual(shown(dialog), ids);
      assert.ok(textOf(dialog).includes(says), textOf(dialog));
    }
  });
  await t.test("one the search hides is no longer chosen", async () => {
    const { dialog } = await start([file()]);
    await choose(dialog, "a2");
    type(dialog, "push");
    assert.equal(radios(dialog, "artifactID")[0].checked, true);
    assert.equal(radios(dialog, "openToReaders").length, 2);
    type(dialog, "notes");
    assert.equal(radios(dialog, "openToReaders").length, 0);
  });
  for (const [name, permissions, open] of [["who manages it", ["artifacts.read", "artifacts.manage"], true], ["who only reads it", ["artifacts.read"], false]]) {
    await t.test(name, async () => {
      const { p, dialog } = await start([file()], { read: { permissions } });
      assert.equal(radios(dialog, "openToReaders").length, 0, "the question waits for an artifact");
      await choose(dialog, "a2");
      assert.equal(!radios(dialog, "openToReaders")[0].disabled, open);
      assert.equal(textOf(dialog).includes("Noa (@noa), who owns it, can open it to more people."), !open);
      pick(dialog, String(open));
      await submit(dialog);
      assert.deepEqual(calls, [["POST", api + "/artifacts", { artifactID: "a2", openToReaders: open }]]);
      assert.equal(p.refreshed.length, 1);
    });
  }
  const website = { id: "r1", slug: "website" };
  for (const [name, visibility, changes, says] of [
    ["private, on a private issue", "private", {}, "Everyone else who reads ACME-2 sees its name, and can’t open it."],
    ["private, on a public issue", "public", {}, "Other members who read ACME-2 see its name, and can’t open it. Visitors see nothing."],
    ["shared with the organization", "public", { audience: "organization" }, "Everyone in Acme can open it already. Visitors see nothing."],
    ["its repository's", "private", { audience: "repository", repository: website }, "Whoever reads website can open it already. Others see its name."],
    ["public", "public", { audience: "organization", repository: website, publicAccess: "view" }, "Anyone can open it already."]]) {
    await t.test("who may open one today: " + name, async () => {
      const { dialog } = await start([], { visibility, listed: [artifact("a2", "Push design", changes)] });
      await choose(dialog, "a2");
      assert.ok(textOf(dialog).includes(says), textOf(dialog));
    });
  }
  for (const [name, text] of [["none to choose", "nothing"], ["one the search hid", "notes"]]) {
    await t.test(name + " asks for an artifact", async () => {
      const { dialog } = await start([file()]);
      await choose(dialog, "a2");
      type(dialog, text);
      await submit(dialog);
      assert.ok(textOf(dialog).includes("Choose an artifact to add."), textOf(dialog));
      assert.deepEqual(calls, []);
    });
  }
  await t.test("one that can't be read says why, and isn't added", async () => {
    const { dialog } = await start([file()], { read: { status: 500, detail: "the database is down" } });
    await choose(dialog, "a2");
    assert.ok(textOf(dialog).includes("the database is down"), textOf(dialog));
    await submit(dialog);
    assert.ok(textOf(dialog).includes("Push design can’t be added before Cobranch has read it."), textOf(dialog));
    assert.deepEqual(calls, []);
    assert.equal(body.children.includes(dialog), true);
  });
  await t.test("with none left to add", async () => {
    const { dialog } = await start([file()], { listed: artifacts.slice(0, 1) });
    assert.ok(textOf(dialog).includes("There is no other artifact you can open."));
  });
});

test("a file in Markdown is a picture or a link", async (t) => {
  const cases = [
    { name: "a picture", file: file({ title: "a.png", mediaType: "image/png" }), want: "![a.png](http://console.test/api/v1/orgs/acme/artifacts/a1/versions/1/raw)" },
    { name: "a log", file: file(), want: "[crash.log](http://console.test/acme/artifacts/a1)" },
    { name: "a name with brackets", file: file({ title: "[a]\\.log" }), want: "[\\[a\\]\\\\.log](http://console.test/acme/artifacts/a1)" },
  ];
  for (const c of cases) await t.test(c.name, () => assert.equal(fileMarkdown(org, c.file), c.want));
});

test("a text takes the files pasted or dropped into it", async (t) => {
  const cases = [
    { name: "a pasted picture", type: "paste", data: { files: [png], types: ["Files"] }, takes: true },
    { name: "cells of a sheet, which bring a picture of themselves", type: "paste", data: { files: [png], types: ["text/plain", "Files"] } },
    { name: "pasted text", type: "paste", data: { files: [], types: ["text/plain"] } },
    { name: "a dropped file", type: "drop", data: { files: [png], types: ["Files"] }, takes: true },
    { name: "dropped text", type: "drop", data: { files: [], types: ["text/plain"] } },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      answers = { ...readable("private"), ["POST " + api + "/files"]: file({ title: "a.png", mediaType: "image/png" }) };
      const text = new Element("textarea");
      const written = [];
      Object.assign(text, { selectionStart: 3, selectionEnd: 5, setRangeText: (...args) => written.push(args) });
      takeFiles(text, org, 2, (err) => { throw err; });
      let kept = false;
      text.dispatchEvent({ type: c.type, clipboardData: c.data, dataTransfer: c.data, preventDefault: () => { kept = true; } });
      assert.equal(kept, !!c.takes);
      if (!c.takes) return;
      await settled();
      const dialog = body.children.at(-1);
      pick(dialog, "true");
      Object.assign(text, { selectionStart: 0, selectionEnd: 0 }); // As the page draws itself again.
      await submit(dialog);
      await settled();
      assert.deepEqual(written, [["![a.png](http://console.test/api/v1/orgs/acme/artifacts/a1/versions/1/raw)", 3, 5, "end"]]);
    });
  }
});
