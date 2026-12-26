import { api, apiPage } from "./api.js";
import { orgPages } from "./assets.js";
import { citationLink } from "./branchlinks.js";
import { markCode } from "./codemarks.js";
import { ask } from "./dialog.js";
import { diagramSource } from "./diagrams.js";
import { h } from "./dom.js";
import { ago, commitLink, separated, shortSHA, whenExactly } from "./format.js";
import { banner } from "./forms.js";
import { avatar, icon, machineAvatar } from "./icons.js";
import { takeFiles } from "./issuefiles.js";
import { renderedFrame } from "./markdown.js";
import { popover } from "./menu.js";
import { mentionMenu } from "./mentionmenu.js";
import { mention, principal, principalParts } from "./principal.js";
import { agents, base, me } from "./state.js";

// lineLabel names lines of a file a thread is on: its path, then its line or its first and last.
export const lineLabel = (a) => a.path + ":" + a.startLine + (a.endLine > a.startLine ? "–" + a.endLine : "");
// linesAnchor is the anchor of a file's page that marks lines: #L3, or #L3-L5.
export const linesAnchor = (start, end) => "#L" + start + (end > start ? "-L" + end : "");
// linkedMessage is the ID of the message the page's address names (#message-<id>), as a message's link does, or "".
export const linkedMessage = () => location.hash.startsWith("#message-") ? location.hash.slice("#message-".length) : "";

// The elements a chat message's HTML keeps, of those the API's sanitizer lets through: messageBody copies these
// alone, with the few attributes Markdown writes, into the page's own elements, so a message draws as written and
// runs nothing.
const messageTags = new Set(["P", "BR", "HR", "EM", "STRONG", "DEL", "S", "CODE", "PRE", "BLOCKQUOTE", "UL", "OL", "LI", "H1", "H2", "H3", "H4", "H5",
  "H6", "TABLE", "THEAD", "TBODY", "TR", "TH", "TD", "A", "IMG", "DETAILS", "SUMMARY", "INPUT", "SUP", "SUB", "SPAN", "DIV"]);

// diagramFrame is a message's mermaid block as a small rendered document of its own (lib/markdown.js), which draws
// the block as its diagram where the message had it: a message's elements are the page's, where a drawing, which
// comes from a document anyone wrote, must not be, so each diagram gets a frame that runs nothing.
function diagramFrame(source) {
  const code = document.createElement("code");
  code.className = "language-mermaid";
  code.textContent = source;
  return renderedFrame("<pre>" + code.outerHTML + "</pre>");
}

