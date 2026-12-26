// The publication check in the Console: Settings · Publication of a repository, or of an organization's own content,
// which shows the newest check and its findings, and the part of a Make public dialog that says whether that check
// lets the dialog publish (the publication check design,
// https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/publication-check.mdx).

import { api, apiPage } from "./api.js";
import { artifactHref } from "./artifacts.js";
import { openDialog } from "./dialog.js";
import { h } from "./dom.js";
import { fromNow, capitalized, plural, shortSHA, whenExactly } from "./format.js";
import { banner, field, textarea } from "./forms.js";
import { icon } from "./icons.js";
import { pause, readTagged, watchLists } from "./live.js";
import { previewButton } from "./preview.js";
import { render } from "./router.js";
import { base, follows, me } from "./state.js";
import { issueIcon } from "./statusicons.js";

// checksPath is where the API keeps the checks of scope: a repository's ({ org, repo }), or an organization's own
// content ({ org }).
export const checksPath = ({ org, repo }) => "/orgs/" + org.slug + (repo ? "/repos/" + repo.slug : "") + "/publication-checks";

// publicAccessAllowed is whether this installation allows public access, as its API says; an API that doesn't say
// allows it, and refuses a switch it wouldn't take.
export const publicAccessAllowed = () => api("GET", "/installation").then((i) => i.publicAccess !== "forbidden", () => true);

// reportHref is scope's Settings · Publication, which shows its newest check.
const reportHref = ({ org, repo }) => base + org.slug + (repo ? "/" + repo.slug : "") + "/settings/publication";

// scopeName is what a check of scope reads, as a sentence names it: the repository's slug or the organization's name.
const scopeName = ({ org, repo }) => repo ? repo.slug : org.name;

// unfinished reports whether c has yet to end, pending or scanning.
const unfinished = (c) => c.state === "pending" || c.state === "scanning";

// states is how an unfinished or failed check's Status reads, and in which tone; a done one reads by its findings.
const states = { pending: ["Waiting to scan", "info"], scanning: ["Scanning", "info"], failed: ["Failed", "danger"] };
// decisions is how a finding's Decision reads, and in which tone: none yet reads To decide.
const decisions = { open: ["To decide", "warning"], fixed: ["Fixed", "success"], dismissed: ["Dismissed", "neutral"] };
// rules names the credential patterns a check matches, as people call what each finds.
const rules = {
  "cobranch-token": "Cobranch token", "private-key": "Private key", "aws-access-key-id": "AWS access key", "github-token": "GitHub token",
  "github-fine-grained-token": "GitHub fine-grained token", "gitlab-token": "GitLab token", "google-api-key": "Google API key", "slack-token": "Slack token",
  "slack-webhook": "Slack webhook", "stripe-secret-key": "Stripe secret key", "anthropic-api-key": "Anthropic API key", "openai-api-key": "OpenAI API key",
  "npm-token": "npm token", "pypi-token": "PyPI token", "sendgrid-api-key": "SendGrid API key", "digitalocean-token": "DigitalOcean token",
  "hashicorp-vault-token": "Vault token", "azure-storage-key": "Azure storage key",
};

const quiet = ([word, tone], title) => h("span", { class: "badge-quiet tone-" + tone, title: title || null }, word);
const count = (n) => n.toLocaleString();
// many is a count of things in words, "1,204 files", as plural says it with the count grouped, or with words for a
// word whose plural isn't its own with an s.
const many = (n, word, words) => count(n) + (words && n !== 1 ? " " + words : plural(n, word).replace(/^\d+/, ""));
// remoteName is a mirror's remote without its scheme and the user it signs in as, as the Mirrors tab names it.
const remoteName = (m) => m.url.replace(/^[a-z]+:\/\/([^@/]*@)?/, "");

