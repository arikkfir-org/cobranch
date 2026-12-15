import { api } from "../../../lib/api.js";
import { openDialog } from "../../../lib/dialog.js";
import { h } from "../../../lib/dom.js";
import { checkbox, failure, field, input, selectBox, textarea } from "../../../lib/forms.js";
import { icon } from "../../../lib/icons.js";
import { drawAgain, followLists, readTagged } from "../../../lib/live.js";
import { principal } from "../../../lib/principal.js";
import { instructionsLine, patternText, reviewerBody, takesWords } from "../../../lib/reviewerdata.js";
import { reviewerCell, reviewsCell, sectionHeader } from "../../../lib/reviewers.js";
import { render } from "../../../lib/router.js";

export const tab = { label: "Reviewers", order: 45 };
export const view = "organization.settings";
export default ({ org, main, can, actions }) => showReviewers(org, main, can, actions);

// showReviewers lists the organization's reviewers (Settings · Reviewers): each one's agent, whether its approval is
// required, its instructions, the pushes its patterns take in and the repositories they take today, with Add reviewer
// in the heading's actions and each row's Change and Delete for a viewer with org.manage. It follows them while they
// show: once they change, it draws the page again, once no dialog is open.
async function showReviewers(org, main, can, actions) {
  const path = "/orgs/" + org.slug + "/reviewers";
  const manage = can("org.manage");
  const error = failure();
  const { data, tag } = await readTagged(path);
  const list = data.reviewers;
  const add = () => h("button", { class: "btn btn-primary", type: "button", onclick: () => reviewerDialog(org, path, null).catch(error.fail) },
    icon("plus"), "Add reviewer");
  if (actions) actions.replaceChildren(manage ? add() : "");
  const ghost = (label, onclick) => h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick }, label);
  const item = (r) => path + "/" + r.id;
  const row = (r) => {
    const [count, slugs] = takesWords(r);
    return h("tr", {},
      reviewerCell(principal(r.agent, { agent: true, org }), r.required ? h("span", { class: "tag" }, "Required") : null, instructionsLine(r)),
      reviewsCell(r),
      h("td", { class: "cell-two-lines" }, h("span", {}, count), slugs ? h("span", { class: "cell-mono", title: r.takes.join(", ") }, slugs) : null),
      manage ? h("td", { class: "cell-actions" }, ghost("Change", () => reviewerDialog(org, item(r), r).catch(error.fail)),
        ghost("Delete", () => deleteReviewer(item(r), r))) : null);
  };
  main.replaceChildren(error.el,
    sectionHeader("Reviewers", "Each reviewer has one of the organization’s agents review the pushes its patterns take in, and its approval counts toward merging. " +
      "A repository adds its own in main’s /cobranch.yaml, and can’t turn these off."),
    list.length ? h("table", { class: "table reviewers-table reviewers-table-org" },
      h("thead", {}, h("tr", {}, h("th", {}, "Reviewer"), h("th", {}, "Reviews"), h("th", {}, "Takes today"), manage ? h("th", { "aria-label": "Actions" }) : null)),
      h("tbody", {}, list.map(row)))
      : h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("badge-check")), h("h2", { class: "empty-title" }, "No reviewers yet"),
        h("p", { class: "empty-description" }, "Nothing reviews the organization’s pushes until you add a reviewer here, or a repository adds one under reviewers in its main /cobranch.yaml."),
        manage ? add() : null));
  const still = () => error.el.isConnected;
  followLists([[path, tag]], still, () => drawAgain(render, still));
}

// deleteReviewer asks before it deletes reviewer r at item, at the version the page shows.
function deleteReviewer(item, r) {
  const [count] = takesWords(r);
  openDialog({ title: "Delete the reviewer of " + r.agent.displayName + "?", action: "Delete reviewer", danger: true,
    body: h("p", {}, r.agent.displayName + " stops reviewing the pushes of " + (r.takes.length ? count.replace(/^All/, "all") : "the repositories its patterns take") +
      ", and no branch requires its approval through it any more. Its reviews so far stay, and so does the agent."),
    submit: () => api("DELETE", item, undefined, { "If-Match": '"' + r.version + '"' }).then(render) });
}

// reviewerDialog adds a reviewer at path, or changes reviewer r at it from the version shown: its agent, one of the
// organization's own, picked by name and sent by its username; whether its approval is required; the patterns of the
// pushes it reviews; its instructions and the files it reads as more; and the most diff lines it reviews.
async function reviewerDialog(org, path, r) {
  const agents = (await api("GET", "/orgs/" + org.slug + "/agents")).agents.filter((a) => !a.repositoryID && !a.retiredAt);
  const current = r ? r.agent.username : null;
  const agent = h("select", { name: "agent", required: true },
    agents.map((a) => h("option", { value: a.username, selected: a.username === current }, a.name)));
  const required = h("input", { type: "checkbox", name: "required", checked: !!(r && r.required) });
  // filled is a Textarea holding text, which a textarea takes as its value rather than as an attribute.
  const filled = (attrs, text) => Object.assign(textarea({ rows: 4, ...attrs }), { value: text || "" });
  const list = (name, text) => filled({ name, spellcheck: false }, text);
  const repositories = list("repositories", patternText(r && r.repositories));
  const branches = list("branches", patternText(r && r.branches));
  const paths = list("paths", patternText(r && r.paths));
  const instructions = filled({ name: "instructions", maxlength: 20000 }, r && r.instructions);
  const include = list("include", ((r && r.include) || []).join("\n"));
  const maxDiffLines = input({ name: "maxDiffLines", type: "number", min: 1, max: 20000, placeholder: "5000", value: r ? r.maxDiffLines : null });
  const body = [
    field("Agent", selectBox(agent), "One of the organization’s agents. Its model, instructions and secrets are its own."),
    checkbox(required, "Required: its approval is required on every branch it reviews"),
    h("div", { class: "reviewer-pushes" }, h("span", { class: "reviewer-pushes-title" }, "Pushes it reviews"),
      h("div", { class: "reviewer-pushes-lists" }, field("Repositories", repositories), field("Branches", branches), field("Paths", paths)),
      h("span", { class: "field-help" }, "One pattern a line: * matches within a name, ** across slashes, and a pattern that starts with ! leaves out what it matches. " +
        "An empty list takes everything.")),
    field("Instructions", instructions, "Added to the agent’s own instructions for these reviews, in Markdown, up to 20,000 characters."),
    h("div", { class: "reviewer-include" }, field("Include", include, "Files of each repository’s main it reads as instructions, one a line, up to 20."),
      field("Max diff lines", maxDiffLines, "A larger change gets a Neutral review that says so.")),
  ];
  const send = () => {
    const sent = reviewerBody({ agent: agent.value, required: required.checked, repositories: repositories.value, branches: branches.value,
      paths: paths.value, instructions: instructions.value, include: include.value, maxDiffLines: maxDiffLines.value }, !!r);
    return r ? api("PATCH", path, sent, { "If-Match": '"' + r.version + '"', "Content-Type": "application/merge-patch+json" }) : api("POST", path, sent);
  };
  openDialog({ title: r ? "Change reviewer" : "Add reviewer", action: r ? "Save" : "Add", body, submit: () => send().then(render) }).classList.add("reviewer-dialog");
  agent.focus();
}
