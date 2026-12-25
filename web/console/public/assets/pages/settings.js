import { api } from "../lib/api.js";
import { accessWords, appFrom, appReach } from "../lib/apps.js";
import { ask, dialog, openDialog } from "../lib/dialog.js";
import { h } from "../lib/dom.js";
import { avatar, icon } from "../lib/icons.js";
import { pageHeader, signOut, themeSwitch } from "../lib/layout.js";
import { principal } from "../lib/principal.js";
import { me, orgs, permissions, setMe } from "../lib/state.js";
import { usernameField } from "../lib/usernames.js";

// The viewer's own pages, which the avatar menu opens: Account at /settings, and Preferences at
// /settings/preferences.
export const view = "settings";
export const crumbs = ({ rest }) => [{ label: rest[0] === "preferences" ? "Preferences" : "Account" }];
export default ({ main, rest }) => (rest[0] === "preferences" ? showPreferences(main) : showAccount(main));

const day = 24 * 60 * 60 * 1000;

// card is B's Card with its header: a title, a count, and an action.
const card = (title, meta, action, ...body) => h("section", { class: "card" },
  h("header", { class: "card-header" }, h("h2", { class: "card-title" }, title), meta ? h("span", { class: "card-meta" }, meta) : null, action || null), ...body);

// button is B's small Button, with its icon before its label.
const button = (glyph, label, onclick) => h("button", { class: "btn btn-sm", type: "button", onclick }, icon(glyph), h("span", {}, label));

// ago is how long ago a moment was, as a table of the viewer's things says it: 2 minutes ago, 3 days ago, 2 weeks
// ago, 4 months ago.
function ago(at) {
  const words = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" });
  const seconds = (new Date(at).getTime() - Date.now()) / 1000;
  const units = [[60, "second"], [60, "minute"], [24, "hour"], [7, "day"], [4.35, "week"], [12, "month"]];
  let n = seconds;
  for (const [size, unit] of units) {
    if (Math.abs(n) < size) return unit === "second" ? "just now" : words.format(Math.round(n), unit);
    n /= size;
  }
  return words.format(Math.round(n), "year");
}

