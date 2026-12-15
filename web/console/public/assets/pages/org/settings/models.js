import { api } from "../../../lib/api.js";
import { emptyState, providerName } from "../../../lib/agent.js";
import { ask, openDialog } from "../../../lib/dialog.js";
import { h } from "../../../lib/dom.js";
import { failure, field, selectBox } from "../../../lib/forms.js";
import { plural } from "../../../lib/format.js";
import { icon } from "../../../lib/icons.js";
import { followLists, readTagged } from "../../../lib/live.js";
import { popover } from "../../../lib/menu.js";
import { principal } from "../../../lib/principal.js";
import { base } from "../../../lib/state.js";

export const tab = { label: "Models", order: 60 };
export const allowed = (can) => can("org.manage");
export const view = "organization.settings";
export default ({ org, main, can }) => showModels(org, main, can);

// sectionHeader is a section's title over the line on what it holds, with its action on the right.
const sectionHeader = (title, description, action) => h("header", { class: "section-header" },
  h("div", { class: "section-header-text" }, h("h2", { class: "section-header-title" }, title), h("p", { class: "section-header-description" }, description)), action || "");
// providerPath and modelPath are the API's paths of one of the organization's providers and models.
const providerPath = (org, name) => "/orgs/" + org.slug + "/model-providers/" + encodeURIComponent(name);
const modelPath = (org, m) => "/orgs/" + org.slug + "/models/" + encodeURIComponent(m.provider) + "/" + encodeURIComponent(m.name);
// more is a row's menu of what the viewer may do with it.
function more(label, items) {
  const button = h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-haspopup": "menu", "aria-label": label, title: label }, icon("ellipsis"));
  button.addEventListener("click", () => popover(button, "end", (close) => items.map(([word, glyph, run, danger]) =>
    h("button", { class: "menu-item" + (danger ? " menu-item-danger" : ""), type: "button", role: "menuitem", onclick: () => { close(); run(); } }, icon(glyph), h("span", {}, word)))));
  return button;
}

// showModels is Settings · Models: the providers the organization's agents reach, each through one of its secrets, those
// the installation knows that it hasn't connected, and its models, which the installation's catalog lists of those
// providers and its agents pick from: their provider, the agents on them and the default a new agent starts on. The
// catalog prices every call. What a task may spend is its agent's cap, in Settings · Agents. It follows both lists while
// it shows, and draws itself again once one changes, here or elsewhere.
async function showModels(org, main, can) {
  const error = failure();
  const refresh = () => showModels(org, main, can).catch(error.fail);
  const lists = ["/orgs/" + org.slug + "/model-providers", "/orgs/" + org.slug + "/models"];
  const [providerList, modelList, keys] = await Promise.all([...lists.map((path) => readTagged(path)),
    can("secrets.manage") ? api("GET", "/orgs/" + org.slug + "/secrets").then((d) => d.secrets) : []]);
  const { modelProviders: providers, availableProviders } = providerList.data;
  const models = modelList.data.models;
  const unconnected = availableProviders.filter((name) => !providers.some((p) => p.name === name));
  const connect = (name) => connectProvider(org, keys, unconnected, name, null, refresh);
  main.replaceChildren(error.el,
    sectionHeader("Providers", "A provider is reached with one of the organization's secrets. Its models become available to every agent; pick the default each new agent starts with.",
      unconnected.length ? h("button", { class: "btn", type: "button", onclick: () => connect(unconnected[0]) }, icon("plus"), "Add provider") : ""),
    providers.length || unconnected.length ? h("div", { class: "card" }, ...providers.map((p) => providerRow(org, p, models, keys, refresh)),
      ...unconnected.map((name) => h("div", { class: "card-row" }, h("div", { class: "card-row-text" }, h("span", { class: "card-row-title" }, providerName(name)),
        h("span", { class: "card-row-meta" }, "Secret — · not configured")), h("span", { class: "badge-quiet tone-neutral" }, "Not configured"),
      h("button", { class: "btn btn-sm", type: "button", onclick: () => connect(name) }, "Connect"))))
      : h("div", { class: "card" }, emptyState("key-round", "No providers", "This installation knows no model providers, so its agents run on none.")),
    sectionHeader("Models", "The installation's catalog lists these for the providers connected above, with their prices. Agents pick from them; each agent's settings carry its own cap per task."),
    models.length ? modelsTable(org, models, refresh, error.fail)
      : h("div", { class: "card" }, providers.length ? emptyState("sparkles", "No models", "The installation's catalog lists no models of the connected providers.")
        : emptyState("sparkles", "No models until a provider is connected", "Each provider brings the models the installation's catalog lists for it.")));
  followLists([[lists[0], providerList.tag], [lists[1], modelList.tag]], () => error.el.isConnected, refresh);
}

