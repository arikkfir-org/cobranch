import { artifactSubject, knowTitle, showArtifact, titleOf } from "../../lib/artifact.js";
import { accessCell, artifactHref, emptyCard, filterMenu, formats, kindOptions, kinds, listedOnly, nameCell, producer, search, updatedLabel } from "../../lib/artifacts.js";
import { h } from "../../lib/dom.js";
import { icon } from "../../lib/icons.js";
import { pageHeader } from "../../lib/layout.js";
import { drawAgain, followLists, readTagged } from "../../lib/live.js";
import { go } from "../../lib/router.js";
import { base } from "../../lib/state.js";

// nav puts Artifacts in the sidebar after Agents, with the artifacts the viewer may open under it.
export const nav = { label: "Artifacts", order: 60, icon: "file", items: artifactItems };
// allowed opens the list to members and an artifact's page to anyone: a visitor reads one its public repository
// shows, and the API answers no other.
export const allowed = (can, sub) => can("org.read") || !!sub;
export const crumbs = ({ root, sub }) => sub ? [{ label: "Artifacts", href: root + "/artifacts" }, { label: titleOf(sub) }] : [{ label: "Artifacts" }];
// subject is, on an artifact's page, the viewer's conversation about its repository, where they ask an agent to revise it.
export const subject = ({ org, can, sub }) => (sub ? artifactSubject(org, can, sub) : null);

// The organization's artifacts the viewer may list or read, or, under /artifacts/<id>, one of them.
export default ({ org, main, can, sub }) => (sub ? showArtifact(org, main, can, sub) : showArtifacts(org, main));

// artifactItems are the organization's artifacts the viewer may open, newest change first, as the sidebar lists them,
// and the list they came from, which the sidebar follows.
async function artifactItems({ org }) {
  const path = "/orgs/" + org.slug + "/artifacts";
  const { data, tag } = await readTagged(path);
  const list = data.artifacts;
  list.forEach(knowTitle);
  return { whole: true, count: list.length, items: list.filter((a) => !listedOnly(a)).map((a) => ({ key: a.id, label: a.title, href: artifactHref(org, a), code: true, icon: "file" })),
    follow: [[path, tag]] };
}

// listPath is the page's path with the filters query names.
const listPath = (org, query) => "/" + org.slug + "/artifacts" + (query.size ? "?" + query : "");

// showArtifacts draws the organization's artifacts (Figma "Artifacts"): those the viewer may list or read, newest
// change first, filtered by the page's query (repository, kind, mine) through the API and by title as typed, and
// follows them and the repositories it filters by while it shows.
async function showArtifacts(org, main) {
  const query = new URLSearchParams(location.search);
  const params = new URLSearchParams();
  if (query.get("repository")) params.set("repositoryID", query.get("repository"));
  if (query.get("kind")) params.set("kind", query.get("kind"));
  if (query.get("mine")) params.set("mine", "true");
  const paths = ["/orgs/" + org.slug + "/artifacts" + (params.size ? "?" + params : ""), "/orgs/" + org.slug + "/repos"];
  const answers = await Promise.all(paths.map((path) => readTagged(path)));
  const [list, repos] = [answers[0].data.artifacts, answers[1].data.repositories];
  list.forEach(knowTitle);
  const reposByID = new Map(repos.map((r) => [r.id, r]));
  const repoCount = new Set(list.filter((a) => a.repository).map((a) => a.repository.id)).size;
  const description = list.length + (list.length === 1 ? " artifact" : " artifacts") + " across " + repoCount + (repoCount === 1 ? " repository" : " repositories") + " · what agents produced for you and your organization";
  const header = pageHeader({ title: "Artifacts", description });
  const follow = () => {
    const drawn = main.firstElementChild;
    const still = () => drawn.isConnected;
    followLists(paths.map((path, i) => [path, answers[i].tag]), still, () => drawAgain(() => showArtifacts(org, main), still));
  };
  if (!list.length && !query.size) {
    main.replaceChildren(header, emptyCard("No artifacts yet", "Ask an agent in a conversation for a document, a diagram, a report or a page, and it shows here."));
    return follow();
  }
  const refilter = (q) => go(listPath(org, q), true);
  const tbody = h("tbody", {});
  const none = h("p", { class: "cell-muted", hidden: true }, "No artifact matches.");
  const filter = search("Filter artifacts", () => draw());
  const table = h("table", { class: "table" }, h("thead", {}, h("tr", {}, ["Name", "Repository", "Produced by", "Access", "Updated"].map((t) => h("th", {}, t)))), tbody);
  const row = (a) => h("tr", {}, nameCell(org, a, "file", [formats[a.mediaType], kinds[a.kind].word].filter(Boolean).join(" · ")),
    h("td", {}, a.repository ? h("a", { href: base + org.slug + "/" + a.repository.slug, "data-nav": "" }, h("code", { class: "cell-mono" }, a.repository.slug))
      : h("span", { class: "cell-muted" }, listedOnly(a) ? "" : "None")),
    h("td", {}, producer(org, a)), accessCell(a, a.repository && reposByID.get(a.repository.id), false), h("td", { class: "cell-muted" }, a.updatedAt ? updatedLabel(a.updatedAt) : ""));
  const rows = new Map(list.map((a) => [a, row(a)]));
  const count = h("span", { class: "filters-count" });
  const draw = () => {
    const shownArtifacts = list.filter(filter.matches);
    tbody.replaceChildren(...shownArtifacts.map((a) => rows.get(a)));
    table.hidden = !shownArtifacts.length;
    none.hidden = !!shownArtifacts.length;
    count.textContent = shownArtifacts.length === 1 ? "1 artifact" : shownArtifacts.length + " artifacts";
  };
  const showMine = (on) => {
    const q = new URLSearchParams(location.search);
    if (on) q.set("mine", "1");
    else q.delete("mine");
    refilter(q);
  };
  const scope = h("div", { class: "segmented artifact-scope", role: "group", "aria-label": "Whose" },
    h("button", { type: "button", "aria-pressed": String(!query.get("mine")), onclick: () => showMine(false) }, "All"),
    h("button", { type: "button", "aria-pressed": String(!!query.get("mine")), onclick: () => showMine(true) }, "Mine"));
  const repoOptions = [{ value: "", word: "Any repository" }, ...repos.map((r) => ({ value: r.id, word: r.slug, lead: icon("folder-git-2") }))];
  draw();
  main.replaceChildren(header, h("div", { class: "filters" }, filter.el, h("span", { class: "artifact-spacer" }),
    filterMenu("repository", "folder-git-2", "Any repository", repoOptions, refilter), scope,
    filterMenu("kind", "file", "Any kind", kindOptions("Any kind"), refilter), count), table, none);
  follow();
}
