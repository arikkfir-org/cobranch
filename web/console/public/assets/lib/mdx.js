// MDX pages, rendered in the browser (docs/cobranch/designs/mdx-pages.mdx): an .mdx file shows as its page, with the
// components it imports from its repository. The page's code runs in a renderer frame of its own, as Mermaid does
// (lib/diagrams.js): the frame is sandboxed with scripts alone, so it has no origin and holds no session, cookie or
// storage, and its Content Security Policy lets it load only the Console's files and the modules it makes, and call
// nowhere. In it, a worker compiles the page and asks the Console for each file the page imports, from the page's
// repository at the page's commit, which the page's viewer may read. It answers the page's HTML, its stylesheets
// and its title. The Console keeps only what a document may hold of that HTML, points its links and images where the
// Console reads them, as the API does for a Markdown file, and shows it in a document's frame, which runs nothing
// (lib/markdown.js renderedFrame). An issue's MDX description renders in the same frame, which only parses it and
// draws it with Cobranch's components, and runs none of it (renderDescription).
import { lengthReason, resolve } from "../frames/mdx-modules.js";
import { base } from "./state.js";

// assets is where the Console's files came from, under their release, which the renderer frame loads its script,
// the worker and their modules from.
const assets = new URL("../", import.meta.url);

// limits bound what a page may take: readCount files it imports, importLength characters of them together,
// htmlLength characters of HTML and stylesheets it renders to, which the Console's own thread cleans, and
// quietTimeoutMs of work between two words from the renderer.
// A renderer that doesn't say it is ready within loadTimeoutMs has failed to load, and a file that isn't read within
// readTimeoutMs stops the page.
export const limits = { readCount: 200, importLength: 10 << 20, htmlLength: 5 << 20, quietTimeoutMs: 20000, loadTimeoutMs: 30000, readTimeoutMs: 30000 };

// renderer renders a page in a renderer that start(receive) starts, as lib/diagrams.js's drawer does: a renderer has
// post(message) and stop(), and hands each message of its frame to receive. Once the renderer is ready, it gets
// request, the page's source and path, with htmlLength, so that the worker sends no page that is too long. It asks for
// the files the page imports, which read(path, as) answers: { text }, { url } with as "url", or { error }. It answers
// the page's { html, css, title }, or { error }, why it can't be shown. Its work stops at the first answer, and the
// renderer with it. A renderer that says it is ready again gets nothing more. The clock stops while a read is pending,
// so only the renderer's own work counts against quietTimeoutMs, and each read has readTimeoutMs of its own.
export function renderer(start, request, read, { readCount, importLength, htmlLength, quietTimeoutMs, loadTimeoutMs, readTimeoutMs } = limits, timers = globalThis) {
  return new Promise((done) => {
    let frame = null, timeoutID, finished = false, requested = false, readsMade = 0, readsPending = 0, importedLength = 0;
    const readTimeoutIDs = new Set();
    const finish = (answer) => {
      if (finished) return;
      finished = true;
      timers.clearTimeout(timeoutID);
      readTimeoutIDs.forEach((id) => timers.clearTimeout(id));
      if (frame) frame.stop();
      done(answer);
    };
    const wait = (ms, error) => {
      timers.clearTimeout(timeoutID);
      timeoutID = timers.setTimeout(() => finish({ error }), ms);
    };
    const answerRead = async (message) => {
      if (++readsMade > readCount) return finish({ error: "it imports more than " + readCount + " files" });
      timers.clearTimeout(timeoutID);
      readsPending++;
      const readTimeoutID = timers.setTimeout(() => finish({ error: message.read + " took too long to read" }), readTimeoutMs);
      readTimeoutIDs.add(readTimeoutID);
      let answer;
      try {
        answer = await read(message.read, message.as);
      } catch (err) {
        answer = { error: String((err && err.message) || err) };
      }
      if (!answer || typeof answer !== "object") answer = { error: message.read + " couldn't be read" };
      timers.clearTimeout(readTimeoutID);
      readTimeoutIDs.delete(readTimeoutID);
      if (finished) return;
      if (typeof answer.text === "string" && (importedLength += answer.text.length) > importLength) {
        return finish({ error: "its imports are more than " + (importLength >> 20) + " MiB together" });
      }
      if (--readsPending === 0) wait(quietTimeoutMs, "it took too long to render");
      frame.post({ readID: message.readID, ...answer });
    };
    frame = start((message) => {
      if (finished || !message || typeof message !== "object") return;
      if (message.ready) {
        if (requested) return;
        requested = true;
        wait(quietTimeoutMs, "it took too long to render");
        frame.post({ ...request, htmlLength });
      } else if (typeof message.read === "string") {
        answerRead(message);
      } else if (typeof message.html === "string") {
        const css = String(message.css ?? "");
        finish(message.html.length + css.length > htmlLength ? { error: lengthReason(htmlLength) }
          : { html: message.html, css, title: String(message.title ?? "") });
      } else if (typeof message.error === "string" || typeof message.failed === "string") {
        finish({ error: message.error ?? message.failed });
      }
    });
    wait(loadTimeoutMs, "the renderer couldn't be loaded");
  });
}

