import { annotationStatuses } from "../../lib/annotations.js";
import { plainText } from "../../lib/ansi.js";
import { api, apiPage } from "../../lib/api.js";
import { copyBranchName } from "../../lib/code.js";
import { diffView } from "../../lib/diff.js";
import { h } from "../../lib/dom.js";
import { foldedFiles } from "../../lib/folds.js";
import { fromNow, plural, shortSHA, whenExactly } from "../../lib/format.js";
import { icon } from "../../lib/icons.js";
import { readTagged } from "../../lib/live.js";
import { popover } from "../../lib/menu.js";
import { visiting } from "../../lib/organization.js";
import { author, principal } from "../../lib/principal.js";
import { commitReviews } from "../../lib/reviews.js";
import { render } from "../../lib/router.js";
import { me } from "../../lib/state.js";

export const under = "";
export const accepts = (rest) => rest.length === 1;
export const crumbs = ({ rest }) => [{ label: shortSHA(rest[0]) }];
export default ({ org, path, at, rest, can, fail, follow }) => repositoryCommit(org, path, at, rest[0], can, fail, follow);

// repositoryCommit is a commit's page, as the Commit screens draw it: its subject beside Browse files and its SHA,
// its message's body, who wrote, committed and pushed it, the branch that brought it, and its parents, the annotations
// principals set on it and its jobs, then its changes, whose files its viewer collapses (kept in this browser for the
// commit), and the reviews of it, which a reviewer submits on its branch.
// It follows its annotations and its reviews with follow(path, tag). A visitor reads only the commits a live branch or
// tag reaches, so one the API answers 404 for is not public to them, as far as they can tell.
async function repositoryCommit(org, path, at, sha, can, fail, follow) {
  const commit = path + "/commits/" + encodeURIComponent(sha);
  let c;
  try {
    const [commitData, annotations, reviews] = await Promise.all([api("GET", commit), readTagged(commit + "/annotations"), readTagged(commit + "/reviews")]);
    c = commitData;
    follow(commit + "/annotations", annotations.tag);
    follow(commit + "/reviews", reviews.tag);
  } catch (err) {
    if (err.status !== 404 && err.status !== 400) throw err;
    if (visiting(org)) return [noCommit("lock", "No public commit " + shortSHA(sha), "Visitors read the commits a live branch or tag reaches. None of this repository’s reaches " + shortSHA(sha) + ", or it holds no such commit.")];
    return [noCommit("git-commit-horizontal", "No commit " + shortSHA(sha), "This repository holds no commit " + shortSHA(sha) + ". It may live on a branch that was deleted, or in another repository.")];
  }
  const [first, ...rest] = c.message.split("\n");
  const body = rest.filter((line) => !coAuthor.test(line)).join("\n").trim();
  const jobs = commitJobs(path, at, c, can, fail);
  const header = h("header", { class: "commit-header" },
    h("div", { class: "commit-title-line" }, h("h1", { class: "commit-title" }, first || "(no message)"),
      h("a", { class: "btn", href: at.tree(c.sha, ""), "data-nav": "" }, icon("folder"), "Browse files"), shaButton(c.sha)),
    body ? h("p", { class: "commit-body" }, body) : null, commitMeta(at, c), jobs.line);
  const branch = (c.push.branches || [])[0]; // a REST server of the release before answers none, mid-upgrade
  const reviews = c.reviews.length ? commitReviews(path, c, (p) => p !== "reviews.submit" && can(p), fail, null) : null;
  if (reviews && branch) reviews.querySelector(".card-header").append(h("a", { class: "card-meta", href: at.changes(branch), "data-nav": "" }, "Review on " + branch));
  const folds = foldedFiles(foldsKeyPrefix + path + "/commits/" + c.sha);
  // The page draws once its jobs are counted too, so its jobs line draws with them.
  const [diff] = await Promise.all([diffView(path + "/commits/" + c.sha + "/diff", at, null, null, null, null, folds), jobs.counted]);
  return [header, ...diff, reviews].filter(Boolean);
}

// foldsKeyPrefix starts the key under which this browser keeps the files its viewer collapsed on a commit's page,
// before the commit's API path, which names its organization, its repository and its SHA.
const foldsKeyPrefix = "cobranch.diff.folded:";

// noCommit is the Empty state a commit's page shows in place of a commit it can't read.
const noCommit = (glyph, title, text) => h("section", { class: "card empty-centred" }, h("div", { class: "empty" }, h("span", { class: "empty-icon" }, icon(glyph)),
  h("h2", { class: "empty-title" }, title), h("p", { class: "empty-description" }, text)));

// coAuthor is a Co-authored-by trailer: the meta line names its people, so the body leaves it out.
const coAuthor = /^co-authored-by:\s*(.*?)\s*(<[^>]*>)?\s*$/i;

// shaButton is the button that shows a commit's short SHA and copies the whole, showing a check for two seconds once
// it has.
function shaButton(sha) {
  const glyph = h("span", { class: "commit-sha-icon" }, icon("copy"));
  const button = h("button", { class: "btn", type: "button", title: "Copy " + sha, "aria-label": "Copy the commit's SHA, " + sha }, glyph, shortSHA(sha));
  button.onclick = () => navigator.clipboard.writeText(sha).then(() => {
    glyph.replaceChildren(icon("check"));
    setTimeout(() => glyph.replaceChildren(icon("copy")), 2000);
  }, () => {});
  return button;
}