// standing is where a check stands, as its Status badge says it: unfinished or failed as its state says, and done as
// its findings say, too many to be clean, some still to decide, changed since it read what it read, or clean.
const standing = (c) => c.state !== "done" ? states[c.state]
  : c.truncated ? ["Too many findings", "danger"]
    : c.openFindingCount ? [count(c.openFindingCount) + " to decide", "warning"]
      : c.stale ? ["Changed since", "warning"] : ["Clean", "success"];

// sectionHeader is Settings · Publication's title over what a check of scope reads, and its actions: Preview as a
// visitor, when previewable, and action.
const sectionHeader = (scope, previewable, action) => h("header", { class: "section-header" }, h("div", { class: "section-header-text" },
  h("h2", { class: "section-header-title" }, "Publication check"),
  h("p", { class: "section-header-description" }, scope.repo
    ? "Before this repository is published, Cobranch reads everything a visitor would see for what looks like a secret: its whole Git history, its runs and their logs, its issues, reviews and chats, and its deliveries. A public mirror syncs only while the newest check is clean; making the repository public waits for one that is clean and read it as it is now."
    : "Before " + scope.org.name + " is public, Cobranch reads what the organization says of itself, its URL name and name, for what looks like a secret. Making " + scope.org.name + " public waits for a check that is clean and read it as it is now; each repository made public gets a check of its own.")),
h("div", { class: "section-header-actions" }, previewable ? previewButton(scope) : null, action));

// previewable is whether scope ({ org } or { org, repo }) may be previewed as a visitor: where it could turn public,
// an organization, or a repository of a public one, on an installation that allows public access.
const previewable = async (scope) => (!scope.repo || scope.org.visibility === "public") && await publicAccessAllowed();

// publicationReport is scope's Settings · Publication: the newest check, where it stands and what it read, or why it
// failed, and its findings, which whoever may publish scope marks fixed, dismisses or reopens. For a repository, a
// banner names the public mirrors that wait for a clean check; for either, one says when what the check read changed
// since. Start check starts one, unless one is unfinished, which it would answer instead. A public repository's page
// then lists what its runs' logs held since it turned public (logFindingsSection). It answers the page's elements and
// the lists it read, each a path and its ETag, for the page to follow; at links a repository's commits, files, runs
// and branches.
export async function publicationReport(scope, { at, fail }) {
  const checks = checksPath(scope);
  const { org, repo } = scope;
  const mirrorList = repo ? "/orgs/" + org.slug + "/repos/" + repo.slug + "/mirrors" : null;
  const logList = repo && repo.visibility === "public" ? logFindingsPath(org, repo) : null;
  const [page, mirrorsAnswer, members, previews, logs] = await Promise.all([readTagged(checks + "?limit=1"), mirrorList ? readTagged(mirrorList) : null,
    api("GET", "/orgs/" + org.slug + "/members").then((d) => d.members, () => []), previewable(scope), logList ? apiPage(logList) : null]);
  const lists = [[checks + "?limit=1", page.tag]];
  if (mirrorsAnswer) lists.push([mirrorList, mirrorsAnswer.tag]);
  if (logs) lists.push([logList, logs.tag]);
  const mirrors = mirrorsAnswer ? mirrorsAnswer.data.mirrors : [];
  const names = new Map([...members.map((m) => [m.userID, m.displayName]), ...mirrors.map((m) => [m.principalID, "the mirror of " + remoteName(m)]), [me.id, "you"]]);
  // whoIs names a principal a check or a finding names: the viewer, a mirror by its remote, or a member, and nobody it
  // can't tell.
  const whoIs = (id) => names.get(id);
  const since = logs ? logFindingsSection(logList, logs, at, whoIs, fail) : null;
  const start = (primary) => h("button", { class: "btn" + (primary ? " btn-primary" : ""), type: "button",
    onclick: () => api("POST", checks, {}).then(render).catch(fail) }, "Start check");
  if (!page.data.checks.length) {
    return { lists, elements: [h("div", { class: "publication-report" }, sectionHeader(scope, previews, start(true)),
      h("div", { class: "card empty-centred" }, h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("shield-check")), h("h2", { class: "empty-title" }, "No check yet"),
        h("p", { class: "empty-description" }, repo ? "Start one to see what publishing this repository would make public. Adding a public mirror starts one too."
          : "Start one to see what making " + org.name + " public would show of it."))), since)] };
  }
  const item = checks + "/" + page.data.checks[0].id;
  const answer = await readTagged(item);
  lists.push([item, answer.tag]);
  const { check, findings } = answer.data;
  const running = unfinished(check);
  const failed = check.state === "failed" || check.truncated;
  const decide = (f, decision) => api("PATCH", item + "/findings/" + f.id, { decision },
    { "If-Match": '"' + f.version + '"', "Content-Type": "application/merge-patch+json" }).then(render).catch(fail);
  return { lists, elements: [h("div", { class: "publication-report" },
    sectionHeader(scope, previews, running ? null : start(failed || check.stale)),
    waitingBanner(mirrors.filter((m) => m.state === "active" && m.visibility === "public" && !m.publicationCleared), running, failed),
    check.stale && !failed && !check.openFindingCount ? staleBanner(scope) : null,
    checkCard(check, whoIs),
    !running && findings.length ? findingsCard(findings, (f) => where(f, at, org), whoIs, decide) : null, since)] };
}

