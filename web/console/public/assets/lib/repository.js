import { api } from "./api.js";
import { repoPages } from "./assets.js";
import { privateSubject } from "./chat.js";
import { cloneMenu } from "./code.js";
import { h } from "./dom.js";
import { plural } from "./format.js";
import { icon } from "./icons.js";
import { frame, pageHeading } from "./layout.js";
import { drawAgain, followLists, readTagged } from "./live.js";
import { crumbsOf, subjectOf, visibilities, visibilityTag, visiting } from "./organization.js";
import { busyUntil, readStore } from "./reads.js";
import { go, render } from "./router.js";
import { base, carried, config, setCarried } from "./state.js";
import { branchIcon } from "./statusicons.js";
import { countTabs } from "./tabs.js";

// A repository's slug in a form: 1 to 100 lowercase letters, digits, dots, underscores and hyphens, from a letter
// or digit. The API refuses the rest: a slug ending in .git, and the organization's own pages.
export const repoSlugInput = (value) => h("input", { name: "slug", required: true, value, placeholder: "website", pattern: "[a-z0-9][a-z0-9._\\-]*", maxlength: 100 });

// repoSubject is a repository's conversation, which every page of the repository that names no other has: each
// viewer's own, private to them, where the agents they ask work in the repository.
const repoSubject = (org, repo, orgCan) => privateSubject("repo:" + org.slug + "/" + repo.slug, repo.slug, true, "/orgs/" + org.slug + "/repos/" + repo.slug + "/conversation", orgCan);