// showPreferences draws the viewer's preferences: their theme, light, dark, or the system's, which follows their
// operating system. The theme is kept with the person (lib/theme.js), so every browser they sign in from follows it,
// as the avatar menu's switch does; a save that fails is said above it (Preferences · Save failed), the choice still
// drawn here, and choosing again retries it.
function showPreferences(main) {
  const error = h("div", { class: "banner banner-danger", role: "alert", hidden: true }, icon("circle-x"),
    h("div", { class: "banner-text" }, h("span", { class: "banner-title" }, "Your theme wasn't saved"),
      h("p", {}, "Cobranch could not keep the theme with your account. It stays as you set it here; choose it again to retry.")),
    h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": "Dismiss", title: "Dismiss", onclick: () => { error.hidden = true; } }, icon("x")));
  const showSaveError = (err) => { error.hidden = !err; };
  main.replaceChildren(pageHeader({ title: "Preferences", description: "How Cobranch looks for you, in every browser you sign in from." }), error,
    card("Appearance", null, null, h("div", { class: "preference" },
      h("div", { class: "row-text" }, h("span", { class: "row-title" }, "Theme"),
        h("span", { class: "row-meta" }, "System follows your device; Light and Dark override it. The same switch is in the avatar menu.")),
      themeSwitch(showSaveError))));
}

// showAccount draws the viewer's account: who they are, their personal tokens, which act as them wherever a password
// or a bearer token goes, the apps they let act as them, their SSH keys, which act as them over SSH, and who lists or
// reads all their artifacts. made is a token just made, whose secret it shows once.
async function showAccount(main, createdToken = null) {
  const error = h("div", { class: "banner banner-danger", role: "alert", hidden: true }, icon("circle-x"), h("div", { class: "banner-text" }, h("p", {})));
  const fail = (err) => { error.querySelector("p").textContent = err.message; error.hidden = false; };
  const refresh = (freshToken) => showAccount(main, freshToken || null).catch(fail);
  const [tokens, apps, keys, access] = await Promise.all([api("GET", "/me/tokens").then((d) => d.tokens), api("GET", "/me/connected-apps").then((d) => d.connectedApps),
    api("GET", "/me/ssh-keys").then((d) => d.sshKeys), api("GET", "/me/artifact-access").then((d) => d.grants).then(withAgents)]);
  main.replaceChildren(pageHeader({ title: "Account", description: "Who you are to Cobranch, the tokens and apps that act as you, the keys that push as you, and who sees all your artifacts. Your name and email come from sign-in; your username is yours to change." }),
    ...[error, createdToken ? revealToken(createdToken) : null, profile(refresh), tokensCard(tokens, refresh, fail), appsCard(apps, refresh, fail),
      keysCard(keys, refresh, fail), accessCard(access, refresh, fail)].filter(Boolean));
}

// profile is who the viewer is: their name and email as sign-in gave them, their username, which opens the dialog that
// changes it, and the organizations they are in; refresh draws the page again.
function profile(refresh) {
  const email = me.emails && me.emails.length ? me.emails[0].email : "";
  const fact = (name, kind, ...value) => h("div", { class: "fact-row" + (kind ? " fact-row-" + kind : "") }, h("span", { class: "fact-label" }, name), h("div", { class: "fact-value" }, value));
  const member = orgs.length ? orgs.map((o) => o.name).join(", ") : "No organization yet";
  return card("Profile", null, button("log-out", "Log out", signOut),
    fact("Name", "person", avatar(me.displayName, false, 32),
      h("div", { class: "fact-person" }, h("span", { class: "fact-person-name" }, me.displayName), email ? h("span", { class: "fact-person-email" }, email) : null)),
    fact("Username", null, h("button", { class: "btn btn-ghost btn-sm", type: "button", "aria-label": "Username " + me.username + ": change it",
      onclick: () => changeUsername(refresh) }, me.username, icon("pencil"))),
    fact("Member of", null, member));
}

// changeUsername asks for the viewer's new username, checked as they type it, changes it from the version of them the
// Console read, and draws the page again with it.
function changeUsername(refresh) {
  const username = usernameField({ value: me.username, own: me.username, ownHelp: me.username + " is yours." });
  openDialog({ title: "Change username", action: "Change username",
    body: [h("p", {}, "People and agents name you by your username, as a required reviewer for one. Your old username is free for anyone once you change it."),
      username.el],
    submit: async () => {
      if (!(await username.check())) throw Object.assign(new Error("Pick a username that is free."), { shown: true });
      if (username.input.value.trim().toLowerCase() === me.username) return;
      setMe(await api("PATCH", "/me", { username: username.input.value.trim() }, { "Content-Type": "application/merge-patch+json", "If-Match": `"${me.version}"` })
        .catch(async (err) => { throw err.code === "username.taken" && !(await username.check()) ? Object.assign(err, { shown: true }) : err; }));
      refresh();
    } });
  username.input.select();
}

// tokensCard lists the viewer's personal tokens, each with what it may do, when it was made and last used, when it
// ends, a button that changes what it may do and one that revokes it, and opens the form that makes one.
function tokensCard(tokens, refresh, fail) {
  const scope = (t) => permissions.length && permissions.every((p) => t.permissions.includes(p)) ? "full access" : t.permissions.join(", ");
  const ends = (t) => {
    const remainingMillis = new Date(t.expiresAt).getTime() - Date.now();
    return remainingMillis <= 0 ? h("span", { class: "badge-quiet tone-danger" }, "Expired") : remainingMillis < day ? "within a day" : "in " + Math.floor(remainingMillis / day) + " days";
  };
  const revoke = (t) => ask("Revoke " + t.name + "?", "Whatever uses it stops working at once. This can't be undone.", "Revoke",
    () => api("DELETE", "/me/tokens/" + t.id).then(() => refresh()));
  const row = (t) => h("tr", {}, h("td", {}, h("div", { class: "row-text" }, h("code", { class: "cell-mono" }, t.name), h("span", { class: "row-meta", title: t.permissions.join(", ") }, scope(t)))),
    h("td", {}, ago(t.createdAt)), h("td", {}, t.lastUsedAt ? ago(t.lastUsedAt) : "never"), h("td", {}, ends(t)),
    h("td", { class: "cell-actions" },
      h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": "Edit permissions of " + t.name, title: "Edit permissions", onclick: () => editToken(t, refresh) }, icon("pencil")),
      h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": "Revoke " + t.name, title: "Revoke", onclick: () => revoke(t).catch(fail) }, icon("x"))));
  return card("Personal tokens", tokens.length === 1 ? "1 token" : tokens.length + " tokens", button("plus", "New token", () => newToken(refresh)),
    tokens.length ? h("table", { class: "table listing" }, h("thead", {}, h("tr", {}, ["Token", "Created", "Last used", "Expires"].map((t) => h("th", {}, t)), h("th", { "aria-label": "Actions" }))),
      h("tbody", {}, tokens.map(row)))
      : empty("key-round", "No personal tokens", "A token acts as you, narrowed to the permissions it lists: Git asks for one as your password over HTTPS, and scripts send it as a bearer token."));
}

// appsCard lists the apps the viewer let act as them, each with where it is from, what it may do and where, when they
// allowed it and when it last acted, and End access, which ends its grant at once.
function appsCard(apps, refresh, fail) {
  const orgNames = new Map(orgs.map((o) => [o.id, o.name]));
  const end = (a) => ask("End " + a.app.name + "'s access?", a.app.name + " stops acting as you at once, and its tokens stop working. It can ask you again.", "End access",
    () => api("DELETE", "/me/connected-apps/" + a.id).then(() => refresh()));
  const twoLines = (first, second) => h("div", { class: "row-text" }, h("span", {}, first), h("span", { class: "row-meta" }, second));
  const row = (a) => h("tr", {}, h("td", {}, twoLines(a.app.name, appFrom(a))), h("td", {}, twoLines(accessWords[a.access] || a.access, appReach(a, orgNames))),
    h("td", {}, ago(a.createdAt)), h("td", {}, a.lastUsedAt ? ago(a.lastUsedAt) : "never"),
    h("td", { class: "cell-actions" }, h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => end(a).catch(fail) }, "End access")));
  return card("Connected apps", apps.length ? (apps.length === 1 ? "1 app" : apps.length + " apps") : null, null,
    apps.length ? h("table", { class: "table listing" }, h("thead", {}, h("tr", {}, ["App", "Access", "Approved", "Last acted"].map((t) => h("th", {}, t)), h("th", { "aria-label": "Actions" }))),
      h("tbody", {}, apps.map(row)))
      : h("div", { class: "empty-centred" }, empty("link", "No connected apps", "Apps you let act as you, such as Claude, show here, and you can end their access at any time.")));
}

// keysCard lists the viewer's SSH keys, each with its fingerprint, when it was added and a button that deletes it,
// and opens the form that adds one.
function keysCard(keys, refresh, fail) {
  const remove = (k) => ask("Delete " + k.name + "?", "Git over SSH no longer signs in with it. This can't be undone.", "Delete",
    () => api("DELETE", "/me/ssh-keys/" + k.id).then(() => refresh()));
  const row = (k) => h("tr", {}, h("td", {}, k.name), h("td", { class: "cell-mono cell-muted" }, k.fingerprint), h("td", {}, ago(k.createdAt)),
    h("td", {}, h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": "Delete " + k.name, title: "Delete", onclick: () => remove(k).catch(fail) }, icon("x"))));
  return card("SSH keys", keys.length === 1 ? "1 key" : keys.length + " keys", button("plus", "Add key", () => addKey(refresh)),
    keys.length ? h("table", { class: "table listing" }, h("thead", {}, h("tr", {}, ["Key", "Fingerprint", "Added"].map((t) => h("th", {}, t)), h("th", { "aria-label": "Actions" }))),
      h("tbody", {}, keys.map(row)))
      : empty("key-round", "No SSH keys", "An SSH key acts as you over SSH, with everything your roles give: Git signs in with it instead of a password."));
}

// withAgents is grants, each agent grantee's with the organization it is an agent of (org) and its record (record), as
// its Principal card describes it, which a grant, spanning the viewer's organizations, doesn't carry: read from those
// organizations' agents, when an agent holds one.
async function withAgents(grants) {
  if (!grants.some((g) => g.kind === "agent")) return grants;
  const agentsByID = new Map();
  // An organization whose agents the viewer may not read leaves its agents as the grant names them: no page, no details.
  await Promise.all(orgs.map((o) => api("GET", "/orgs/" + o.slug + "/agents").then((d) => d.agents.forEach((a) => agentsByID.set(a.id, { org: o, record: a })), () => {})));
  return grants.map((g) => ({ ...g, ...agentsByID.get(g.principalID) }));
}

// accessRoles are the roles a person gives on themselves, which reach every artifact they own in each organization they
// share with the grantee.
const accessRoles = { lister: "Lists your artifacts", viewer: "Reads your artifacts" };

// accessCard lists who lists or reads every artifact the viewer owns, in each organization both belong to, with a button
// that stops it, and opens the form that shares them with another member or agent.
function accessCard(grants, refresh, fail) {
  const unshare = (g) => ask("Stop sharing with " + g.displayName + "?", "They keep what is shared with them one artifact at a time, and what their own roles reach.", "Stop sharing",
    () => api("DELETE", "/me/artifact-access/" + g.principalID).then(() => refresh()));
  const row = (g) => h("tr", {}, h("td", {}, principal(g, { org: g.org, record: g.record })),
    h("td", {}, accessRoles[g.role] || g.role),
    h("td", {}, h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": "Stop sharing with " + g.displayName, title: "Stop sharing",
      onclick: () => unshare(g).catch(fail) }, icon("x"))));
  return card("Artifact access", grants.length === 1 ? "1 grant" : grants.length + " grants", button("plus", "Share", () => shareArtifacts(refresh, fail)),
    grants.length ? h("table", { class: "table listing" }, h("thead", {}, h("tr", {}, ["Who", "Access"].map((t) => h("th", {}, t)), h("th", { "aria-label": "Actions" }))),
      h("tbody", {}, grants.map(row)))
      : empty("file", "Your artifacts are yours", "What agents write for you stays private until you share it: one artifact from its page, or all of them here, with a member or an agent of your organizations."));
}

// shareArtifacts opens the form that lets a member or an agent of the viewer's organizations list or read every
// artifact the viewer owns in the organizations both belong to.
async function shareArtifacts(refresh, fail) {
  const people = new Map();
  await Promise.all(orgs.map((o) => Promise.all([api("GET", "/orgs/" + o.slug + "/members").then((d) => d.members, () => []),
    api("GET", "/orgs/" + o.slug + "/agents").then((d) => d.agents.filter((a) => !a.retiredAt), () => [])]).then(([members, agents]) => {
    members.filter((m) => m.userID !== me.id).forEach((m) => people.set(m.userID, m.displayName));
    agents.forEach((a) => people.set(a.id, a.name + " (agent of " + o.name + ")"));
  }))).catch(fail);
  const principalSelect = h("select", { id: "access-who" }, [...people].sort((x, y) => x[1].localeCompare(y[1])).map(([id, name]) => h("option", { value: id }, name)));
  const role = h("select", { id: "access-role" }, Object.entries(accessRoles).map(([r, w]) => h("option", { value: r }, w.replace("your", "all your"))));
  dialog("Share your artifacts", [
    h("p", {}, "They reach every artifact you own in each organization you share with them, those agents write for you later included."),
    field("With", h("div", { class: "select" }, principalSelect)),
    field("Access", h("div", { class: "select" }, role), "Listing shows their titles; reading opens them."),
  ], "Share", "btn-primary", () => {
    if (!principalSelect.value) throw new Error("Pick a member or an agent to share with.");
    return api("POST", "/me/artifact-access", { principalID: principalSelect.value, role: role.value }).then(() => refresh());
  });
}

// empty is B's Empty state in a card: what a list with nothing in it would hold.
const empty = (glyph, title, description) => h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon(glyph)),
  h("h2", { class: "empty-title" }, title), h("p", { class: "empty-description" }, description));

