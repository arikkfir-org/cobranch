import { api } from "../../../lib/api.js";
import { ask, openDialog } from "../../../lib/dialog.js";
import { h } from "../../../lib/dom.js";
import { banner, field, input, selectBox, textarea } from "../../../lib/forms.js";
import { capitalized, fromNow, plural, shortSHA } from "../../../lib/format.js";
import { continueOnGitHub, mirrorConnection } from "../../../lib/github.js";
import { icon } from "../../../lib/icons.js";
import { readTagged } from "../../../lib/live.js";
import { render } from "../../../lib/router.js";

export const tab = { label: "Mirrors", order: 30 };

// standings is how a mirror's Status reads and in which tone: its state when it doesn't sync, waiting, paused or being
// deleted, checking while a public one waits for a clean publication check, and otherwise where its remote stands
// against the repository.
const standings = {
  waiting: ["Waiting", "warning"], paused: ["Paused", "neutral"], deleting: ["Deleting", "neutral"], checking: ["Checking", "info"],
  in_sync: ["In sync", "success"], pending: ["Pending", "info"], syncing: ["Syncing", "info"], failed: ["Failed", "danger"],
};
// waitsForCheck is whether a mirror syncs nothing until its repository's newest publication check is clean: an active,
// public one whose check isn't. A paused or deleted one waits for more than the check.
const waitsForCheck = (m) => m.state === "active" && !m.publicationCleared;
// standingOf is where a mirror stands, as its Status says it.
const standingOf = (m) => waitsForCheck(m) ? "checking" : m.state === "active" ? m.sync : m.state;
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

// text is a text node, whose words a dialog changes as its fields do.
const text = (words) => document.createTextNode(words);
const quiet = ([word, tone, title]) => h("span", { class: "badge-quiet tone-" + tone, title: title || null }, word);
const ifMatch = (m) => ({ "If-Match": '"' + m.version + '"' });
// remoteName is a mirror's remote without its scheme and the user it signs in as, as a title names it.
const remoteName = (m) => m.url.replace(/^[a-z]+:\/\/([^@/]*@)?/, "");
// summary is what a mirror's row says under its remote: what it waits for, what its deletion waits on or why its last
// sync failed, and otherwise what kind of host the remote is on, whether anyone reads it, who the mirror signs in as and
// what it does with drift.
const summary = (m) => m.state === "waiting" ? "Its next sync overwrites what the remote holds: review the plan."
  : m.state === "deleting" ? "Cobranch removes its rulesets from GitHub, then deletes it."
  : waitsForCheck(m) ? "Public: it waits for a clean publication check of the repository."
    : !m.credentialGranted ? "The mirror may not read its secret: grant its principal Secret reader on it."
      : m.sync === "failed" && m.syncReason ? m.syncReason
        : [hosts[m.host] || m.host, m.visibility === "public" ? "public" : null, "signs in as " + m.username, m.onDrift === "pause" ? "pauses on drift" : "repairs drift"]
          .filter(Boolean).join(" · ");

// deletes is what deleting a mirror does to its remote, as its dialog says it.
const deletes = (m) => m.host === "github"
  ? "Cobranch stops syncing it and removes its rulesets from the GitHub repository, so that its owner can write there again. The repository keeps what it holds."
  : "Cobranch stops syncing it. The remote keeps what it holds.";