// A repository's pages, each a module of pages/repo/ (its branches index.js), in the app shell, under the
// repository's heading and its tabs. A page's module answers the sections it shows from its default export, given the
// organization, the repository, its API path, its links, the route's parts after the page's own (rest), can, orgCan,
// the repository's root and fail; its nav ({ label, order }) makes it a tab, its under names the tab it shows under
// instead ("" for Branches), its allowed(can, orgCan), when it has one, says whether the viewer may open it, and its accepts(rest), when it has one,
// which parts it shows. Its heading, true or a function of rest, says whether the repository's heading and tabs show
// above it (a page about one branch, commit or run shows its own instead); its crumbs name it in the breadcrumbs after
// the repository, and its subject the conversation the pane shows (lib/pane.js); its count(ctx), when it has one,
// answers how many its tab holds, which the tab shows once it arrives. A page follows the lists it read with
// ctx.follow(path, tag), and draws itself again, with the tabs' counts, once one changes or is gone (lib/live.js); one
// that shows only some of a list follows it with ctx.follow(path, tag, same), and is drawn again only once same(data)
// answers false for the list as it is then. A page that follows two queries of one list names a key for one of them,
// ctx.follow(path, tag, same, key), so that the other doesn't take its place. Any
// other route opens the repository's branches, its first tab, but a number alone opens the page of the branch that has it.
export async function showRepository(org, orgCan, orgCrumb, orgSubject, slug, sub, rest) {
  let repo;
  try {
    repo = await api("GET", "/orgs/" + org.slug + "/repos/" + encodeURIComponent(slug));
  } catch (err) {
    if (err.status !== 404) throw err;
    const main = frame({ org, can: orgCan, part: "repos", crumbs: [orgCrumb, { label: slug }], subject: visiting(org) ? null : orgSubject });
    return main.replaceChildren(h("h1", {}, "No such repository"), h("p", {}, "There is no repository ", h("code", {}, org.slug + "/" + slug), " that you may read."),
      h("div", {}, h("a", { class: "btn", href: base + org.slug, "data-nav": "" }, "Back to " + org.name)));
  }
  if (repo.slug !== slug) return go("/" + [org.slug, repo.slug, sub, ...rest].filter(Boolean).map(encodeURIComponent).join("/"), true);
  if (/^[1-9]\d*$/.test(sub || "") && !rest.length) {
    const page = await numberedPage(org, repo, sub);
    if (page) return go(page, true);
  }
  const can = (p) => repo.viewerPermissions.includes(p);
  const pageModule = repoPages.get(sub);
  const allowed = (m) => !m.allowed || m.allowed(can, orgCan);
  const tabs = [...repoPages].filter(([, m]) => m.nav && allowed(m)).sort(([, a], [, b]) => a.nav.order - b.nav.order);
  // A page shown under another's tab lights that tab, as a branch, a history and a commit light Branches and a file
  // Files.
  const tabOf = pageModule && pageModule.under !== undefined ? pageModule.under : sub;
  if (!tabs.some(([t]) => t === tabOf) || (pageModule.accepts && !pageModule.accepts(rest))) return go("/" + org.slug + "/" + repo.slug, true);
  const root = base + org.slug + "/" + repo.slug;
  const path = "/orgs/" + org.slug + "/repos/" + repo.slug;
  const at = repoLinks(org, repo);
  const ctx = { org, repo, path, at, rest, can, orgCan, root };
  const visibility = visibilities[repo.visibility];
  const headed = pageModule.heading === undefined || (typeof pageModule.heading === "function" ? pageModule.heading(rest) : pageModule.heading);
  const tabLinks = headed ? tabs.map(([t, m]) => [h("a", { class: "tab", href: root + (t ? "/" + t : ""), "data-nav": "", "aria-current": t === tabOf ? "page" : null }, m.nav.label), m]) : [];
  // A tab's count draws at once as it was read last, none for 0, and a count that fails to arrive leaves it so; a page
  // without the heading reads none.
  const counted = countTabs(tabLinks.filter(([, m]) => m.count).map(([a, m]) => [a, () => Promise.resolve(m.count(ctx)).then((n) => n || null)]));
  const clone = h("button", { class: "btn", type: "button", "aria-haspopup": "dialog", onclick: () => cloneMenu(clone, org, repo, can("repo.push")) },
    "Clone", icon("chevron-down"));
  // The heading says how many mirrors the repository has, once it has any, and links to them: at once as it counted
  // them last (mirrorCounts), then as each draw counts them again, following their list with the page's, so the count
  // changes as they do; a count that fails to arrive leaves the heading as it was.
  const mirrored = h("a", { class: "tag tone-neutral", href: root + "/settings/mirrors", "data-nav": "", hidden: true, title: "Exact copies of this repository on other Git hosts" });
  const mirrorList = path + "/mirrors";
  const showMirrors = (n) => {
    mirrored.textContent = plural(n, "mirror");
    mirrored.hidden = !n;
  };
  if (mirrorCounts.entry(mirrorList)?.value !== undefined) showMirrors(mirrorCounts.entry(mirrorList).value);
  const countMirrors = (follow) => mirrorCounts.read(mirrorList, () => readTagged(mirrorList).then(({ data, tag }) => {
    follow(mirrorList, tag);
    return data.mirrors.length;
  }), true, showMirrors);
  // A public repository's Tag says so in the tone and icon its lists give it; a private or an internal one's is quiet.
  const visibilityShown = repo.visibility === "public" ? visibilityTag("public") : h("span", { class: "tag tone-neutral", title: visibility.title }, visibility.name);
  const head = headed ? pageHeading({ title: repo.name, tag: [visibilityShown, mirrored],
    description: repo.description, actions: clone, tabs: tabLinks.map(([a]) => a) }) : null;
  const main = frame({ org, can: orgCan, part: "repos", crumbs: [orgCrumb, { label: repo.slug, href: root }, ...crumbsOf(pageModule, ctx)],
    subject: subjectOf(pageModule, ctx, repoSubject(org, repo, orgCan)), head });
  const error = h("p", { class: "alert", hidden: true });
  const fail = (err) => { error.textContent = err.message; error.hidden = false; };
  if (carried) {
    fail(carried);
    setCarried(null);
  }
  const still = () => main.isConnected;
  // draw draws the page's sections, then follows the lists they read; a page drawn again counts its tabs again too, and
  // one whose repository is gone meanwhile shows the route anew, which says so, as one that follows the repository itself
  // always does, since its heading shows it too. A list the page follows once drawn (its
  // filter typed, which reads its first page anew) takes the place of the one it followed at that path, whatever its
  // query, or under that key, and the page follows them anew; one a page drawn since follows is no longer its own, and
  // is dropped.
  let drawing = 0;
  const draw = async (again) => {
    const generation = ++drawing;
    const lists = new Map();
    let drawn = false;
    const followAll = () => followLists([...lists.values()], still,
      () => drawAgain(() => lists.has(path) ? render() : draw(true).catch((err) => { if (err.status !== 404) throw err; render(); }), still), { gone: true });
    const follow = (path, tag, same, key) => {
      const at = key || path.split("?")[0];
      if (!tag || generation !== drawing || (lists.get(at)?.[0] === path && lists.get(at)[1] === tag)) return;
      // A change the page asks past still counts the tabs again, in place: a branch pushed while its files show.
      lists.set(at, [path, tag, same && ((data) => same(data) && (counted.again(), true))]);
      if (drawn) followAll();
    };
    const mirrorsCounted = headed && !visiting(org); // a visitor reads no mirror
    const settled = counted.settled && (!mirrorsCounted || mirrorCounts.settled(mirrorList));
    const mirrorsRead = mirrorsCounted ? countMirrors(follow) : null;
    // A repository's first page keeps its heading hidden until its counts were read, so it draws once, with them.
    if (!again && head) busyUntil(head, settled, [...counted.reads, mirrorsRead].filter(Boolean));
    const sections = await pageModule.default({ ...ctx, fail, follow });
    if (!still() || generation !== drawing) return;
    main.replaceChildren(error, ...sections.filter(Boolean));
    if (again) counted.again();
    drawn = true;
    if (lists.size) followAll();
  };
  await draw(false);
}