// waitingBanner names the active public mirrors that wait for a clean check, and what they wait for: this check to end and its
// findings to be decided, or, once it failed or found too much to be clean, a newer one.
function waitingBanner(waiting, running, failed) {
  if (!waiting.length) return null;
  const remotes = waiting.map(remoteName).join(", ");
  const verb = waiting.length === 1 ? " syncs" : " sync";
  const title = failed ? (waiting.length === 1 ? "A public mirror waits for a clean check" : plural(waiting.length, "public mirror") + " wait for a clean check")
    : waiting.length === 1 ? "A public mirror waits for this check" : plural(waiting.length, "public mirror") + " wait for this check";
  const message = failed ? remotes + verb + " once a newer check is clean."
    : remotes + verb + (running ? " once the scan ends and every finding is fixed or dismissed." : " once every finding is fixed or dismissed.");
  return h("div", { class: "banner banner-" + (failed ? "danger" : "warning"), role: "status" }, icon(failed ? "circle-x" : "triangle-alert"),
    h("div", { class: "banner-text" }, h("p", { class: "banner-title" }, title), h("p", {}, message)));
}

// staleBanner says that what the newest check read changed since, so it no longer lets scope be made public, though a
// repository's public mirrors, which a clean check lets sync, keep syncing.
const staleBanner = (scope) => h("div", { class: "banner banner-warning", role: "status" }, icon("triangle-alert"),
  h("div", { class: "banner-text" }, h("p", { class: "banner-title" }, scopeName(scope) + " changed since this check"),
    h("p", {}, "What it read changed since, so it no longer vouches for making " + scopeName(scope) + " public. Start a check to read it as it is now." +
      (scope.repo ? " Public mirrors keep syncing while it is clean." : ""))));

