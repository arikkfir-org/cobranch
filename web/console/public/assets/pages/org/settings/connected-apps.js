import { accessWords, appFrom, appReach, appsCount } from "../../../lib/apps.js";
import { h } from "../../../lib/dom.js";
import { failure } from "../../../lib/forms.js";
import { fromNow, when } from "../../../lib/format.js";
import { avatar, icon } from "../../../lib/icons.js";
import { drawAgain, followLists, readTagged } from "../../../lib/live.js";

export const tab = { label: "Connected apps", order: 35 };
export const allowed = (can) => can("org.principals.manage");
export const view = "organization.connected-apps";
export default ({ org, main }) => showConnectedApps(org, main);

// showConnectedApps lists, for a viewer with org.principals.manage, the apps the organization's members let act as
// them here: each app, where it is from, whose it is, what it may do, when it was allowed and when it last acted. It
// only reads: a member ends an app's access from their own account. It follows the apps while it shows, and draws
// itself again once they change, keeping the filter.
async function showConnectedApps(org, main) {
  const error = failure();
  const path = "/orgs/" + org.slug + "/connected-apps";
  const list = await readTagged(path);
  const apps = list.data.connectedApps;
  const orgNames = new Map([[org.id, org.name]]);
  const twoLines = (first, second) => h("td", { class: "cell-two-lines" }, h("span", {}, first), h("span", {}, second));
  const row = (a) => h("tr", { "data-filter": (a.app.name + " " + appFrom(a) + " " + (a.person ? a.person.displayName : "")).toLowerCase() },
    twoLines(a.app.name, appFrom(a)),
    h("td", {}, a.person ? h("div", { class: "cell-person" }, avatar(a.person.displayName), h("span", {}, a.person.displayName)) : h("span", { class: "cell-muted" }, "Someone since gone")),
    twoLines(accessWords[a.access] || a.access, appReach(a, orgNames)),
    h("td", { class: "cell-muted" }, when(a.createdAt)),
    h("td", { class: "cell-muted" }, a.lastUsedAt ? fromNow(a.lastUsedAt) : "never"));
  const rows = apps.map(row);
  const none = h("p", { class: "cell-muted", hidden: true }, "No app matches.");
  const table = h("table", { class: "table" }, h("thead", {}, h("tr", {}, ["App", "Person", "Access", "Approved", "Last acted"].map((t) => h("th", {}, t)))), h("tbody", {}, rows));
  const filter = h("input", { type: "search", placeholder: "Filter apps", "aria-label": "Filter apps", oninput: () => {
    const q = filter.value.trim().toLowerCase();
    const visibleCount = rows.filter((r) => { r.hidden = !!q && !r.dataset.filter.includes(q); return !r.hidden; }).length;
    table.hidden = !visibleCount;
    none.hidden = !!visibleCount;
  } });
  main.replaceChildren(error.el,
    h("header", { class: "section-header" }, h("div", { class: "section-header-text" }, h("h2", { class: "section-header-title" }, "Connected apps"),
      h("p", { class: "section-header-description" }, "Apps that members let act as them. An app acts as its person, within what they allowed, in the organizations they chose. A member ends an app's access from their account."))),
    ...(apps.length ? [h("div", { class: "filters" }, h("div", { class: "input" }, icon("search"), filter), h("span", { class: "filters-count" }, appsCount(apps))), table, none]
      : [h("div", { class: "card empty-centred" }, h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("link")), h("h2", { class: "empty-title" }, "No connected apps"),
        h("p", { class: "empty-description" }, "Apps that members let act as them show here, with who let them and what they may do.")))]));
  const still = () => error.el.isConnected;
  followLists([[path, list.tag]], still, () => drawAgain(() => showConnectedApps(org, main), still));
}
