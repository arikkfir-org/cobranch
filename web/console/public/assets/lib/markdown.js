import { citationLinksIn } from "./branchlinks.js";
import { drawDiagrams, drawingWidth, markShrunkDiagrams, shrunkDiagram } from "./diagrams.js";
import { h } from "./dom.js";
import { selectTab } from "./mdx.js";
import { mentionsIn } from "./principal.js";
import { go } from "./router.js";
import { base } from "./state.js";
import { onThemeChange } from "./theme.js";

// frameStyle draws a rendered document with the design system's tokens, which the frame takes from the page (tokens), as
// the File · Markdown screen draws one, its inline code as Figma's Inline code does.
const frameStyle = "html,body{margin:0;background:transparent}body{color:var(--color-fg-default);font:var(--text-body-medium);overflow-wrap:break-word}" +
  "body>:first-child{margin-top:0}body>:last-child{margin-bottom:0}a{color:var(--color-fg-link)}img{max-width:100%}" +
  "h1{font:var(--text-heading-medium);letter-spacing:var(--text-heading-medium-tracking)}" +
  "h2{font:var(--text-heading-small);letter-spacing:var(--text-heading-small-tracking)}" +
  "h3,h4,h5,h6{font:var(--text-body-medium-strong);letter-spacing:var(--text-body-medium-strong-tracking)}" +
  "h1,h2,h3,h4,h5,h6,p,ul,ol,table,pre,blockquote,details,figure{margin:0 0 var(--space-12)}ul,ol{padding-left:var(--space-20)}li+li{margin-top:var(--space-4)}" +
  "code{font:var(--text-code-medium);padding:0 var(--space-4);border-radius:var(--radius-sm);background:var(--color-bg-code)}" +
  "pre{padding:var(--space-12);overflow:auto;border-radius:var(--radius-md);background:var(--color-bg-sunken);font:var(--text-code-small)}" +
  "pre code{padding:0;font:var(--text-code-small);background:none}" +
  "table{display:block;max-width:100%;overflow:auto;border-collapse:collapse}th,td{padding:var(--space-6) var(--space-12);border:1px solid var(--color-border-default)}" +
  "blockquote{margin-left:0;padding:0 var(--space-16);color:var(--color-fg-muted);border-left:4px solid var(--color-border-default)}" +
  "hr{border:0;border-top:1px solid var(--color-border-default)}li>input[type=checkbox]{margin:0 .4em 0 -1.3em}kbd{font:var(--text-code-small);" +
  "padding:0 var(--space-4);border:1px solid var(--color-border-default);border-radius:var(--radius-sm)}" +
  "figure.diagram{overflow:auto;text-align:center}figure.diagram svg{max-width:100%;height:auto;vertical-align:top}p.diagram-error{color:var(--color-status-danger-fg)}" +
  "figure.diagram-shrunk{cursor:zoom-in;border-radius:var(--radius-sm)}figure.diagram-shrunk:focus-visible{outline:2px solid var(--color-border-focus);outline-offset:2px}";

// pageRules are the rules of the page's stylesheets whose selectors match pattern, as the page has them, which a
// document draws the Console's components with.
export const pageRules = (pattern) => [...document.styleSheets]
  .flatMap((sheet) => { try { return [...sheet.cssRules]; } catch { return []; } }) // another origin's sheet keeps its rules
  .filter((rule) => rule.selectorText && pattern.test(rule.selectorText))
  .map((rule) => rule.cssText).join("");

// principalStyle is the component stylesheet's rules that draw a Principal, its avatar and their glyph, which a
// document with mentions draws them with (lib/principal.js mentionsIn): read from the page once.
let principalRules = null;
const principalStyle = () => principalRules ??= pageRules(/\.(principal(-name)?|avatar(-[a-z0-9]+)?|icon)(?![\w-])/);

