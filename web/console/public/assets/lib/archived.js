import { api, apiPage } from "./api.js";
import { autoMergedFor, autoMergedHow } from "./automerge.js";
import { branchBadge, branchNumber } from "./branches.js";
import { copyBranchName } from "./code.js";
import { openDialog } from "./dialog.js";
import { h } from "./dom.js";
import { field, input } from "./forms.js";
import { fromNow, shortSHA, whenExactly } from "./format.js";
import { icon } from "./icons.js";
import { popover } from "./menu.js";
import { principal, principalFace } from "./principal.js";
import { go } from "./router.js";
import { base, follows, me } from "./state.js";

// archivedCount reads how many archived branches the repository at path has, and the ETag of the read, which a page
// that shows the count follows; undefined from an API that doesn't count them yet, or when the read fails, which
// leaves the count out.
export const archivedCount = (path) => apiPage(path + "/archived-branches?limit=1")
  .then((page) => ({ archivedCount: page.data.archivedCount, tag: page.tag }), () => ({}));

// archivedNamed finds the repository's branch of name archived last, among those whose names hold it, or null.
export async function archivedNamed(path, name) {
  for (let from = path + "/archived-branches?" + new URLSearchParams({ name, limit: "100" }); from;) {
    const page = await apiPage(from);
    const found = page.data.branches.find((b) => b.name === name);
    if (found) return found;
    from = page.next;
  }
  return null;
}

// stateSwitch is the Branches tab's switch between the repository's active branches and its archived ones (Segmented
// control, with counts): the one shown is pressed, the other opens it, and a count that isn't known stays out.
export function stateSwitch(root, archivedShown, activeCount, archivedCount) {
  const option = (label, count, shown, href) => h("button", { type: "button", "aria-pressed": String(shown), onclick: shown ? null : () => go(href.slice(base.length - 1)) },
    label, count === undefined ? null : h("span", { class: "segmented-count" }, count.toLocaleString()));
  return h("div", { class: "segmented branch-states", role: "group", "aria-label": "Branches shown" },
    option("Active", activeCount, !archivedShown, root), option("Archived", archivedCount, archivedShown, root + "?state=archived"));
}

// filterNames are the archived list's filters, which the address names beside state=archived: a part of a name, merged
// or not, a person, an issue's number, and the days it starts and ends on.
const filterNames = ["q", "merged", "person", "issue", "from", "to"];
// listPath is the list's path under the Console's root with the filters the address names now, each of changes set to
// its value, or dropped for none.
function listPath(changes) {
  const p = new URLSearchParams(location.search);
  for (const [name, value] of Object.entries(changes)) if (value) p.set(name, value); else p.delete(name);
  return "/" + location.pathname.slice(base.length) + (p.toString() ? "?" + p : "");
}
// day is the start of the day a date input names, in the viewer's time zone, moved on by days, as the API takes a time;
// null for no date, or one that is none.
function day(value, days = 0) {
  const d = /^\d{4}-\d{2}-\d{2}$/.test(value || "") ? new Date(value + "T00:00:00") : null;
  if (!d || Number.isNaN(d.getTime())) return null;
  d.setDate(d.getDate() + days);
  return d.toISOString();
}
// apiQuery is the API's query for the archived branches the filters params name keep: an issue by its number, however
// it is named, and the days from the first's start to the last's end.
function apiQuery(params) {
  const query = new URLSearchParams();
  if (params.get("q")) query.set("name", params.get("q"));
  if (["true", "false"].includes(params.get("merged"))) query.set("merged", params.get("merged"));
  if (params.get("person")) query.set("person", params.get("person"));
  const issue = /(\d+)\s*$/.exec(params.get("issue") || "");
  if (issue && Number(issue[1]) > 0) query.set("issue", String(Number(issue[1])));
  const since = day(params.get("from")), until = day(params.get("to"), 1);
  if (since) query.set("since", since);
  if (until && (!since || until > since)) query.set("until", until);
  return query;
}

