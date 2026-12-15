import { agentPage, declaredIn, emptyState, mayEdit, newAgent, readProviderKey, spendReport } from "../../../lib/agent.js";
import { api } from "../../../lib/api.js";
import { markCode } from "../../../lib/codemarks.js";
import { ask, openDialog } from "../../../lib/dialog.js";
import { h } from "../../../lib/dom.js";
import { banner, checkbox, failure, field, input, selectBox, textarea } from "../../../lib/forms.js";
import { avatar, icon } from "../../../lib/icons.js";
import { followLists, readTagged } from "../../../lib/live.js";
import { popover } from "../../../lib/menu.js";
import { inCatalog, modelGroups, modelKey } from "../../../lib/modeldata.js";
import { opensCard } from "../../../lib/principal.js";
import { go } from "../../../lib/router.js";
import { base, roles } from "../../../lib/state.js";
import { usernameField } from "../../../lib/usernames.js";

export const tab = { label: "Agents", order: 40 };
export const allowed = (can) => can("agents.create") || can("org.principals.manage");
export const view = "organization.settings";
export default ({ org, main, can }) => showAgents(org, main, can, new URLSearchParams(location.search).get("agent"));

// tabPath is Settings · Agents' path, with the editor of the agent id open when given.
const tabPath = (org, id) => "/" + org.slug + "/settings/agents" + (id ? "?" + new URLSearchParams({ agent: id }) : "");
// grantName names a grant as a list of them does: the role, and the repository it holds it on.
const grantName = (g) => g.repositorySlug ? g.repositorySlug + " · " + g.roleName : g.roleName;
// sectionHeader is a section's title over the line on what it holds, with its action on the right.
const sectionHeader = (title, description, action) => h("header", { class: "section-header" },
  h("div", { class: "section-header-text" }, h("h2", { class: "section-header-title" }, title), h("p", { class: "section-header-description" }, description)), action || "");

// showAgents lists the organization's agents (Settings · Agents): the model each runs on, marked when the installation's
// catalog lacks it, its cap, the secrets its tasks receive, its grants and its tasks this month, each with a menu, then
// its repositories' agents, which only their files change; the agent editing names, when the viewer may change it, opens in its editor under them. saved says the last save worked. Without an editor open, whose changes a draw would
// lose, it follows the agents and the models while they show, and draws itself again once they change, here or elsewhere.
async function showAgents(org, main, can, editing, saved = false) {
  const path = "/orgs/" + org.slug + "/agents";
  const modelsPath = "/orgs/" + org.slug + "/models";
  const [list, modelList, report] = await Promise.all([readTagged(path), readTagged(modelsPath).catch(() => null), spendReport(org).catch(() => null)]);
  const models = modelList ? modelList.data.models : null;
  const agents = list.data.agents.filter((a) => !a.repositoryID);
  const declared = list.data.agents.filter((a) => a.repositoryID && !a.retiredAt);
  const monthly = new Map((report ? report.agents : []).map((s) => [s.agent.id, s.tasks]));
  const error = failure();
  const redraw = (id, ok) => showAgents(org, main, can, id, ok).catch(error.fail);
  const open = agents.find((a) => a.id === editing && mayEdit(a, can));
  const row = (a) => h("tr", { class: a === open ? "row-selected" : "" },
    h("td", {}, opensCard(h("a", { class: "agents-agent agents-agent-small", href: agentPage(org, a.id), "data-nav": "" }, avatar(a.name, true, 24),
      h("span", { class: "cell-two-lines" }, h("span", {}, a.name), a.description ? h("span", {}, a.description) : "")), a, { agent: true, org })),
    modelCell(models, a),
    h("td", { class: a.cap ? "cell-mono" : "cell-muted" }, a.cap ? "$" + a.cap : "—"),
    h("td", { class: Object.keys(a.secrets).length ? "cell-mono" : "cell-muted" }, Object.keys(a.secrets).join(", ") || "—"),
    h("td", { class: a.grants.length ? "" : "cell-muted" }, a.grants.map(grantName).join(", ") || "None"),
    h("td", {}, report ? String(monthly.get(a.id) || 0) : "–"),
    h("td", { class: "cell-actions" }, rowMenu(org, a, can)));
  const table = agents.length ? h("table", { class: "table settings-agents" }, h("thead", {}, h("tr", {}, ["Agent", "Model", "Cap per task", "Secrets", "Grants", "Tasks"].map((t) => h("th", {}, t)),
    h("th", { "aria-label": "Actions" }))), h("tbody", {}, agents.map(row)))
    : h("div", { class: "card" }, emptyState("bot", "No agents yet", "An agent takes the tasks it is given. Make one with New agent."));
  main.replaceChildren(error.el, saved ? banner("success", null, "Saved.") : "",
    sectionHeader("Agents", "Each agent runs on one model with its own instructions, the secrets it may use, an optional cap, and the grants that say what it may touch.",
      can("agents.create") ? h("button", { class: "btn btn-primary", type: "button", onclick: () => newAgent(org, can).catch(error.fail) }, icon("plus"), "New agent") : ""),
    table, ...(declared.length ? repositoryAgents(org, declared, models, report, monthly) : []), open ? await editor(org, open, can, models, redraw) : "");
  if (!open) followLists([[path, list.tag], ...(modelList ? [[modelsPath, modelList.tag]] : [])], () => error.el.isConnected, () => redraw(editing, saved));
}