// messageBody is a chat message's rendered HTML as the page's elements: links to the Console's pages stay in the
// Console, other links open in a new tab, each with its title, and a link that cites a branch by its number shows the
// branch's status (lib/branchlinks.js). Only web addresses are followed or shown. A mention draws as the person or agent it names, and a mermaid block as
// its diagram, in a frame of its own.
export function messageBody(html) {
  const copy = (node) => {
    if (node.nodeType === Node.TEXT_NODE) return document.createTextNode(node.data);
    if (node.nodeType !== Node.ELEMENT_NODE) return null;
    const source = diagramSource(node);
    if (source !== null) return diagramFrame(source);
    if (node.tagName === "A" && node.classList.contains("mention")) return mention(node);
    const children = [...node.childNodes].map(copy);
    if (!messageTags.has(node.tagName)) return children;
    const el = document.createElement(node.tagName);
    const web = (name) => { try { const u = new URL(node.getAttribute(name) || "", location.href); return /^https?:$/.test(u.protocol) ? u : null; } catch { return null; } };
    const tag = node.tagName, u = tag === "A" ? web("href") : tag === "IMG" ? web("src") : null;
    if (tag === "A" && u && u.origin === location.origin && u.pathname.startsWith(base)) {
      el.setAttribute("data-nav", "");
      el.setAttribute("href", u.pathname + u.search + u.hash);
    } else if (tag === "A" && u) Object.assign(el, { href: u.href, target: "_blank", rel: "noopener noreferrer" });
    else if (tag === "IMG") Object.assign(el, { src: u ? u.href : "", alt: node.getAttribute("alt") || "", loading: "lazy" });
    else if (tag === "INPUT" && node.getAttribute("type") !== "checkbox") return null;
    else if (tag === "INPUT") Object.assign(el, { type: "checkbox", checked: node.hasAttribute("checked"), disabled: true });
    else if (tag === "CODE" && /^language-[\w+#.-]+$/.test(node.className)) el.className = node.className;
    else if ((tag === "TD" || tag === "TH") && /^(left|right|center)$/.test(node.getAttribute("align") || "")) el.style.textAlign = node.getAttribute("align");
    if (tag === "A" && u && node.hasAttribute("title")) el.title = node.getAttribute("title");
    el.append(...children.flat(Infinity).filter(Boolean));
    return tag === "A" && u ? citationLink(el) : el;
  };
  return [...new DOMParser().parseFromString(html, "text/html").body.childNodes].map(copy).flat(Infinity).filter(Boolean);
}

// taskStates are the tone and word of a task's state, on the row of the message that asked for it.
const taskStates = { queued: ["neutral", "Queued"], running: ["info", "Working"], waiting: ["warning", "Waiting for an answer"],
  succeeded: ["success", "Done"], failed: ["danger", "Failed"], cancelled: ["neutral", "Cancelled"] };

// kinds and formats name an artifact's kind and the format its versions are written in, as its card shows them.
const kinds = { document: "Document", diagram: "Diagram", report: "Report", page: "Page" };
const formats = { "text/markdown": "Markdown", "image/svg+xml": "SVG", "text/html": "HTML" };
// audienceOf says who reads an artifact, beside its format on its card: only its owner, whose conversation's
// artifacts stay theirs until they share them; someone who shared it; or its repository's or organization's readers.
const audienceOf = (a) => a.audience === "organization" ? "everyone in the organization"
  : a.audience === "repository" ? "members of " + (a.repository ? a.repository.slug : "the repository")
    : me && a.owner && a.owner.id === me.id ? "only you" : "shared with you";

// readOnlyBranchChat is what an empty branch chat says to a viewer who may not post there, a visitor among them.
const readOnlyBranchChat = "Threads on the branch show here, for everyone who reads the repository.";

// branchSubject is a branch's conversation, as the pane shows it on the branch's pages and those of its commits,
// files and runs (lib/pane.js): its chat, shared with everyone who reads the repository, agents included, to which a
// viewer with messages.post posts, and which one with messages.moderate moderates. A branch that isn't live any more
// shows its chat as it was, to be read; the pane asks whether it is only when it opens. headAuthorID is the principal
// who wrote the branch's head, who resolves the review comments on it too: a page that read the branch passes it, and
// the pane learns it from the branch it asks for as it opens.
export function branchSubject(org, repo, path, at, name, can, headAuthorID) {
  const chat = path + "/branches/" + encodeURIComponent(name) + "/chat";
  const s = { key: "branch:" + org.slug + "/" + repo.slug + "/" + name, title: name, code: true, scope: "Shared with everyone on the branch", chat, at,
    post: can("messages.post"), moderate: can("messages.moderate"), headAuthorID, placeholder: "Message the branch",
    none: can("messages.post") ? "Start a thread here, or on lines of a file from its page on this branch." : readOnlyBranchChat,
    gone: () => api("GET", path + "/branches/" + encodeURIComponent(name))
      .then((b) => { s.headAuthorID = headAuthorOf(b); return false; }, (err) => err.status === 404 ? true : Promise.reject(err)) };
  return s;
}

// headAuthorOf is the principal who wrote a branch's head, undefined when its author is nobody Cobranch knows.
export const headAuthorOf = (b) => b.commit?.author?.principal?.id;

// archivedSubject is an archived branch's conversation, as the pane shows it on the branch's page: the chat it had while
// it lived, which stays open to those who post and moderate, and where Ask brings in an agent, as on a live branch, which
// reads the branch at the head it was archived at and pushes nothing.
export const archivedSubject = (org, repo, path, at, b, can) => ({
  key: "archived:" + org.slug + "/" + repo.slug + "/" + b.id, title: b.name, code: true, scope: "Shared with everyone on the branch",
  chat: path + "/archived-branches/" + b.id + "/chat", at, post: can("messages.post"), moderate: can("messages.moderate"),
  headAuthorID: headAuthorOf(b), placeholder: "Message the archived branch",
  none: can("messages.post") ? "Start a thread here: the branch is archived, and its conversation stays open." : readOnlyBranchChat,
});

// issueSubject is an issue's conversation, its comments: shared with everyone who may see the issue, agents
// included, to which a viewer with issues.write on it posts, and which one with issues.manage moderates. A file pasted
// or dropped into the text of a comment goes on the issue (takeFiles).
export const issueSubject = (org, number, identifier, can) => ({
  key: "issue:" + org.slug + "/" + number, title: identifier, code: true, scope: "Shared with everyone who can see the issue",
  chat: "/orgs/" + org.slug + "/issues/" + number + "/chat", post: can("issues.write"), moderate: can("issues.manage"),
  takeFiles: (text, fail) => takeFiles(text, org, number, fail), placeholder: "Comment on the issue", none: "Comments on the issue show here, to everyone who can see it.",
});

// privateSubject is the viewer's own conversation about an organization or one of its repositories, which every page of
// it that names no other has: private to them, where a viewer who may ask the organization's agents (can's
// agents.assign) brings one in by its tag. Nobody else reads it (alone), so a message there that asks no agent gets no
// answer, which the conversation then says.
export const privateSubject = (key, title, code, chat, can) => ({
  key, title, code, chat, post: true, moderate: true, ask: can("agents.assign"), alone: true,
  scope: can("agents.assign") ? "Private to you · tag an agent to bring it in" : "Private to you", placeholder: "Message " + title,
  none: can("agents.assign") ? "Ask one of the organization's agents with Ask or @ to get an answer here; a message that asks none is a note only you read."
    : "Write a note or a question; only you read it.",
});

// agentSubject is the viewer's conversation with one of the organization's agents, on the agent's page: private to
// them, where every thread they start asks the agent, which takes agents.assign; the agent's task there sees its tasks
// and its queue. A viewer who may not ask it reads the conversation and replies in its threads.
export const agentSubject = (org, agent, can) => ({
  key: "agent:" + org.slug + "/" + agent.id, title: agent.name, scope: "Private to you · every message asks " + agent.name,
  chat: "/orgs/" + org.slug + "/agents/" + agent.id + "/conversation", post: true, moderate: true, ask: can("agents.assign"), asks: agent,
  placeholder: "Message " + agent.name,
  none: can("agents.assign") ? "Ask " + agent.name + " for work, or about its tasks and queue." : "Asking " + agent.name + " takes the Assign tasks permission.",
});

// threadBoard draws the threads of subject s's conversation, for the pane and for a diff's lines alike: place(t) draws
// a thread, or draws it again as it is now, and apply(u) one of the conversation's updates. o says what its viewer may
// do (post, moderate), what stops it (signal) and where a failure shows (fail(err, v), v the thread's view when one
// failed); o.attach(v, older) puts a new thread's element (v.el) where it shows, and o.drawn(v) hears of each thread
// drawn. o.atBottom and o.keepDown keep a list that scrolls at its newest messages. With o.inline, a diff's, a thread
// has no head, since it shows where its lines are, its row says how it starts, o.folded(t) folds one that isn't
// resolved, and o.actions(v) adds to its actions. With o.draftReply, a thread's reply box also offers Add to review,
// which hands o.draftReply(v, body) what was written, to send with the viewer's review, rather than posting it.
export function threadBoard(s, o) {
  const chat = s.chat, { post, moderate, signal } = o;
  const fail = (err, v) => o.fail(err, v);
  const atBottom = o.atBottom || (() => false), keepDown = o.keepDown || (() => {});
  const avatarSize = o.inline ? 24 : 32; // Comment's avatars are the smaller size
  const idOf = (id) => o.inline ? null : id; // the pane's elements alone carry the IDs its links name
  const threadViews = new Map(); // each thread's view, by its ID: the thread as last read, its element, and its messages'
  const org = chat.split("/")[2];
  let roster = null; // the agents that work here, read once Ask first opens them or a status needs them
  let agentRoster = null; // the same, once read
  // The agents asked here are the organization's, and a repository's own in its branches' chats; never a retired one.
  const worksHere = (a) => !a.retiredAt && (!a.repositorySlug || chat.includes("/repos/" + a.repositorySlug + "/"));
  const agentsToAsk = () => roster || (roster = api("GET", "/orgs/" + org + "/agents").then((d) => (agentRoster = d.agents.filter(worksHere)),
    (err) => { roster = null; throw err; }));

  // The tasks the conversation's messages asked for, by number: each task as last read, the badges on its asked rows
  // that show its state, and the threads whose status follows it. A task that has yet to end is read again every few
  // seconds while its row shows, until it ends or the conversation stops.
  const askedTasks = new Map();
  const ended = (t) => t.state === "succeeded" || t.state === "failed" || t.state === "cancelled";
  const readTask = (n) => api("GET", "/orgs/" + org + "/tasks/" + n, undefined, {}, signal).then((t) => {
    const e = askedTasks.get(n);
    const changed = !e.task || e.task.version !== t.version || e.task.state !== t.state;
    e.task = t;
    if (!changed) return;
    e.badges.forEach((b) => taskState(b, t));
    e.threads.forEach(settle);
  }, () => {});
  const follow = (n, v) => {
    let e = askedTasks.get(n);
    if (!e) {
      if (!askedTasks.size) readTasks();
      askedTasks.set(n, e = { task: null, badges: new Set(), threads: new Set() });
      readTask(n);
    }
    e.threads.add(v);
    return e;
  };
  // readTasks starts with the first task asked for: a conversation that asks none reads none.
  const readTasks = async () => {
    while (!signal.aborted) {
      await new Promise((resolve) => setTimeout(resolve, 5000));
      for (const [n, e] of askedTasks) {
        e.badges.forEach((b) => { if (!b.isConnected) e.badges.delete(b); });
        if (e.task && !ended(e.task) && e.badges.size && !document.hidden) readTask(n);
      }
    }
  };

  const artifacts = new Map(); // the artifacts the thread's cards name, by ID, read once each

  // artifactCard is the card of an artifact a message names (Figma "Pane · Artifact card"), under the message across
  // its row: its title, then its format and who reads it, which the artifact itself answers, and Open to its page. Anyone who reads the thread
  // sees the card, but only those its grants let in read the artifact, so for the others it shows the kind alone and
  // opens nothing.
  const artifactCard = (a) => {
    const meta = h("span", { class: "artifact-card-meta" }, kinds[a.kind] || "Artifact");
    const actions = h("div", { class: "artifact-card-actions" });
    const card = h("div", { class: "artifact-card" }, icon("file"),
      h("div", { class: "artifact-card-text" }, h("span", { class: "artifact-card-name", title: a.title }, a.title), meta), actions);
    if (!artifacts.has(a.id)) artifacts.set(a.id, api("GET", "/orgs/" + org + "/artifacts/" + a.id).catch(() => null));
    artifacts.get(a.id).then((full) => {
      if (!full) return;
      meta.textContent = [formats[full.mediaType], audienceOf(full)].filter(Boolean).join(" · ");
      if (orgPages.has("artifacts")) actions.append(h("a", { class: "btn btn-sm", href: base + org + "/artifacts/" + a.id, "data-nav": "" }, "Open"));
    });
    return card;
  };

  // asker picks the agent a message asks, beside its text: Ask opens the agents that work here in a menu above form,
  // and picking one of them in the @ menu asks it too (askMentioned). The agent picked shows as its tag at the start
  // of form, in Ask's place, whose × asks nobody again, and the text's placeholder asks it.
  const asker = (form, text) => {
    const placeholder = text.placeholder;
    let picked = null;
    const ask = h("button", { class: "app-pane-ask", type: "button", "aria-haspopup": "menu", title: "Ask one of the organization's agents" }, icon("sparkles"), h("span", {}, "Ask"));
    const tag = h("span", { class: "tag tone-ai app-pane-asked", hidden: true });
    const pick = (a) => {
      picked = a;
      ask.hidden = !!a;
      tag.hidden = !a;
      text.placeholder = a ? "Ask " + a.name : placeholder;
      tag.replaceChildren(...(a ? [icon("sparkles"), h("span", {}, a.name), h("button", { type: "button", "aria-label": "Ask nobody", title: "Ask nobody",
        onclick: () => { pick(null); text.focus(); } }, icon("x"))] : []));
    };
    const menu = (list) => (close) => [h("div", { class: "app-ask-menu-heading", "aria-hidden": "true" }, "Ask an agent"),
      list.length ? list.map((a) => h("button", { class: "menu-item app-ask-menu-item", type: "button", role: "menuitem", onclick: () => {
        close();
        pick(a);
        text.focus();
      } }, avatar(a.name, true, 24), h("span", { class: "app-ask-menu-text" }, h("strong", {}, a.name), a.description ? h("span", {}, a.description) : null)))
        : h("p", { class: "app-ask-menu-none" }, "The organization has no agents yet.")];
    ask.addEventListener("click", () => agentsToAsk().then((list) => {
      const el = popover(form, "above", menu(list), "app-ask-menu");
      if (el) el.style.width = form.offsetWidth + "px";
    }).catch(fail));
    // askMentioned asks the agent a choice of the @ menu names, when it works here.
    const askMentioned = (c) => {
      if (c.kind === "agent") agentsToAsk().then((list) => { const a = list.find((x) => x.id === c.id); if (a) pick(a); }).catch(fail);
    };
    return { tag, ask, askMentioned, agent: () => picked, clear: () => pick(null) };
  };
  // asking is what a message's input adds for the agent it asks, if any.
  const asking = (picker) => (picker && picker.agent() ? { askedAgentID: picker.agent().id } : {});

  // message draws one of a thread's messages, or draws it again as it is now, unless its author is editing it.
  const message = (v, m) => {
    const old = v.messages.get(m.id);
    if (old && old.m.version > m.version) return;
    if (old && old.editing) return void (old.pending = m);
    const el = messageView(v, m);
    if (old) old.el.replaceWith(el);
    else v.list.append(el);
    v.messages.set(m.id, { m, el });
    settle(v);
  };
  // byAgent says whether an agent posted m.
  const byAgent = (m) => !!m.taskNumber || !!(m.author && agents.has(m.author.id));
  // statusRow is a reply of Cobranch's own under a thread's messages (Figma "Pane · Status replies"), which says why
  // nobody answers: drawn from how things stand, never stored, and gone once they change.
  const statusRow = (at, ...body) => h("div", { class: "chat-message chat-message-status", role: "status" }, machineAvatar("Cobranch", avatarSize),
    h("div", { class: "chat-message-text-column" },
      h("div", { class: "chat-message-header" }, h("strong", {}, "Cobranch"), at ? h("time", { datetime: at, title: whenExactly(at) }, ago(at)) : null),
      h("p", { class: "chat-message-body" }, body)));
  // ending is why the task a message asked for ended without its agent answering in the thread, or null.
  const ending = (t) => {
    const who = t.agent ? principal(t.agent, { agent: true }) : "The agent";
    // A person's cancel records "Cancelled" as its reason, which says nothing the sentence doesn't.
    const why = t.reason && t.reason.toLowerCase() !== t.state ? ": " + t.reason.replace(/\.?$/, ".") : ".";
    if (t.state === "failed") return [who, " couldn't answer: task #" + t.number + " failed" + why];
    if (t.state === "cancelled") return [who, " won't answer: task #" + t.number + " was cancelled", t.cancelledBy ? [" by ", principal(t.cancelledBy)] : null, why];
    if (t.state === "succeeded") return [who, " ended task #" + t.number + " without answering here."];
    return null;
  };
  // nobody is why a message the viewer wrote in their private conversation, asking no agent, gets no answer: they may
  // not ask one, the organization has none, or it asked none, with what to do; null while the organization's agents
  // are being read.
  const nobody = () => {
    if (!s.ask) return ["Nobody will answer this: only you read this conversation, and asking an agent takes the Assign tasks permission."];
    if (!agentRoster) return null;
    if (!agentRoster.length) return ["Nobody will answer this: the organization has no agents yet. ",
      orgPages.has("agents") ? h("a", { href: base + org + "/agents", "data-nav": "" }, "Create one") : "An admin creates one", " to ask it here."];
    return ["Nobody will answer this: it asks no agent. Pick one with Ask, or type @, to give it a task in this thread."];
  };
  // statusOf is the status a thread's end shows, if any: why the task its last ask started ended without answering, or,
  // in a private conversation, why the viewer's last message gets no answer. A task that hasn't ended shows its state on
  // the asked row instead and reads what follows the ask, replies included; a thread an agent answered last shows nothing.
  const statusOf = (v) => {
    const ms = [...v.messages.values()].map((e) => e.m).filter((m) => !m.deletedAt);
    const last = ms[ms.length - 1];
    if (!last) return null;
    const at = ms.findLastIndex((m) => m.askedTaskNumber);
    if (at >= 0) {
      const e = askedTasks.get(ms[at].askedTaskNumber), t = e && e.task;
      if (!t || !ended(t)) return null;
      // A task that failed or was cancelled says so whatever its agent posted first; one that succeeded, only when its
      // agent posted nothing after the ask.
      const why = t.state !== "succeeded" || !ms.slice(at + 1).some(byAgent) ? ending(t) : null;
      if (why) return statusRow(t.endedAt, why);
    }
    if (byAgent(last) || !s.alone || last.askedTaskNumber || !last.author || last.author.id !== me.id) return null;
    if (s.ask && !agentRoster) agentsToAsk().then(() => settle(v), () => {});
    const why = nobody();
    return why ? statusRow(last.createdAt, why) : null;
  };
  // settle draws the status at a thread's end again, as its messages and the tasks they asked for now stand.
  const settle = (v) => {
    const row = statusOf(v);
    v.status.replaceChildren(...(row ? [row] : []));
  };
  // taskState shows task t's state in badge, on the row of a message that asked for it.
  const taskState = (badge, t) => {
    const [tone, word] = taskStates[t.state] || ["neutral", t.state];
    badge.className = "badge-quiet tone-" + tone;
    badge.textContent = word;
    badge.title = t.reason || "";
    badge.parentElement.hidden = false;
  };
  // taskAt is the address of agent's task number, on its agent's page, or, for an agent since gone, the address that
  // finds its agent.
  const taskAt = (agent, number) => base + org + (agent ? "/agents/" + agent.id : "") + "/tasks/" + number;
  const messageView = (v, m) => {
    const mine = !!(me && m.author && m.author.id === me.id); // a signed-out visitor wrote nothing
    const agent = !!m.taskNumber || (m.author && agents.has(m.author.id));
    const target = chat + "/threads/" + v.t.id + "/messages/" + m.id;
    const content = m.deletedAt ? h("p", { class: "muted" }, "Deleted", m.deletedBy ? [" by ", principal(m.deletedBy)] : null, ", " + whenExactly(m.deletedAt) + ".")
      : m.html ? h("div", { class: "chat-message-body" }, messageBody(m.html)) : h("p", { class: "chat-message-body chat-message-text" }, m.body);
    const edit = () => {
      const entry = v.messages.get(m.id);
      entry.editing = true;
      const text = mentionMenu(h("textarea", { class: "textarea", required: true, maxlength: 20000, "aria-label": "Message" }));
      text.value = m.body;
      s.takeFiles?.(text, (err) => fail(err, v));
      const save = h("button", { class: "btn btn-primary btn-sm", type: "submit" }, "Save");
      const done = (latest) => {
        entry.editing = false;
        entry.pending = null;
        if (latest) message(v, latest);
        else form.replaceWith(content);
      };
      const form = h("form", { class: "app-pane-form", onsubmit: (e) => {
        e.preventDefault();
        save.disabled = true;
        api("PATCH", target, { body: text.value }, { "If-Match": `"${m.version}"` }).then(done).catch((err) => { save.disabled = false; fail(err, v); });
      } }, markCode(text), h("div", { class: "app-pane-form-actions" }, h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => done(entry.pending) }, "Cancel"), save));
      content.replaceWith(form);
      text.focus();
    };
    const remove = () => ask(mine ? "Delete your message?" : "Delete " + (m.author ? m.author.displayName + "'s" : "this") + " message?",
      "It shows as deleted to everyone in the conversation. This can't be undone.", "Delete",
      () => api("DELETE", target, undefined, { "If-Match": `"${m.version}"` }).then(() => api("GET", target)).then((gone) => message(v, gone)));
    const act = (glyph, label, onclick) => h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": label, title: label, onclick }, icon(glyph));
    // copy(text, glyph, label) puts text on the clipboard, and its button says so for a moment: Copy the message's
    // Markdown, Copy link the link that opens it (its url).
    const copy = (text, glyph, label) => (e) => {
      const button = e.currentTarget;
      navigator.clipboard.writeText(text).then(() => {
        button.replaceChildren(icon("check"));
        button.title = "Copied";
        setTimeout(() => { button.replaceChildren(icon(glyph)); button.title = label; }, 1500);
      }, (err) => fail(err, v));
    };
    const actions = m.deletedAt ? [] : [act("copy", "Copy", copy(m.body, "copy", "Copy")),
      m.url ? act("link", "Copy link", copy(new URL(m.url, location.href).href, "link", "Copy link")) : null,
      mine && post ? act("pencil", "Edit", edit) : null, (mine && post) || moderate ? act("x", "Delete", remove) : null].filter(Boolean);
    const who = m.author ? principalParts(m.author, { agent, size: avatarSize }) : { avatar: avatar("Someone since gone", agent, avatarSize), name: h("strong", {}, "Someone since gone") };
    const tag = !agent ? null : m.taskNumber ? h("a", { class: "tag tone-ai", href: taskAt(m.author, m.taskNumber), "data-nav": "",
      title: "An agent posted it, working task #" + m.taskNumber + "." }, icon("sparkles"), "Agent") : h("span", { class: "tag tone-ai" }, icon("sparkles"), "Agent");
    // A message that asked an agent names it, links the task it asked for, and shows the task's state as it changes.
    const state = h("span", { class: "badge-quiet tone-neutral" });
    const askedNote = m.askedTaskNumber ? h("p", { class: "chat-message-asked" }, icon("sparkles"), h("span", {}, "Asked ", m.askedAgent ? principal(m.askedAgent, { agent: true }) : "an agent since gone"),
      "·", h("a", { href: taskAt(m.askedAgent, m.askedTaskNumber), "data-nav": "" }, "#" + m.askedTaskNumber),
      h("span", { class: "chat-message-asked-state", hidden: true }, "·", state)) : null;
    if (askedNote && !m.deletedAt) {
      const e = follow(m.askedTaskNumber, v);
      e.badges.add(state);
      if (e.task) taskState(state, e.task);
    }
    // The message a link names is marked, wherever it shows.
    return h("div", { class: m.id === linkedMessage() ? "chat-message chat-message-linked" : "chat-message", id: idOf("message-" + m.id) }, who.avatar,
      h("div", { class: "chat-message-text-column" },
        h("div", { class: "chat-message-header" }, who.name, tag,
          h("time", { datetime: m.createdAt, title: whenExactly(m.createdAt) }, ago(m.createdAt)),
          m.editedAt ? h("span", { title: "Edited " + whenExactly(m.editedAt) }, "edited") : null,
          actions.length ? h("span", { class: "chat-message-actions" }, actions) : null),
        content, askedNote),
      m.artifact && !m.deletedAt ? artifactCard(m.artifact) : null);
  };
  // head is a thread's anchor, when it has one: the lines it is on, whether a review opened it, and whether it is
  // resolved or the branch no longer shows them as they were (it moved on and they have no position now, or one at
  // the lines that took their place), which a line under it explains.
  const head = (t) => {
    const a = t.anchor;
    const outdated = t.outdated && (!t.position || t.position.changed);
    if (o.inline || (!a && !t.reviewID && !outdated && !t.resolvedAt)) return null;
    const state = t.resolvedAt ? h("span", { class: "badge-quiet tone-success" }, "Resolved") : outdated ? h("span", { class: "badge-quiet tone-warning" }, "Outdated") : null;
    return h("div", { class: "app-thread-head" },
      h("div", { class: "app-thread-anchor" },
        a ? h("a", { class: "app-thread-lines", href: s.at.blob(a.sha, a.path) + linesAnchor(a.startLine, a.endLine), "data-nav": "", title: "At " + shortSHA(a.sha) },
          icon("file"), h("code", {}, lineLabel(a))) : h("span", { class: "app-thread-lines" }, icon("message-square"), h("span", {}, "Thread")),
        t.reviewID ? h("span", { class: "tag tone-neutral", title: "A comment of a review, which opened this thread." }, "review") : null, state),
      outdated && a && !t.resolvedAt ? h("p", { class: "app-thread-note" }, "The lines changed after ", commitLink(s.at, a.sha), "; this thread is about that version.") : null);
  };
  // foldedRow stands for a folded thread's messages, which Show opens: who resolved it and when, or why else it is
  // folded (o.folded), and how many it has; a diff's also says who started it and how it starts.
  const foldedRow = (v) => {
    const t = v.t, first = [...v.messages.values()][0];
    const show = h("button", { class: "btn btn-ghost btn-sm", type: "button", "aria-expanded": String(!!v.open), onclick: () => { v.open = !v.open; fold(v); } }, v.open ? "Hide" : "Show");
    const why = [...(t.resolvedAt ? [["Resolved", t.resolvedBy ? [" by ", principal(t.resolvedBy)] : null], ago(t.resolvedAt)] : []), o.folded && o.folded(t)];
    const starts = o.inline && first && !first.m.deletedAt ? [first.m.author ? first.m.author.displayName + ": " : null, first.m.body.split("\n")[0]] : null;
    return h("div", { class: "app-thread-resolved" + (t.resolvedAt ? "" : " app-thread-folded") }, icon(t.resolvedAt ? "circle-check" : "clock"),
      h("span", {}, separated([...why, v.messages.size === 1 ? "1 message" : v.messages.size + " messages", starts].filter(Boolean))), show);
  };
  // fold shows a resolved thread, and one o.folded names, as its row until the viewer opens it, and any other whole.
  const fold = (v) => {
    const folds = !!v.t.resolvedAt || !!(o.folded && o.folded(v.t)), folded = folds && !v.open;
    const row = folds ? foldedRow(v) : h("span", { hidden: true });
    v.row.replaceWith(row);
    v.row = row;
    v.list.hidden = folded;
    v.status.hidden = folded;
    v.foot.hidden = folded;
    if (v.reply) v.reply.hidden = folded;
  };
  // foot is a thread's actions: replying, for a viewer who may post, and resolving or reopening it, for its starter,
  // a moderator, or the author of the branch's head when it is a review's comment, which holds their merge.
  const foot = (v) => {
    const t = v.t;
    const may = moderate || (post && me && ((t.startedBy && t.startedBy.id === me.id) || (t.reviewID && s.headAuthorID === me.id)));
    const toggle = (e) => {
      e.target.disabled = true;
      api("PATCH", chat + "/threads/" + t.id, { resolved: !t.resolvedAt }, { "If-Match": `"${t.version}"` }).then((updatedThread) => place(updatedThread))
        .catch((err) => { e.target.disabled = false; fail(err, v); });
    };
    const more = o.actions ? o.actions(v) : null;
    if (!post && !may && !more) return null;
    return h("div", { class: "app-thread-foot" }, post ? h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: () => replying(v) }, "Reply") : null,
      may ? h("button", { class: "btn btn-ghost btn-sm", type: "button", onclick: toggle }, t.resolvedAt ? "Reopen" : "Resolve") : null, more);
  };
  // replying opens a thread's reply under its actions: a box like the composer, where Enter sends and Escape closes it,
  // with Ask for a viewer who may ask an agent, or a Reply button, and Add to review with o.draftReply.
  const replying = (v) => {
    if (v.reply) return v.reply.querySelector("textarea").focus();
    const close = () => { v.reply.remove(); v.reply = null; };
    const drafts = o.draftReply && ((text) => h("button", { class: "btn btn-sm", type: "button", title: "Send it with your review, its comments and verdict",
      onclick: () => { if (text.value.trim()) { o.draftReply(v, text.value); close(); } } }, "Add to review"));
    v.reply = composerBox("Reply in Markdown", "Reply", { ask: s.ask, button: "Reply", cancel: close, extra: drafts }, (text, picker, done) => {
      const was = atBottom();
      return api("POST", chat + "/threads/" + v.t.id + "/messages", { body: text.value, ...asking(picker) }).then((m) => {
        close();
        message(v, m);
        keepDown(was);
        // A reply changes its thread's version, which Resolve sends; the chat's updates bring it if this read fails.
        return api("GET", chat + "/threads/" + v.t.id).then(place, () => {});
      }).finally(done);
    }, (err) => fail(err, v));
    v.reply.classList.add("app-pane-reply");
    v.el.append(v.reply);
    v.reply.querySelector("textarea").focus();
  };
  // composerBox is a form that sends one message: its text, which grows with what is written, Enter sending it and
  // Shift+Enter starting a new line, Escape calling o.cancel when given; at its end what o.extra(text) answers, if
  // anything, then Ask, when o.ask, or else the button o.button names, if any. submit(text, picker, done) sends it,
  // calling done once it is through.
  const composerBox = (placeholder, label, { ask, button, cancel, extra }, submit, failed = fail) => {
    const text = h("textarea", { name: "body", required: true, maxlength: 20000, rows: 1, placeholder, "aria-label": label });
    const grow = () => { text.style.height = "auto"; text.style.height = Math.min(text.scrollHeight, 200) + "px"; };
    const form = h("form", { class: "app-pane-composer" });
    const picker = ask ? asker(form, text) : null;
    mentionMenu(text, { anchor: form, picked: picker && picker.askMentioned });
    const send = picker || !button ? null : h("button", { class: "btn btn-primary btn-sm", type: "submit", title: button + " (Enter), in Markdown; Shift+Enter starts a new line" }, button);
    let busy = false;
    text.addEventListener("input", grow);
    s.takeFiles?.(text, failed);
    text.addEventListener("keydown", (e) => {
      if (e.key === "Enter" && !e.shiftKey && !e.isComposing) { e.preventDefault(); form.requestSubmit(); }
      if (e.key === "Escape" && cancel) cancel();
    });
    form.addEventListener("submit", (e) => {
      e.preventDefault();
      if (busy || !text.value.trim()) return;
      busy = true;
      if (send) send.disabled = true;
      submit(text, picker, () => { busy = false; if (send) send.disabled = false; }).then(() => { text.value = ""; grow(); if (picker) picker.clear(); }, failed);
    });
    form.append(...[picker && picker.tag, markCode(text), extra && extra(text), picker ? picker.ask : send].filter(Boolean));
    return form;
  };
  // place draws a thread, or draws it again as it is now, with the messages it comes with: one of an older page at the
  // top, and a new one at the bottom, by the composer.
  const place = (t, older) => {
    let v = threadViews.get(t.id);
    if (!v) {
      v = { t, list: h("div", { class: "app-thread-messages" }), status: h("div", { class: "app-thread-status" }), messages: new Map(), reply: null, open: false,
        row: h("span", { hidden: true }) };
      v.head = head(t) || h("span", { hidden: true });
      v.foot = foot(v) || h("span", { hidden: true });
      v.el = h("article", { class: "app-thread", id: idOf("thread-" + t.id) }, v.head, v.row, v.list, v.status, v.foot);
      threadViews.set(t.id, v);
      o.attach(v, older);
    } else if (t.version >= v.t.version) {
      v.t = t;
      const again = head(t) || h("span", { hidden: true });
      v.head.replaceWith(again);
      v.head = again;
      const after = foot(v) || h("span", { hidden: true });
      v.foot.replaceWith(after);
      v.foot = after;
    }
    (t.messages || []).forEach((m) => message(v, m));
    if (location.hash === "#thread-" + t.id || v.messages.has(linkedMessage())) v.open = true;
    fold(v);
    if (o.drawn) o.drawn(v);
  };
  // An update to a thread of a page not read yet shows when that page is.
  const apply = (u) => {
    if (!threadViews.has(u.thread.id) && u.kind !== "thread.started") return;
    const was = atBottom();
    place(u.thread);
    if (u.message) message(threadViews.get(u.thread.id), u.message);
    fold(threadViews.get(u.thread.id));
    keepDown(was);
  };
  return { views: threadViews, place, apply, fold, composerBox, asking };
}