// checkCard is the newest check: where it stands, when, and what it read, or why it failed.
function checkCard(c, whoIs) {
  const by = c.createdByID && whoIs(c.createdByID);
  const started = capitalized(fromNow(c.createdAt)) + (by ? ", by " + by : "");
  const status = unfinished(c) ? "Started " + fromNow(c.startedAt || c.createdAt) + (by ? ", by " + by : "")
    : c.state === "failed" ? "Failed " + fromNow(c.finishedAt)
      : "Done " + fromNow(c.finishedAt) + " · " + (c.truncated ? "it recorded the first " + count(c.findingCount) + ", so it can't be clean"
        : !c.findingCount ? "it found nothing that looks like a secret"
          : many(c.findingCount, "finding") + ", " + (c.openFindingCount ? count(c.findingCount - c.openFindingCount) + " decided" : "all decided")) +
        (c.stale ? " · what it read changed since" : "");
  const facts = c.state === "done" ? [fact("Started", started), ...readFacts(c),
    fact("Secrets", many(c.searchedSecretCount, "stored secret") + ", by value, as they are and encoded" +
      (c.unsearchedSecretCount ? "; " + count(c.unsearchedSecretCount) + " too short to search" : ""))]
    : c.reason ? [fact(c.state === "failed" ? "Why" : "Last attempt", c.reason + (c.state === "failed" ? "" : " It tries again.")), fact("Started", started)]
      : c.state === "failed" ? [fact("Started", started)] : [];
  return h("section", { class: "card publication-check" },
    h("header", { class: "card-header" }, h("h2", { class: "card-title" }, "Newest check")),
    h("p", { class: "publication-status", title: whenExactly(c.finishedAt || c.startedAt || c.createdAt) }, quiet(standing(c)), h("span", {}, status)),
    facts.length ? h("div", { class: "facts" }, facts)
      : h("p", { class: "card-body card-note" }, c.repositoryID
        ? "It reads the whole history, every file, commit message and annotated tag its refs reach, and everything else a visitor would see. Its findings show once the scan ends."
        : "It reads what the organization says of itself. Its findings show once the scan ends."));
}

// readFacts are the facts of what a done check read: an organization's own content, the history alone, or the history
// and everything else a visitor would read.
function readFacts(c) {
  if (c.sources.includes("organization")) return [fact("Read", "The organization's URL name and name")];
  const history = many(c.fileCount, "file") + ", " + many(c.commitCount, "commit message") + " and " + many(c.tagCount, "annotated tag") +
    (c.skippedFileCount ? "; " + many(c.skippedFileCount, "file") + " skipped, binary or over 16 MiB" : "");
  return c.sources.length > 1 ? [fact("History", history), fact("Everything else", rowsRead(c))] : [fact("Read", history)];
}

// rowsRead is what a check read beside the history, each kind it read any of.
function rowsRead(c) {
  const read = [[c.annotationCount, "annotation"], [c.runCount, "run"], [c.logCount, "log"], [c.issueCount, "issue"], [c.labelCount, "label"],
    [c.commentCount, "comment"], [c.reviewCount, "review"], [c.deliveryCount, "delivery", "deliveries"], [c.environmentCount, "environment"],
    [c.artifactCount, "artifact"]]
    .filter(([n]) => n).map(([n, word, words]) => many(n, word, words));
  const list = read.length > 1 ? read.slice(0, -1).join(", ") + " and " + read.at(-1) : read[0] || "The repository's name and description";
  return list + (c.skippedLogCount ? "; " + many(c.skippedLogCount, "log") + " skipped, over 16 MiB" : "");
}

const fact = (label, value) => h("div", { class: "fact-row" }, h("span", { class: "fact-label" }, label), h("span", { class: "fact-value" }, value));

// findingsCard lists the check's findings, in the order it found them: what found each, where it sits, and what
// someone decided of it, with the decisions it takes.
function findingsCard(findings, whereOf, whoIs, decide) {
  const row = (f) => h("tr", {},
    h("td", { class: "cell-two-lines" }, ...found(f)),
    h("td", { class: "cell-two-lines" }, ...whereOf(f)),
    h("td", {}, decisionBadge(f, whoIs)),
    h("td", { class: "cell-actions" }, f.decision ? ghost("Reopen", "Take the decision back", () => decide(f, null))
      : [ghost("Mark fixed", "It's gone from what would be published, or rotated, so publishing it harms nobody", () => decide(f, "fixed")),
        ghost("Dismiss", "It's no secret", () => decide(f, "dismissed"))]));
  return h("div", { class: "card" }, findingsTable(h("tbody", {}, findings.map(row))));
}

