import { api } from "../../../lib/api.js";
import { h } from "../../../lib/dom.js";
import { fromNow, capitalized, plural, shortSHA, whenExactly } from "../../../lib/format.js";
import { icon } from "../../../lib/icons.js";
import { readTagged } from "../../../lib/live.js";
import { render } from "../../../lib/router.js";
import { base, me } from "../../../lib/state.js";

export const tab = { label: "Publication", order: 40 };
// A report says where secrets sit in what the repository would publish, so only those who may publish it read it.
export const allowed = (can) => can("repo.manage");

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
// its findings say, too many to be clean, some still to decide, or clean.
const standing = (c) => c.state !== "done" ? states[c.state]
  : c.truncated ? ["Too many findings", "danger"]
    : c.openFindingCount ? [count(c.openFindingCount) + " to decide", "warning"] : ["Clean", "success"];

// The repository's publication check: what publishing it would make public, its whole Git history and everything else
// a visitor would read, read for what looks like a secret. It shows the newest check, where it stands and what it read, and its findings, which whoever manages
// the repository marks fixed, dismisses or reopens; a banner names the public mirrors that wait for a clean check.
// Start check starts one, unless one is unfinished, which it would answer instead. It follows the check and the
// mirrors.
export default async ({ org, path, at, fail, follow }) => {
  const checks = path + "/publication-checks";
  const mirrorList = path + "/mirrors";
  const [page, mirrorsAnswer, members] = await Promise.all([api("GET", checks + "?limit=1"), readTagged(mirrorList),
    api("GET", "/orgs/" + org.slug + "/members").then((d) => d.members, () => [])]);
  follow(mirrorList, mirrorsAnswer.tag);
  const mirrors = mirrorsAnswer.data.mirrors;
  const start = (primary) => h("button", { class: "btn" + (primary ? " btn-primary" : ""), type: "button",
    onclick: () => api("POST", checks, {}).then(render).catch(fail) }, "Start check");
  const header = (action) => h("header", { class: "section-header" }, h("div", { class: "section-header-text" },
    h("h2", { class: "section-header-title" }, "Publication check"),
    h("p", { class: "section-header-description" }, "Before this repository is published, Cobranch reads everything a visitor would see for what looks like a secret: its whole Git history, its runs and their logs, its issues, reviews and chats, and its deliveries. A public mirror syncs only while the newest check is clean.")),
  action);
  if (!page.checks.length) {
    return [h("div", { class: "repo-publication" }, header(start(true)),
      h("div", { class: "card empty-centred" }, h("div", { class: "empty" }, h("div", { class: "empty-icon" }, icon("shield-check")), h("h2", { class: "empty-title" }, "No check yet"),
        h("p", { class: "empty-description" }, "Start one to see what publishing this repository would make public. Adding a public mirror starts one too."))))];
  }
  const item = checks + "/" + page.checks[0].id;
  const answer = await readTagged(item);
  follow(item, answer.tag);
  const { check, findings } = answer.data;
  const unfinished = check.state === "pending" || check.state === "scanning";
  const failed = check.state === "failed" || check.truncated;
  // whoIs names a principal a check names: the viewer, a mirror by its remote, or a member, and nobody it can't tell.
  const names = new Map([...members.map((m) => [m.userID, m.displayName]), ...mirrors.map((m) => [m.principalID, "the mirror of " + remoteName(m)]), [me.id, "you"]]);
  const whoIs = (id) => names.get(id);
  const decide = (f, decision) => api("PATCH", item + "/findings/" + f.id, { decision },
    { "If-Match": '"' + f.version + '"', "Content-Type": "application/merge-patch+json" }).then(render).catch(fail);
  return [h("div", { class: "repo-publication" },
    header(unfinished ? null : start(failed)),
    waitingBanner(mirrors.filter((m) => m.state === "active" && m.visibility === "public" && !m.publicationCleared), unfinished, failed),
    checkCard(check, whoIs),
    !unfinished && findings.length ? findingsCard(findings, (f) => where(f, at, org), whoIs, decide) : null)];
};

