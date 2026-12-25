import { plainText } from "./ansi.js";
import { h } from "./dom.js";

export const when = (at) => new Date(at).toLocaleDateString(undefined, { dateStyle: "medium" });
export const whenExactly = (at) => new Date(at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
export const shortSHA = (sha) => sha.slice(0, 7);
// commitLink is a commit's short SHA in running text, linking the commit's page through at.commit. It keeps the
// text's own type. Without at.commit, for a viewer who may not read the commit, it is the SHA alone.
export const commitLink = (at, sha) => at && at.commit
  ? h("a", { class: "commit-link", href: at.commit(sha), "data-nav": "", title: sha }, shortSHA(sha)) : shortSHA(sha);
export const subject = (message) => message.split("\n")[0] || "(no message)";
// who is a commit's author or committer by the name the commit gives, with the user behind them when they differ.
export const who = (person) => person.principal && person.principal.displayName !== person.name
  ? [person.name, " ", h("span", { class: "chip", title: "The user who holds " + person.email }, person.principal.displayName)] : person.name;

// size is a file's size as people read it.
export function size(bytes) {
  if (bytes < 1024) return bytes + " B";
  const units = ["KiB", "MiB", "GiB", "TiB"];
  let n = bytes / 1024, u = 0;
  while (n >= 1024 && u < units.length - 1) { n /= 1024; u++; }
  return n.toFixed(n < 10 ? 1 : 0) + " " + units[u];
}
export const plural = (n, word) => n + " " + word + (n === 1 ? "" : "s");
// separated is parts that are there, each text or nodes (a Principal among words), with a dot between each two.
export const separated = (parts) => parts.filter((p) => p && (!Array.isArray(p) || p.length)).flatMap((p, i) => i ? [" · ", p] : [p]);

export const capitalized = (text) => text.charAt(0).toUpperCase() + text.slice(1);

// since is how long ago a moment was, as a table's column says it: just now, 14 min ago, 2 h ago, yesterday, 3 days
// ago, 2 weeks ago, then its date.
export function since(at) {
  const minutes = Math.floor((Date.now() - new Date(at).getTime()) / 60000);
  const days = Math.floor(minutes / (24 * 60));
  if (minutes < 1) return "just now";
  if (minutes < 60) return minutes + " min ago";
  if (days < 1) return Math.floor(minutes / 60) + " h ago";
  if (days < 2) return "yesterday";
  if (days < 14) return days + " days ago";
  return days < 60 ? Math.floor(days / 7) + " weeks ago" : when(at);
}

// age is how old something is, as an Age column says it: just now, 14 min, 2 h, yesterday, then its date.
export function age(at) {
  const minutes = Math.floor((Date.now() - new Date(at).getTime()) / 60000);
  if (minutes < 1) return "just now";
  if (minutes < 60) return minutes + " min";
  if (minutes < 24 * 60) return Math.floor(minutes / 60) + " h";
  return minutes < 48 * 60 ? "yesterday" : when(at);
}

// ago is how long ago a moment was, as a conversation says it: just now, 14 min ago, 2 h ago, yesterday, then its
// date.
export const ago = (at) => { const a = age(at); return /\d (min|h)$/.test(a) ? a + " ago" : a; };

// fromNow is how long ago a moment was, as a sentence says it: just now, 14 minutes ago, 2 hours ago, yesterday, 3
// days ago, 2 weeks ago, then on its date.
export function fromNow(at) {
  const minutes = Math.floor((Date.now() - new Date(at).getTime()) / 60000);
  if (minutes < 1) return "just now";
  if (minutes < 60) return plural(minutes, "minute") + " ago";
  if (minutes < 24 * 60) return plural(Math.floor(minutes / 60), "hour") + " ago";
  if (minutes < 48 * 60) return "yesterday";
  if (minutes < 7 * 24 * 60) return Math.floor(minutes / (24 * 60)) + " days ago";
  return minutes < 30 * 24 * 60 ? plural(Math.floor(minutes / (7 * 24 * 60)), "week") + " ago" : "on " + when(at);
}

// cantStart is whether what x names, a run, a delivery, a delivery's root or an agent's task, has failed to start for
// ten minutes, or its pod has waited for the cluster that long: its start problem is stalled. Before that it says why it waits where
// its page says why it is queued, and no more.
export const cantStart = (x) => Boolean(x && x.startProblem && x.startProblem.stalled);

// doing is what delivery d's roots are doing while it renders, where it says so: publishing files, copying images.
export const doing = (d) => (d.state === "rendering" && d.reason ? plainText(d.reason) : "");

// doingOrState is what a running delivery's rows say of it: what its roots are doing, or its state.
export const doingOrState = (d) => doing(d) || d.state;

// cantStartText is what a warning banner says of a start problem p, at now: the step that failed, in Cobranch's
// words, how often it was tried since when, and when it is tried next; or, of a pod the cluster hasn't started, which
// nothing tries again (no attempts), since when it waits and when it fails if it still does.
export function cantStartText(p, now = Date.now()) {
  const since = new Date(p.since);
  const sameDay = since.toDateString() === new Date(now).toDateString();
  const from = sameDay ? since.toLocaleTimeString(undefined, { timeStyle: "short" }) : whenExactly(p.since);
  const minutes = Math.ceil((new Date(p.retryAt).getTime() - now) / 60000);
  if (!p.attemptCount) {
    const end = minutes < 1 ? "now" : minutes === 1 ? "in a minute" : minutes < 120 ? "in " + minutes + " minutes" : "in " + Math.floor(minutes / 60) + " hours";
    return "Can't start yet: " + p.reason + ". Its pod has waited since " + from + ", and it fails " + end + " if its pod still waits.";
  }
  const next = minutes < 1 ? "now" : minutes === 1 ? "in a minute" : minutes < 60 ? "in " + minutes + " minutes" : "in an hour";
  return "Can't start yet: " + p.reason + ". It was tried " + plural(p.attemptCount, "time") + " since " + from + ", and is tried again " + next + ".";
}