// field is B's Input field: its label, the control, and help under it.
const field = (label, control, help) => h("div", { class: "field" }, h("label", { class: "field-label", for: control.id || null }, label), control, help ? h("p", { class: "field-help" }, help) : null);

// permissionPicks are the checkboxes that choose what a token may do, those in checked ticked: the catalog's
// permissions, and any in checked that it lists no more, so that saving drops none unseen. chosen answers those ticked,
// and refuses none.
function permissionPicks(catalog, checked) {
  const boxes = [...new Set([...catalog, ...checked])].map((p) => h("input", { type: "checkbox", value: p, checked: checked.includes(p) }));
  const chosen = () => {
    const ticked = boxes.filter((b) => b.checked).map((b) => b.value);
    if (ticked.length === 0) throw new Error("Pick at least one permission for the token.");
    return ticked;
  };
  return { el: h("div", { class: "picks" }, boxes.map((b) => h("label", { class: "checkbox" }, b, h("code", {}, b.value)))), chosen };
}

// editToken opens the form that changes what personal token t may do.
export function editToken(t, refresh) {
  const picks = permissionPicks(permissions, t.permissions);
  dialog("Edit permissions", [
    h("p", {}, "What " + t.name + " may do, as far as your roles give it too. Its secret and its expiry stay the same, and its next request follows the change."),
    picks.el,
  ], "Save", "btn-primary", () => api("PATCH", "/me/tokens/" + t.id, { permissions: picks.chosen() },
    { "Content-Type": "application/merge-patch+json", "If-Match": `"${t.version}"` }).then(() => refresh()));
}

