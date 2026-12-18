// A branch's chat's threads on the lines of its diff, as Branch · Files changed draws them: each open thread at the
// branch's head, or on a removed line at its base, shows under its line (Comment), its messages oldest first, then
// Reply, Resolve and Open in conversation. The conversation pane shows every thread, those that are resolved or
// outdated included.

import { api, apiPage } from "./api.js";
import { messageBody, watchThreads } from "./chat.js";
import { markCode } from "./codemarks.js";
import { h } from "./dom.js";
import { ago, whenExactly } from "./format.js";
import { avatar, icon } from "./icons.js";
import { mentionMenu } from "./mentionmenu.js";
import { openThread } from "./pane.js";
import { principal, principalParts } from "./principal.js";
import { agents, me } from "./state.js";

// pages bounds how many pages of a conversation's threads a diff reads: 1,000 threads.
const pages = 10;

// lineKey names the line an anchor ends on, which its thread shows under.
const lineKey = (a) => a.sha + "\n" + a.path + "\n" + a.endLine;

// lineThreads reads the open threads on lines of conversation c ({ chat, post, moderate }, as the branch's subject has
// them) and answers what draws them: under(anchor) is the views of those on the line anchor names, each drawn once and
// kept, so that a view moves with its line when the diff's layout changes; countAt(sha, path) is how many are on the
// lines of the file at path in the commit sha names.
// It also tallies the threads on each file (Badge/Threads): tally(paths) is how many on the files at paths are open at
// the branch's head or on a removed line at its base, and how many are resolved, at any commit. A thread resolved or
// reopened, under its line or in the conversation pane, changes the tally, and listen(key, fn) calls fn after each
// such change. key names what fn paints, so the same part drawn again replaces its fn rather than adding one.
export async function lineThreads(c) {
  const byLine = new Map(), files = new Map(), listeners = new Map();
  let page = await apiPage(c.chat + "?limit=100");
  for (let n = 1; ; n++) {
    for (const t of page.data.threads || []) {
      // An open thread whose lines changed since shows nowhere in the diff, so it counts nowhere either.
      if (!t.anchor || (t.outdated && !t.resolvedAt)) continue;
      files.set(t.id, { path: t.anchor.path, open: !t.resolvedAt });
      if (t.resolvedAt) continue;
      const key = lineKey(t.anchor);
      byLine.set(key, [...(byLine.get(key) || []), t]);
    }
    if (!page.next || n === pages) break;
    page = await apiPage(page.next);
  }
  // changed takes thread t as it is now. A thread the tally doesn't hold yet joins it, and one reopened once its
  // lines changed leaves it: such a thread counts nowhere, as at the start.
  const changed = (t) => {
    if (!t.anchor) return;
    const file = files.get(t.id), open = !t.resolvedAt;
    if (open && t.outdated) {
      if (!file) return;
      files.delete(t.id);
    } else if (!file) files.set(t.id, { path: t.anchor.path, open });
    else if (file.open !== open) file.open = open;
    else return;
    listeners.forEach((fn) => fn());
  };
  watchThreads(c.chat, changed);
  const views = new Map();
  const view = (t) => {
    if (!views.has(t.id)) views.set(t.id, threadView(t, c, changed));
    return views.get(t.id);
  };
  const countAt = (sha, path) => [...byLine].reduce((n, [key, threads]) => key.startsWith(sha + "\n" + path + "\n") ? n + threads.length : n, 0);
  const tally = (paths) => {
    const counts = { open: 0, resolved: 0 };
    for (const file of files.values()) if (paths.includes(file.path)) counts[file.open ? "open" : "resolved"]++;
    return counts;
  };
  return { under: (anchor) => (byLine.get(lineKey(anchor)) || []).map(view), countAt, tally, listen: (key, fn) => listeners.set(key, fn) };
}

