import { h } from "./dom.js";
import { authorAvatar, avatar, icon, machineAvatar } from "./icons.js";
import { cardPlace, mentioned, principalKind, principalPath, shownPrincipal } from "./principaldata.js";
import { agents, agentsOrg, base } from "./state.js";

// A person or an agent wherever the Console names one (Figma's Principal): its avatar (a person's or a bot's glyph
// until people have pictures and agents images) and its name, the whole a link to its page, and the Principal card
// that hovering or focusing it opens (docs/cobranch/designs/usernames.mdx). An agent is told apart and described by the
// agents of the organization shown, which load before its page draws, or by the record and org the caller names; its
// page is in that organization. A person's page is the address of their username, /@username, as is an agent's whose
// organization the Console doesn't know, which leads to it (docs/cobranch/designs/mentions.mdx). A machine (an API key,
// a job) shows its avatar and name alone.

// hoverDelay and leaveDelay are how long, in milliseconds, the pointer rests on a principal before its card opens, and
// how long the card waits after the pointer leaves both before it closes: long enough to cross the gap between them.
const hoverDelay = 300, leaveDelay = 150;

// machineGlyphs are the glyphs of a machine's avatar, by its kind: a job's cog, an API key's key.
const machineGlyphs = { job: "cog", api_key: "key-round" };

// shownOf is p as principal and principalParts show it, with the organization whose agent it is, and its page
// (principalPath), unless p is nested in a link to something else (a row that opens a version), which a link can't
// hold. agent marks p as an agent where the organization's agents don't list it; record is its
// agent's record where they can't (an agent of another organization, org); machine marks p as a machine, unless it is
// an agent.
function shownOf(p, { agent = false, machine = false, org = null, record = null, nested = false } = {}) {
  const listed = record || agents.get(p.id || p.principalID);
  const shown = shownPrincipal(p, listed || (agent ? p : null));
  if (machine && shown.kind === "person") shown.kind = "machine";
  const orgOf = shown.kind === "agent" ? org || (listed ? agentsOrg : null) : null;
  const path = nested ? null : principalPath(shown, orgOf);
  return { shown, orgName: orgOf ? orgOf.name : null, href: path ? base + path : null, nested,
    glyph: machineGlyphs[p.kind] || (p.kind ? "server" : "cog") };
}

// face is a shown principal's avatar at size, without the name it would show on hover: its card does that.
function face({ shown, glyph }, size) {
  const el = shown.kind === "machine" ? machineAvatar(shown.name, size, glyph) : avatar(shown.name, shown.kind === "agent", size);
  el.removeAttribute("title");
  return el;
}

// principal is p as the Console names a person or an agent: its avatar at size and its name, a link to its page with
// its card on hover or focus. opts: size (20, 24, 32 or 40), agent, record, machine and nested as shownOf takes them,
// and org, the organization whose agent p is. Nested in another link, it opens its card on hover alone.
export function principal(p, opts = {}) {
  const s = shownOf(p, opts);
  const name = h("span", { class: "principal-name" }, s.shown.name);
  if (s.shown.kind === "machine") return h("span", { class: "principal principal-plain", title: s.shown.name }, face(s, opts.size), name);
  return carded(s.href ? h("a", { class: "principal", href: s.href, "data-nav": "" }, face(s, opts.size), name)
    : h("span", { class: "principal", tabindex: s.nested ? null : "0" }, face(s, opts.size), name), s);
}

// principalParts are p's avatar and name apart, for a layout that sets them apart (a message's author, a member's
// row): each opens its card, the name links to its page, and the avatar too, out of the tab order. nameClass is the
// name's own class in that layout.
export function principalParts(p, opts = {}, nameClass = "") {
  const s = shownOf(p, opts), cls = "principal" + (nameClass ? " " + nameClass : "");
  if (s.shown.kind === "machine") return { avatar: face(s, opts.size), name: h("span", { class: nameClass || null }, s.shown.name) };
  const lead = s.href ? h("a", { class: "principal-avatar", href: s.href, "data-nav": "", tabindex: "-1", "aria-hidden": "true" }, face(s, opts.size)) : face(s, opts.size);
  const name = s.href ? h("a", { class: cls, href: s.href, "data-nav": "" }, h("span", { class: "principal-name" }, s.shown.name))
    : h("span", { class: cls, tabindex: s.nested ? null : "0" }, h("span", { class: "principal-name" }, s.shown.name));
  return { avatar: carded(lead, s), name: carded(name, s) };
}

// principalFace is p's avatar alone, where a layout has no room for its name (a line of blame): a link to its page, or
// a span to focus, named for it, that opens its card.
export function principalFace(p, opts = {}) {
  const s = shownOf(p, opts);
  if (s.shown.kind === "machine") return h("span", { class: "principal-avatar", title: s.shown.name }, face(s, opts.size));
  return carded(s.href ? h("a", { class: "principal-avatar", href: s.href, "data-nav": "", "aria-label": s.shown.name }, face(s, opts.size))
    : h("span", { class: "principal-avatar", tabindex: s.nested ? null : "0", role: "img", "aria-label": s.shown.name }, face(s, opts.size)), s);
}