// modelCell is the model agent a runs on, as a list of agents shows it: Not set without one, and over a tag when the
// organization's models, which the installation's catalog brings, lack it, as its tasks fail until it gets another.
const modelCell = (models, a) => !a.model ? h("td", { class: "settings-agents-unset" }, "Not set")
  : inCatalog(models, a) ? h("td", { class: "cell-mono" }, a.model)
    : h("td", { class: "cell-mono" }, h("span", { class: "settings-agents-model" }, h("span", {}, a.model), h("span", { class: "tag tone-warning" }, "Not in the catalog")));

// repositoryAgents lists the agents the organization's repositories declare (Settings · Agents, Repository agents),
// read-only: the repository of each, linking to it, the model it runs on, marked when models lack it, its image, the
// permissions it declares and its tasks this month, each with a menu.
function repositoryAgents(org, declared, models, report, monthly) {
  const mono = (text, none) => h("td", { class: text ? "cell-mono" : "cell-muted" }, text || none);
  const row = (a) => h("tr", {},
    h("td", {}, opensCard(h("a", { class: "agents-agent agents-agent-small", href: agentPage(org, a.id), "data-nav": "" }, avatar(a.name, true, 24),
      h("span", { class: "cell-two-lines" }, h("span", {}, a.name), a.description ? h("span", {}, a.description) : "")), a, { agent: true, org })),
    h("td", {}, h("a", { href: base + org.slug + "/" + a.repositorySlug, "data-nav": "" }, a.repositorySlug)), a.model ? modelCell(models, a) : mono("", "Not set"), mono(a.image, "The installation's"), mono(a.permissions.join(", "), "None"),
    h("td", {}, report ? String(monthly.get(a.id) || 0) : "–"),
    h("td", { class: "cell-actions" }, rowMenu(org, a, () => false)));
  return [sectionHeader("Repository agents", "Declared in each repository's main /cobranch.yaml, and changed only by a push to its main. Each works in its repository alone."),
    h("table", { class: "table settings-agents" }, h("thead", {}, h("tr", {}, ["Agent", "Repository", "Model", "Image", "Permissions", "Tasks"].map((t) => h("th", {}, t)),
      h("th", { "aria-label": "Actions" }))), h("tbody", {}, declared.map(row)))];
}

// rowMenu is an agent's menu: edit it and open its page, and delete it for a viewer who manages the organization's
// principals, unless Cobranch made it; a repository's agent's opens its lines of main's /cobranch.yaml instead.
function rowMenu(org, a, can) {
  const items = [
    mayEdit(a, can) ? ["Edit", "pencil", () => go(tabPath(org, a.id))] : null,
    ["Open its page", "bot", () => go("/" + org.slug + "/agents/" + a.id)],
    a.repositoryID ? ["Open its lines", "file", () => go(declaredIn(org, a).slice(base.length - 1))] : null,
    can("org.principals.manage") && !a.builtIn && !a.repositoryID ? ["Delete " + a.name, "trash-2", () => remove(org, a), true] : null,
  ].filter(Boolean);
  const button = h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-haspopup": "menu", "aria-label": "More for " + a.name, title: "More for " + a.name }, icon("ellipsis"));
  button.addEventListener("click", () => popover(button, "end", (close) => items.map(([word, glyph, run, danger]) =>
    h("button", { class: "menu-item" + (danger ? " menu-item-danger" : ""), type: "button", role: "menuitem", onclick: () => { close(); run(); } }, icon(glyph), h("span", {}, word)))));
  return button;
}

