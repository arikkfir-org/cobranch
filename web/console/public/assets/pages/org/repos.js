import { h } from "../../lib/dom.js";
import { plural, since } from "../../lib/format.js";
import { icon } from "../../lib/icons.js";
import { pageHeading } from "../../lib/layout.js";
import { drawAgain, followLists, readTagged } from "../../lib/live.js";
import { banner } from "../../lib/forms.js";
import { visibilities, visibilityIcon, visibilityTag, visiting } from "../../lib/organization.js";
import { base, config, me } from "../../lib/state.js";

// mainStatuses are how a repository's main stands by the annotations on its head, as its Status and its sidebar dot say it:
// the word and the tone; one without pipelines has no dot.
export const mainStatuses = {
  failing: { word: "Failing", tone: "danger" },
  running: { word: "Running", tone: "info" },
  passing: { word: "Passing", tone: "success" },
  none: { word: "No pipelines", tone: "neutral" },
};

// nav puts Repositories in the sidebar, with the repositories the viewer may read under it in alphabetical order, ten of
// them around the one the page shows, each with main's status as its dot, and follows them.
export const nav = { label: "Repositories", order: 20, icon: "folder-git-2", windowItemCount: 10,
  items: ({ org }) => readTagged(reposPath(org)).then(({ data: d, tag }) => ({ whole: true, count: d.repositories.length,
    items: [...d.repositories].sort((a, b) => a.slug.localeCompare(b.slug)).map((r) => repoItem(org, r)), follow: [[reposPath(org), tag]] })) };

// repoItem is repository r as a sub item of the sidebar's Repositories: its icon, the image its README shows, or else
// a folder; main's status as its dot, which pulses while the repository is working; and its visibility as a small icon
// after the dot, which its title says in words. A working repository whose main has no status shows the dot of a run.
export function repoItem(org, r) {
  const main = mainStatuses[r.summary?.mainStatus] || mainStatuses.none;
  const working = !!r.summary?.working;
  const dot = main !== mainStatuses.none ? main.tone : working ? mainStatuses.running.tone : null;
  const labels = [main !== mainStatuses.none ? "main " + main.word.toLowerCase() : "", working ? "a job or delivery running" : ""].filter(Boolean);
  const visibility = visibilities[r.visibility];
  const image = r.summary?.icon ? config.restURL + "/v1/orgs/" + org.slug + "/repos/" + r.slug + "/raw?" +
    new URLSearchParams({ ref: r.summary.icon.commit, path: r.summary.icon.path }) : null;
  return { key: r.slug, label: r.slug, href: base + org.slug + "/" + r.slug, code: true, icon: "folder-git-2", image,
    badge: visibilityIcon(r.visibility), badgeLabel: visibility ? visibility.name : null, title: visibility ? r.slug + " · " + visibility.name : r.slug,
    dot, dotLabel: labels.join(", ") || null, pulsing: working };
}

// reposPath is the API's path of the organization's repositories.
const reposPath = (org) => "/orgs/" + org.slug + "/repos";
export const view = "organization";
export const crumbs = [{ label: "Repositories" }];

// heading is the page's title, what it holds and New repository, for a viewer holding repos.create; for a visitor, whose
// home it is, the organization's name, as public, over what it shows them.
export const heading = ({ org, can }) => visiting(org) ? pageHeading({ title: org.name, tag: visibilityTag("public"),
  description: "The repositories " + org.name + " makes public. Anyone may read them; its members change them." }) : pageHeading({ title: "Repositories",
  description: "Every repository " + org.name + " hosts. Push to one and Cobranch runs its pipelines, reviews the push and keeps the branch status current.",
  actions: can("repos.create") ? [h("a", { class: "btn btn-primary", href: base + org.slug + "/new", "data-nav": "" }, icon("plus"), "New repository")] : [] });

// The organization's repositories that the viewer may read, as a table under its filters, followed while it shows. A
// visitor signed in as someone else is told whose organization they visit first.
export default async function show({ org, main, can }) {
  const { data, tag } = await readTagged(reposPath(org));
  const list = data.repositories;
  const visitor = visiting(org);
  const visited = visitor && me ? banner("info", "You are visiting " + org.name, "You read what " + org.name + " makes public, as anyone does. Its members are the ones who change it.") : null;
  main.replaceChildren(...[visited, ...(list.length ? repositoriesTable(org, list, !visitor) : [visitor ? nothingPublic(org) : noRepositories(org, can)])].filter(Boolean));
  const drawn = main.firstElementChild;
  const still = () => drawn.isConnected;
  followLists([[reposPath(org), tag]], still, () => drawAgain(() => show({ org, main, can }), still));
}

