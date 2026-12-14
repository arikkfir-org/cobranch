// What the Console makes of webhooks' data, apart from the page that draws them (lib/webhooks.js): the events a
// webhook may want, the body its form sends, and how its deliveries read.
import { h } from "./dom.js";
import { capitalized } from "./format.js";

// eventKinds are the events a webhook may want, by the API's name and as the Console labels them, in the order its
// Events field lists them: down the first column, then the second.
export const eventKinds = [
  ["push", "Push"], ["branch.merged", "Branch merged"], ["branch.status_changed", "Branch status changed"], ["auto_merge.changed", "Auto-merge changed"],
  ["review.submitted", "Review submitted"], ["message.posted", "Message posted"], ["issue.changed", "Issue changed"], ["run.ended", "Run ended"],
  ["delivery.ended", "Delivery ended"],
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

// webhookBody is the body that adds or changes a webhook, from its form's fields: its receiver's URL, the events
// checked, how its posts carry them, and its headers as [name, value] pairs. A header without a value goes by its name
// alone, which keeps the value the webhook has sealed for it; a webhook that wants no event is refused unsent.
export function webhookBody(url, events, bodyFormat, headers) {
  if (!events.length) throw Object.assign(new Error("Choose at least one event."), { status: 400 });
  const header = ([name, value]) => (value ? { name: name.trim(), value } : { name: name.trim() });
  return { url: url.trim(), events, bodyFormat, headers: headers.map(header) };
}