// commitMeta is the line under a commit's body: who wrote it and when it was committed, the branch that brought it,
// live or archived, its parents, who committed it when someone else did, who pushed it and how, whether it is signed,
// and the people its message names as co-authors.
function commitMeta(at, c) {
  const samePerson = (a, b) => (a.principal && b.principal ? a.principal.id === b.principal.id : a.name === b.name && a.email === b.email);
  const parents = c.parents.map((p, i) => [i ? ", " : null, h("a", { href: at.commit(p), "data-nav": "" }, shortSHA(p))]);
  const pusher = c.push.pusher ? principal(c.push.pusher) : "a user since gone";
  const how = c.push.transport === "api" ? " through the API" : " over " + c.push.transport.toUpperCase();
  const coAuthors = c.message.split("\n").map((line) => line.match(coAuthor)).filter((m) => m && m[1]).map((m) => m[1]);
  const clause = (...parts) => h("span", { class: "commit-meta-part" }, ...parts);
  return h("p", { class: "commit-meta" },
    clause(author(c.author),
      h("span", { title: "Written " + whenExactly(c.author.at) + ", committed " + whenExactly(c.committer.at) }, "committed " + fromNow(c.committer.at) + (c.branch ? " on" : "")),
      c.branch ? broughtBy(at, c.branch) : null),
    parents.length ? clause(h("span", {}, c.parents.length > 1 ? "· parents" : "· parent"), h("span", { class: "commit-meta-shas" }, parents)) : null,
    samePerson(c.author, c.committer) ? null : clause(h("span", {}, "· committed by "), author(c.committer)),
    clause(h("span", { title: "Pushed " + whenExactly(c.push.at) }, "· pushed by ", pusher, how,
      c.signature ? h("span", { title: "Cobranch doesn't check signatures yet" }, ", signed") : null)),
    coAuthors.length ? clause(h("span", {}, "· Co-authored-by " + coAuthors.join(", "))) : null);
}

// broughtBy is b, the branch that brought a commit, on its meta line: its live status icon and its name, which links
// its page, or for an archived branch the Archived icon, its name, which links its archived page, and Archived.
// Copy branch name follows the name.
const broughtBy = (at, b) => b.archived ? [at.branchIcon(b), h("a", { href: at.archived(b.id), "data-nav": "" }, b.name), copyBranchName(b.name), h("span", { class: "tag" }, "Archived")]
  : [at.branchIcon(b), h("a", { href: at.branchPage(b.name), "data-nav": "" }, b.name), copyBranchName(b.name)];

// annotationWords are what a commit's Jobs line says of each annotation's status, after its name.
const annotationWords = { pending: "pending", in_progress: "running", failed: "failed", successful: "passed" };

// commitJobs is the line of a commit's annotations, each a badge whose menu opens its details and deletes it for a
// viewer who may (its principal with annotations.write, anyone with annotations.delete_any), then the jobs that ran
// on it, once counted; with neither, it hides. It answers the line and the promise of its count, which never rejects.
function commitJobs(path, at, c, can, fail) {
  const deletable = (a) => can("annotations.delete_any") || (can("annotations.write") && a.principal && a.principal.id === me.id);
  // It deletes the version it shows: one changed meanwhile is refused, saying so.
  const remove = (a) => api("DELETE", path + "/commits/" + c.sha + "/annotations/" + encodeURIComponent(a.name), undefined, { "If-Match": `"${a.version}"` })
    .then(render).catch(fail);
  const badge = (a) => {
    const s = annotationStatuses[a.status];
    const label = a.name + " " + annotationWords[a.status];
    const title = (a.summary ? plainText(a.summary) + " · " : "") + (a.principal ? "Set by " + a.principal.displayName : "Set by a principal since gone");
    if (!a.link && !deletable(a)) return h("span", { class: "badge-quiet tone-" + s.tone, title }, label);
    const button = h("button", { class: "badge-quiet commit-annotation tone-" + s.tone, type: "button", title, "aria-haspopup": "menu" }, label);
    button.onclick = () => popover(button, "start", (close) => [
      a.link ? h("a", { class: "menu-item", href: a.link, target: "_blank", rel: "noopener noreferrer", role: "menuitem", onclick: close }, icon("link"), h("span", {}, "Open " + a.name)) : null,
      deletable(a) ? h("button", { class: "menu-item menu-item-danger", type: "button", role: "menuitem",
        onclick: () => { close(); if (confirm("Delete annotation " + a.name + " of " + shortSHA(c.sha) + "?")) remove(a); } }, icon("trash-2"), h("span", {}, "Delete annotation")) : null])
      ?.classList.add("commit-annotation-menu");
    return button;
  };
  const jobs = h("a", { class: "commit-jobs-link", href: at.runs(c.sha), "data-nav": "", hidden: true });
  const line = h("div", { class: "commit-jobs", hidden: !c.annotations.length }, c.annotations.map(badge), jobs);
  // A count that fails to arrive leaves the line without one.
  const counted = apiPage(path + "/runs?" + new URLSearchParams({ sha: c.sha })).then((page) => {
    const n = page.data.runs.length;
    if (!n) return;
    jobs.textContent = (page.next ? n + "+ jobs" : plural(n, "job")) + " on this commit";
    jobs.hidden = false;
    line.hidden = false;
  }, () => {});
  return { line, counted };
}