// findingsTable is the table of findings, a check's or a repository's logs', over body, their rows.
const findingsTable = (body) => h("table", { class: "table publication-findings" },
  h("thead", {}, h("tr", {}, h("th", {}, "Found"), h("th", {}, "Where"), h("th", {}, "Decision"), h("th", { "aria-label": "Actions" }))), body);

// ghost is a small ghost button, labelled label with title for its tooltip, that runs onclick.
const ghost = (label, title, onclick) => h("button", { class: "btn btn-ghost btn-sm", type: "button", title, onclick }, label);

// foundName names what f found: a stored secret by its name, a file no check reads, or what people call what a pattern
// finds.
const foundName = (f) => f.kind === "secret" ? f.secretName : f.kind === "unscanned" ? "A file no check reads" : rules[f.rule] || f.rule;

// foundBy says how f was found.
const foundBy = (f) => f.kind === "secret" ? "A stored secret's value" : f.kind === "unscanned" ? "Look at it yourself" : "Pattern " + f.rule;

// found is what found f, over what kind of finding it is.
const found = (f) => [h("span", {}, foundName(f)), h("span", {}, foundBy(f))];

// decisionBadge is f's Decision, with who decided it and when in its tooltip.
function decisionBadge(f, whoIs) {
  const decidedBy = f.decidedByID && whoIs(f.decidedByID);
  return quiet(decisions[f.decision || "open"], f.decision ? capitalized(f.decision) + (decidedBy ? " by " + decidedBy : "") + ", " + fromNow(f.decidedAt) : null);
}

// logFindingsPath is where the API keeps what a repository's runs' logs held that looks like a secret.
export const logFindingsPath = (org, repo) => "/orgs/" + org.slug + "/repos/" + repo.slug + "/log-findings";

// logFindingsSection is Settings · Publication's section of a public repository's log findings, from first, the newest
// page: what its runs' logs held that looks like a secret since it turned public, newest first, each with the log that
// holds it, why it was decided, and Mark fixed and Dismiss, which ask why, or Reopen; Older findings lists the next
// page, and stops the page following what it shows, which a draw would drop.
function logFindingsSection(list, first, at, whoIs, fail) {
  const row = (f) => h("tr", {},
    h("td", { class: "cell-two-lines" }, ...found(f)),
    h("td", { class: "cell-two-lines" }, h("a", { href: at.run(f.runNumber) + "?step=" + encodeURIComponent(f.container), "data-nav": "" }, "Run #" + f.runNumber),
      h("span", { title: whenExactly(f.createdAt) }, "The log of " + f.container + ", line " + f.line + " · " + fromNow(f.createdAt)),
      f.reason ? h("span", {}, "Why: " + f.reason) : null),
    h("td", {}, decisionBadge(f, whoIs)),
    h("td", { class: "cell-actions" }, f.decision ? ghost("Reopen", "Take the decision back", () => decideLogFinding(list, f, null, null).then(render).catch(fail))
      : [ghost("Mark fixed", "It's rotated, so it works no more", () => askWhy(list, f, "fixed")), ghost("Dismiss", "It's no secret", () => askWhy(list, f, "dismissed"))]));
  const rows = h("tbody", {}, first.data.findings.map(row));
  let next = first.next;
  const older = h("button", { class: "btn btn-ghost btn-sm publication-older", type: "button", hidden: !next, onclick: async () => {
    follows(null);
    older.disabled = true;
    try {
      const page = await apiPage(next);
      rows.append(...page.data.findings.map(row));
      next = page.next;
      older.hidden = !next;
    } catch (err) {
      fail(err);
    } finally {
      older.disabled = false;
    }
  } }, "Older findings");
  return h("section", { class: "publication-since" },
    h("header", { class: "section-header" }, h("div", { class: "section-header-text" }, h("h2", { class: "section-header-title" }, "Since it turned public"),
      h("p", { class: "section-header-description" }, "Cobranch searches each run's logs for what looks like a secret as it keeps them, once the run ends. A visitor may have read a log by then: rotate a secret it holds before you mark it fixed, or dismiss what is no secret, saying why."))),
    first.data.findings.length ? h("div", { class: "card" }, findingsTable(rows))
      : h("div", { class: "card" }, h("p", { class: "card-body card-note" }, "Nothing in its runs' logs has looked like a secret since it turned public.")),
    older);
}

