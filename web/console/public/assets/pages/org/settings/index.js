import { api } from "../../../lib/api.js";
import { openDialog } from "../../../lib/dialog.js";
import { h } from "../../../lib/dom.js";
import { banner, checkbox, failure, field, input, selectBox } from "../../../lib/forms.js";
import { icon } from "../../../lib/icons.js";
import { roleSelect } from "../../../lib/organization.js";
import { readOrganizations } from "../../../lib/orgs.js";
import { go, render } from "../../../lib/router.js";
import { base, config } from "../../../lib/state.js";

export const tab = { label: "General", order: 0 };
export const view = "organization.settings";
export default ({ org, main, can }) => showGeneral(org, main, can);

// sectionHeader is a section's title over the line on what it holds.
const sectionHeader = (title, description) => h("header", { class: "section-header" },
  h("div", { class: "section-header-text" }, h("h2", { class: "section-header-title" }, title), h("p", { class: "section-header-description" }, description)));

// installationProviders are the identity providers this installation signs people in with, as its Auth server lists
// them: none when sign-in isn't set up or the server doesn't answer.
const installationProviders = () => config.authURL
  ? fetch(config.authURL + "/providers", { headers: { Accept: "application/json" } }).then((r) => r.ok ? r.json() : { providers: [] }).then((d) => d.providers || [], () => [])
  : Promise.resolve([]);

// showGeneral is how the organization is named and who may join it, a card each with its own Save, the identity
// providers its members may sign in with, a row each that turns one on or off, and the Danger zone, which deletes it. A
// viewer without org.manage sees the rest as they are, with nothing to change.
async function showGeneral(org, main, can) {
  const manage = can("org.manage");
  const error = failure();
  const savedBanner = banner("success", null, "Saved.");
  savedBanner.hidden = true;
  const providers = await installationProviders();

  // change sends one card's fields, and draws the tab again with what the API answers; a new slug opens its address.
  const change = async (fields, button) => {
    error.el.hidden = savedBanner.hidden = true;
    button.disabled = true;
    try {
      const updatedOrg = await api("PATCH", "/orgs/" + org.slug, fields, { "If-Match": `"${org.version}"` });
      await readOrganizations();
      if (updatedOrg.slug !== org.slug) return go("/" + updatedOrg.slug + "/settings");
      // The whole page draws again, so the sidebar, breadcrumb and heading take a new name too.
      await render();
      document.querySelector("main .banner-success").hidden = false;
    } catch (err) {
      error.fail(err);
      button.disabled = false;
    }
  };
  // card is a form whose fields change together, with Save in its footer for a viewer who may.
  const card = (body, fields) => {
    const save = h("button", { class: "btn btn-primary", type: "submit" }, "Save");
    return h("form", { class: "card", onsubmit: (e) => { e.preventDefault(); change(fields(), save); } },
      h("div", { class: "card-body" }, body), manage ? h("footer", { class: "card-footer" }, save) : null);
  };

  const name = input({ name: "name", required: true, maxlength: 100, value: org.name, disabled: !manage });
  const slug = input({ name: "slug", required: true, value: org.slug, pattern: "[a-z0-9]+(-[a-z0-9]+)*", minlength: 2, maxlength: 39, disabled: !manage });
  const issueKey = input({ name: "issueKey", required: true, value: org.issueKey, pattern: "[A-Z][A-Z0-9]{0,9}", maxlength: 10, disabled: !manage,
    oninput: (e) => { e.target.value = e.target.value.toUpperCase(); } });
  const role = roleSelect(org.membershipRoleID);
  role.disabled = !manage;
  const acceptsInput = h("input", { name: "acceptsJoinRequests", type: "checkbox", checked: org.acceptsJoinRequests, disabled: !manage });

  main.replaceChildren(error.el, savedBanner,
    sectionHeader("Organization", "How the organization appears across Cobranch."),
    card(h("div", { class: "general-fields" },
      field("Name", name),
      field("Slug", slug, "Its address. The old slug keeps pointing here after a change."),
      field("Issue key", issueKey, "Issues are numbered " + org.issueKey + "-1, " + org.issueKey + "-2, …. A change renames every issue; links to the old identifiers still open them.")),
    () => ({ name: name.value, slug: slug.value, issueKey: issueKey.value })),
    sectionHeader("Membership", "Who gets in, and what they can do when they do."),
    card([h("div", { class: "general-fields" }, field("Default role", selectBox(role), "Given to everyone who joins, by invitation or request.")),
      h("div", { class: "field" }, checkbox(acceptsInput, "Anyone signed in may request to join"), h("span", { class: "field-help" }, "Anyone who manages members approves the requests, on the Members tab."))],
    () => ({ membershipRoleID: role.value, acceptsJoinRequests: acceptsInput.checked })),
    ...(providers.length ? [sectionHeader("Identity providers", "How members sign in. At least one stays enabled."), providerRows(org, providers, manage, change)] : []),
    ...(manage ? [sectionHeader("Danger zone", "These cannot be undone."), dangerZone(org)] : []));
}