// startFrame starts a renderer frame: sandboxed with scripts alone, so its origin is no one's, under a policy that
// loads script from the Console's files and the modules its worker makes, starts that worker, and does nothing else.
// It draws nothing, so it is hidden. Its script is in frames/, which the shell doesn't list, so a page loads it, and
// MDX and React with it, only once a page asks.
function startFrame(receive) {
  const policy = `default-src 'none'; script-src ${assets.href} blob:; worker-src blob:`;
  const frame = document.createElement("iframe");
  frame.hidden = true;
  frame.setAttribute("sandbox", "allow-scripts");
  frame.setAttribute("aria-hidden", "true");
  frame.tabIndex = -1;
  frame.srcdoc = '<!doctype html><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="' + policy + '">' +
    '<script type="module" src="' + new URL("frames/mdx.js", assets).href + '"></script>';
  const listen = (e) => { if (e.source === frame.contentWindow && e.data && typeof e.data === "object") receive(e.data); };
  addEventListener("message", listen);
  document.body.append(frame);
  return {
    post: (message) => frame.contentWindow.postMessage(message, "*"),
    stop: () => { removeEventListener("message", listen); frame.remove(); },
  };
}

// idPrefix starts every id and name of a page's HTML, as the API's for a Markdown file's (internal/adapters/markdown),
// so that no page clobbers its frame's own and an anchor finds its heading the same way.
const idPrefix = "user-content-";

// decoded is s with its percent-escapes decoded, or s as written when it has none that decode.
const decoded = (s) => {
  try {
    return decodeURIComponent(s);
  } catch {
    return s;
  }
};

// anchor is the id a fragment of a link names in a page's HTML: with idPrefix, escaped for a URL.
const anchor = (fragment) => {
  const id = decoded(fragment);
  return encodeURIComponent(id.startsWith(idPrefix) ? id : idPrefix + id);
};

// scheme is the scheme an address starts with, in lower case, or "" for a relative one.
const scheme = (address) => (/^([a-z][a-z0-9+.-]*):/i.exec(address)?.[1] ?? "").toLowerCase();