// logFindingsBanner is the banner of a run of a public repository whose logs hold findings nobody decided yet, for
// someone who may decide them: the first and how many more, what to do of them, and a link to report, Settings ·
// Publication, where they are decided.
export function logFindingsBanner(findings, report) {
  if (!findings.length) return null;
  const [f] = findings;
  const many = findings.length > 1;
  return banner("warning", "Its logs hold what looks like " + (many ? findings.length + " secrets" : "a secret"),
    foundName(f) + " in the log of " + f.container + ", line " + f.line + (many ? ", and " + (findings.length - 1) + " more" : "") +
      ". The repository is public, so a visitor may have read " + (many ? "them: rotate each" : "it: rotate it") + ", then mark it fixed, or dismiss it if it is no secret.",
    h("a", { class: "btn btn-ghost btn-sm", href: report, "data-nav": "" }, "Open Publication"));
}

// decideLogFinding records decision (fixed, dismissed, or null to reopen) of f, one of the log findings at list, and
// why, at the version shown.
const decideLogFinding = (list, f, decision, reason) => api("PATCH", list + "/" + f.id, { decision, reason },
  { "If-Match": '"' + f.version + '"', "Content-Type": "application/merge-patch+json" });

// askWhy asks why f, one of the log findings at list, is fixed or dismissed (decision), and records it with the reason
// given.
function askWhy(list, f, decision) {
  const why = textarea({ name: "reason", required: true, maxlength: 1000, rows: 3 });
  const place = foundName(f) + " in the log of " + f.container + ", line " + f.line + ", of run #" + f.runNumber + ". ";
  openDialog({ title: decision === "fixed" ? "Mark the finding fixed" : "Dismiss the finding", action: decision === "fixed" ? "Mark fixed" : "Dismiss",
    body: [h("p", {}, place + (decision === "fixed" ? "A visitor may have read it: mark it fixed once it is rotated and works no more." : "Dismiss it when it is no secret, such as a test fixture's value.")),
      field("Why", why, "Kept with the decision, for whoever reads it next.")],
    submit: () => decideLogFinding(list, f, decision, why.value).then(render) });
  why.focus();
}

// where is where a finding sits: the file at the commit that brought it in, the commit whose message holds it, the
// annotated tag's ref, what the ref whose name holds it points at, or the row that holds it, over what holds it and its
// line.
function where(f, at, org) {
  const line = f.line ? ", line " + f.line : "";
  const commit = (sha) => h("a", { href: at.commit(sha), "data-nav": "" }, shortSHA(sha));
  if (f.object === "file") {
    return [f.commitSHA ? h("a", { href: at.blob(f.commitSHA, f.path), "data-nav": "" }, h("code", {}, f.path)) : h("code", {}, f.path),
      h("span", {}, "A file" + line, f.commitSHA ? [" · brought in by ", commit(f.commitSHA)] : null, f.occurrenceCount > 1 ? ", in " + f.occurrenceCount + " versions" : "")];
  }
  if (f.object === "commit") {
    const sha = f.commitSHA || f.objectSHA;
    return [h("a", { href: at.commit(sha), "data-nav": "" }, h("code", {}, shortSHA(sha))), h("span", {}, "A commit's message" + line)];
  }
  if (f.object === "tag") return [h("code", {}, f.path || shortSHA(f.objectSHA)), h("span", {}, "An annotated tag's message" + line)];
  if (f.object === "ref") {
    // A branch names a commit, which the finding links; a tag alone may name an annotated tag, which has no page.
    return [f.commitSHA ? commit(f.commitSHA) : h("code", {}, shortSHA(f.objectSHA)),
      h("span", {}, "The name of " + (f.occurrenceCount > 1 ? count(f.occurrenceCount) + " refs that point" : "a branch or tag that points") + " at it")];
  }
  const [name, what] = rowPlace(f, at, org);
  const among = f.object === "artifact" ? " of its versions" : " of its job's runs";
  return [name, h("span", {}, what + line, f.commitSHA && f.object !== "review" ? [" · on ", commit(f.commitSHA)] : null,
    f.occurrenceCount > 1 ? ", in " + count(f.occurrenceCount) + among : "")];
}

