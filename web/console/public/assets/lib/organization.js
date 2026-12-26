import { api } from "./api.js";
import { consolePages, orgPages } from "./assets.js";
import { privateSubject } from "./chat.js";
import { h } from "./dom.js";
import { icon } from "./icons.js";
import { frame, notFound, pageHeading, showCard } from "./layout.js";
import { checkButton } from "./menu.js";
import { leavePreview, previewing } from "./preview.js";
import { showRepository } from "./repository.js";
import { go } from "./router.js";
import { base, me, orgs, roles, setAgents, setRoles } from "./state.js";
import { showSignIn } from "../pages/sign-in.js";

export const roleSelect = (selected) => h("select", { name: "roleID" }, roles.map((r) => h("option", { value: r.id, selected: r.id === selected }, r.name)));

// rolesMenu is the roles a principal holds at the organization (a member, an API key), a check button (checkButton)
// over the organization's roles, each checked when held, whose menu stays open for several picks and, once it closes,
// hands save(granted, revoked) the roles to grant and those to revoke, showing them saving until the promise it
// answers settles; title names whose roles they are. With keepOne, the principal's last role can't be unchecked, as an
// API key's can't.
export function rolesMenu(heldRoles, title, save, keepOne = false) {
  return checkButton({ choices: roles.map((r) => ({ id: r.id, name: r.name, title: r.description, checked: heldRoles.some((x) => x.id === r.id) })),
    save, empty: "No role", align: "end", keepOne, why: "A key holds at least one role; grant another first.", title });
}

// changeRoles grants the roles granted, then revokes those revoked, one call each through grant(role) and
// revoke(role), and answers once every call has; granting first keeps a principal that must hold a role holding one.
export async function changeRoles(grantedRoles, revokedRoles, grant, revoke) {
  for (const r of grantedRoles) await grant(r);
  for (const r of revokedRoles) await revoke(r);
}

// What a repository's visibility means, as the API names it.
export const visibilities = {
  private: { name: "Private", title: "Only those granted a role on it, and the organization's Owners, read it." },
  internal: { name: "Internal", title: "Others of the organization read it too, through a grant on it or an organization role." },
  public: { name: "Public", title: "Anyone reads it, signed in or not." },
};

// The Tag each visibility shows in a list: its icon and tone.
const visibilityTags = { private: { icon: "lock", tone: "warning" }, internal: { icon: "building-2", tone: "neutral" }, public: { icon: "globe", tone: "info" } };

// visibilityIcon is the icon that stands for a visibility, as its Tag shows it and the sidebar's badge on a repository.
export const visibilityIcon = (visibility) => visibilityTags[visibility]?.icon || null;

// visibilityTag is the Tag that says who reads a repository, by its visibility, as a list shows it, or an organization,
// public as a visitor's home shows it.
export const visibilityTag = (visibility) => h("span", { class: "tag tone-" + visibilityTags[visibility].tone, title: visibilities[visibility].title },
  icon(visibilityTags[visibility].icon), visibilities[visibility].name);

// visiting is whether the viewer visits org: they hold nothing of their own there (no org.read), so they read what it
// makes public, as anyone does: a signed-out browser, or someone signed in who isn't a member. A Console page drawn
// without an organization visits none.
export const visiting = (org) => !!org && !org.viewerPermissions.includes("org.read");

// readOnly is a shared conversation as a visitor reads it: its threads, with nothing to write, ask or moderate, not to
// be pinned, since a visitor's other pages have no pane, and a note in the composer's place on who writes there.
export const readOnly = (s, org) => ({ ...s, post: false, moderate: false, ask: false, pin: false, note: "Only members of " + org.name + " write here." });

// crumbsOf is the breadcrumbs a page's module names after its organization's (and its repository's): its crumbs
// export, a list or a function of what the page shows that returns one.
export const crumbsOf = (m, ctx) => (typeof m.crumbs === "function" ? m.crumbs(ctx) : m.crumbs) || [];

// subjectOf is the conversation a page's module names for the pane (lib/pane.js), from its subject export, which
// may answer a promise of it, or else fallback: its organization's, or its repository's. A visitor has the pane only
// where the module says visitors see its subject (visitorsSeeSubject: a branch's chat, an issue's comments), to read;
// nowhere else, since every other conversation is a member's own.
export function subjectOf(m, ctx, fallback) {
  if (visiting(ctx.org)) return m.visitorsSeeSubject && m.subject ? Promise.resolve(m.subject(ctx)).then((s) => s && readOnly(s, ctx.org), () => null) : null;
  const s = m.subject ? m.subject(ctx) : null;
  return s && typeof s.then === "function" ? s.then((r) => r || fallback, () => fallback) : s || fallback;
}

// orgSubject is an organization's conversation, which every page of the organization that names no other has: each
// viewer's own, private to them.
const orgSubject = (org, can) => privateSubject("org:" + org.slug, org.name, false, "/orgs/" + org.slug + "/conversation", can);

// tabsOf is the tabs of an organization page that has pages under it, or that is under another (its nav's under): the
// parent's, labelled by its nav's tab or its label, then those under it, in order of their nav; null for a page with
// none.
function tabsOf(org, can, part, m) {
  const parent = m.nav && m.nav.under ? m.nav.under : part;
  const allowed = (p) => !p.allowed || p.allowed(can, "", org);
  const under = [...orgPages].filter(([, p]) => p.nav && p.nav.under === parent && allowed(p)).sort(([, a], [, b]) => a.nav.order - b.nav.order);
  const top = orgPages.get(parent);
  if (!under.length || !top || !top.nav) return null;
  const tab = ([p, t]) => h("a", { class: "tab", href: base + org.slug + (p ? "/" + p : ""), "data-nav": "", "aria-current": p === part ? "page" : null }, t.nav.tab || t.nav.label);
  return { parent, title: top.nav.label, description: top.nav.description, tabs: [tab([parent, top]), ...under.map(tab)] };
}