// providerRow is a provider the organization connected: the secret its key is in and how many models it has, whether
// its key is still there, and Manage, which names another secret or removes it.
function providerRow(org, p, models, keys, refresh) {
  const count = models.filter((m) => m.provider === p.name).length;
  const secret = p.secretName ? h("code", {}, p.secretName) : p.broken ? "gone" : "one you don't manage";
  return h("div", { class: "card-row" },
    h("div", { class: "card-row-text" }, h("span", { class: "card-row-title" }, providerName(p.name)),
      h("span", { class: "card-row-meta" }, "Secret ", secret, " · " + plural(count, "model"))),
    p.broken ? h("span", { class: "badge-quiet tone-danger" }, "Its key is gone") : h("span", { class: "badge-quiet tone-success" }, "Connected"),
    h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => connectProvider(org, keys, [], p.name, p, refresh) }, "Manage"));
}

// connectProvider asks for the secret that holds a provider's key: connecting one of left, the providers not yet
// connected, starting at name, or naming another for p, which it may also remove once no agent runs on it.
function connectProvider(org, keys, unconnected, name, p, refresh) {
  const provider = h("select", { required: true, disabled: !!p }, (p ? [name] : unconnected).map((n) => h("option", { value: n, selected: n === name }, providerName(n))));
  const key = h("select", { required: true }, keys.map((s) => h("option", { value: s.id, selected: p && s.id === p.secretID }, s.name)));
  const body = [field("Provider", selectBox(provider)),
    keys.length ? field("Secret", selectBox(key), "One of the organization's secrets, which holds the provider's API key. An agent's tasks run only while the agent may read it.")
      : h("p", {}, "The key goes in one of the organization's secrets first: add it in ", h("a", { href: base + org.slug + "/settings/secrets", "data-nav": "" }, "Settings · Secrets"), ".")];
  if (p) body.push(h("p", { class: "field-help" }, h("button", { class: "btn btn-ghost btn-sm settings-models-remove", type: "button", onclick: () => removeProvider(org, p, refresh) },
    icon("trash-2"), "Remove " + providerName(p.name))));
  openDialog({ title: p ? providerName(p.name) : "Connect a provider", action: p ? "Save" : "Connect", body,
    submit: () => keys.length ? api("PUT", providerPath(org, provider.value), { secretID: key.value }, p ? { "If-Match": `"${p.version}"` } : { "If-None-Match": "*" }).then(refresh)
      : Promise.reject(new Error("Add the provider's key as one of the organization's secrets first.")) });
}

// removeProvider asks before it removes provider p, which the API refuses while agents run on it.
function removeProvider(org, p, refresh) {
  document.querySelector("dialog[open]")?.close();
  ask("Remove " + providerName(p.name) + "?", "Its models go with it. Agents on them must move to another model first.", "Remove",
    () => api("DELETE", providerPath(org, p.name), undefined, { "If-Match": `"${p.version}"` }).then(refresh));
}

// modelsTable is the organization's models: each one's provider, the agents on it, whether it is the default or one the
// catalog no longer lists, and a menu that makes a listed one the default; fail shows what failed.
function modelsTable(org, models, refresh, fail) {
  const usedBy = (m) => m.agents.length ? h("span", { class: "settings-models-agents" }, m.agents.map((a) =>
    principal(a, { agent: true, org }))) : h("span", { class: "cell-muted" }, "No agent");
  const row = (m) => h("tr", {}, h("td", { class: "cell-mono" }, m.name), h("td", {}, providerName(m.provider)), h("td", {}, usedBy(m)),
    h("td", {}, m.isDefault ? h("span", { class: "tag tone-info" }, icon("check"), "Default") : m.listed ? "" : h("span", { class: "tag tone-warning" }, "Unlisted")),
    h("td", { class: "cell-actions" }, m.isDefault || !m.listed ? "" : more("More for " + m.name, [
      ["Make it the default", "check", () => api("PUT", modelPath(org, m), { isDefault: true }, { "If-Match": `"${m.version}"` }).then(refresh, fail)]])));
  return h("table", { class: "table settings-models" }, h("thead", {}, h("tr", {}, ["Model", "Provider", "Used by", "Default"].map((t) => h("th", {}, t)), h("th", { "aria-label": "Actions" }))),
    h("tbody", {}, models.map(row)));
}