// newToken opens the form that makes a personal token: its name, its permissions, and when it ends, and shows the
// token made, once.
function newToken(refresh) {
  const name = h("input", { class: "input", id: "token-name", maxlength: 100, placeholder: "Laptop's Git" });
  const picks = permissionPicks(permissions, ["repo.read", "repo.push"]);
  const lifetime = tokenLifetime();
  dialog("New personal token", [
    h("p", {}, "A token acts as you, with only what both its permissions and your roles give. Every token ends within a year."),
    field("Name", name, "What it's for, so you know which to revoke."),
    h("div", { class: "field" }, h("span", { class: "field-label" }, "Permissions"), picks.el, h("p", { class: "field-help" }, "Reading and pushing to repositories is what Git needs.")),
    lifetime.el,
  ], "Make the token", "btn-primary", () => {
    if (!name.value.trim()) throw new Error("Name the token, so you know which to revoke.");
    return api("POST", "/me/tokens", { name: name.value.trim(), permissions: picks.chosen(), ...lifetime.value() }).then(refresh);
  });
  name.focus();
}

// addKey opens the form that adds an SSH key: its public key and its name.
function addKey(refresh) {
  const publicKey = h("textarea", { class: "textarea", id: "key-public", rows: 3, placeholder: "ssh-ed25519 AAAA… you@laptop" });
  const name = h("input", { class: "input", id: "key-name", maxlength: 100, placeholder: "Laptop" });
  dialog("Add an SSH key", [
    field("Public key", publicKey, "The line of your .pub file: Ed25519, ECDSA, or RSA of 2048 bits or more."),
    field("Name", name, "What it's for; the key's comment when empty."),
  ], "Add the key", "btn-primary", () => {
    if (!publicKey.value.trim()) throw new Error("Paste the public key: the line of your .pub file.");
    return api("POST", "/me/ssh-keys", { name: name.value.trim(), publicKey: publicKey.value.trim() }).then(() => refresh());
  });
  publicKey.focus();
}