// waitingBanner names the active public mirrors that wait for a clean check, and what they wait for: this check to end and its
// findings to be decided, or, once it failed or found too much to be clean, a newer one.
function waitingBanner(waiting, unfinished, failed) {
  if (!waiting.length) return null;
  const remotes = waiting.map(remoteName).join(", ");
  const verb = waiting.length === 1 ? " syncs" : " sync";
  const title = failed ? (waiting.length === 1 ? "A public mirror waits for a clean check" : plural(waiting.length, "public mirror") + " wait for a clean check")
    : waiting.length === 1 ? "A public mirror waits for this check" : plural(waiting.length, "public mirror") + " wait for this check";
  const message = failed ? remotes + verb + " once a newer check is clean."
    : remotes + verb + (unfinished ? " once the scan ends and every finding is fixed or dismissed." : " once every finding is fixed or dismissed.");
  return h("div", { class: "banner tone-" + (failed ? "danger" : "warning"), role: "status" }, icon(failed ? "circle-x" : "triangle-alert"),
    h("div", { class: "banner-text" }, h("p", { class: "banner-title" }, title), h("p", {}, message)));
}

// checkCard is the newest check: where it stands, when, and what it read, or why it failed.
function checkCard(c, whoIs) {
  const by = c.createdByID && whoIs(c.createdByID);
  const started = capitalized(fromNow(c.createdAt)) + (by ? ", by " + by : "");
  const status = c.state === "pending" || c.state === "scanning" ? "Started " + fromNow(c.startedAt || c.createdAt) + (by ? ", by " + by : "")
    : c.state === "failed" ? "Failed " + fromNow(c.finishedAt)
      : "Done " + fromNow(c.finishedAt) + " · " + (c.truncated ? "it recorded the first " + count(c.findingCount) + ", so it can't be clean"
        : !c.findingCount ? "it found nothing that looks like a secret"
          : many(c.findingCount, "finding") + ", " + (c.openFindingCount ? count(c.findingCount - c.openFindingCount) + " decided" : "all decided"));
  const facts = c.state === "done" ? [fact("Started", started),
    fact(c.sources.length > 1 ? "History" : "Read", many(c.fileCount, "file") + ", " + many(c.commitCount, "commit message") + " and " + many(c.tagCount, "annotated tag") +
      (c.skippedFileCount ? "; " + many(c.skippedFileCount, "file") + " skipped, binary or over 16 MiB" : "")),
    c.sources.length > 1 ? fact("Everything else", rowsRead(c)) : null,
    fact("Secrets", many(c.searchedSecretCount, "stored secret") + ", by value, as they are and encoded" +
      (c.unsearchedSecretCount ? "; " + count(c.unsearchedSecretCount) + " too short to search" : ""))]
    : c.reason ? [fact(c.state === "failed" ? "Why" : "Last attempt", c.reason + (c.state === "failed" ? "" : " It tries again.")), fact("Started", started)]
      : c.state === "failed" ? [fact("Started", started)] : [];
  return h("section", { class: "card publication-check" },
    h("header", { class: "card-header" }, h("h2", { class: "card-title" }, "Newest check")),
    h("p", { class: "publication-status", title: whenExactly(c.finishedAt || c.startedAt || c.createdAt) }, quiet(standing(c)), h("span", {}, status)),
    facts.length ? h("div", { class: "facts" }, facts)
      : h("p", { class: "card-body card-note" }, "It reads the whole history, every file, commit message and annotated tag its refs reach, and everything else a visitor would see. Its findings show once the scan ends."));
}

// rowsRead is what a check read beside the history, each kind it read any of.
function rowsRead(c) {
  const read = [[c.annotationCount, "annotation"], [c.runCount, "run"], [c.logCount, "log"], [c.issueCount, "issue"], [c.labelCount, "label"],
    [c.commentCount, "comment"], [c.reviewCount, "review"], [c.deliveryCount, "delivery", "deliveries"], [c.environmentCount, "environment"]]
    .filter(([n]) => n).map(([n, word, words]) => many(n, word, words));
  const list = read.length > 1 ? read.slice(0, -1).join(", ") + " and " + read.at(-1) : read[0] || "The repository's name and description";
  return list + (c.skippedLogCount ? "; " + many(c.skippedLogCount, "log") + " skipped, over 16 MiB" : "");
}