// remove asks before it deletes agent a, with its grants and its tasks, then lists the agents left.
function remove(org, a) {
  return ask("Delete " + a.name + "?", a.name + " goes with its grants and its tasks, and its tasks' transcripts. This can't be undone.", "Delete",
    () => api("DELETE", "/orgs/" + org.slug + "/agents/" + a.id, undefined, { "If-Match": `"${a.version}"` }).then(() => go(tabPath(org), true)));
}

// editor is agent a's editor (Card): its name, username, model and cap, what it is for, the image its tasks run in, its standing
// instructions, the secrets its tasks receive and its grants, with Cancel and Save. Its creator changes its words; a viewer who manages the
// organization's principals changes the rest too, and one who manages its grants lets it read its provider's key. models
// are the organization's, null when they didn't load.
async function editor(org, a, can, models, redraw) {
  const manage = can("org.principals.manage");
  const ownSecrets = manage ? await ownedSecrets(org) : [];
  const error = failure();
  const current = a.provider ? modelKey(a.provider, a.model) : "";
  const name = input({ required: true, maxlength: 100, value: a.name });
  const username = usernameField({ value: a.username, own: a.username, ownHelp: "Unique among people and agents." });
  const { model, help: modelHelp } = modelPicker(models, a, current, manage);
  const readKey = h("input", { type: "checkbox", checked: true });
  const cap = input({ value: a.cap || "", placeholder: "None", inputmode: "decimal", pattern: "\\d{1,7}(\\.\\d{1,6})?", disabled: !manage });
  const description = input({ maxlength: 1000, value: a.description });
  const image = input({ maxlength: 512, value: a.image || "", placeholder: "The installation's image", disabled: !manage });
  const instructions = textarea({ maxlength: 20000, rows: 5 });
  instructions.value = a.instructions;
  const secrets = secretLines(a, ownSecrets, manage);
  const save = h("button", { class: "btn btn-primary", type: "submit" }, "Save");
  const changes = { name, username, description, image, instructions, cap, model, readKey, secrets };
  return h("form", { class: "card settings-agent", onsubmit: (e) => { e.preventDefault(); saveAgent(org, a, can, changes, current, save, error).then(() => redraw(a.id, true), () => {}); } },
    h("header", { class: "card-header" }, h("h2", { class: "card-title" }, a.name), h("span", { class: "card-meta" }, "editing"),
      manage && !a.builtIn ? h("button", { class: "btn btn-danger btn-sm", type: "button", onclick: () => remove(org, a) }, "Delete agent") : ""),
    h("div", { class: "card-body" }, error.el,
      h("div", { class: "settings-agent-fields" }, field("Name", name), username.el,
        field("Model", selectBox(model), manage ? [modelHelp, can("org.grants.manage") ? checkbox(readKey, "Let it read the new model's provider key") : ""] : "Changed by whoever manages the organization's principals."),
        field("Cap per task", cap, "Optional. A task fails once it spends this much, in US dollars.")),
      field("Description", description, "One line, shown on the Agents page and in menus."),
      field("Image", image, manage ? "Optional. The container image its tasks run in, with sh, git and the tools they need, such as ghcr.io/acme/tools:1.4." : "Changed by whoever manages the organization's principals."),
      field("Instructions", markCode(instructions), "What the agent is told before every task."),
      secrets.el, grantsField(org, a, can, () => redraw(a.id))),
    h("footer", { class: "card-footer" }, h("button", { class: "btn", type: "button", onclick: () => go(tabPath(org)) }, "Cancel"), save));
}

