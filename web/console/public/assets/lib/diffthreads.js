// A branch's chat's threads on the lines of its diff, as Branch · Files changed draws them: each thread about a line
// shows under that line (Comment), drawn as the conversation pane draws it (lib/chat.js threadBoard): its messages
// oldest first, then Reply, Resolve and Open in conversation. A resolved thread folds to a row. A thread is drawn where
// the API says its lines are in the branch's diff now (its position), which follows them from the commit it names
// through every push. One whose lines were rewritten since shows under the lines that took their place, folded as
// outdated, with the line and commit it was written on. One whose lines the branch no longer shows has no position,
// and shows folded at the top of its file as outdated, with the line and commit it names; so does one whose line is
// outside the change. The diff follows the chat's updates itself, so what anyone posts, edits, resolves or
// reopens shows without a reload, whether the pane is open or not. A reviewer may also draft a reply to a thread
// (Add to review), which shows under its messages until their review sends it.

import { apiPage } from "./api.js";
import { followChat, linkedMessage, threadBoard } from "./chat.js";
import { h } from "./dom.js";
import { draftCard } from "./drafts.js";
import { commitLink } from "./format.js";
import { openThread } from "./pane.js";

// pages bounds how many pages of a conversation's threads a diff reads: 1,000 threads.
const pages = 10;

// linesOf says which lines an anchor is on, for a thread that shows away from them.
const linesOf = (a) => a.endLine > a.startLine ? "Lines " + a.startLine + "–" + a.endLine : "Line " + a.startLine;

// lineKey names the line an anchor or a position ends on, which its thread shows under.
const lineKey = (a) => a.sha + "\n" + a.path + "\n" + a.endLine;

// fileOf is the path of the file a thread shows in: where its lines are now, or, once they are gone, where they were.
const fileOf = (t) => (t.position || t.anchor).path;

// looseLabel says where the lines of thread t are, for one that shows away from them: where they are now, or, once
// the branch shows them no longer, that it is outdated, with the lines and commit it names, which links its page
// through at.commit.
export const looseLabel = (at, t) => t.position ? [linesOf(t.position)] : ["Outdated · " + linesOf(t.anchor) + " at ", h("code", {}, commitLink(at, t.anchor.sha))];

// changedLabel says of thread t, which shows under the lines that took its own's place, that it is outdated, with
// the lines and commit it was written on, which links its page through at.commit; null for any other thread.
export const changedLabel = (at, t) => t.position?.changed
  ? ["Outdated · written on " + linesOf(t.anchor).toLowerCase() + " at ", h("code", {}, commitLink(at, t.anchor.sha))] : null;

