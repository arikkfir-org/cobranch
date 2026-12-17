import { api } from "../../lib/api.js";
import { archivedCount, archivedList, stateSwitch } from "../../lib/archived.js";
import { autoMergedFor } from "../../lib/automerge.js";
import { archiveDialog, branchBadge, checkShort, mayArchive, processingWhat } from "../../lib/branches.js";
import { copyBranchName } from "../../lib/code.js";
import { h } from "../../lib/dom.js";
import { fromNow, plural, shortSHA } from "../../lib/format.js";
import { icon } from "../../lib/icons.js";
import { readTagged } from "../../lib/live.js";
import { author as authorPrincipal, authorFace, principal } from "../../lib/principal.js";
import { reviewsWords } from "../../lib/reviewerdata.js";
import { render } from "../../lib/router.js";
import { config, me } from "../../lib/state.js";

export const nav = { label: "Branches", order: 0 };
export const view = "repository.branches";
// count is how many branches the repository has besides main, each a request to merge into it.
export const count = ({ path }) => listBranches(path).then(({ branches }) => branches.filter((b) => b.status).length);
export default (ctx) => repositoryBranches(ctx);

// listBranches reads the repository's branches at path, and their ETag, once for a page and its tab's count: the one
// that reads second within two seconds takes what the first read, and leaves nothing to take after it, so that a page
// drawn again reads them afresh.
let cachedBranches = null;
function listBranches(path) {
  const cachedRead = cachedBranches && cachedBranches.path === path && Date.now() - cachedBranches.at <= 2000 ? cachedBranches.read : null;
  cachedBranches = cachedRead ? null : { path, at: Date.now(), read: readTagged(path + "/branches").then(({ data, tag }) => ({ branches: data.branches, tag })) };
  return cachedRead || cachedBranches.read;
}

// repositoryBranches is the repository's first tab, as the Repository screen draws it: the switch between its active
// branches and its archived ones, with how many each has; its branches, filtered by
// name and by what they are, main above the rest, each but main with Archive for a viewer who may archive it, and beside
// them what a merge into main needs and the environments branches deliver to. A repository nothing was pushed to says how to push its first commit. It follows the branches,
// which it draws in the API's order, as they change, and the archived branches' count. With state=archived in its
// address it shows the archived branches in their place (lib/archived.js).
export async function repositoryBranches(ctx) {
  const { at, root, path, follow } = ctx;
  const archivedShown = new URLSearchParams(location.search).get("state") === "archived";
  const [{ branches, tag }, environments, archived] = await Promise.all([listBranches(path),
    api("GET", path + "/environments").then((d) => d.environments, () => []), archivedShown ? null : archivedCount(path)]);
  follow(path + "/branches", tag);
  if (archivedShown) {
    const main = branches.find((b) => !b.status);
    return [h("div", { class: "branches-page" }, h("div", { class: "branches-main" }, await archivedList(ctx, branches.filter((b) => b.status).length)),
      h("div", { class: "branches-side" }, main ? mergeCard(ctx, main) : null, environmentsCard(at, root, environments)))];
  }
  if (archived.tag) follow(path + "/archived-branches?limit=1", archived.tag);
  // A repository with no live branch may still have archived ones: the switch keeps them in reach.
  if (!branches.length) return [archived.archivedCount ? h("div", { class: "branch-filters" }, stateSwitch(root, false, 0, archived.archivedCount)) : null,
    h("section", { class: "card empty-centred" }, h("div", { class: "empty" }, h("span", { class: "empty-icon" }, icon("git-branch")),
      h("h2", { class: "empty-title" }, archived.archivedCount ? "No active branches" : "No branches yet"),
      h("p", { class: "empty-description" }, archived.archivedCount ? "Every branch of this repository is archived. Push main: every other branch is then a request to merge into it."
        : "Nothing has been pushed to this repository. Clone it and push main: every other branch is then a request to merge into it.")))];
  const main = branches.find((b) => !b.status);
  const others = branches.filter((b) => b.status);
  const rows = others.map((b) => [b, branchRow(ctx, b)]);
  const none = h("li", { class: "branch-row", hidden: true }, h("span", { class: "row-meta" }, "No branches match."));
  const list = others.length ? h("ul", { class: "list" }, rows.map(([, el]) => el), none)
    : h("div", { class: "card-body" }, h("p", { class: "muted" }, "No branches besides main yet. Push one, and it shows here as a request to merge into main."));
  return [h("div", { class: "branches-page" },
    h("div", { class: "branches-main" }, branchFilters(rows, none, stateSwitch(root, false, others.length, archived.archivedCount)),
      main ? h("ul", { class: "list" }, branchRow(ctx, main)) : null,
      h("section", { class: "card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Branches"), h("span", { class: "card-meta" }, "Into main")), list)),
    h("div", { class: "branches-side" }, main ? mergeCard(ctx, main) : null, environmentsCard(at, root, environments)))];
}

