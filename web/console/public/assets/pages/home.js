import { api } from "../lib/api.js";
import { h } from "../lib/dom.js";
import { failure } from "../lib/forms.js";
import { since } from "../lib/format.js";
import { icon } from "../lib/icons.js";
import { frame, pageHeader } from "../lib/layout.js";
import { lastOrganization, visibilityTag } from "../lib/organization.js";
import { publicAccessAllowed } from "../lib/publication.js";
import { go } from "../lib/router.js";
import { base, me, orgs } from "../lib/state.js";

// The Console's home, at its root, for everyone (the homepage design,
// https://claude.ai/artifact/11fgTCHwdwRzHZi1zungTm): the repositories the viewer reads through a grant of their own,
// then the public ones, each group with the latest push on top, as the API orders and pages them. Signed out, a line
// on what Cobranch is stands over the public ones; signed in and in no organization, the way to create or join one
// does. Where the installation doesn't allow public access, a signed-out browser moves to the sign-in page and a
// member sees their own alone.
export async function showHome() {
  let home, publicAccess;
  try {
    [home, publicAccess] = await Promise.all([api("GET", "/home"), me ? publicAccessAllowed() : true]);
  } catch (err) {
    if (!me && err.status === 401) return go("/sign-in", true);
    throw err;
  }
  const org = await lastOrganization();
  const can = (p) => !!org && org.viewerPermissions.includes(p);
  const subject = me ? { key: "console:home", title: "", scope: "Nothing to follow on this page", chat: null } : null;
  const main = frame({ org, can, part: null, crumbs: [{ label: "Home" }], subject });
  const { el: failed, fail } = failure();
  const yours = home.yours.repositories.length || orgs.length
    ? group("Your repositories", "yoursAfter", home.yours, "yours", noneOfYours, fail) : null;
  main.replaceChildren(...[
    me ? pageHeader({ title: "Home", description: "Your repositories first, then the public ones, each with the latest push on top." })
      : pageHeader({ title: "Cobranch", description: "Cobranch hosts code, CI, delivery and review in one place." }),
    failed, me && !orgs.length ? nowhere() : null, yours,
    publicAccess ? group("Public repositories", "publicAfter", home.public, "public", nothingPublic, fail) : null].filter(Boolean));
}

// nowhere is the card of a viewer who belongs to no organization: the way to the page that creates or joins one.
const nowhere = () => h("div", { class: "card" }, h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("folder-git-2")),
  h("h2", { class: "empty-title" }, "You don't belong to an organization yet"),
  h("p", { class: "empty-description" }, "Create one to host your repositories, or ask to join one you work with."),
  h("a", { class: "btn btn-primary", href: base + "new", "data-nav": "" }, icon("plus"), "Create or join an organization")));

// noneOfYours is the card of a member who reads no repository of their organizations yet.
const noneOfYours = () => h("div", { class: "card" }, h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("folder-git-2")),
  h("h2", { class: "empty-title" }, "No repositories yet"),
  h("p", { class: "empty-description" }, "None of your organizations hosts a repository you may read yet.")));

// nothingPublic is the card of an installation where no organization makes a repository public, or none besides the
// viewer's own; signed out, it says what signing in shows.
const nothingPublic = () => h("div", { class: "card" }, h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("globe")),
  h("h2", { class: "empty-title" }, "Nothing public yet"),
  h("p", { class: "empty-description" }, me ? "No other organization here has made a repository public." : "No organization here has made a repository public. Sign in to see what you belong to.")));

// group is one of the home's two groups: its Section header over its repositories as a Table, or the card empty()
// draws while it has none, and Show more while the API names a page after the last one read (first is the group's
// first page, { repositories, next }): it reads the next with its cursor as the query's parameter, and adds its rows.
function group(title, parameter, first, key, empty, fail) {
  const heading = h("div", { class: "section-header" }, h("div", { class: "section-header-text" }, h("h2", { class: "section-header-title" }, title)));
  if (!first.repositories.length) return h("section", { class: "home-group" }, heading, empty());
  const tbody = h("tbody", {}, first.repositories.map(row));
  let next = first.next;
  const more = h("button", { class: "btn btn-sm", type: "button", hidden: !next, onclick: async () => {
    more.disabled = true;
    try {
      const page = (await api("GET", "/home?" + new URLSearchParams({ [parameter]: next })))[key];
      tbody.append(...page.repositories.map(row));
      next = page.next;
      more.hidden = !next;
    } catch (err) {
      fail(err);
    } finally {
      more.disabled = false;
    }
  } }, "Show more");
  return h("section", { class: "home-group" }, heading,
    h("table", { class: "table" }, h("thead", {}, h("tr", {}, h("th", {}, "Repository"), h("th", {}, "Visibility"), h("th", {}, "Last push"))), tbody), h("div", {}, more));
}

// row is one repository's row: its organization's slug and its own, each a link to its page, over its description; its
// visibility; and when its last push was recorded.
const row = (r) => h("tr", {},
  h("td", { class: "cell-two-lines" }, icon("folder-git-2"),
    h("code", {}, h("a", { href: base + r.organization.slug, "data-nav": "", title: r.organization.name }, r.organization.slug), "/",
      h("a", { href: base + r.organization.slug + "/" + r.repository.slug, "data-nav": "", title: r.repository.name }, r.repository.slug)),
    r.repository.description ? h("span", {}, r.repository.description) : null),
  h("td", {}, visibilityTag(r.repository.visibility)),
  h("td", { class: "cell-muted" }, r.pushedAt ? since(r.pushedAt) : "never"));