// An organization's pages, each a module of pages/org/ (its home index.js), and its repositories' pages, in the app
// shell (lib/layout.js). A page's module draws it into main from its default export, given the organization, main,
// can, the route's part after its own (sub) and the parts after that (rest); its nav places it in the sidebar
// ({ label, order, icon }, with items for a section and place "foot" for the sidebar's foot) or under another page,
// as one of its tabs ({ label, order, under }); its allowed(can, sub, org), when it has one, says whether the viewer may
// open it (with sub, the part it shows, "" for its own), which sends anyone else to the organization's home; its crumbs name it in the breadcrumbs after the
// organization, its heading(ctx), when it has one, draws the heading above it (a page whose views are tabs of its
// own, lib/tabs.js), which its default export is given too, and its subject the conversation the pane shows
// (lib/pane.js). Every other part of the route is a repository's slug: no repository takes a page's
// (repos.ReservedSlugs).
//
// A visitor (visiting) reads only what the organization makes public: the pages whose allowed admits them, its
// repositories for its home, where its Overview is a member's. A signed-out browser that may not read the organization
// signs in, since it may be one of its members.
export async function showOrganization(slug, page, sub, rest) {
  let org;
  try {
    org = await api("GET", "/orgs/" + encodeURIComponent(slug));
  } catch (err) {
    if (previewing() && err.code && err.code.startsWith("preview.")) return previewRefused(err);
    if (!me && (err.status === 401 || err.status === 404)) return showSignIn();
    if (err.status === 404) return notFound(slug);
    throw err;
  }
  if (org.slug !== slug) return go("/" + [org.slug, page, sub].filter(Boolean).join("/"), true);
  const visitor = visiting(org);
  // The Console's own pages draw in the sidebar of the organization the viewer opened last: one of theirs, never one they visit.
  if (!visitor) try { localStorage.setItem("cobranch.org", org.slug); } catch { /* a convenience */ }
  // Its roles, and its agents, which every principal on its pages is told apart and described by (lib/principal.js).
  const [roleList, agentList] = visitor ? [[], []] : await Promise.all([api("GET", "/orgs/" + org.slug + "/roles").then((d) => d.roles),
    api("GET", "/orgs/" + org.slug + "/agents").then((d) => d.agents, () => [])]);
  setRoles(roleList);
  setAgents(org, agentList, true);
  const can = (p) => org.viewerPermissions.includes(p);
  const home = !page && visitor;
  const pageModule = orgPages.get(home ? "repos" : page);
  if (pageModule && pageModule.allowed && !pageModule.allowed(can, sub, org)) return go("/" + org.slug);
  const crumb = { label: org.name, href: base + org.slug };
  if (!pageModule) return showRepository(org, can, crumb, orgSubject(org, can), page, sub, rest);
  const ctx = { org, can, sub, rest, root: base + org.slug };
  const tabs = tabsOf(org, can, page, pageModule);
  const part = tabs ? tabs.parent : home ? "repos" : page;
  const head = tabs ? pageHeading({ title: tabs.title, description: tabs.description, tabs: tabs.tabs }) : pageModule.heading ? pageModule.heading(ctx) : null;
  const crumbs = home ? [crumb] : [crumb, ...crumbsOf(pageModule, ctx)];
  const main = frame({ org, can, part, crumbs, subject: subjectOf(pageModule, ctx, orgSubject(org, can)), head });
  return pageModule.default({ org, main, can, sub, rest, head });
}

// previewRefused says why the API refused the tab's preview, err, with Exit preview, which reads the page as the person.
const previewRefused = (err) => showCard(h("h2", {}, "No preview"), h("p", {}, err.message),
  h("button", { class: "button", type: "button", onclick: leavePreview }, "Exit preview"));

// lastOrganization reads the organization this browser opened last, or the viewer's first: null for a viewer in none,
// and for one the API no longer answers.
export function lastOrganization() {
  const last = (() => { try { return localStorage.getItem("cobranch.org"); } catch { return null; } })();
  const lastOrg = orgs.find((o) => o.slug === last) || orgs[0];
  return lastOrg ? api("GET", "/orgs/" + encodeURIComponent(lastOrg.slug)).catch(() => null) : null;
}

// showConsolePage draws one of the Console's own pages (consolePages, pages/<part>.js) in the app shell, with the
// sidebar of the organization this browser opened last, or its first, or of none. Its module draws it into main from its
// default export, given main, the route's parts after its own (rest) and that organization, and names it in the
// breadcrumbs with its crumbs; the pane shows its subject, or says there is no conversation here.
export const showConsolePage = (part, rest) => showShellPage(consolePages.get(part), part, rest);

// showShellPage draws module m's page in the app shell, as showConsolePage does, at the Console's path part, with
// draw, m's default export unless given: one of the Console's own pages, or another the router names, as a username's
// address (pages/person.js), which claims no path of its own.
export async function showShellPage(m, part, rest, draw = m.default) {
  const org = await lastOrganization();
  const can = (p) => !!org && org.viewerPermissions.includes(p);
  const ctx = { org, rest, root: base + part };
  const none = { key: "console:" + part, title: "", scope: "Nothing to follow on this page", chat: null };
  const main = frame({ org, can, part: null, crumbs: crumbsOf(m, ctx), subject: subjectOf(m, ctx, none) });
  return draw({ main, rest, org });
}