// branchFilters filters rows, each a branch and its row, by a part of its name and by what it is: all, Ready, Blocked,
// or the signed-in viewer's own, those whose head they wrote; none shows when no row is left. states, the switch to the
// archived branches, leads them.
function branchFilters(rows, none, states) {
  const groups = [["All", () => true], ["Ready", (b) => b.status === "ready"], ["Blocked", (b) => b.status === "blocked"],
    me ? ["Mine", (b) => !!(b.commit && b.commit.author.principal && b.commit.author.principal.id === me.id)] : null].filter(Boolean);
  let group = groups[0], text = "";
  const apply = () => {
    let visibleCount = 0;
    for (const [b, el] of rows) {
      el.hidden = !(group[1](b) && b.name.toLowerCase().includes(text));
      if (!el.hidden) visibleCount++;
    }
    none.hidden = visibleCount > 0 || !rows.length;
  };
  const buttons = groups.map((g) => h("button", { class: "btn btn-sm" + (g === group ? "" : " btn-ghost"), type: "button", "aria-pressed": String(g === group),
    onclick: () => {
      group = g;
      buttons.forEach((button, i) => {
        button.className = "btn btn-sm" + (groups[i] === g ? "" : " btn-ghost");
        button.setAttribute("aria-pressed", String(groups[i] === g));
      });
      apply();
    } }, g[0] + " " + rows.filter(([b]) => g[1](b)).length));
  return h("div", { class: "branch-filters" }, states,
    h("label", { class: "input branch-filter" }, icon("search"), h("input", { type: "search", placeholder: "Filter branches", "aria-label": "Filter branches",
      oninput: (e) => { text = e.target.value.trim().toLowerCase(); apply(); } })),
    h("div", { class: "branch-groups", role: "group", "aria-label": "Show branches" }, buttons));
}

// branchRow is a branch as a Branch row: its name, over what it would merge, when it moved and by whose head, and
// where it stands; Auto-merge while it merges by itself once Ready, its status, the avatar of its head's author, and
// Archive for a viewer who may archive it, which asks as the branch's page does and leaves the repository's branches
// drawn without it.
// Copy branch name follows the name.
function branchRow({ org, path, at, can }, b) {
  const author = b.commit && b.commit.author;
  const meta = h("span", { class: "row-meta" }, branchMeta(b));
  meta.title = meta.textContent;
  const label = "Archive " + b.name;
  return h("li", { class: "branch-row" }, icon("git-branch"),
    h("div", { class: "row-text" }, h("span", { class: "row-name" }, h("a", { class: "row-title", href: at.branchPage(b.name), "data-nav": "" }, b.name),
      copyBranchName(b.name)), meta),
    b.autoMerge ? h("span", { class: "badge-quiet tone-info", title: "Merges by itself once Ready, for " + b.autoMerge.holder.displayName }, "Auto-merge") : null,
    b.status ? branchBadge(b.status) : null, author ? authorFace(author) : null,
    mayArchive(b, can) ? h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": label, title: label,
      onclick: () => archiveDialog({ org, path }, b, render) }, icon("archive")) : null);
}