// modelPicker is the picker of agent a's model (current, a modelKey) for a viewer who may change it when manage says
// so: Not set, then the models the catalog lists, by provider, with what a million input and output tokens cost, and the
// one a runs on, by name alone where models don't have it. One they lack stays picked, in error, with help saying so,
// until another is.
function modelPicker(models, a, current, manage) {
  const known = inCatalog(models, a);
  const usual = "From the catalog in Settings · Models; input · output prices per million tokens.";
  // A text of the field's help, not a span, which a label draws muted: the help turns the danger colour with the picker.
  const help = document.createTextNode(known ? usual : "Not in the catalog. Pick another.");
  const groups = modelGroups(models || [], current);
  const offered = current && groups.some((g) => g.choices.some((c) => c.value === current));
  const model = h("select", { disabled: !manage, "aria-invalid": known ? null : "true", onchange: () => {
    const kept = !known && model.value === current;
    model.setAttribute("aria-invalid", String(kept));
    help.data = kept ? "Not in the catalog. Pick another." : usual;
  } }, h("option", { value: "" }, "Not set"),
  groups.map((g) => h("optgroup", { label: g.label }, g.choices.map((c) => h("option", { value: c.value, selected: c.value === current }, c.text)))),
  current && !offered ? h("option", { value: current, selected: true }, a.model) : "");
  return { model, help };
}

// saveAgent saves what changed in agent a's editor, each step on the version the last one answered: its words, username
// and cap, then its model, letting it read the model's provider key when asked, then its image, then its secrets. It shows what failed and
// rejects, leaving the editor as the viewer filled it.
async function saveAgent(org, a, can, c, current, button, error) {
  const path = "/orgs/" + org.slug + "/agents/" + a.id;
  const manage = can("org.principals.manage");
  button.disabled = true;
  error.el.hidden = true;
  try {
    const patch = { name: c.name.value, description: c.description.value, instructions: c.instructions.value };
    const typed = c.username.input.value.trim().toLowerCase();
    if (typed !== a.username) {
      if (!(await c.username.check())) throw new Error("Pick a username that is free.");
      patch.username = typed;
    }
    if (manage && c.cap.value.trim() !== (a.cap || "")) patch.cap = c.cap.value.trim() || null;
    let now = await api("PATCH", path, patch, { "If-Match": `"${a.version}"` });
    if (manage && c.model.value !== current) {
      const [provider, model] = c.model.value ? c.model.value.split("\n") : [];
      now = await api("PUT", path + "/model", provider ? { provider, model } : {}, { "If-Match": `"${now.version}"` });
      if (provider && c.readKey.checked && can("org.grants.manage")) await readProviderKey(org, now, provider);
    }
    if (manage && c.image.value.trim() !== (a.image || "")) now = await api("PUT", path + "/image", { image: c.image.value.trim() }, { "If-Match": `"${now.version}"` });
    if (manage && c.secrets.changed()) now = await api("PUT", path + "/secrets", { secrets: c.secrets.value() }, { "If-Match": `"${now.version}"` });
  } catch (err) {
    error.fail(err);
    button.disabled = false;
    throw err;
  }
}

// ownedSecrets are the secrets the viewer manages, the organization's and its repositories', which an agent's tasks may
// receive.
async function ownedSecrets(org) {
  const repos = await api("GET", "/orgs/" + org.slug + "/repos").then((d) => d.repositories, () => []);
  const lists = await Promise.all([api("GET", "/orgs/" + org.slug + "/secrets").then((d) => d.secrets.map((s) => ({ id: s.id, label: s.name })), () => []),
    ...repos.map((r) => api("GET", "/orgs/" + org.slug + "/repos/" + r.slug + "/secrets").then((d) => d.secrets.map((s) => ({ id: s.id, label: r.slug + " / " + s.name })), () => []))]);
  return lists.flat();
}