// The repository's mirrors: each remote, where it stands against the repository, how it is kept read-only and when it
// last held what the repository holds. Whoever manages mirrors adds one, confirms the plan of one that waits, syncs
// one now, pauses, resumes and deletes it; everyone who reads the repository reads its mirrors and their history. A
// public one that waits for a clean publication check links to the check for whoever manages the repository, who
// alone adds a public one. It follows them.
export default async ({ org, repo, path, root, can, fail, follow }) => {
  const list = path + "/mirrors";
  const answer = await readTagged(list);
  const mirrors = answer.data.mirrors;
  follow(list, answer.tag);
  const manage = can("repo.mirrors.manage");
  const publish = can("repo.manage");
  const ghost = (label, onclick) => h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick }, label);
  const item = (m) => list + "/" + m.id;
  const change = (m, state) => api("PATCH", item(m), { state }, { ...ifMatch(m), "Content-Type": "application/merge-patch+json" }).then(render).catch(fail);
  const actions = (m) => [
    manage && m.state === "waiting" ? h("button", { class: "btn btn-sm", type: "button", onclick: () => reviewPlan(item(m), m).catch(fail) }, "Review plan") : null,
    publish && waitsForCheck(m) ? h("a", { class: "btn btn-sm", href: root + "/settings/publication", "data-nav": "" }, "View check") : null,
    ghost("History", () => showHistory(item(m), m).catch(fail)),
    manage && m.state === "active" && m.publicationCleared ? ghost("Sync now", () => api("POST", item(m) + "/syncs", {}).then(render).catch(fail)) : null,
    manage && m.state !== "paused" && m.state !== "deleting" ? ghost("Pause", () => change(m, "paused")) : null,
    manage && m.state === "paused" ? ghost("Resume", () => change(m, "active")) : null,
    manage && m.state !== "deleting" ? ghost("Delete", () => ask("Delete the mirror of " + remoteName(m) + "?", deletes(m), "Delete",
      () => api("DELETE", item(m), undefined, ifMatch(m)).then(render))) : null,
  ];
  const row = (m) => h("tr", {},
    h("td", { class: "cell-two-lines" }, h("code", {}, m.url), h("span", {}, summary(m))),
    h("td", {}, quiet(standings[standingOf(m)])),
    h("td", {}, quiet(m.protection === "broken" && m.protectionReason ? [...protections.broken.slice(0, 2), m.protectionReason] : protections[m.protection])),
    h("td", { class: "cell-muted", title: m.syncedAt ? new Date(m.syncedAt).toLocaleString() : null },
      m.syncedAt ? (m.state === "active" && m.sync === "in_sync" && m.checkedAt ? capitalized(fromNow(m.checkedAt)) : capitalized(fromNow(m.syncedAt))) : "Never"),
    h("td", { class: "cell-actions" }, actions(m)));
  const add = manage ? h("button", { class: "btn btn-primary", type: "button", onclick: () => addMirror(org, repo, path, publish).catch(fail) }, icon("plus"), "Add mirror") : null;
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

// addMirror asks for a mirror's remote, who it signs in as, the secret that holds its token or key, what it does with
// drift and, of a viewer who may publish the repository, who reads the remote, and adds it. An SSH remote also takes
// the host key it must present. The secrets are the repository's and the organization's, as far as the viewer may
// list them. A remote on GitHub, while the installation has a GitHub App, is mirrored as GitHub's unless the viewer
// picks any Git host's: it takes no credentials, and the viewer continues on GitHub, which checks that they
// administer the repository and sends them back to /connect/github, where the mirror is added (pages/connect.js).
async function addMirror(org, repo, path, publish) {
  const secretsAt = (at) => api("GET", at).then((d) => d.secrets, (err) => { if (err.status === 403) return []; throw err; });
  const [own, shared] = await Promise.all([secretsAt(path + "/secrets"), secretsAt("/orgs/" + org.slug + "/secrets")]);
  const url = input({ name: "url", type: "url", required: true, maxlength: 2000, placeholder: "https://git.example.com/acme/website.git", pattern: "(https|ssh)://.+" });
  const username = input({ name: "username", maxlength: 100, placeholder: "git" });
  const hostKey = textarea({ name: "sshHostKey", rows: 2, placeholder: "ssh-ed25519 AAAA…" });
  const secret = h("select", { name: "secretID", required: true }, h("option", { value: "" }, "Choose a secret"),
    own.length ? h("optgroup", { label: "This repository's" }, own.map((s) => h("option", { value: s.id }, s.name))) : null,
    shared.length ? h("optgroup", { label: org.name + "'s" }, shared.map((s) => h("option", { value: s.id }, s.name))) : null);
  const onDrift = h("select", { name: "onDrift" }, h("option", { value: "repair" }, "Put it back"), h("option", { value: "pause" }, "Pause the mirror"));
  const visibility = h("select", { name: "visibility" }, h("option", { value: "private" }, "Only those the remote lets in"), h("option", { value: "public" }, "Anyone: it publishes the repository"));
  const secretLabel = text("Token");
  const usernameField = field("Username", username, "Who the mirror signs in to the remote as.");
  const hostKeyField = field("Host key", hostKey, "The public key the remote must present, as ssh-keyscan prints it without the host.");
  const secretField = field(secretLabel, selectBox(secret), "A secret of this repository or its organization. The mirror alone is granted it.");
  const driftHelp = text("");
  const github = githubChoice(path, url);
  const overSSH = () => url.value.startsWith("ssh://");
  const aim = () => {
    const viaApp = github.aim();
    usernameField.hidden = viaApp;
    secretField.hidden = viaApp;
    secret.required = !viaApp;
    hostKeyField.hidden = viaApp || !overSSH();
    hostKey.required = !viaApp && overSSH();
    secretLabel.textContent = overSSH() ? "Private key" : "Token";
    driftHelp.textContent = viaApp ? "GitHub refuses pushes from anyone but Cobranch while the mirror's rulesets stand. If someone removes them, Cobranch sets them back, then puts back what was written, or pauses."
      : "Cobranch can't make a remote it reaches with Git alone read-only. Pausing waits for someone to confirm the repair.";
  };
  github.onChange(aim);
  url.addEventListener("input", aim);
  aim();
  const repository = { org: { slug: org.slug, name: org.name }, slug: repo.slug };
  openDialog({ title: "Add mirror", action: github.action,
    body: [field("Remote URL", url, "An https:// or ssh:// URL, without credentials. The remote becomes an exact copy: what it holds that the repository doesn't is deleted."),
      github.field, usernameField, hostKeyField, secretField, field("When someone else writes to the remote", selectBox(onDrift), driftHelp),
      publish ? field("Who reads the remote", selectBox(visibility), "Publishing takes Manage on the repository. A public mirror syncs only once a publication check of the repository's whole history is clean, and Cobranch starts one.") : null,
      github.banner],
    submit: async () => {
      // Whoever may not publish the repository adds a private mirror: through GitHub's App, the API then refuses it on
      // a public GitHub repository (mirror.github_public), whose first sync would publish this one.
      const visible = publish ? visibility.value : "private";
      if (await github.current()) return continueOnGitHub(repository, { url: url.value, visibility: visible, onDrift: onDrift.value });
      return api("POST", path + "/mirrors", { url: url.value, username: username.value || undefined, secretID: secret.value,
        sshHostKey: overSSH() ? hostKey.value.trim() : undefined, onDrift: onDrift.value, visibility: visible }).then(render);
    } });
  url.focus();
}