// conversation draws a subject's conversation for the pane (lib/pane.js), which it follows live until signal stops it:
// its threads, oldest at the top, each perhaps on lines of a file at a commit, with their messages in Markdown, to
// which a viewer who may post (s.post) replies, and which one who moderates (s.moderate) resolves and deletes; below
// them the composer, which starts a thread. It reads the conversation's updates as they come, each read waiting up to
// 15 seconds for one; a conversation that stays as it was (s.gone) shows to be read, and nothing follows it. A viewer
// who may ask the organization's agents (s.ask) picks one with Ask, in the composer and in a reply, and the message
// then gives the agent a task in its thread; in an agent's conversation (s.asks) every thread asks the agent.
export async function conversation(s, signal) {
  const chat = s.chat;
  const [page, gone] = await Promise.all([apiPage(chat).catch((err) => err.status === 404 ? null : Promise.reject(err)),
    typeof s.gone === "function" ? s.gone() : !!s.gone]);
  if (!page) return h("p", { class: "app-pane-none" }, "This conversation is gone.");
  const post = s.post && !gone, moderate = s.moderate && !gone;
  const error = h("p", { class: "alert", hidden: true });
  const fail = (err) => { error.textContent = err.message; error.hidden = false; };
  const live = h("div", { class: "banner banner-warning app-pane-live", role: "status", hidden: true }, icon("triangle-alert"), h("div", { class: "banner-text" }, h("p", {})));
  const list = h("div", { class: "app-pane-threads" });
  const empty = gone ? goneState(s) : emptyState(s);
  const more = h("button", { class: "btn btn-ghost btn-sm", type: "button", hidden: true }, "Older threads");
  const messages = h("div", { class: "app-pane-messages" }, more, empty, list);
  // atBottom says whether the viewer reads the newest messages, which the list then keeps in view as more come.
  const atBottom = () => messages.scrollHeight - messages.scrollTop - messages.clientHeight < 24;
  const keepDown = (was) => { if (was) messages.scrollTop = messages.scrollHeight; };
  const { views: threadViews, place, apply, fold, composerBox, asking } = threadBoard(s, { post, moderate, signal, fail, atBottom, keepDown,
    attach: (v, older) => { if (older) list.prepend(v.el); else list.append(v.el); empty.hidden = true; } });
  let next = null; // the page of older threads, while there is one
  const show = (p) => {
    const height = messages.scrollHeight;
    p.data.threads.forEach((t) => place(t, true));
    messages.scrollTop += messages.scrollHeight - height;
    next = p.next;
    more.hidden = !next;
    more.onclick = () => { more.disabled = true; apiPage(next).then(show).catch(fail).finally(() => { more.disabled = false; }); };
  };
  // reveal opens the thread the page's address names, by its ID (#thread-) or one of its messages' (#message-), and
  // scrolls to it, or to the message, reading older pages until it shows, as a link to it does (lib/pane.js
  // openLinked); a thread the conversation doesn't have leaves it where it was, and a message it doesn't have, which
  // may be one the viewer can't see, says so.
  const missing = banner("info", null, "This message isn't in this conversation, or you can't see it.");
  missing.hidden = true;
  const reveal = async () => {
    const threadID = location.hash.startsWith("#thread-") ? location.hash.slice("#thread-".length) : "", messageID = linkedMessage();
    // The address may name another message than when the conversation was drawn: only the one it names now is marked.
    for (const v of threadViews.values()) for (const [id, w] of v.messages) w.el.classList.toggle("chat-message-linked", id === messageID);
    if (!threadID && !messageID) return void (missing.hidden = true);
    const shown = () => messageID ? [...threadViews.values()].find((v) => v.messages.has(messageID)) : threadViews.get(threadID);
    while (!shown() && next) {
      more.disabled = true;
      try {
        show(await apiPage(next));
      } catch (err) {
        fail(err);
        return;
      } finally {
        more.disabled = false;
      }
    }
    const v = shown();
    missing.hidden = !!v || !messageID;
    if (!v) return;
    v.open = true;
    fold(v);
    if (messageID) v.messages.get(messageID).el.scrollIntoView({ block: "center" });
    else v.el.scrollIntoView({ block: "start" });
  };
  show(page);
  empty.hidden = threadViews.size > 0;

  let composer = gone ? h("div", { class: "app-pane-composer", "aria-disabled": "true" },
    h("textarea", { rows: 1, disabled: true, placeholder: "Read-only: the branch was archived", "aria-label": "New thread" })) : null;
  // The composer starts a thread; in an agent's conversation every thread asks the agent, which a viewer who may not
  // ask it can't start.
  if (post && (!s.asks || s.ask)) {
    const placeholder = (s.placeholder || "Message, in Markdown") + (s.ask && !s.asks ? ", or @mention an agent" : "");
    composer = composerBox(placeholder, "New thread", { ask: s.ask && !s.asks, button: s.asks ? null : "Send" }, (text, picker, done) =>
      api("POST", chat + "/threads", { body: text.value, ...asking(picker) }).then((t) => { place(t); keepDown(true); }).finally(done));
  }
  // A visitor reads the conversation and writes nothing: where the composer would be, the pane says who writes (s.note).
  if (!composer && s.note) composer = h("div", { class: "app-pane-note" }, h("p", {}, icon("lock"), s.note));
  const el = h("div", { class: "app-pane-conversation" }, error, missing, gone && threadViews.size ? goneBanner(s) : null, gone ? null : live, messages, composer);
  el.reveal = reveal;
  if (!gone) followChat(chat, page.data.updatesCursor, apply, live, signal);
  // The newest messages show first, or the thread or message a link names.
  setTimeout(() => {
    messages.scrollTop = messages.scrollHeight;
    reveal();
  }, 0);
  return el;
}