// archivedList is the repository's archived branches as the Repository · Branches · Archived screen draws them, under
// the switch and their filters: Filter archived branches, a part of a name, as it is typed; All, Merged and Not
// merged; the person who archived, merged or wrote the head of them; the issue they worked on; and the days they were
// archived between. The address keeps the filters. They come newest archived first, a page at a time, Older branches
// adding the next. It follows the first page it shows with follow(path, tag), until the viewer reads older ones, which
// a page drawn again would drop.
export async function archivedList({ org, root, path, at, can, fail, follow }, activeCount) {
  const rows = h("ul", { class: "list" });
  const more = h("button", { class: "btn btn-sm", type: "button", hidden: true }, "Older branches");
  const card = h("section", { class: "card" }, h("div", { class: "card-header" }, h("h2", { class: "card-title" }, "Archived"), h("span", { class: "card-meta" }, "Newest first")),
    rows, h("div", { class: "branch-older" }, more));
  const none = h("section", { class: "card", hidden: true });
  const switchSlot = h("div", {});
  let next = null;
  let loadCount = 0;
  // show draws the branches the address's filters keep, and the switch with the count it read beside them. A later
  // show overtakes it: what it reads after one started draws nothing.
  async function show() {
    const generation = ++loadCount;
    // The list it replaces has no next page any more: Older branches waits for this one's.
    next = null;
    more.hidden = true;
    const params = new URLSearchParams(location.search);
    const first = path + "/archived-branches?" + apiQuery(params);
    let page;
    try {
      page = await apiPage(first);
    } catch (err) {
      if (generation === loadCount) fail(err);
      return;
    }
    if (generation !== loadCount) return;
    follow(first, page.tag);
    const total = page.data.archivedCount;
    switchSlot.replaceChildren(stateSwitch(root, true, activeCount, total));
    rows.replaceChildren(...page.data.branches.map((b) => archivedRow({ path, at, can }, b)));
    next = page.next;
    more.hidden = !next;
    card.hidden = !page.data.branches.length;
    none.hidden = !card.hidden;
    none.replaceChildren(...(none.hidden ? [] : [noneShown(params, total)]));
    // A repository with no archived branch has nothing to narrow.
    narrowing.hidden = total === 0;
  }
  more.addEventListener("click", async () => {
    if (!next) return;
    follows(null);
    more.disabled = true;
    // A show that started meanwhile drew another list: this page isn't its next.
    const generation = loadCount;
    try {
      const page = await apiPage(next);
      if (generation !== loadCount) return;
      rows.append(...page.data.branches.map((b) => archivedRow({ path, at, can }, b)));
      next = page.next;
      more.hidden = !next;
    } catch (err) {
      if (generation === loadCount) fail(err);
    } finally {
      more.disabled = false;
    }
  });
  const params = new URLSearchParams(location.search);
  let typing = 0;
  // typed keeps what a field holds in the address, once its typing pauses, and shows what it keeps.
  const typed = (name, field) => () => {
    clearTimeout(typing);
    typing = setTimeout(() => {
      history.replaceState(history.state, "", base + listPath({ [name]: field.value.trim() }).slice(1));
      show();
    }, 250);
  };
  const text = h("input", { type: "search", placeholder: "Filter archived branches", "aria-label": "Filter archived branches", value: params.get("q") || "" });
  text.oninput = typed("q", text);
  const merged = params.get("merged") || "";
  const groups = [["", "All"], ["true", "Merged"], ["false", "Not merged"]].map(([value, label]) => h("button", { class: "btn btn-sm" + (value === merged ? "" : " btn-ghost"),
    type: "button", "aria-pressed": String(value === merged), onclick: () => go(listPath({ merged: value }), true) }, label));
  // A visitor's organization comes without its issue key, so their hint names the number alone.
  const issue = h("input", { class: "input branch-filter-issue", type: "text", inputmode: "numeric", placeholder: "Issue number", "aria-label": "Issue number",
    title: "The number of the issue they worked on, such as 42" + (org.issueKey ? " or " + org.issueKey + "-42" : ""), value: params.get("issue") || "" });
  issue.oninput = typed("issue", issue);
  // A date field says what it is for until it holds a day: an empty one is a text field with a placeholder, which
  // turns into the browser's date field while it has the focus.
  const date = (name, label) => {
    const value = params.get(name) || "";
    const field = h("input", { class: "input branch-filter-date", type: value ? "date" : "text", placeholder: label, "aria-label": label, title: label, value });
    field.onfocus = () => { field.type = "date"; };
    field.onblur = () => { if (!field.value) field.type = "text"; };
    field.onchange = () => go(listPath({ [name]: field.value }), true);
    return field;
  };
  const narrowing = h("div", { class: "branch-filters" }, personFilter(org, params.get("person") || ""), issue, date("from", "Archived from"), date("to", "Archived until"));
  await show();
  return [h("div", { class: "branch-filters" }, switchSlot, h("label", { class: "input branch-filter" }, icon("search"), text),
    h("div", { class: "branch-groups", role: "group", "aria-label": "Show archived branches" }, groups)), narrowing, card, none];
}