// lineThreads reads the threads on lines of conversation c (a branch's subject). It answers what a
// diff draws them with:
//   - top(paths) is the element that heads a file's card: it takes every thread on the files at paths, folded, and
//     the lines drawn after it take theirs back;
//   - under(anchor, row) is the views of the threads whose lines are now on the line anchor names, which row shows,
//     each drawn once and kept, so a view moves with its line as the diff's layout changes;
//   - countAt(sha, path) is how many are now on lines of the file at path in the commit sha names, and
//     draftsAt(sha, path) how many replies to them drafting holds;
//   - tally(paths) is how many on the files at paths are open and how many resolved (Badge/Threads), and
//     listen(key, fn) calls fn after each change of a thread; key names what fn paints, so the same part drawn again
//     replaces its fn;
//   - follow(el) applies the chat's updates as they come, until el, which shows the diff, has left the page, or
//     never joined it;
//   - linked() is the element of the message the page's address names (#message-), whose thread opens as it
//     draws, or null when no thread here holds it.
// With drafting, a viewer reviewing the branch's head drafts replies to the threads into drafting's.
export async function lineThreads(c, drafting) {
  const stop = new AbortController();
  const held = new Map(), byLine = new Map(), rows = new Map(), tops = new Map(), listeners = new Map();
  const on = (paths) => [...held.values()].filter((w) => paths.includes(fileOf(w.v.t)));
  // loose folds thread view w, or opens it, as it leaves its line or takes it.
  const loose = (w, is) => { w.loose = is; board.fold(w.v); };
  // drafted draws the replies drafting holds to thread view v's thread under its messages, where they stay as it folds.
  const drafted = (v) => {
    if (!v.drafts) v.status.after(v.drafts = h("div", { class: "diff-thread-drafts" }));
    const replies = drafting.replies.filter((r) => r.threadID === v.t.id);
    v.drafts.replaceChildren(...replies.map((r) => draftCard(drafting.replies, r, () => drafting.changed(), (card) => {
      card.remove();
      v.drafts.hidden = !v.drafts.children.length;
    })));
    v.drafts.hidden = !replies.length;
  };
  const draftReply = (v, body) => {
    drafting.replies.push({ threadID: v.t.id, body });
    drafted(v);
    drafting.changed();
  };
  const board = threadBoard(c, { post: c.post, moderate: c.moderate, signal: stop.signal, inline: true, draftReply: drafting ? draftReply : null,
    fail: (err, v) => {
      const w = v && held.get(v.t.id);
      if (w) Object.assign(w.error, { textContent: err.message, hidden: false });
    },
    folded: (t) => held.get(t.id)?.loose ? looseLabel(c.at, t) : changedLabel(c.at, t),
    actions: (v) => h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => openThread(v.t.id) }, "Open in conversation"),
    // A thread that starts while the diff shows goes under its line, or to the top of its file.
    attach: (v) => {
      if (!v.t.anchor) return;
      const error = h("p", { class: "alert", hidden: true });
      const w = { v, error, loose: true, el: h("div", { class: "diff-thread", "data-thread": v.t.id }, h("div", { class: "diff-thread-comment" }, v.el), error) };
      held.set(v.t.id, w);
      // A thread without a position is on no line the diff shows.
      const key = v.t.position ? lineKey(v.t.position) : "";
      if (key) byLine.set(key, [...(byLine.get(key) || []), w].sort((a, b) => a.v.t.createdAt < b.v.t.createdAt ? -1 : 1));
      let row = rows.get(key);
      if (row && row.isConnected) {
        while (row.nextElementSibling && row.nextElementSibling.classList.contains("diff-thread")) row = row.nextElementSibling;
        row.after(w.el);
        w.loose = false;
      } else tops.get(fileOf(v.t))?.append(w.el);
    },
    drawn: (v) => {
      const w = held.get(v.t.id);
      if (w) w.error.hidden = true;
      if (drafting && !v.drafts) drafted(v);
      listeners.forEach((fn) => fn());
    } });
  const at = (sha, path) => [...held.values()].filter((w) => w.v.t.position?.sha === sha && w.v.t.position.path === path);
  let page = await apiPage(c.chat + "?limit=100");
  const after = page.data.updatesCursor;
  for (let n = 1; ; n++) {
    (page.data.threads || []).forEach((t) => board.place(t));
    if (!page.next || n === pages) break;
    page = await apiPage(page.next);
  }
  return {
    top: (paths) => {
      const el = tops.get(paths[0]) || h("div", { class: "diff-threads" });
      paths.forEach((p) => tops.set(p, el));
      on(paths).forEach((w) => { el.append(w.el); loose(w, true); });
      return el;
    },
    under: (anchor, row) => {
      const key = lineKey(anchor);
      rows.set(key, row);
      return (byLine.get(key) || []).map((w) => { loose(w, false); return w.el; });
    },
    countAt: (sha, path) => at(sha, path).length,
    draftsAt: (sha, path) => drafting ? at(sha, path).reduce((n, w) => n + drafting.replies.filter((r) => r.threadID === w.v.t.id).length, 0) : 0,
    tally: (paths) => on(paths).reduce((counts, w) => { counts[w.v.t.resolvedAt ? "resolved" : "open"]++; return counts; }, { open: 0, resolved: 0 }),
    listen: (key, fn) => listeners.set(key, fn),
    follow: (el) => {
      followChat(c.chat, after, board.apply, h("div", {}, h("p", {})), stop.signal);
      let shown = false, waited = 0;
      const timer = setInterval(() => {
        shown ||= el.isConnected;
        if (shown ? el.isConnected : ++waited < 12) return;
        stop.abort();
        clearInterval(timer);
      }, 5000);
    },
    linked: () => [...held.values()].map((w) => w.v.messages.get(linkedMessage())).find(Boolean)?.el || null,
  };
}