// emptyState is what the pane shows while a subject has no conversation, or its conversation no threads yet: B's Empty
// state, naming the subject, with what would start one.
export const emptyState = (s) => h("div", { class: "empty app-pane-empty" }, h("div", { class: "empty-icon" }, icon("sparkles")),
  h("h2", { class: "empty-title" }, s.chat && s.title ? ["There's no conversation " + (s.asks ? "with " : "about "), h(s.code ? "code" : "span", {}, s.title), " yet"]
    : "There's no conversation here yet"),
  h("p", { class: "empty-description" }, s.chat ? s.none : "The Console's own pages have none; every page of an organization has one."));

// goneState is what the pane shows of an archived branch's conversation that had no threads, on the pages that name the
// branch by its name; goneBanner tops one that had: the branch isn't live, and its conversation shows as it was, to be
// read. The archived branch's own page carries it on.
const goneState = (s) => h("div", { class: "empty app-pane-empty" }, h("div", { class: "empty-icon" }, icon("circle-x")),
  h("h2", { class: "empty-title" }, "This branch was archived"), h("p", { class: "empty-description" }, h("code", {}, s.title), " was archived. Its conversation carries on from its page, under the archived branches."));
const goneBanner = (s) => h("div", { class: "banner app-pane-live", role: "status" }, icon("info"),
  h("div", { class: "banner-text" }, h("p", {}, h("code", {}, s.title), " was archived. Its conversation shows here as it was, and carries on from its page, under the archived branches.")));

// followChat applies a chat's updates after cursor after as they come, until signal stops it (the pane stops it when it
// closes, shows another conversation or a card replaces the shell) or the chat is gone; its banner, live, says when it doesn't follow, and it tries again,
// waiting longer each time, when a read fails.
export async function followChat(chat, after, apply, live, signal) {
  let delay = 1000;
  while (!signal.aborted) {
    try {
      const d = await api("GET", chat + "/updates?" + new URLSearchParams({ updatesCursor: after, waitSeconds: 15 }), undefined, {}, signal);
      d.updates.forEach(apply);
      after = d.updatesCursor;
      delay = 1000;
      live.hidden = true;
    } catch (err) {
      if (signal.aborted) return;
      live.hidden = false;
      if (err.status === 404) return void (live.querySelector("p").textContent = "This conversation is gone.");
      live.querySelector("p").textContent = "Reconnecting…";
      await new Promise((resolve) => setTimeout(resolve, delay));
      delay = Math.min(delay * 2, 60000);
    }
  }
}