// branchMeta is the line under a branch's name in its row: main's head, or what a branch would merge, when it moved
// and by whose head, and what holds it back or how it stands.
function branchMeta(b) {
  const author = b.commit && b.commit.author;
  const by = author ? [" by ", authorPrincipal(author)] : "";
  if (!b.status) return ["Default branch · " + shortSHA(b.head) + " · updated " + fromNow(b.updatedAt), by];
  if (b.status === "merged") {
    const holder = autoMergedFor(b);
    return ["Merged", holder ? [" automatically, for ", principal(holder)] : b.merge && b.merge.by ? [" by ", principal(b.merge.by)] : "", " " +
      fromNow(b.merge ? b.merge.at : b.updatedAt) + " · archive it to tear down its environments"];
  }
  if (b.ahead === undefined) return ["Pushed " + fromNow(b.updatedAt), by, " · working out what it would merge"];
  if (!b.ahead) return "No commits ahead of " + b.base + " · created " + fromNow(b.createdAt);
  const notes = { blocked: () => { const c = b.checks.find((c) => !c.met); return c ? checkShort(b, c) : null; }, processing: () => processingWhat(b),
    ready: () => { const a = b.checks.find((c) => c.kind === "approvals"); return a && a.count ? plural(a.count, "approval") : null; } };
  const note = notes[b.status] && notes[b.status]();
  return [plural(b.ahead, "commit") + " · updated " + fromNow(b.updatedAt), by, note ? " · " + note : ""];
}

// mergeCard is what a merge into main needs (Fact rows, until the Patterns page draws them): the annotations main's
// /cobranch.yaml requires on a branch's head, the reviews, linear history, and where to clone the repository from.
export function mergeCard({ org, repo }, main) {
  const r = main.requirements;
  const requires = r && r.annotations.length ? h("span", { class: "fact-row-tags" }, r.annotations.map((n) => h("span", { class: "tag" }, n)))
    : "Nothing besides being up to date";
  const reviews = reviewsWords(r && r.reviews);
  const url = config.gitURL ? config.gitURL + "/" + org.slug + "/" + repo.slug + ".git" : config.gitSSHURL ? config.gitSSHURL + "/" + org.slug + "/" + repo.slug + ".git" : null;
  return h("section", { class: "card" },
    h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Merge into main")),
    h("dl", { class: "fact-rows" }, factRow("Requires", requires), factRow("Reviews", reviews),
      factRow("History", r && r.linearHistory ? "Linear history required" : "Linear history not required"),
      url ? factRow("Clone", h("code", { class: "fact-row-mono", title: url }, url.replace(/^https?:\/\//, ""))) : null));
}
// factRow is a label and its value, as a Fact row.
const factRow = (label, value) => h("div", { class: "fact-row" }, h("dt", {}, label), h("dd", {}, value));

// environmentsCard lists the environments the repository's branches deliver to, each its branch's name and how it
// stands (Environment rows, until the Patterns page draws them), with a link to Delivery.
// Copy branch name follows each name.
function environmentsCard(at, root, environments) {
  const targets = new Set(environments.map((e) => e.target.id)).size;
  return h("section", { class: "card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Environments"),
    h("a", { class: "card-meta card-link", href: root + "/environments", "data-nav": "" }, "Delivery")),
  environments.length ? h("ul", { class: "list" }, environments.map((e) => h("li", { class: "environment-row" },
    h("span", { class: "row-name" }, h("a", { class: "row-mono", href: at.environment(e.id), "data-nav": "", title: e.target.displayName + " · " + e.branch },
      targets > 1 ? e.target.displayName + " · " + e.branch : e.branch), copyBranchName(e.branch)),
    environmentTag(e))))
    : h("div", { class: "card-body" }, h("p", { class: "muted" }, "None yet. Each target main's /cobranch.yaml declares under delivery makes one for every branch it matches.")));
}

// environmentTag is how an environment stands, as a tag: Paused, its health when it is degraded or missing, Syncing
// while a delivery runs, else Synced, Error once the controller gave up, or Drift.
function environmentTag(e) {
  const [tone, word] = e.paused ? ["neutral", "Paused"] : e.health === "degraded" ? ["danger", "Degraded"] : e.health === "missing" ? ["danger", "Missing"]
    : e.latestDelivery && ["queued", "rendering", "applying"].includes(e.latestDelivery.state) ? ["info", "Syncing"] : e.state === "sync" ? ["success", "Synced"] : e.state === "error" ? ["danger", "Error"] : ["neutral", "Drift"];
  return h("span", { class: "tag tone-" + tone }, word);
}