// citationLinkStyle is the component stylesheet's rules that draw a Branch link and a Status icon, which a description
// draws its links to branches and issues with (writtenFrame): read from the page once.
let citationLinkRules = null;
// spinRules turn an In progress icon as components.css does: pageRules leaves out rules without a selector.
const spinRules = "@keyframes icon-spin{to{transform:rotate(360deg)}}@media (prefers-reduced-motion:reduce){.icon-spin svg{animation:none}}";
const citationLinkStyle = () => citationLinkRules ??=
  pageRules(/^\.(branch-link|icon|icon-spin|status-icon|tone-(neutral|info|success|warning|danger|merged))(?![\w-])/) + spinRules;

// tokensOf are the tokens a style draws with.
const tokensOf = (style) => [...new Set(style.match(/--[a-z0-9-]+/g))];

// fonts is the Console's typefaces' stylesheet, which a frame loads from where the Console's modules come from.
const fonts = new URL("../fonts.css", import.meta.url);

// frames are the rendered documents' frames on the page, each with what sizes it to its content (fit) and the tokens
// its style draws with (names), which draw again in the theme's colours when it changes, their diagrams too. A frame
// joins them when it loads, which it does each time it enters the page, and each load drops the frames that have left
// it, a message's or a page's that was replaced, so their documents aren't kept.
const frames = new Map();
onThemeChange(() => frames.forEach(({ fit, names }, frame) => {
  const style = frame.isConnected && frame.contentDocument && frame.contentDocument.getElementById("tokens");
  if (style) {
    style.textContent = tokens(names);
    frame.contentDocument.documentElement.dataset.theme = drawnTheme();
    drawDiagrams(frame, fit);
  } else if (!frame.isConnected) frames.delete(frame);
}));

// tokens are the tokens names of a frame, as the page has them now, and its colour scheme.
function tokens(names) {
  const style = getComputedStyle(document.documentElement);
  return ":root{" + names.map((t) => t + ":" + style.getPropertyValue(t)).join(";") + ";color-scheme:" + style.colorScheme + "}";
}

// drawnTheme is the theme the Console draws, light or dark: the person's choice, which data-theme on its <html> holds,
// or the system's while they follow it. A frame's <html> carries it as its data-theme, as the docs site's always does,
// so that a document's own rules for a theme, such as an MDX page's stylesheet's, apply in its frame too.
function drawnTheme() {
  const theme = document.documentElement.dataset.theme;
  if (theme === "light" || theme === "dark") return theme;
  return getComputedStyle(document.documentElement).colorScheme === "dark" ? "dark" : "light";
}

// renderedFrame shows a document's HTML, which the API rendered and sanitized, in a frame that runs nothing and loads
// only images, the REST API's and other hosts', and the Console's typefaces: sandboxed without scripts and under its
// own Content Security Policy, as a second guard behind the sanitizer. The Console sizes the frame to its content,
// draws its mermaid blocks as their diagrams (lib/diagrams.js), switches its tabs (lib/mdx.js selectTab) and follows
// its links: its own pages within the Console, anchors by scrolling to them, anything else in a new tab. Its mentions draw as the page draws a person or an
// agent, with their cards (lib/principal.js). With extraStyle, the frame draws with it after a document's own style,
// as a diff's Preview draws a change's marks, and drawn, when given, draws more in it once it loads.
export function renderedFrame(html, extraStyle = "", drawn = null) {
  const mentions = html.includes('class="mention"');
  const style = frameStyle + (mentions ? principalStyle() : "") + extraStyle, names = tokensOf(style);
  const policy = "default-src 'none'; img-src * data:; style-src 'unsafe-inline' " + fonts.origin + "; font-src " + fonts.origin;
  const frame = h("iframe", { class: "markdown", sandbox: "allow-same-origin", title: "Rendered document",
    srcdoc: '<!doctype html><html data-theme="' + drawnTheme() + '">' +
      '<meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="' + policy + '">' +
      '<link rel="stylesheet" href="' + fonts.href + '"><style id="tokens">' + tokens(names) + "</style><style>" + style + "</style><body>" + html });
  let width = 0;
  const fit = () => {
    const doc = frame.contentDocument;
    if (doc && doc.body) frame.style.height = Math.ceil(doc.documentElement.getBoundingClientRect().height) + "px";
  };
  frame.addEventListener("load", () => {
    const doc = frame.contentDocument;
    if (!doc) return;
    frames.forEach((_, other) => { if (!other.isConnected) frames.delete(other); });
    frames.set(frame, { fit, names });
    if (mentions) mentionsIn(frame);
    if (drawn) drawn(frame);
    fit();
    doc.fonts.ready.then(fit);
    doc.querySelectorAll("img").forEach((img) => img.addEventListener("load", fit));
    // A details element that opens or closes changes the document's height; its toggle doesn't bubble.
    doc.addEventListener("toggle", fit, true);
    doc.addEventListener("click", (e) => (selectTab(e) ? fit() : enlarge(e) ? undefined : follow(e, frame)));
    doc.addEventListener("keydown", (e) => (selectTab(e) ? fit() : enlarge(e)));
    drawDiagrams(frame, fit);
    if (location.hash) reveal(frame, location.hash.slice(1), "auto");
  });
  new ResizeObserver(([entry]) => {
    if (entry.contentRect.width !== width) { width = entry.contentRect.width; fit(); markShrunkDiagrams(frame); }
  }).observe(frame);
  return frame;
}