// githubChoice asks how the repository at path would mirror to the remote url holds, a moment after it changes, and
// holds the dialog's parts that follow the answer: Mirror as, shown for a remote on GitHub that the installation's App
// may mirror, which picks GitHub's or any Git host's; the banner that says GitHub asks first; and the action, Add or
// Continue on GitHub. aim draws them and answers whether the mirror goes through GitHub's App; current asks again
// first when the answer is for another remote, as when someone adds before it came; onChange hears each new answer
// and pick.
function githubChoice(path, url) {
  let connection = null; // how the repository would mirror to the remote at connectionURL, while it is valid
  let connectionURL = "";
  let pick = "github";
  let askCount = 0; // numbers the asks, so that only the last one's answer counts
  let timer = 0;
  let changed = () => {};
  const choice = (value, label) => h("button", { type: "button", "aria-pressed": "false", onclick: () => { pick = value; changed(); } }, label);
  const choices = [choice("github", "GitHub"), choice("git", "Any Git host")];
  const help = h("span", { class: "field-help" });
  const control = h("div", { class: "field", hidden: true }, h("span", { class: "field-label" }, "Mirror as"),
    h("div", { class: "segmented mirror-host", role: "group", "aria-label": "Mirror as" }, choices), help);
  const bannerTitle = text("");
  const bannerText = text("");
  const askBanner = banner("info", bannerTitle, bannerText);
  const actionLabel = text("Add");
  const actionIcon = icon("external-link");
  const ask = async () => {
    const n = ++askCount;
    const at = url.value;
    const answer = url.checkValidity() ? await mirrorConnection(path, at).catch(() => null) : null;
    if (n !== askCount) return;
    connection = answer;
    connectionURL = at;
    changed();
  };
  url.addEventListener("input", () => {
    clearTimeout(timer);
    timer = setTimeout(ask, 300);
  });
  const aim = () => {
    const onGitHub = !!connection && connection.host === "github";
    const viaApp = onGitHub && pick === "github";
    control.hidden = !onGitHub;
    choices.forEach((b, i) => b.setAttribute("aria-pressed", String((i === 0) === (pick === "github"))));
    help.textContent = pick === "github" ? (connection ? connection.repository : "The repository") + " on GitHub takes Cobranch's GitHub App: no token to paste, and GitHub refuses everyone else's pushes."
      : "As any Git host's, the mirror pushes with a token you give it, and Cobranch can't keep the repository read-only.";
    askBanner.hidden = !viaApp;
    const installed = onGitHub && connection.installed;
    bannerTitle.textContent = installed ? "Installed on GitHub already" : "GitHub asks first";
    bannerText.textContent = installed ? "Cobranch's GitHub App is installed on " + connection.repository + ". Continue on GitHub to confirm that you administer it, and the mirror is added."
      : "Continue on GitHub to install Cobranch's App on " + (connection ? connection.repository : "the repository") + ". GitHub checks that you administer it, then sends you back here and the mirror is added.";
    actionLabel.textContent = viaApp ? "Continue on GitHub" : "Add";
    actionIcon.hidden = !viaApp;
    return viaApp;
  };
  return { field: control, banner: askBanner, action: [actionLabel, actionIcon], aim,
    onChange: (f) => { changed = f; },
    current: async () => {
      if (connectionURL !== url.value) {
        clearTimeout(timer);
        await ask();
      }
      return aim();
    } };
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
