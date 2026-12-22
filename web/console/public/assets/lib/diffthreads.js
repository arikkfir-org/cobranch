// A branch's chat's threads on the lines of its diff, as Branch · Files changed draws them: each thread about a line
// shows under that line (Comment), drawn as the conversation pane draws it (lib/chat.js threadBoard): its messages
// oldest first, then Reply, Resolve and Open in conversation. A resolved thread folds to a row. A thread whose line the
// diff doesn't show, because the branch moved on from the commit it names or the line is outside the change, shows
// folded at the top of its file. The diff follows the chat's updates itself, so what anyone posts, edits, resolves or
// reopens shows without a reload, whether the pane is open or not.

import { apiPage } from "./api.js";
import { followChat, threadBoard } from "./chat.js";
import { h } from "./dom.js";
import { shortSHA } from "./format.js";
import { openThread } from "./pane.js";

// pages bounds how many pages of a conversation's threads a diff reads: 1,000 threads.
const pages = 10;

// linesOf says which lines an anchor is on, for a thread that shows away from them.
const linesOf = (a) => a.endLine > a.startLine ? "Lines " + a.startLine + "–" + a.endLine : "Line " + a.startLine;

// lineKey names the line an anchor ends on, which its thread shows under.
const lineKey = (a) => a.sha + "\n" + a.path + "\n" + a.endLine;

// lineThreads reads the threads on lines of conversation c (a branch's subject). It answers what a
// diff draws them with:
//   - top(paths) is the element that heads a file's card: it takes every thread on the files at paths, folded, and
//     the lines drawn after it take theirs back;
//   - under(anchor, row) is the views of the threads on the line anchor names, which row shows, each drawn once and
//     kept, so a view moves with its line as the diff's layout changes;
//   - countAt(sha, path) is how many are on lines of the file at path in the commit sha names;
//   - tally(paths) is how many on the files at paths are open and how many resolved (Badge/Threads), and
//     listen(key, fn) calls fn after each change of a thread; key names what fn paints, so the same part drawn again
//     replaces its fn;
//   - follow(el) applies the chat's updates as they come, until el, which shows the diff, has left the page, or
//     never joined it.
export async function lineThreads(c) {
  const stop = new AbortController();
  const held = new Map(), byLine = new Map(), rows = new Map(), tops = new Map(), listeners = new Map();
  const on = (paths) => [...held.values()].filter((w) => paths.includes(w.v.t.anchor.path));
  // loose folds thread view w, or opens it, as it leaves its line or takes it.
  const loose = (w, is) => { w.loose = is; board.fold(w.v); };
  const board = threadBoard(c, { post: c.post, moderate: c.moderate, signal: stop.signal, inline: true,
    fail: (err, v) => {
      const w = v && held.get(v.t.id);
      if (w) Object.assign(w.error, { textContent: err.message, hidden: false });
    },
    folded: (t) => held.get(t.id)?.loose ? [linesOf(t.anchor) + " at ", h("code", {}, shortSHA(t.anchor.sha))] : null,
    actions: (v) => h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => openThread(v.t.id) }, "Open in conversation"),
    // A thread that starts while the diff shows goes under its line, or to the top of its file.
    attach: (v) => {
      if (!v.t.anchor) return;
      const error = h("p", { class: "alert", hidden: true });
      const w = { v, error, loose: true, el: h("div", { class: "diff-thread", "data-thread": v.t.id }, h("div", { class: "diff-thread-comment" }, v.el), error) };
      held.set(v.t.id, w);
      const key = lineKey(v.t.anchor);
      byLine.set(key, [...(byLine.get(key) || []), w].sort((a, b) => a.v.t.createdAt < b.v.t.createdAt ? -1 : 1));
      let row = rows.get(key);
      if (row && row.isConnected) {
        while (row.nextElementSibling && row.nextElementSibling.classList.contains("diff-thread")) row = row.nextElementSibling;
        row.after(w.el);
        w.loose = false;
      } else tops.get(v.t.anchor.path)?.append(w.el);
    },
    drawn: (v) => {
      const w = held.get(v.t.id);
      if (w) w.error.hidden = true;
      listeners.forEach((fn) => fn());
    } });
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
    countAt: (sha, path) => [...held.values()].filter((w) => w.v.t.anchor.sha === sha && w.v.t.anchor.path === path).length,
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
  };
}