// writtenFrame is renderedFrame for a text people and agents write in Cobranch, a branch's description or an issue's: its
// links that cite a branch by its number or an issue by its key show its status (lib/branchlinks.js).
export const writtenFrame = (html, extraStyle = "") => renderedFrame(html, citationLinkStyle() + extraStyle, citationLinksIn);

// enlarge opens the shrunk diagram a click or a key press in a rendered document asks for at full size, and says
// whether it did: over the page, in a frame of its own that runs nothing, as its document's does, in a panel that
// scrolls when the drawing is larger than the window. Escape or a click outside the panel closes it, and the panel's
// frame leaves the page's frames with it.
function enlarge(e) {
  const figure = shrunkDiagram(e);
  if (!figure) return false;
  e.preventDefault();
  const svg = figure.querySelector("svg");
  const full = renderedFrame('<figure class="diagram">' + svg.outerHTML + "</figure>");
  full.title = "Diagram at full size";
  full.style.width = Math.ceil(drawingWidth(svg.getAttribute("viewBox"))) + "px";
  const el = h("dialog", { class: "dialog diagram-dialog", "aria-label": "Diagram at full size", onclose: () => { frames.delete(full); el.remove(); },
    onclick: (click) => { if (click.target === el) el.close(); } }, h("div", { class: "diagram-dialog-body" }, full));
  document.body.append(el);
  el.showModal();
  return true;
}

// follow follows a click on a link in a rendered document's frame: the Console's own pages within the Console, with
// the anchor they name, which their frame scrolls to once it loads; an anchor of the document by scrolling to it;
// any other web or mail address in a new tab, and nothing else, whatever the document holds.
function follow(e, frame) {
  const a = e.target.closest ? e.target.closest("a[href]") : null;
  if (!a) return;
  e.preventDefault();
  const href = a.getAttribute("href");
  if (href.startsWith("#")) return reveal(frame, href.slice(1), "smooth");
  const url = new URL(href, location.href);
  if (!/^(https?|mailto):$/.test(url.protocol)) return;
  if (url.origin === location.origin && url.pathname.startsWith(base) && !e.metaKey && !e.ctrlKey) return go(url.pathname.slice(base.length - 1) + url.hash);
  open(url.href, "_blank", "noopener");
}

// reveal scrolls the page to the element of a rendered document's frame whose id is the anchor, if it has one.
function reveal(frame, anchor, behavior) {
  let id = anchor;
  try { id = decodeURIComponent(anchor); } catch { /* not percent-encoded: the id as written */ }
  const target = frame.contentDocument && frame.contentDocument.getElementById(id);
  if (target) scrollTo({ top: scrollY + frame.getBoundingClientRect().top + target.getBoundingClientRect().top - 16, behavior });
}
