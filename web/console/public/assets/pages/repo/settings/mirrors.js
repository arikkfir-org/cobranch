import { api } from "../../../lib/api.js";
import { ask, openDialog } from "../../../lib/dialog.js";
import { h } from "../../../lib/dom.js";
import { field, input, selectBox, textarea } from "../../../lib/forms.js";
import { capitalized, fromNow, plural, shortSHA } from "../../../lib/format.js";
import { icon } from "../../../lib/icons.js";
import { readTagged } from "../../../lib/live.js";
import { render } from "../../../lib/router.js";

export const tab = { label: "Mirrors", order: 30 };

// standings is how a mirror's Status reads and in which tone: its state when it doesn't sync, waiting or paused, and
// otherwise where its remote stands against the repository.
const standings = {
  waiting: ["Waiting", "warning"], paused: ["Paused", "neutral"], in_sync: ["In sync", "success"], pending: ["Pending", "info"],
  syncing: ["Syncing", "info"], failed: ["Failed", "danger"],
};
// protections is how a mirror's Protection reads, in which tone, and what it means; a Broken one says why instead.
const protections = {
  enforced: ["Enforced", "success", "The remote's host refuses every write but Cobranch's."],
  unverified: ["Unverified", "neutral", "Cobranch can't tell whether anyone else may write to the remote; it puts back what they do."],
  broken: ["Broken", "danger", "The remote's host no longer keeps it read-only."],
};
// hosts names the kinds of Git host; triggers what made a mirror due a sync, as its history says it.
const hosts = { git: "Any Git host", github: "GitHub" };
const triggers = { push: "A push", reconcile: "The scheduled check", request: "Sync now", change: "A change to the mirror" };
const results = { synced: ["Synced", "success"], failed: ["Failed", "danger"], waiting: ["Waiting", "warning"] };

const quiet = ([word, tone, title]) => h("span", { class: "badge-quiet tone-" + tone, title: title || null }, word);
const ifMatch = (m) => ({ "If-Match": '"' + m.version + '"' });
// remoteName is a mirror's remote without its scheme and the user it signs in as, as a title names it.
const remoteName = (m) => m.url.replace(/^[a-z]+:\/\/([^@/]*@)?/, "");
// summary is what a mirror's row says under its remote: why its last sync failed or what it waits for, and otherwise
// what kind of host the remote is on, who the mirror signs in as and what it does with drift.
const summary = (m) => m.state === "waiting" ? "Its next sync overwrites what the remote holds: review the plan."
  : !m.credentialGranted ? "The mirror may not read its secret: grant its principal Secret reader on it."
    : m.sync === "failed" && m.syncReason ? m.syncReason
      : [hosts[m.host] || m.host, "signs in as " + m.username, m.onDrift === "pause" ? "pauses on drift" : "repairs drift"].join(" · ");