// mirrorCounts holds how many mirrors each repository had when its heading last counted them, by their list's API path.
const mirrorCounts = readStore(0);

// numberedPage is the page of the repository's branch of a number, live or archived, under the Console's root, at the
// tab and place the address names; null for a number no branch has.
async function numberedPage(org, repo, number) {
  try {
    const b = await api("GET", "/orgs/" + org.slug + "/repos/" + repo.slug + "/branch-numbers/" + number);
    const at = repoLinks(org, repo);
    return (b.archived ? at.archived(b.id) : at.branchPage(b.name)).slice(base.length - 1) + location.search + location.hash;
  } catch (err) {
    // A number past what the API takes names no branch either.
    if (err.status !== 404 && err.status !== 400) throw err;
    return null;
  }
}

// repoLinks makes the links of a repository's code: to the history of a ref, through every parent or along first
// parents, or of a path in it, to a branch's page and to one of its tabs (lib/branches.js branchTabs), to an archived branch's page and to one of its tabs, to a commit, to the runs at a commit, to a run, to an
// environment, to one of its deliveries, to a directory or a file at a ref, and to a file's bytes, which the REST API serves.
// branchIcon is the live status icon that starts a link to one of its branches (lib/statusicons.js).
export function repoLinks(org, repo) {
  const root = base + org.slug + "/" + repo.slug;
  const parts = (...names) => names.filter(Boolean).join("/").split("/").map(encodeURIComponent).join("/");
  return {
    history: (ref, first, path) => root + "/commits/" + parts(ref) + (first ? "?parents=first" : path ? "?" + new URLSearchParams({ path }) : ""),
    branchPage: (name, tab) => root + "/branches/" + parts(name) + (tab ? "?tab=" + tab : ""),
    branchIcon: (b) => branchIcon(org.slug, repo.slug, b),
    archived: (id, tab) => root + "/archived/" + id + (tab ? "?tab=" + tab : ""),
    changes: (name) => root + "/branches/" + parts(name) + "?tab=changes",
    commit: (sha) => root + "/commit/" + sha,
    runs: (sha) => root + "/runs" + (sha ? "?" + new URLSearchParams({ q: sha.slice(0, 7) }) : ""),
    run: (number) => root + "/runs/" + number,
    environment: (id) => root + "/environments/" + id,
    delivery: (environmentID, number) => root + "/environments/" + environmentID + "/" + number,
    tree: (ref, path) => root + "/tree/" + parts(ref, path),
    blob: (ref, path) => root + "/blob/" + parts(ref, path),
    raw: (commit, path, download) => config.restURL + "/v1/orgs/" + org.slug + "/repos/" + repo.slug + "/raw?" +
      new URLSearchParams(download ? { ref: commit, path, download: "true" } : { ref: commit, path }),
  };
}
