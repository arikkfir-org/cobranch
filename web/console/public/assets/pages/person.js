import { api } from "../lib/api.js";
import { h } from "../lib/dom.js";
import { avatar, icon } from "../lib/icons.js";
import { go } from "../lib/router.js";
import { base } from "../lib/state.js";

// A username's address, /@username (docs/cobranch/designs/mentions.mdx, "A username's address"): a person's page
// (Figma "Person"), or the way to an agent's, in its organization. Whoever the viewer may not see, and a username nobody
// holds, read alike (Figma "Person · Not found"), so the address never says that a name is held. The router opens it
// (lib/router.js), with draw rather than a default export, so it claims no path of its own among the Console's pages.
export const view = "person";
export const crumbs = ({ rest }) => [{ label: "@" + rest[0] }];

// draw draws the address of username rest[0] into main: the person who holds it, or, for an agent, its page in its
// organization, in place of the address.
export async function draw({ main, rest }) {
  const username = rest[0];
  const holder = !username ? null : await api("GET", "/principals/" + encodeURIComponent(username)).catch((err) => {
    if (err.status === 404) return null;
    throw err;
  });
  const org = holder && holder.organizations[0];
  if (holder && holder.kind === "agent" && org) return go(org.slug + "/agents/" + holder.id, true);
  if (!holder || holder.kind !== "user") return main.replaceChildren(nobody(username));
  main.replaceChildren(header(holder), profile(holder));
}

// header is the top of a person's page: their avatar, their name, and their @username under it.
const header = (p) => h("header", { class: "page-header person-header" }, avatar(p.displayName, false, 40),
  h("div", { class: "page-header-text" }, h("h1", { class: "page-header-title" }, p.displayName), h("p", { class: "page-header-description" }, "@" + p.username)));

// profile is the card of what the address shows of a person: their username, and the organizations of theirs the
// viewer reads, each a link to it, which a viewer who reads none of theirs, on their own address, doesn't get.
function profile(p) {
  const fact = (name, ...value) => h("div", { class: "fact-row" }, h("span", { class: "fact-label" }, name), h("div", { class: "fact-value" }, value));
  return h("section", { class: "card" }, h("header", { class: "card-header" }, h("h2", { class: "card-title" }, "Profile")),
    fact("Username", p.username),
    p.organizations.length ? fact("Organizations", p.organizations.map((o) => h("a", { href: base + o.slug, "data-nav": "" }, o.name))) : null);
}

// nobody is what the address of a username shows when the viewer may see no one by it.
const nobody = (username) => h("section", { class: "card" }, h("div", { class: "empty empty-centred" }, h("div", { class: "empty" },
  h("div", { class: "empty-icon" }, icon("at-sign")), h("h2", { class: "empty-title" }, "No one goes by @" + username + " here"),
  h("p", { class: "empty-description" }, "A username shows who holds it only to people who share an organization with them."))));