// secretLines is the editor of the secrets agent a's tasks receive: each an environment variable's name and one of the
// secrets the viewer manages, added and removed in place; changed says whether they differ from the agent's and value
// is them by name.
function secretLines(a, ownSecrets, manage) {
  const lines = h("div", { class: "settings-agent-secrets" });
  const line = (env = "", id = "") => {
    const name = input({ required: true, maxlength: 100, pattern: "[A-Za-z_][A-Za-z0-9_]*", value: env, placeholder: "NPM_TOKEN", "aria-label": "Environment variable", disabled: !manage });
    const pick = h("select", { required: true, "aria-label": "Secret", disabled: !manage }, ownSecrets.map((s) => h("option", { value: s.id, selected: s.id === id }, s.label)),
      id && !ownSecrets.some((s) => s.id === id) ? h("option", { value: id, selected: true }, "A secret you don't manage") : "");
    const el = h("div", { class: "settings-agent-secret" }, name, selectBox(pick),
      manage ? h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": "Remove", title: "Remove", onclick: () => el.remove() }, icon("x")) : "");
    el.named = () => [name.value.trim(), pick.value];
    return el;
  };
  lines.append(...Object.entries(a.secrets).map(([env, id]) => line(env, id)));
  const value = () => Object.fromEntries([...lines.children].map((el) => el.named()));
  const el = h("div", { class: "field" }, h("span", { class: "field-label" }, "Secrets"), lines,
    manage && ownSecrets.length ? h("div", {}, h("button", { class: "btn btn-sm", type: "button", onclick: () => lines.append(line()) }, icon("plus"), "Add secret")) : "",
    h("span", { class: "field-help" }, "From Settings · Secrets. Each goes in a task's environment under its name, if the agent may read it: grant it Secret reader on the secret."));
  return { el, value, changed: () => JSON.stringify(Object.entries(value()).sort()) !== JSON.stringify(Object.entries(a.secrets).sort()) };
}

// grantsField is agent a's grants: its roles at the organization and on repositories, which a viewer who manages the
// organization's grants adds and removes; done draws the editor again.
function grantsField(org, a, can, done) {
  const manage = can("org.grants.manage");
  const revoke = (g) => api("DELETE", (g.repositorySlug ? "/orgs/" + org.slug + "/repos/" + g.repositorySlug + "/access/" : "/orgs/" + org.slug + "/agents/") + a.id + "/roles/" + g.roleID).then(done);
  const where = (g) => g.repositorySlug || "the organization";
  const row = (g) => h("tr", {}, h("td", {}, g.repositorySlug || "The organization"), h("td", {}, g.roleName),
    h("td", { class: "cell-actions" }, manage ? h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": "Revoke " + grantName(g), title: "Revoke",
      onclick: () => ask("Revoke " + g.roleName + " on " + where(g) + "?", a.name + "'s tasks lose what the role gives them there.", "Revoke", () => revoke(g)) }, icon("trash-2")) : ""));
  return h("div", { class: "field" }, h("span", { class: "field-label" }, "Grants"),
    a.grants.length ? h("table", { class: "table" }, h("thead", {}, h("tr", {}, h("th", {}, "Scope"), h("th", {}, "Role"), h("th", { "aria-label": "Actions" }))), h("tbody", {}, a.grants.map(row)))
      : h("p", { class: "field-help" }, "None: its tasks may touch nothing."),
    manage ? h("div", {}, h("button", { class: "btn btn-sm", type: "button", onclick: () => addGrant(org, a, done) }, icon("plus"), "Add grant")) : "");
}

// addGrant asks for a role at the organization or on one of its repositories and gives it to agent a there. At the
// organization, it offers the roles the viewer holds every permission of that the agent doesn't hold yet.
async function addGrant(org, a, done) {
  const repos = await api("GET", "/orgs/" + org.slug + "/repos").then((d) => d.repositories, () => []);
  const scope = h("select", { required: true }, h("option", { value: "" }, "The organization"), repos.map((r) => h("option", { value: r.slug }, r.name)));
  const role = h("select", { required: true });
  const held = new Set(a.grants.filter((g) => !g.repositorySlug).map((g) => g.roleID));
  const orgRoles = () => roles.filter((r) => !held.has(r.id) && r.permissions.every((p) => org.viewerPermissions.includes(p)));
  const option = (r) => h("option", { value: r.id }, r.name);
  const fill = () => scope.value
    ? api("GET", "/orgs/" + org.slug + "/repos/" + scope.value + "/roles").then((d) => role.replaceChildren(...d.roles.map(option)), () => role.replaceChildren())
    : role.replaceChildren(...orgRoles().map(option));
  scope.addEventListener("change", fill);
  fill();
  openDialog({ title: "Give " + a.name + " a role", action: "Grant",
    body: [h("p", {}, "A role at the organization reaches every repository of it; one on a repository, that repository alone."),
      field("Scope", selectBox(scope), "The organization, or one of its repositories"),
      field("Role", selectBox(role), "Only roles whose every permission you hold there.")],
    submit: () => api("POST", scope.value ? "/orgs/" + org.slug + "/repos/" + scope.value + "/access/" + a.id + "/roles" : "/orgs/" + org.slug + "/agents/" + a.id + "/roles",
      { roleID: role.value }).then(done) });
}
