// What the Console makes of webhooks' data, apart from the page that draws them (lib/webhooks.js): the events a
// webhook may want, what it watches, the webhooks a header may copy from, the body its form sends, and how its
// deliveries read.
import { h } from "./dom.js";
import { capitalized } from "./format.js";
import { icon } from "./icons.js";

// eventKinds are the events a webhook may want, by the API's name and as the Console labels them, in the order its
// Events field lists them: down the first column, then the second.
export const eventKinds = [
  ["push", "Push"], ["branch.merged", "Branch merged"], ["branch.status_changed", "Branch status changed"], ["auto_merge.changed", "Auto-merge changed"],
  ["review.submitted", "Review submitted"], ["message.posted", "Message posted"], ["issue.changed", "Issue changed"], ["run.ended", "Run ended"],
  ["delivery.ended", "Delivery ended"], ["run.stalled", "Run can't start"], ["delivery.stalled", "Delivery can't start"], ["task.stalled", "Task can't start"],
];
export const kindLabels = new Map(eventKinds);

// clock is the time of day of at, as a retry's next try names it.
export const clock = (at) => new Date(at).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });

// answered is what the receiver answered a delivery's last try: its status line, which the delivery's reason holds
// when the post failed, or its code alone, or what went wrong when nothing answered.
export const answered = (d) => {
  const said = (d.reason || "").replace(/^the receiver answered /, "");
  if (d.statusCode && said.startsWith(String(d.statusCode))) return said;
  if (d.statusCode) return String(d.statusCode) + ({ 200: " OK", 201: " Created", 202: " Accepted", 204: " No Content" }[d.statusCode] || "");
  return said ? "no answer (" + said + ")" : "no answer";
};

// standingOf is how a delivery's state reads and in which tone; a pending one tried already is retrying.
export const standingOf = (d) => d.state === "delivered" ? ["Delivered", "success"] : d.state === "failed" ? ["Failed", "danger"]
  : d.attemptCount ? ["Retrying", "warning"] : ["Pending", "info"];

// eventTags are the events a webhook wants as tags, in the order of eventKinds, or one that says it wants every event;
// a kind the Console doesn't list yet follows by its API name.
export const eventTags = (events) => {
  const unlisted = events.filter((kind) => !kindLabels.has(kind)).map((kind) => h("span", { class: "tag" }, kind));
  if (eventKinds.every(([kind]) => events.includes(kind))) return [h("span", { class: "tag tone-info" }, "Every event"), ...unlisted];
  return [...eventKinds.filter(([kind]) => events.includes(kind)).map(([, label]) => h("span", { class: "tag" }, label)), ...unlisted];
};

// wantedEvents are the events a webhook's form sends: the kinds checked, and those of the webhook's own the Console
// doesn't list yet, which it has no box for and so keeps.
export const wantedEvents = (checked, current = []) => [...checked, ...current.filter((kind) => !kindLabels.has(kind))];

// tryWord is how a delivery's tries count, as its line says it.
const tryWord = (n) => n === 1 ? "the first try" : "try " + n;

// deliveryLine is what a delivery's second line says of its tries: what answered the last, and when the next comes.
export function deliveryLine(d) {
  if (d.state === "delivered") return answered(d) + " on " + tryWord(d.attemptCount) + ".";
  if (d.state === "failed") return (d.statusCode ? "Gave up after a day: " + tryWord(d.attemptCount) + " got " + answered(d) : capitalized(d.reason || "Gave up")) + ".";
  if (!d.attemptCount) return "Waiting for its first try.";
  return capitalized(tryWord(d.attemptCount)) + " got " + answered(d) + ". Trying again at " + clock(d.dueAt) + ".";
}