// author is a commit's author or committer as principal names one: the user behind them, or, for an author no account
// holds, the dashed avatar and the name the commit gives, which open no card. authorParts and authorFace are the same
// as principalParts and principalFace.
export const author = (person, opts = {}) => person.principal ? principal(person.principal, opts)
  : h("span", { class: "principal principal-plain", title: person.email || null }, authorAvatar(person, opts.size), h("span", { class: "principal-name" }, person.name));
export const authorParts = (person, opts = {}, nameClass = "") => person.principal ? principalParts(person.principal, opts, nameClass)
  : { avatar: authorAvatar(person, opts.size), name: h("span", { class: nameClass || null }, person.name) };
export const authorFace = (person, opts = {}) => person.principal ? principalFace(person.principal, opts) : authorAvatar(person, opts.size);

// mention is a mention in a message's rendered HTML (lib/chat.js messageBody) as the page names a principal: the link
// the API wrote for it (a, of class mention) as principal draws who it names.
export const mention = (a) => principal(mentioned(a.dataset, a.textContent));

// mentionsIn draws the mentions in a rendered document's frame (lib/markdown.js) as principal draws one: each link the
// API wrote for one gets the avatar before its name and Principal's classes, whose rules the frame takes from the page,
// leads to its page, and opens its card where the frame shows it.
export function mentionsIn(frame) {
  const doc = frame.contentDocument;
  doc.querySelectorAll("a.mention").forEach((a) => {
    const s = shownOf(mentioned(a.dataset, a.textContent));
    const name = doc.createElement("span");
    name.className = "principal-name";
    name.textContent = s.shown.name;
    a.className = "mention principal";
    a.replaceChildren(doc.importNode(face(s), true), name);
    if (s.href) a.setAttribute("href", s.href);
    carded(a, s, frame);
  });
}

// opensCard makes el, a row or link that stands for p as a whole (an agent's row in a list of agents), open p's card
// as a Principal does, and returns it.
export const opensCard = (el, p, opts = {}) => carded(el, shownOf(p, opts));

// The one Principal card open, the principal it is about, and the timers that open and close it.
let card = null, cardAnchor = null, opening = 0, closing = 0, watching = false;

// carded makes hovering or focusing el, a principal, open its card, and leaving it close the card. An el in a rendered
// document's frame names the frame, which places the card on the page.
function carded(el, s, frame = null) {
  const open = (delay) => { clearTimeout(closing); clearTimeout(opening); opening = setTimeout(() => showCard(el, s, frame), delay); };
  el.addEventListener("mouseenter", () => open(hoverDelay));
  el.addEventListener("focus", () => open(0));
  el.addEventListener("mouseleave", closeSoon);
  el.addEventListener("blur", closeSoon);
  return el;
}

// cardOf is the Principal card of shown principal s: its avatar at 40, its name over its @username, what it is, and an
// agent's description.
const cardOf = ({ shown, orgName }) => h("div", { class: "app-popover principal-card", id: "principal-card", role: "tooltip" },
  h("div", { class: "principal-card-head" }, face({ shown }, 40),
    h("div", { class: "principal-card-names" }, h("span", { class: "principal-card-name" }, shown.name),
      shown.username ? h("span", { class: "principal-card-username" }, "@" + shown.username) : null)),
  h("div", { class: "principal-card-kind" }, icon(shown.kind === "agent" ? "bot" : "user"), principalKind(shown, orgName)),
  shown.description ? h("p", { class: "principal-card-description" }, shown.description) : null);

// showCard opens the card of s under anchor, closing any other, unless the page has drawn anchor away meanwhile; an
// anchor in a frame is where the frame shows it.
function showCard(anchor, s, frame) {
  closeCard();
  if (!anchor.isConnected) return;
  watch();
  card = cardOf(s);
  card.addEventListener("mouseenter", () => clearTimeout(closing));
  card.addEventListener("mouseleave", closeSoon);
  document.body.append(card);
  const at = anchor.getBoundingClientRect(), offset = frame ? frame.getBoundingClientRect() : { top: 0, left: 0 };
  const rect = { top: at.top + offset.top, bottom: at.bottom + offset.top, left: at.left + offset.left };
  const place = cardPlace(rect, card.getBoundingClientRect(), { width: document.documentElement.clientWidth, height: window.innerHeight });
  card.style.top = Math.round(place.top) + "px";
  card.style.left = Math.round(place.left) + "px";
  cardAnchor = anchor;
  anchor.setAttribute("aria-describedby", card.id);
}

// closeCard closes the card open, if any.
function closeCard() {
  clearTimeout(opening);
  clearTimeout(closing);
  if (card) card.remove();
  if (cardAnchor) cardAnchor.removeAttribute("aria-describedby");
  card = cardAnchor = null;
}
const closeSoon = () => { clearTimeout(opening); clearTimeout(closing); closing = setTimeout(closeCard, leaveDelay); };

// watch closes the card when the page moves under it or goes: a scroll, a press outside it, Escape or Enter (which
// follows a link), or the history moving.
function watch() {
  if (watching) return;
  watching = true;
  addEventListener("scroll", closeCard, true);
  addEventListener("pointerdown", (e) => { if (card && !card.contains(e.target)) closeCard(); }, true);
  addEventListener("keydown", (e) => { if (e.key === "Escape" || e.key === "Enter") closeCard(); }, true);
  addEventListener("popstate", closeCard);
}