// namesHost is whether address names a host alone, after two slashes, as Go's url.Parse reads it: a third slash starts
// a path instead.
const namesHost = (address) => /^\/\/[^/?#]/.test(address);

// link is where href, a link of the page at path, points, as the API points a Markdown file's (internal/adapters/
// markdown link): a web or mail address as it is, at https when it names a host alone; an anchor of the page with
// idPrefix; a path in the repository, relative to the page or from the root, at the Console's page of it (links.blob,
// or links.tree for a directory, whose path ends in a slash). An organization's document, such as an issue's
// description, has no repository: a path, with its query, is a page of the Console instead (links.page), from the
// root as it is written, or else relative to the document. It is null for anything else.
export function link(href, path, links) {
  const address = href.trim();
  if (namesHost(address)) return "https:" + address;
  if (scheme(address)) return ["http", "https", "mailto"].includes(scheme(address)) ? address : null;
  const hash = address.indexOf("#"), fragment = hash < 0 ? "" : address.slice(hash + 1), anchored = fragment ? "#" + anchor(fragment) : "";
  const pathAndQuery = hash < 0 ? address : address.slice(0, hash), query = /\?.*$/.exec(pathAndQuery)?.[0] ?? "", filePath = pathAndQuery.replace(/\?.*$/, "");
  if (filePath === "") return anchored || null;
  const p = resolve(path, decoded(filePath));
  if (p === null) return null;
  if (links.page) return links.page(filePath.startsWith("/") ? filePath.slice(1).split("/").map(decoded) : p.split("/"), filePath.startsWith("/")) + query + anchored;
  return (p === "" || filePath.endsWith("/") ? links.tree(p) : links.blob(p)) + anchored;
}

// image is where src, an image of the page at path, loads from, as the API takes a Markdown file's (internal/adapters/
// markdown image): an inline PNG, JPEG, GIF or WebP as it is, an image from a web address as it is, at https when it
// names a host alone, and a file of the repository from the API's raw bytes (links.raw), which an organization's
// document has none of. It is null for anything else.
export function image(src, path, links) {
  const address = src.trim();
  if (!address) return null;
  if (scheme(address) === "data") return /^data:image\/(png|jpeg|gif|webp);base64,/i.test(address) ? address : null;
  if (namesHost(address)) return "https:" + address;
  if (scheme(address)) return ["http", "https"].includes(scheme(address)) ? address : null;
  const p = resolve(path, decoded(address.replace(/[?#].*$/, "")));
  return p && links.raw ? links.raw(p) : null;
}

// prefixed is value, a list of ids separated by spaces, with idPrefix before each.
const prefixed = (value) => value.split(/\s+/).filter(Boolean).map((id) => (id.startsWith(idPrefix) ? id : idPrefix + id)).join(" ");

// idLists are the attributes that name other elements by their ids.
const idLists = ["id", "name", "for", "aria-labelledby", "aria-describedby", "aria-controls"];

// rewrite makes el, an element of a page's HTML, one a document may hold, as the API does with a Markdown file's
// (internal/adapters/markdown element): its ids prefixed, and each reference to one (#id, url(#id)) with them; its
// links and images pointed where the Console reads them; an element's other links, such as an SVG use's, kept only
// to a part of the page; only disabled checkboxes of its inputs; and no mention, which a page can't make.
export function rewrite(el, path, links) {
  for (const name of idLists) if (el.hasAttribute(name)) el.setAttribute(name, prefixed(el.getAttribute(name)));
  for (const { name, value } of [...el.attributes]) {
    const named = value.replace(/url\((\s*['"]?)#(?!user-content-)/g, "url($1#" + idPrefix);
    if (named !== value) el.setAttribute(name, named);
  }
  el.removeAttribute("srcset");
  el.classList.remove("mention");
  for (const name of ["href", "xlink:href"]) {
    if (!el.hasAttribute(name)) continue;
    const value = el.getAttribute(name).trim();
    const to = el.localName === "a" ? link(value, path, links) : el.localName === "image" ? image(value, path, links)
      : value.startsWith("#") ? "#" + anchor(value.slice(1)) : null;
    if (to === null) el.removeAttribute(name);
    else el.setAttribute(name, to);
  }
  if (el.localName === "img") {
    const src = image(el.getAttribute("src") ?? "", path, links);
    if (src === null) el.remove();
    else el.setAttribute("src", src);
  } else if (el.localName === "input") {
    if ((el.getAttribute("type") ?? "").toLowerCase() !== "checkbox") el.remove();
    else el.setAttribute("disabled", "");
  }
}

// controlTags are the controls that DOMPurify keeps and a page's document doesn't: a document only shows. Their text
// stays. An input is rewritten instead, since a task list's checkbox stays.
const controlTags = ["button", "datalist", "optgroup", "option", "select", "textarea"];

// documentOf is the document of answer, the rendered page at path: its HTML with what a document may not hold taken
// out (DOMPurify, which keeps SVG drawings), controls a viewer could use too, each element rewritten, under its
// title; and its stylesheets, whose "<" is escaped, so that they can't end the style element they go in.
async function documentOf(answer, path, links) {
  const { default: purify } = await import("../vendor/mdx/dompurify.js");
  const body = purify.sanitize(answer.html, { USE_PROFILES: { html: true, svg: true, svgFilters: true }, FORBID_TAGS: ["style", "form", ...controlTags], RETURN_DOM: true });
  body.querySelectorAll("*").forEach((el) => rewrite(el, path, links));
  if (answer.title) {
    const title = body.ownerDocument.createElement("h1");
    title.textContent = answer.title;
    body.prepend(title);
  }
  return { html: body.innerHTML, style: answer.css.replaceAll("<", "\\3c ") };
}

// sentence is reason, why a page can't be shown, as a sentence: with a capital first, unless it starts with a file's
// path, which keeps its own case, and a full stop last, unless it ends in one, a question mark or an exclamation
// mark.
export const sentence = (reason) =>
  (String(reason || "").replace(/[\s:;,]+$/, "") || "it failed")
    .replace(/^[a-z](?=[^\s,./]*(?:[\s,]|$))/, (c) => c.toUpperCase()).replace(/([^.?!])$/, "$1.");

// renderMDX renders source, the MDX page at path, and answers its document, { html, style }, for a document's frame,
// or { error }, why it can't be shown. read answers the files the page imports (renderer), and links points the
// page's links and images at the Console's pages of the repository (blob and tree) and the API's raw bytes (raw).
export async function renderMDX(source, path, read, links) {
  const answer = await renderer(startFrame, { id: "page", source, path }, read);
  return answer.error === undefined ? documentOf(answer, path, links) : answer;
}

// renderDescription renders source, the MDX description of the issue identifier of the organization org, as
// renderMDX renders a page, and answers its document, { html, style }, or { error }. The renderer frame only parses a
// description and runs none of it (frames/mdx-description.js), so it reads no file. Its links point at the Console's
// pages as the API points a Markdown description's: a relative one beside the organization's issues.
export async function renderDescription(source, org, identifier) {
  const answer = await renderer(startFrame, { id: "description", description: source }, () => ({ error: "a description reads no file" }));
  return answer.error === undefined ? documentOf(answer, "issues/" + identifier, organizationLinks(org, location.origin)) : answer;
}

// organizationLinks point the links of a document of the organization org at the Console's pages, at origin, as the
// API's do (link): a path from the root as it is, and any other under the organization's pages. A path's segments
// come decoded, each on its own, so an escaped slash stays in its segment.
export const organizationLinks = (org, origin) => ({
  page: (segments, fromRoot) => origin + base + (fromRoot ? segments : [org, ...segments]).map(encodeURIComponent).join("/"),
});

// selectTab selects the tab that e, a click or a key press (Enter or Space) in a rendered document, asks for, of the
// Tabs an MDX page or description drew (frames/starlight.js), and says whether it did: that tab is selected and its
// panel shows, and the other tabs' panels hide. A document's frame runs no script, so the page that shows it does
// this.
export function selectTab(e) {
  const tab = e.target && e.target.closest ? e.target.closest('[role="tab"]') : null;
  if (!tab || (e.type === "keydown" && e.key !== "Enter" && e.key !== " ")) return false;
  e.preventDefault();
  for (const other of tab.parentElement.children) {
    other.setAttribute("aria-selected", String(other === tab));
    const panel = tab.ownerDocument.getElementById(other.getAttribute("aria-controls"));
    if (panel) panel.hidden = other !== tab;
  }
  return true;
}