// revealToken shows a personal token just made, which the API never shows again.
function revealToken(createdToken) {
  const code = h("code", {}, createdToken.secret);
  const copy = h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => {
    navigator.clipboard.writeText(createdToken.secret).then(() => { copy.textContent = "Copied"; }).catch(() => { getSelection().selectAllChildren(code); });
  } }, "Copy");
  return h("div", { class: "banner banner-success", role: "status" }, icon("circle-check"),
    h("div", { class: "banner-text" }, h("span", { class: "banner-title" }, "Copy " + createdToken.token.name + " now"),
      h("p", {}, "It is shown here and never again. Give it to Git as your password, with any user name: ", code)), copy);
}

// tokenLifetime chooses when a personal token ends: in 30 days (the default), 7 or 90 days, a year, or on a date
// within a year.
function tokenLifetime() {
  const local = (t) => { const d = new Date(t); return d.getFullYear() + "-" + String(d.getMonth() + 1).padStart(2, "0") + "-" + String(d.getDate()).padStart(2, "0"); };
  const date = h("input", { class: "input", type: "date", "aria-label": "Expiry date", hidden: true, min: local(Date.now() + day), max: local(Date.now() + 365 * day) });
  const pick = h("select", { id: "token-expiry", onchange: () => { date.hidden = pick.value !== "date"; } },
    h("option", { value: "30" }, "In 30 days"), h("option", { value: "7" }, "In 7 days"), h("option", { value: "90" }, "In 90 days"),
    h("option", { value: "365" }, "In a year"), h("option", { value: "date" }, "On a date…"));
  const el = h("div", { class: "field" }, h("label", { class: "field-label", for: "token-expiry" }, "Expires"), h("div", { class: "select" }, pick), date);
  const value = () => {
    if (pick.value === "30") return {};
    if (pick.value !== "date") return { expiresAt: new Date(Date.now() + Number(pick.value) * day).toISOString() };
    if (!date.value) throw new Error("Pick the day the token ends.");
    return { expiresAt: new Date(date.value + "T00:00:00").toISOString() };
  };
  return { el, value };
}