// listed are the words of a comma-separated field, each trimmed, without the empty ones. A word in double quotes may
// hold commas, as a branch's name may, and doubles each quote of its own.
function listed(text) {
  const words = [];
  let word = "";
  let quoted = false;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (quoted && c === '"' && text[i + 1] === '"') {
      word += c;
      i++;
    } else if (c === '"') quoted = !quoted;
    else if (c === "," && !quoted) {
      words.push(word);
      word = "";
    } else word += c;
  }
  words.push(word);
  return words.map((w) => w.trim()).filter(Boolean);
}

// branchField is the branches a webhook watches as its Branches field shows them: comma-separated, with a name that
// holds a comma or a double quote in double quotes and its own quotes doubled, so the field reads back as the same
// names.
export const branchField = (branches) => branches.map((name) => (/[,"]/.test(name) ? '"' + name.replaceAll('"', '""') + '"' : name)).join(", ");

// isRepositoryPath says a webhooks path, such as /orgs/acme/repos/website/webhooks, is a repository's. It reads the
// route's third segment, so an organization whose slug is repos still reads as an organization.
export const isRepositoryPath = (path) => path.split("/")[3] === "repos";

// watchHelp is the help under a webhook's Branches and Issues fields. An organization's webhook matches a branch's name
// in every repository, and a repository's webhook in its own alone, which needs no saying.
export const watchHelp = (inRepository) => "Comma-separated. With either set, the webhook gets only the events about those branches or issues, and main’s run and delivery of a watched branch’s merge." +
  (inRepository ? "" : " A branch name matches in every repository.");

// watchedIssues are the issue numbers a webhook's Issues field lists, comma-separated, each with or without its #. A
// word that is not a number is refused unsent.
export function watchedIssues(text) {
  return listed(text).map((word) => {
    const digits = word.replace(/^#/, "");
    if (!/^[1-9][0-9]*$/.test(digits)) throw Object.assign(new Error("Issues are numbers, such as 12 or 31. “" + word + "” is not one."), { status: 400 });
    return Number(digits);
  });
}

// watchTags are the branches and issues a webhook watches, as tags, branches first. A webhook that watches neither has
// none, and gets every event it wants.
export const watchTags = (w) => [
  ...w.branches.map((name) => h("span", { class: "tag" }, icon("git-branch"), name)),
  ...w.issues.map((n) => h("span", { class: "tag" }, icon("circle-dot"), "#" + n)),
];

// copyLabel is how a webhook reads where a header copies from it: its receiver's host and the last two parts of its
// path, which tell two Claude routines' API triggers apart.
export function copyLabel(url) {
  let parsed;
  try {
    parsed = new URL(url);
  } catch {
    return url;
  }
  const parts = parsed.pathname.split("/").filter(Boolean);
  return parsed.host + (parts.length > 2 ? "/…/" + parts.slice(-2).join("/") : parts.map((part) => "/" + part).join(""));
}

// copySources are the webhooks of a page that a header may copy from: those with headers, but the one being changed,
// whose ID is exceptID.
export const copySources = (webhooks, exceptID) => webhooks.filter((w) => w.id !== exceptID && w.headerNames.length);

// webhookBody is the body that adds or changes a webhook, from its form's fields: its receiver's URL, the events
// checked, how its posts carry them, its headers as [name, value, fromWebhookID] rows, and its Branches and Issues
// fields as typed. A header without a value goes by its name alone, which keeps the value the webhook has sealed for
// it; one with fromWebhookID copies the value of the header of the same name of that webhook. The lists go as the form
// shows them, so emptied ones clear. A webhook that wants no event is refused unsent.
export function webhookBody(url, events, bodyFormat, headers, branches = "", issues = "") {
  if (!events.length) throw Object.assign(new Error("Choose at least one event."), { status: 400 });
  const header = ([name, value, fromWebhookID]) => (fromWebhookID ? { name: name.trim(), fromWebhookID } : value ? { name: name.trim(), value } : { name: name.trim() });
  return { url: url.trim(), events, bodyFormat, branches: listed(branches), issues: watchedIssues(issues), headers: headers.map(header) };
}
