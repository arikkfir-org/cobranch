import { annotationIcons } from "./annotations.js";
import { broughtByLink } from "./branches.js";
import { copyBranchName, copyIcon } from "./code.js";
import { h } from "./dom.js";
import { fromNow, plural, shortSHA, subject, whenExactly } from "./format.js";
import { authorParts } from "./principal.js";

// commitListRow makes a Commit row of a commit, in a card's list: its author's avatar, its subject over who wrote it
// and when it was committed, or merged with how many parents, the branch that brought it, unless that is the live
// branch shown, whose list it is, its annotations' icons, its short SHA and a button that copies the whole.
// Copy branch name follows the branch that brought it.
export const commitListRow = (at, shownBranch) => (c) => {
  const who = authorParts(c.author, { size: 24 });
  return h("li", { class: "commit-row" }, who.avatar,
    h("div", { class: "row-text" }, h("a", { class: "row-title", href: at.commit(c.sha), "data-nav": "" }, subject(c.message)),
      h("span", { class: "row-meta" }, who.name, h("span", { title: whenExactly(c.committer.at) },
        c.parents.length > 1 ? " merged " + fromNow(c.committer.at) + " · " + plural(c.parents.length, "parent") : " committed " + fromNow(c.committer.at)))),
    c.branch && !(c.branch.name === shownBranch && !c.branch.archived) ? [broughtByLink(at, c.branch), copyBranchName(c.branch.name)] : null,
    annotationIcons(c.annotations), h("a", { class: "row-mono", href: at.commit(c.sha), "data-nav": "" }, shortSHA(c.sha)), copyIcon(c.sha, "Copy the commit's SHA"));
};