// dangerZone is the card that deletes the organization.
const dangerZone = (org) => h("section", { class: "card card-danger" },
  h("div", { class: "card-row" },
    h("div", { class: "card-row-text" }, h("span", { class: "card-row-title" }, "Delete this organization"),
      h("span", { class: "card-row-meta" }, "Deletes its repositories, issues, agents and artifacts for every member. Members keep their accounts.")),
    h("div", { class: "card-row-actions" }, h("button", { class: "btn btn-danger", type: "button", onclick: () => remove(org) }, "Delete organization"))));

// remove asks the viewer to type the organization's name before it deletes the organization at the version they
// read, then opens the Console's home, which finds them another organization of theirs, or none.
function remove(org) {
  const name = input({ name: "confirm", required: true, autocomplete: "off", spellcheck: false, placeholder: org.name });
  const dialog = openDialog({ title: "Delete " + org.name + "?", action: "Delete organization", danger: true,
    body: [h("p", {}, org.name + " goes for every member at once, with its repositories and their code, its issues, agents and their tasks, " +
      "artifacts, secrets and API keys. Its environments are torn down, and its repositories’ mirrors on GitHub archived there; other mirrors keep what they hold. " +
      "Members keep their accounts and their other organizations. This can’t be undone."),
    field("Type " + org.name + " to confirm", name)],
    submit: async () => {
      await api("DELETE", "/orgs/" + org.slug, undefined, { "If-Match": `"${org.version}"` });
      await readOrganizations();
      location.replace(base);
    } });
  // The action waits for the name, as typed.
  const confirm = dialog.querySelector(".dialog-footer .btn-danger");
  const check = () => { confirm.disabled = name.value.trim() !== org.name; };
  name.addEventListener("input", check);
  check();
  name.focus();
}

// providerRows lists the installation's identity providers, each on or off for the organization's members, with what
// turns it the other way: the organization keeps a list of the ones it allows, empty for all of them.
function providerRows(org, providers, manage, change) {
  const allowed = (p) => !org.providers || !org.providers.length || org.providers.includes(p.id);
  const on = providers.filter(allowed).map((p) => p.id);
  const toggle = (p, button) => {
    const next = allowed(p) ? on.filter((id) => id !== p.id) : [...on, p.id];
    change({ providers: next.length === providers.length ? [] : next }, button);
  };
  return h("section", { class: "card" }, providers.map((p) => {
    const enabled = allowed(p);
    const button = h("button", { class: "btn btn-ghost btn-sm", type: "button", disabled: enabled && on.length === 1,
      title: enabled && on.length === 1 ? "At least one provider stays enabled." : null, onclick: () => toggle(p, button) }, enabled ? "Disable" : "Enable");
    return h("div", { class: "card-row" }, icon("globe"),
      h("div", { class: "card-row-text" }, h("span", { class: "card-row-title" }, p.name || p.id),
        h("span", { class: "card-row-meta" }, enabled ? "Members may sign in with it" : "Members can't sign in with it")),
      h("span", { class: "tag " + (enabled ? "tone-success" : "tone-neutral") }, enabled ? "Enabled" : "Off"),
      manage ? h("div", { class: "card-row-actions" }, button) : null);
  }));
}