// The repository's mirrors: each remote, where it stands against the repository, how it is kept read-only and when it
// last held what the repository holds. Whoever manages mirrors adds one, confirms the plan of one that waits, syncs
// one now, pauses, resumes and deletes it; everyone who reads the repository reads its mirrors and their history. It
// follows them.
export default async ({ org, path, can, fail, follow }) => {
  const list = path + "/mirrors";
  const answer = await readTagged(list);
  const mirrors = answer.data.mirrors;
  follow(list, answer.tag);
  const manage = can("repo.mirrors.manage");
  const ghost = (label, onclick) => h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick }, label);
  const item = (m) => list + "/" + m.id;
  const change = (m, state) => api("PATCH", item(m), { state }, { ...ifMatch(m), "Content-Type": "application/merge-patch+json" }).then(render).catch(fail);
  const actions = (m) => [
    manage && m.state === "waiting" ? h("button", { class: "btn btn-sm", type: "button", onclick: () => reviewPlan(item(m), m).catch(fail) }, "Review plan") : null,
    ghost("History", () => showHistory(item(m), m).catch(fail)),
    manage && m.state === "active" ? ghost("Sync now", () => api("POST", item(m) + "/syncs", {}).then(render).catch(fail)) : null,
    manage && m.state !== "paused" ? ghost("Pause", () => change(m, "paused")) : null,
    manage && m.state === "paused" ? ghost("Resume", () => change(m, "active")) : null,
    manage ? ghost("Delete", () => ask("Delete the mirror of " + remoteName(m) + "?", "Cobranch stops syncing it. The remote keeps what it holds.", "Delete",
      () => api("DELETE", item(m), undefined, ifMatch(m)).then(render))) : null,
  ];
  const row = (m) => h("tr", {},
    h("td", { class: "cell-two-lines" }, h("code", {}, m.url), h("span", {}, summary(m))),
    h("td", {}, quiet(standings[m.state === "active" ? m.sync : m.state])),
    h("td", {}, quiet(m.protection === "broken" && m.protectionReason ? [...protections.broken.slice(0, 2), m.protectionReason] : protections[m.protection])),
    h("td", { class: "cell-muted", title: m.syncedAt ? new Date(m.syncedAt).toLocaleString() : null },
      m.syncedAt ? (m.state === "active" && m.sync === "in_sync" && m.checkedAt ? capitalized(fromNow(m.checkedAt)) : capitalized(fromNow(m.syncedAt))) : "Never"),
    h("td", { class: "cell-actions" }, actions(m)));
  const add = manage ? h("button", { class: "btn btn-primary", type: "button", onclick: () => addMirror(org, path).catch(fail) }, icon("plus"), "Add mirror") : null;
  return [h("div", { class: "repo-mirrors" },
    h("header", { class: "section-header" }, h("div", { class: "section-header-text" }, h("h2", { class: "section-header-title" }, "Mirrors"),
      h("p", { class: "section-header-description" }, "Exact, read-only copies of this repository on other Git hosts. Cobranch pushes every change there and puts back what anyone else writes.")),
    add),
    mirrors.length ? h("div", { class: "card" }, h("table", { class: "table" },
      h("thead", {}, h("tr", {}, h("th", {}, "Remote"), h("th", {}, "Status"), h("th", {}, "Protection"), h("th", {}, "In sync"), h("th", { "aria-label": "Actions" }))),
      h("tbody", {}, mirrors.map(row))))
      : h("div", { class: "card empty-centred" }, h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("copy")), h("h2", { class: "empty-title" }, "No mirrors yet"),
        h("p", { class: "empty-description" }, "Add a remote on another Git host, and Cobranch keeps it an exact copy of this repository."))))];
};

// addMirror asks for a mirror's remote, who it signs in as, the secret that holds its token or key and what it does
// with drift, and adds it. An SSH remote also takes the host key it must present. The secrets are the repository's
// and the organization's, as far as the viewer may list them.
async function addMirror(org, path) {
  const secretsAt = (at) => api("GET", at).then((d) => d.secrets, (err) => { if (err.status === 403) return []; throw err; });
  const [own, shared] = await Promise.all([secretsAt(path + "/secrets"), secretsAt("/orgs/" + org.slug + "/secrets")]);
  const url = input({ name: "url", type: "url", required: true, maxlength: 2000, placeholder: "https://git.example.com/acme/website.git", pattern: "(https|ssh)://.+" });
  const username = input({ name: "username", maxlength: 100, placeholder: "git" });
  const hostKey = textarea({ name: "sshHostKey", rows: 2, placeholder: "ssh-ed25519 AAAA…" });
  const secret = h("select", { name: "secretID", required: true }, h("option", { value: "" }, "Choose a secret"),
    own.length ? h("optgroup", { label: "This repository's" }, own.map((s) => h("option", { value: s.id }, s.name))) : null,
    shared.length ? h("optgroup", { label: org.name + "'s" }, shared.map((s) => h("option", { value: s.id }, s.name))) : null);
  const onDrift = h("select", { name: "onDrift" }, h("option", { value: "repair" }, "Put it back"), h("option", { value: "pause" }, "Pause the mirror"));
  const secretLabel = h("span", {}, "Token");
  const hostKeyField = field("Host key", hostKey, "The public key the remote must present, as ssh-keyscan prints it without the host.");
  const overSSH = () => url.value.startsWith("ssh://");
  const aim = () => {
    hostKeyField.hidden = !overSSH();
    hostKey.required = overSSH();
    secretLabel.textContent = overSSH() ? "Private key" : "Token";
  };
  url.addEventListener("input", aim);
  aim();
  openDialog({ title: "Add mirror", action: "Add",
    body: [field("Remote URL", url, "An https:// or ssh:// URL, without credentials. The remote becomes an exact copy: what it holds that the repository doesn't is deleted."),
      field("Username", username, "Who the mirror signs in to the remote as."), hostKeyField,
      field(secretLabel, selectBox(secret), "A secret of this repository or its organization. The mirror alone is granted it."),
      field("When someone else writes to the remote", selectBox(onDrift), "Cobranch can't make a remote it reaches with Git alone read-only. Pausing waits for someone to confirm the repair.")],
    submit: () => api("POST", path + "/mirrors", { url: url.value, username: username.value || undefined, secretID: secret.value,
      sshHostKey: overSSH() ? hostKey.value.trim() : undefined, onDrift: onDrift.value }).then(render) });
  url.focus();
}