// personFilter is the button that keeps the archived branches a person archived, merged or wrote the head of: Anyone,
// until its menu, of the viewer, then the organization's members and agents, names one. They are read when the menu
// first opens.
function personFilter(org, current) {
  const label = h("span", {}, me && current === me.id ? "Me" : current ? "One person" : "Anyone");
  const button = h("button", { class: "btn btn-sm", type: "button", "aria-haspopup": "menu", title: "Who archived, merged or wrote the head of them" }, label, icon("chevron-down"));
  const people = () => Promise.all([api("GET", "/orgs/" + org.slug + "/members").then((d) => d.members.map((m) => [m.userID, m.displayName])),
    api("GET", "/orgs/" + org.slug + "/agents").then((d) => d.agents.map((a) => [a.id, a.name]), () => [])])
    .then(([members, agents]) => [...members, ...agents].filter(([id]) => !me || id !== me.id).sort(([, x], [, y]) => x.localeCompare(y)));
  let peopleRead = null;
  const read = () => (peopleRead ||= people().catch((err) => { peopleRead = null; throw err; }));
  // The button names the person the address does, once the people arrive; until then, and when they don't, One person.
  if (current && !(me && current === me.id)) read().then((list) => { const found = list.find(([id]) => id === current); if (found) label.textContent = found[1]; }, () => {});
  button.addEventListener("click", async () => {
    // People who fail to arrive leave Anyone and the viewer in the menu, and the next click asks again.
    const list = await read().catch(() => []);
    popover(button, "start", (close) => {
      const item = ([value, name]) => h("button", { class: "menu-item", type: "button", role: "menuitemradio", "aria-checked": String(value === current),
        onclick: () => { close(); go(listPath({ person: value }), true); } }, h("span", {}, name));
      return [item(["", "Anyone"]), me ? item([me.id, "Me"]) : null, list.length ? h("hr", { class: "menu-divider" }) : null, list.map(item)];
    });
  });
  return button;
}

// archivedMeta is the line under an archived branch's name in its row: who archived it and when, and who merged it,
// or for whom it merged by itself, or that it never merged.
function archivedMeta(b) {
  const by = b.archivedBy ? [" by ", principal(b.archivedBy)] : "";
  const holder = autoMergedFor(b);
  const merger = holder ? [" " + autoMergedHow(b) + ", for ", principal(holder)] : b.merge && b.merge.by ? [" by ", principal(b.merge.by)] : "";
  return ["Archived", by, " " + fromNow(b.archivedAt) + " · ", b.merged ? ["merged", merger] : "never merged"];
}

// archivedRow is an archived branch as an Archived branch row: its name, linking to its page, over its number, who archived it and
// when; Merged or Not merged; the avatar of who archived it; and Restore, for a viewer who may push to the repository.
// Copy branch name follows the name.
function archivedRow({ path, at, can }, b) {
  const meta = archivedMeta(b);
  return h("li", { class: "archived-branch-row" }, icon("archive"),
    h("div", { class: "row-text" }, h("span", { class: "row-name" }, h("a", { class: "row-title", href: at.archived(b.id), "data-nav": "" }, b.name),
      copyBranchName(b.name)),
      h("span", { class: "row-meta", title: "Archived " + whenExactly(b.archivedAt) }, branchNumber(b), meta)),
    b.merged ? branchBadge("merged") : h("span", { class: "tag" }, "Not merged"), b.archivedBy ? principalFace(b.archivedBy) : null,
    can("repo.push") ? restoreButton(path, at, b) : null);
}