// fields names a row's fields as people call them.
const fields = { slug: "URL name", name: "name", description: "description", summary: "summary", link: "link", trigger: "trigger",
  definition: "job definition", reason: "reason it ended", steps: "steps", title: "title", activity: "history", body: "body",
  branch: "branch", namespace: "namespace", revision: "revision", objects: "objects", note: "note" };

// rowPlace is the row a finding sits in, by its name and as a link to its page where it has one, an issue or a branch
// after its live status icon, and what of it holds
// the finding.
function rowPlace(f, at, org) {
  const link = (href, label) => h("a", { href, "data-nav": "" }, label);
  const field = fields[f.field] || f.field;
  const issue = () => h("span", {}, issueIcon(org.slug, { number: f.objectNumber }), "\u00a0", link(base + org.slug + "/issues/" + f.objectNumber, org.issueKey + "-" + f.objectNumber));
  switch (f.object) {
    case "organization": return [h("span", {}, org.name), "Its " + field];
    case "repository": return [h("span", {}, "This repository"), "Its " + field];
    case "annotation": return [h("code", {}, f.path), "An annotation's " + field];
    case "run": return [link(at.run(f.objectNumber), "Run #" + f.objectNumber), "Its " + field];
    case "log": return [link(at.run(f.objectNumber), "Run #" + f.objectNumber), "The log of " + f.path];
    case "issue": return [issue(), "Its " + field];
    case "label": return [h("code", {}, f.path), "A label's " + field];
    case "comment": return f.objectNumber ? [issue(), "A comment in its chat"]
      : [h("span", {}, at.branchIcon({ name: f.path }), "\u00a0", link(at.branchPage(f.path), h("code", {}, f.path))), "A comment in the branch's chat"];
    case "review": return [link(at.commit(f.commitSHA), "Review of " + shortSHA(f.commitSHA)), "Its " + field];
    case "delivery": return [h("span", {}, "Delivery #" + f.objectNumber), "Its " + field];
    case "environment": return [link(at.environment(f.objectID), h("code", {}, f.path)), "An environment's " + field];
    case "branch": return [link(at.archived(f.objectID), "An archived branch"), "Its " + field];
    case "artifact": return [link(artifactHref(org, { id: f.objectID }, f.objectNumber), f.objectNumber ? "Artifact, version " + f.objectNumber : "Artifact"),
      "Its " + field];
    default: return [h("span", {}, f.object), field ? "Its " + field : ""];
  }
}

// publicationGate is the part of a Make public dialog that says how the newest publication check of scope ({ org },
// or { org, repo }) went, and tells onChange whether it allows publishing, once it knows and whenever that changes:
// only a check that is clean and current does. It follows the check while the dialog is open, and starts one, or
// opens its report, from its banner.
export function publicationGate(scope, { onChange }) {
  const el = h("div", { class: "publication-gate" });
  let allows = null;
  const tell = (now) => {
    if (now !== allows) onChange(allows = now);
  };
  followGate(scope, el, tell);
  return el;
}