// planned is how a plan's change reads and in which tone: a ref the remote holds elsewhere is overwritten.
const planned = { create: ["Created", "neutral"], move: ["Overwritten", "warning"], delete: ["Deleted", "danger"] };

// reviewPlan shows what a waiting mirror's sync would do to its remote, the refs it overwrites and deletes first, and
// confirms that plan, by its ID: a remote that changed meanwhile leaves the mirror waiting, with its new plan.
async function reviewPlan(item, m) {
  const plan = await api("GET", item + "/plan");
  const order = ["move", "delete", "create"];
  const changes = [...plan.changes].sort((a, b) => order.indexOf(a.action) - order.indexOf(b.action));
  const shown = changes.slice(0, 12);
  const line = (c) => h("li", { class: "mirror-line" },
    h("code", {}, c.ref, " ", c.action === "move" ? shortSHA(c.fromSHA) + " → " + shortSHA(c.toSHA) : shortSHA(c.action === "delete" ? c.fromSHA : c.toSHA)), quiet(planned[c.action]));
  openDialog({ title: "Review the sync", action: "Sync and overwrite", danger: true,
    body: [h("p", {}, remoteName(m) + " holds refs this repository doesn't. Syncing makes it an exact copy of the repository, so it changes what is there:"),
      h("ul", { class: "mirror-lines" }, shown.map(line)),
      changes.length > shown.length ? h("p", { class: "field-help" }, "And " + plural(changes.length - shown.length, "more ref") + ".") : null],
    submit: () => api("POST", item + "/syncs", { planID: plan.id }).then(render) });
}

// showHistory lists a mirror's syncs that did or found something, newest first: what made each due, how it ended, what
// it did to the remote and what it found there that someone else wrote.
async function showHistory(item, m) {
  const { syncs } = await api("GET", item + "/syncs");
  // did says what a sync did to the remote's refs: "Created 14 refs, moved 1, deleted 2".
  const did = (s) => capitalized([[s.createdCount, "created"], [s.movedCount, "moved"], [s.deletedCount, "deleted"]].filter(([n]) => n)
    .map(([n, verb], i) => verb + " " + (i ? n : plural(n, "ref"))).join(", "));
  const what = (s) => s.reason || [did(s), s.drift.length ? (s.result === "synced" ? "Put back " : "Found ") + plural(s.drift.length, "ref") + " someone else wrote" : ""].filter(Boolean).join(". ") + ".";
  const drifted = (d) => h("code", {}, d.ref, " ", d.foundSHA ? "found " + shortSHA(d.foundSHA) : "found deleted", ", ", d.expectedSHA ? "left at " + shortSHA(d.expectedSHA) : "not the mirror's");
  const entry = (s) => h("li", { class: "mirror-sync" },
    h("div", { class: "mirror-line" }, h("span", { title: new Date(s.finishedAt).toLocaleString() }, capitalized(fromNow(s.finishedAt)) + " · " + (triggers[s.trigger] || s.trigger)), quiet(results[s.result])),
    h("span", {}, what(s)), s.drift.map(drifted));
  openDialog({ title: "History of " + remoteName(m),
    body: syncs.length ? h("ul", { class: "mirror-lines" }, syncs.map(entry)) : h("p", {}, "No sync of this mirror did or found anything yet.") });
}
