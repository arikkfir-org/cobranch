import { shortSHA } from "./format.js";
import { ejectedWhy } from "./mergequeue.js";

// automerge.js says what a branch's auto-merge is and was, as its page and its row say it: whose it is and how it
// merges while it is on, why it went off, and whether a merged branch merged by itself. A branch carries `autoMerge`
// while it is on and `autoMergeEnded` once it went off, both for members only.

// methodWords name the methods a branch merges by; an auto-merge that names none merges as its base allows then.
export const methodWords = { merge: "Merge commit", fast_forward: "Fast-forward" };

// mergeMethods are the methods a branch merges into base by, each its value, its name and what it does, as the Merge
// dialogs offer them.
export const mergeMethods = (base) => [["merge", methodWords.merge, "keeps its commits, and records the merge in a commit of its own"],
  ["fast_forward", methodWords.fast_forward, "moves " + base + " to its head"]];

// autoMergeMethods are the methods a viewer picks between when they turn auto-merge on: a fast-forward alone where base
// requires linear history (linear), which leaves nothing to pick. Unlike a merge at once, a branch behind base keeps
// both: it merges only once it is Ready, and auto-merge waits for it to be brought up to date.
export const autoMergeMethods = (base, linear) => mergeMethods(base).filter(([m]) => !linear || m === "fast_forward");

// principalName is a principal's name, as words name it.
const principalName = (p) => p.displayName;

// autoMergeOffParts says why a branch's auto-merge went off, from its autoMergeEnded, as the sentence after "Auto-merge
// went off: ", in parts, with who(principal) in place of each principal it names (the Console's Principal), and what
// stands for one since gone: who turned it off, who pushed what without the right to merge, why it could no longer merge
// for its holder (the message alone once the holder is gone, which says so), the refusal that stopped it for good, or
// what ended it with the branch, or why the merge queue ejected the branch; null for a reason it doesn't know. Without
// who, each principal is its name.
export function autoMergeOffParts(ended, who = principalName) {
  const by = ended.by ? who(ended.by) : "someone since gone";
  switch (ended.reason) {
    case "turned_off": return [by, " turned it off"];
    case "pushed": return [by, " pushed " + (ended.head ? shortSHA(ended.head) : "to it") + " and may not merge the branch"];
    case "holder_cannot_merge": return ended.by ? ["it can no longer merge for ", by, ended.message ? ": " + ended.message : ""]
      : [ended.message || "its holder is gone"];
    case "refused": return ["the merge was refused" + (ended.message ? ": " + ended.message : "")];
    case "merged": return ["it merged the branch for ", by];
    case "merged_by_hand": return [by, " merged the branch"];
    case "archived": return [by, " archived the branch"];
    case "ejected": return ["the merge queue ejected it: " + ejectedWhy(ended)];
    default: return null;
  }
}

// autoMergedFor is the principal a merged branch b merged for by itself, its auto-merge's holder; null when
// someone merged it by hand. b is a live branch (status merged) or an archived one (merged), which keeps how its
// auto-merge ended. The merge is the holder's push, so a holder since gone leaves the merge's own principal, which is
// gone too.
export const autoMergedFor = (b) => (b.status === "merged" || b.merged === true) && b.autoMergeEnded && b.autoMergeEnded.reason === "merged"
  ? b.autoMergeEnded.by || (b.merge && b.merge.by) || { displayName: "someone since gone" } : null;

// autoMergedHow says how a branch b that merged by itself merged: through the merge queue, when the queue landed a
// candidate of it, or automatically.
export const autoMergedHow = (b) => (b.autoMergeEnded && b.autoMergeEnded.candidate ? "through the queue" : "automatically");