// followGate draws the gate in el, telling tell whether it allows publishing, and draws it again each time the newest
// check, or which check is newest, changes, until the dialog that holds el closes; starting a check draws it at once.
async function followGate(scope, el, tell) {
  const checks = checksPath(scope);
  const closed = new AbortController();
  let woken = null;
  const wake = () => woken && woken.abort();
  const still = () => !closed.signal.aborted && el.isConnected;
  let delay = 1000;
  await new Promise((resolve) => setTimeout(resolve)); // once the dialog holds el
  el.closest("dialog")?.addEventListener("close", () => closed.abort(), { once: true });
  closed.signal.addEventListener("abort", wake, { once: true });
  while (still()) {
    let lists;
    try {
      const page = await readTagged(checks + "?limit=1");
      lists = [[checks + "?limit=1", page.tag]];
      let check = null;
      if (page.data.checks.length) {
        const item = checks + "/" + page.data.checks[0].id;
        const answer = await readTagged(item);
        lists.push([item, answer.tag]);
        check = answer.data.check;
      }
      el.replaceChildren(gateBanner(scope, check, () => api("POST", checks, {}).then(wake, (err) => el.replaceChildren(gateFailure("Couldn't start a check", err)))));
      tell(!!check && check.cleared);
      delay = 1000;
    } catch (err) {
      el.replaceChildren(gateFailure("Couldn't read the publication check", err));
      tell(false);
      if ([401, 403, 404].includes(err.status)) return;
      delay = await pause(delay);
      continue;
    }
    woken = new AbortController();
    const changed = await watchLists(lists, still, woken.signal);
    if (!changed && !woken.signal.aborted) return;
  }
}

// gateBanner is the gate's banner for scope's newest check c, none when there is none: whether it lets scope be made
// public, and if not, why, with what to do next: start a check, or open the report to decide its findings.
function gateBanner(scope, c, start) {
  const name = scopeName(scope);
  const button = (label) => h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: start }, label);
  const report = h("a", { class: "btn btn-ghost btn-sm", href: reportHref(scope), "data-nav": "", onclick: (e) => e.currentTarget.closest("dialog")?.close() }, "Open report");
  if (!c) return gateBannerOf("info", "shield-check", "No publication check yet", "Cobranch first reads everything " + name + " would publish for what looks like a secret.", button("Start check"));
  if (unfinished(c)) return gateBannerOf("info", "loader-circle", "The publication check is running", "Started " + fromNow(c.startedAt || c.createdAt) + ". Make public waits for it to end clean.");
  if (c.state === "failed") return gateBannerOf("danger", "circle-x", "The newest publication check failed", c.reason || "Check again.", button("Check again"));
  if (c.truncated) {
    return gateBannerOf("danger", "circle-x", "Too many findings to be clean", "It recorded the first " + count(c.findingCount) + " findings. Take them out of what " + name + " would publish, then check again.", report);
  }
  if (c.openFindingCount) return gateBannerOf("warning", "triangle-alert", many(c.openFindingCount, "finding") + " to decide", "Mark each fixed or dismiss it, then make " + name + " public.", report);
  if (c.stale) return gateBannerOf("warning", "triangle-alert", name + " changed since its check", "The newest check was clean, but what it read changed since.", button("Check again"));
  if (!c.cleared) return gateBannerOf("warning", "triangle-alert", "The newest check read only part of " + name, "It's from before checks read everything " + name + " would publish.", button("Check again"));
  return gateBannerOf("success", "circle-check", "The newest publication check is clean", "Done " + fromNow(c.finishedAt) + " · " +
    (!c.findingCount ? "nothing found." : many(c.findingCount, "finding") + ", each fixed or dismissed."));
}

// gateBannerOf is a Banner in tone with glyph, a title over text, and an optional action at its end.
const gateBannerOf = (tone, glyph, title, text, action) => h("div", { class: "banner banner-" + tone, role: tone === "danger" ? "alert" : "status" },
  icon(glyph), h("div", { class: "banner-text" }, h("span", { class: "banner-title" }, title), h("p", {}, text)), action || null);

// gateFailure is the gate's banner when it can't tell: what it couldn't do, and why.
const gateFailure = (title, err) => gateBannerOf("danger", "circle-x", title, err.message || String(err));