// restoreButton is Restore (a Ghost Small Button, archive-restore), which opens the dialog that restores b.
export const restoreButton = (path, at, b) => h("button", { class: "btn btn-ghost btn-sm", type: "button", title: "Restore " + b.name,
  onclick: () => restoreDialog(path, at, b) }, icon("archive-restore"), "Restore");

// restoreDialog asks for the name the archived branch b of the repository at path comes back under, the name it was
// archived with until another is typed, and restores it: the same branch, live again at the head it was archived at,
// whose page it then opens. A name a live branch has, as the dialog opens or once it asks, marks the field, which
// takes another; b restored meanwhile opens as the live branch it became (openRestored); any other refusal, such as a
// name the viewer may not push to, shows above it.
export function restoreDialog(path, at, b) {
  const own = "The name it was archived with, or another.";
  const name = input({ type: "text", value: b.name, required: true, autofocus: true, autocomplete: "off", spellcheck: "false" });
  const nameField = field("Name", name, own);
  const help = nameField.querySelector(".field-help");
  // taken marks the field for a name a live branch has, or clears it for none.
  const taken = (named) => {
    name.setAttribute("aria-invalid", String(!!named));
    help.textContent = named ? "A live branch is named " + named + ": give this one another name." : own;
  };
  name.addEventListener("input", () => taken(null));
  openDialog({ title: "Restore " + b.name, action: "Restore branch",
    body: [h("p", {}, "It comes back as the same branch at " + shortSHA(b.head) + ", with its conversation, reviews and linked issue. Its status is worked out again " +
      "against main, its environments are delivered and its jobs run."), nameField],
    submit: async () => {
      const wanted = name.value.trim();
      try {
        const restored = await api("POST", path + "/archived-branches/" + encodeURIComponent(b.id) + "/restore", { name: wanted });
        go(at.branchPage(restored.name).slice(base.length - 1));
      } catch (err) {
        if (err.code === "branch.not_found") return openRestored(path, at, b, err);
        if (err.code !== "branch.name_taken") throw err;
        taken(wanted);
        name.select();
        throw Object.assign(err, { shown: true });
      }
    } });
  // A live branch that has the name already asks for another before the viewer does. A read that fails leaves it to
  // the restoring to say.
  // b itself, restored meanwhile, is no other branch: Restore opens it.
  api("GET", path + "/branches/" + encodeURIComponent(b.name)).then((live) => {
    if (live.id === b.id || name.value.trim() !== b.name) return;
    taken(b.name);
    name.select();
  }, () => {});
}

// openRestored opens the live branch b became when another restoring brought it back meanwhile under the name it was
// archived with. Brought back under another name, or deleted, it is no archived branch any more, which err, the
// restoring's refusal, then says; a read of the live branch that fails says the same.
async function openRestored(path, at, b, err) {
  const live = await api("GET", path + "/branches/" + encodeURIComponent(b.name)).catch(() => null);
  if (live && live.id === b.id) return go(at.branchPage(live.name).slice(base.length - 1));
  throw Object.assign(err, { message: "It is no longer archived: it was restored under another name, or deleted, meanwhile." });
}

// noneShown is what the list shows in place of its card when it has no branch to show: none archived yet, or none the
// filters params name keep, of the archivedCount the repository has, with the way to clear them.
function noneShown(params, archivedCount) {
  if (!filterNames.some((n) => params.get(n))) {
    return h("div", { class: "empty-centred" }, h("div", { class: "empty" }, h("span", { class: "empty-icon" }, icon("archive")),
      h("h2", { class: "empty-title" }, "No archived branches"),
      h("p", { class: "empty-description" }, "Archive a branch once its work is done. It leaves the active branches and stays here, with its conversation, changes, jobs and deliveries.")));
  }
  const of = archivedCount === undefined ? "." : " of the " + archivedCount.toLocaleString() + " archived " + (archivedCount === 1 ? "branch." : "branches.");
  return h("div", { class: "empty-centred" }, h("div", { class: "empty" }, h("span", { class: "empty-icon" }, icon("search")),
    h("h2", { class: "empty-title" }, "No archived branch matches"), h("p", { class: "empty-description" }, "Change or clear the filters to see more" + of),
    h("button", { class: "btn", type: "button", onclick: () => go(listPath(Object.fromEntries(filterNames.map((n) => [n, ""]))), true) }, "Clear filters")));
}