// noRepositories is the card a viewer who reads no repository sees, with New repository for one who may make one.
const noRepositories = (org, can) => h("div", { class: "card" }, h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("folder-git-2")),
  h("h2", { class: "empty-title" }, "No repositories yet"),
  h("p", { class: "empty-description" }, can("repos.create") ? "Make " + org.name + "'s first repository and push to it." : "None of " + org.name + "'s repositories is shared with you yet."),
  can("repos.create") ? h("a", { class: "btn btn-primary", href: base + org.slug + "/new", "data-nav": "" }, icon("plus"), "New repository") : null));

// nothingPublic is the card a visitor sees of an organization that makes no repository public yet.
const nothingPublic = (org) => h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("globe")),
  h("h2", { class: "empty-title" }, "Nothing public yet"),
  h("p", { class: "empty-description" }, org.name + " hasn't made a repository public. Its members see the rest once they sign in."));

// lastPush is when a repository's last push was recorded, as the table sorts it: never pushed last.
const lastPush = (r) => (r.summary?.lastPushAt ? Date.parse(r.summary.lastPushAt) : 0);

// The orders the sort button steps through, each with its label and how it compares two repositories.
const orders = [
  { label: "Last push", compare: (a, b) => lastPush(b) - lastPush(a) || a.slug.localeCompare(b.slug) },
  { label: "Name", compare: (a, b) => a.slug.localeCompare(b.slug) },
];

// repositoriesTable is the repositories in list as Filters over a Table: by its last push first, or by name, filtered
// by slug, name and description; with their visibility unless withVisibility is false, as a visitor's, whose every
// repository is public.
export function repositoriesTable(org, list, withVisibility = true) {
  const rows = new Map(list.map((r) => [r, repositoryRow(org, r, withVisibility)]));
  const tbody = h("tbody", {});
  const none = h("p", { class: "cell-muted", hidden: true }, "No repository matches.");
  const table = h("table", { class: "table repositories-table" }, h("thead", {}, h("tr", {}, h("th", {}, "Repository"), withVisibility ? h("th", {}, "Visibility") : null, h("th", {}, "Default branch"),
    h("th", {}, "Open branches"), h("th", {}, "Status"), h("th", {}, "Last push"))), tbody);
  let order = 0;
  const sort = h("button", { class: "btn btn-sm", type: "button", title: "Change the order", onclick: () => { order = (order + 1) % orders.length; draw(); } });
  const filter = h("input", { type: "search", placeholder: "Filter repositories", "aria-label": "Filter repositories", oninput: () => draw() });
  const draw = () => {
    const q = filter.value.trim().toLowerCase();
    const shownRepos = [...rows.keys()].filter((r) => !q || [r.slug, r.name, r.description].some((t) => t.toLowerCase().includes(q))).sort(orders[order].compare);
    tbody.replaceChildren(...shownRepos.map((r) => rows.get(r)));
    sort.replaceChildren(icon("arrow-up-down"), orders[order].label);
    table.hidden = !shownRepos.length;
    none.hidden = !!shownRepos.length;
  };
  draw();
  return [h("div", { class: "filters" }, h("div", { class: "input" }, icon("search"), filter), sort, h("span", { class: "filters-count" }, plural(list.length, "repository").replace(/ys$/, "ies"))),
    table, none];
}

// repositoryRow is one repository's row: its slug over its description, its visibility (with withVisibility), its
// default branch, its open branches and how many are ready, main's status and when its last push was recorded.
function repositoryRow(org, r, withVisibility) {
  const s = r.summary || { openBranches: 0, readyBranches: 0, mainStatus: "none" };
  const main = mainStatuses[s.mainStatus] || mainStatuses.none;
  return h("tr", {},
    h("td", { class: "cell-two-lines" }, icon("folder-git-2"), h("code", {}, h("a", { href: base + org.slug + "/" + r.slug, "data-nav": "" }, r.slug)),
      r.description ? h("span", {}, r.description) : null),
    withVisibility ? h("td", {}, visibilityTag(r.visibility)) : null,
    h("td", { class: "cell-mono" }, "main"),
    h("td", {}, s.openBranches + (s.readyBranches ? " · " + s.readyBranches + " ready" : "")),
    h("td", {}, h("span", { class: "badge-quiet tone-" + main.tone }, main.word)),
    h("td", { class: "cell-muted" }, s.lastPushAt ? since(s.lastPushAt) : "never"));
}