const fact = (label, value) => h("div", { class: "fact-row" }, h("span", { class: "fact-label" }, label), h("span", { class: "fact-value" }, value));

// findingsCard lists the check's findings, in the order it found them: what found each, where it sits in the history,
// and what someone decided of it, with the decisions it takes.
function findingsCard(findings, whereOf, whoIs, decide) {
  const ghost = (label, title, onclick) => h("button", { class: "btn btn-ghost btn-sm", type: "button", title, onclick }, label);
  const row = (f) => {
    const decidedBy = f.decidedByID && whoIs(f.decidedByID);
    return h("tr", {},
      h("td", { class: "cell-two-lines" }, h("span", {}, f.kind === "secret" ? f.secretName : rules[f.rule] || f.rule),
        h("span", {}, f.kind === "secret" ? "A stored secret's value" : "Pattern " + f.rule)),
      h("td", { class: "cell-two-lines" }, ...whereOf(f)),
      h("td", {}, quiet(decisions[f.decision || "open"], f.decision ? capitalized(f.decision) + (decidedBy ? " by " + decidedBy : "") + ", " + fromNow(f.decidedAt) : null)),
      h("td", { class: "cell-actions" }, f.decision ? ghost("Reopen", "Take the decision back", () => decide(f, null))
        : [ghost("Mark fixed", "It's gone from what would be published, or rotated, so publishing it harms nobody", () => decide(f, "fixed")),
          ghost("Dismiss", "It's no secret", () => decide(f, "dismissed"))]));
  };
  return h("div", { class: "card" }, h("table", { class: "table publication-findings" },
    h("thead", {}, h("tr", {}, h("th", {}, "Found"), h("th", {}, "Where"), h("th", {}, "Decision"), h("th", { "aria-label": "Actions" }))),
    h("tbody", {}, findings.map(row))));
}

// where is where a finding sits: the file at the commit that brought it in, the commit whose message holds it, the
// annotated tag's ref, or the row that holds it, over what holds it and its line.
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
  const [name, what] = rowPlace(f, at, org);
  return [name, h("span", {}, what + line, f.commitSHA && f.object !== "review" ? [" · on ", commit(f.commitSHA)] : null,
    f.occurrenceCount > 1 ? ", in " + count(f.occurrenceCount) + " of its job's runs" : "")];
}

// fields names a row's fields as people call them.
const fields = { slug: "slug", name: "name", description: "description", summary: "summary", link: "link", trigger: "trigger",
  definition: "job definition", reason: "reason it ended", steps: "steps", title: "title", activity: "history", body: "body",
  branch: "branch", namespace: "namespace", revision: "revision", objects: "objects" };

// rowPlace is the row a finding sits in, by its name and as a link to its page where it has one, and what of it holds
// the finding.
function rowPlace(f, at, org) {
  const link = (href, label) => h("a", { href, "data-nav": "" }, label);
  const field = fields[f.field] || f.field;
  const issue = () => link(base + org.slug + "/issues/" + f.objectNumber, org.issueKey + "-" + f.objectNumber);
  switch (f.object) {
    case "repository": return [h("span", {}, "This repository"), "Its " + field];
    case "annotation": return [h("code", {}, f.path), "An annotation's " + field];
    case "run": return [link(at.run(f.objectNumber), "Run #" + f.objectNumber), "Its " + field];
    case "log": return [link(at.run(f.objectNumber), "Run #" + f.objectNumber), "The log of " + f.path];
    case "issue": return [issue(), "Its " + field];
    case "label": return [h("code", {}, f.path), "A label's " + field];
    case "comment": return f.objectNumber ? [issue(), "A comment in its chat"]
      : [link(at.branchPage(f.path), h("code", {}, f.path)), "A comment in the branch's chat"];
    case "review": return [link(at.commit(f.commitSHA), "Review of " + shortSHA(f.commitSHA)), "Its " + field];
    case "delivery": return [h("span", {}, "Delivery #" + f.objectNumber), "Its " + field];
    case "environment": return [link(at.environment(f.objectID), h("code", {}, f.path)), "An environment's " + field];
    default: return [h("span", {}, f.object), field ? "Its " + field : ""];
  }
}