// threadView is thread t of conversation c under its line: its messages and actions in a Comment, or, once resolved
// here, a row that says so, with Reopen. It tells changed of each new state of the thread.
function threadView(t, c, changed) {
  const el = h("div", { class: "diff-thread", "data-thread": t.id });
  const target = c.chat + "/threads/" + t.id;
  const error = h("p", { class: "alert", hidden: true });
  const fail = (err) => { error.textContent = err.message; error.hidden = false; };
  let reply = null;
  // Its starter and a moderator resolve it and reopen it.
  const may = () => c.moderate || (c.post && t.startedBy && me && t.startedBy.id === me.id);
  const setThread = (next) => {
    t = { ...next, messages: next.messages || t.messages };
    changed(t);
    draw();
  };
  const toggle = (e) => {
    e.currentTarget.disabled = true;
    api("PATCH", target, { resolved: !t.resolvedAt }, { "If-Match": `"${t.version}"` }).then(setThread, (err) => { draw(); fail(err); });
  };
  const replying = () => {
    if (reply) return reply.querySelector("textarea").focus();
    const first = (t.messages || [])[0];
    const text = h("textarea", { class: "textarea", required: true, maxlength: 20000, "aria-label": "Reply",
      placeholder: first && first.author ? "Reply to " + first.author.displayName + "…" : "Reply…" });
    const send = h("button", { class: "btn btn-sm btn-primary", type: "submit" }, "Reply");
    const close = () => { reply = null; draw(); };
    const submit = (e) => {
      e.preventDefault();
      if (!text.value.trim()) return;
      send.disabled = true;
      api("POST", target + "/messages", { body: text.value }).then((m) => {
        reply = null;
        t = { ...t, messages: [...(t.messages || []), m] };
        draw();
        // A message counts as a change of its thread, which is read again for the version Resolve names; a read that
        // fails leaves the reply shown, posted, and Resolve then asks the viewer to try again.
        api("GET", target).then(setThread, () => {});
      }, (err) => { send.disabled = false; fail(err); });
    };
    text.addEventListener("keydown", (e) => { if (e.key === "Escape") close(); });
    reply = h("form", { class: "diff-thread-reply", onsubmit: submit }, markCode(mentionMenu(text)),
      h("div", { class: "draft-comment-actions" }, h("button", { class: "btn btn-sm btn-ghost", type: "button", onclick: close }, "Cancel"), send));
    draw();
    text.focus();
  };
  const draw = () => {
    error.hidden = true;
    if (t.resolvedAt) {
      el.replaceChildren(h("div", { class: "diff-thread-comment diff-thread-resolved" }, icon("circle-check"),
        h("span", {}, "Resolved", t.resolvedBy ? [" by ", principal(t.resolvedBy)] : null), h("span", { class: "spacer" }),
        may() ? h("button", { class: "btn btn-sm btn-ghost", type: "button", onclick: toggle }, "Reopen") : null), error);
      return;
    }
    const actions = [c.post ? h("button", { class: "btn btn-sm btn-ghost", type: "button", onclick: replying }, "Reply") : null,
      may() ? h("button", { class: "btn btn-sm btn-ghost", type: "button", onclick: toggle }, icon("circle-check"), "Resolve") : null,
      h("button", { class: "btn btn-sm btn-ghost", type: "button", onclick: () => openThread(t.id) }, "Open in conversation")];
    el.replaceChildren(h("div", { class: "diff-thread-comment" }, (t.messages || []).map(messageView),
      reply || h("div", { class: "diff-thread-actions" }, actions)), error);
  };
  draw();
  return el;
}

// messageView is one of a thread's messages (Chat message): its author's avatar, their name, whether an agent wrote
// it and when, over its Markdown.
function messageView(m) {
  const agent = !!m.taskNumber || (!!m.author && agents.has(m.author.id));
  const who = m.author ? principalParts(m.author, { agent, size: 24 }) : { avatar: avatar("Someone since gone", agent, 24), name: h("strong", {}, "Someone since gone") };
  const body = m.deletedAt ? h("p", { class: "chat-message-body muted" }, "Deleted", m.deletedBy ? [" by ", principal(m.deletedBy)] : null, ".")
    : m.html ? h("div", { class: "chat-message-body" }, messageBody(m.html)) : h("p", { class: "chat-message-body chat-message-text" }, m.body);
  return h("div", { class: "diff-thread-message" }, who.avatar,
    h("div", { class: "diff-thread-text" }, h("div", { class: "chat-message-header" }, who.name,
      agent ? h("span", { class: "tag tone-ai" }, icon("sparkles"), "Agent") : null,
      h("time", { datetime: m.createdAt, title: whenExactly(m.createdAt) }, ago(m.createdAt))), body));
}
