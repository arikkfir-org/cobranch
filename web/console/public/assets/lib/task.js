// A task's own page (Agent · Task), at its agent's /<organization>/agents/<agent ID>/tasks/<number>
// (pages/org/agents.js): what it was asked and where it stands, what its agent did step by step, its facts, and what it
// spent against its agent's cap. While the task hasn't ended the page follows it through its transcript's stream, and
// Cancel task stops it for its assigner and for a viewer holding org.principals.manage.

import { api } from "./api.js";
import { activeTask, agentPage, card, dollars, emptyState, fact, micros, quiet, stateBadge } from "./agent.js";
import { messageBody } from "./chat.js";
import { copyBranchName } from "./code.js";
import { ask } from "./dialog.js";
import { h } from "./dom.js";
import { ago, cantStart, cantStartText, capitalized, commitLink, plural, separated, whenExactly } from "./format.js";
import { banner } from "./forms.js";
import { icon } from "./icons.js";
import { drawInPlace, newEntries } from "./livetranscript.js";
import { principal } from "./principal.js";
import { repoLinks } from "./repository.js";
import { go } from "./router.js";
import { base, follows, me } from "./state.js";
import { followStream } from "./stream.js";

// mayCancel is whether the viewer may cancel t: its assigner may, and so may whoever manages the organization's
// principals, while it hasn't ended.
const mayCancel = (t, can) => activeTask(t) && ((t.assignedBy && t.assignedBy.id === me.id) || can("org.principals.manage"));
// kindOf is what t is for, as its facts name it.
const kindOf = (t) => t.private ? "Private conversation" : { assigned: "Assigned", chat: "Chat", issue_chat: "Issue chat", job: "Job run" }[t.kind] || capitalized(t.kind);
// origins are where a task the agent was asked for in a conversation came from, as the page's header says it.
const origins = { chat: "from a chat", issue_chat: "from an issue's chat" };
// originOf is where t came from, as the page's header says it: a conversation, or the run of a job, which assigned it.
const originOf = (t) => t.private ? "from a private conversation"
  : t.kind === "job" && t.run ? ["for run #" + t.run, t.assignedBy ? [" of ", assigner(t)] : null] : origins[t.kind];
// assigner is who assigned t (Principal): a person, an agent, or for a job's run its job.
const assigner = (t) => principal(t.assignedBy, { machine: t.kind === "job" });
// runOf is the address of the run whose task t is, or nothing for a task no run started.
const runOf = (org, t) => t.kind === "job" && t.run && t.repositorySlug ? repoLinks(org, { slug: t.repositorySlug }).run(t.run) : null;
// ends are what the header says a task that ended did.
const ends = { succeeded: "finished", failed: "failed", cancelled: "cancelled" };
// whenOf is when t started, or was queued, and by whom, then when it ended.
const whenOf = (t) => [[t.startedAt ? "started " + ago(t.startedAt) : "queued " + ago(t.createdAt), t.assignedBy ? [" by ", assigner(t)] : null],
  t.endedAt ? (ends[t.state] || "ended") + " " + ago(t.endedAt) : ""];
// waitsOf is what t's pod waits for, said in its header until it is stalled, which its banner says.
const waitsOf = (t) => t.startProblem && !cantStart(t) ? t.startProblem.reason : "";
// badge is t's state (Badge/Quiet); a task's page says a task that succeeded finished.
const badge = (t) => t.state === "succeeded" ? quiet("Finished", "success") : stateBadge(t.state);
// turnsOf is how many turns t's model took, as the page says it: the turn it is on while t runs, how many once it ended.
const turnsOf = (t, turns) => turns === null ? "" : activeTask(t) ? "turn " + turns : plural(turns, "turn");

// showTask draws task number of the agent whose ID is agentID: its header, an outcome once it ended, its transcript,
// its facts and its spend. It follows the task until it ends or the viewer leaves the page: the page draws again each
// time the task changes, and the transcript adds each new step in place. Another agent's task number sends the viewer
// to that agent's page of it; a task the viewer may not see, another's private one among them, is none.
export async function showTask(org, main, can, agentID, number) {
  const path = "/orgs/" + org.slug + "/tasks/" + encodeURIComponent(number);
  let t;
  try {
    t = await api("GET", path);
  } catch (err) {
    if (err.status !== 404 && err.status !== 400) throw err;
    api("GET", "/orgs/" + org.slug + "/agents/" + encodeURIComponent(agentID)).then((a) => named(org, a.id, a.name), () => {});
    return main.replaceChildren(emptyState("sparkles", "No such task", "There is no task #" + number + " in " + org.name + ", or you may not see it."));
  }
  if (t.agent.id !== agentID) return go("/" + org.slug + "/agents/" + t.agent.id + "/tasks/" + t.number, true);
  named(org, t.agent.id, t.agent.displayName, "#" + t.number + " " + t.title);
  const transcript = transcriptCard(t, org);
  const head = h("div", { class: "task-head" });
  const side = h("div", { class: "agent-column" });
  const draw = () => {
    head.replaceChildren(taskHeader(org, t, can, transcript.turns(), cancel), outcome(t));
    side.replaceChildren(factsCard(org, t), spendCard(t, transcript.turns(), transcript.calls()));
    transcript.redraw(t);
  };
  const cancel = () => ask("Cancel #" + t.number + "?", t.agent.displayName + " stops where it is. What it pushed stays on its branch.", "Cancel task", async () => {
    t = await api("POST", path + "/cancel", undefined, { "If-Match": `"${t.version}"` });
    draw();
  });
  main.replaceChildren(head, h("div", { class: "agent-columns" }, h("div", { class: "agent-column" }, transcript.el), side));
  draw();
  await transcript.read(path);
  draw();
  // The viewer may have left the page while it read the transcript.
  if (!activeTask(t) || !head.isConnected) return;
  const stop = new AbortController();
  follows(stop, "own");
  transcript.follow(path, (task) => { t = task; draw(); }, stop.signal)
    .catch(() => {}); // the API refused the stream for good, as for a task the viewer may no longer see: the page stays as it was
}

// named shows the agent in the breadcrumbs by its name, linked to its page, and, once the task is read, its number and
// title in the window's title.
function named(org, id, name, title) {
  const crumb = document.querySelector(".app-crumbs li:nth-last-child(2) a");
  if (crumb) { crumb.textContent = name; crumb.href = agentPage(org, id); }
  if (title) document.title = title + " · Cobranch";
}

// taskHeader is the top of t's page: its number, title and state, whose it is, where it came from, where it works,
// when and by whom, what its pod waits for, and, once it started, how many turns its model took; then Open run for a job's run, or Open branch,
// and, for a viewer who may, Cancel task. A job's run works at its commit, which the header names and links.
function taskHeader(org, t, can, turns, cancel) {
  const where = t.repositorySlug && ["on ", placeParts(repoLinks(org, { slug: t.repositorySlug }), t, " ")];
  const facts = separated([principal(t.agent, { agent: true, org }), originOf(t), where, ...whenOf(t), waitsOf(t), t.startedAt ? turnsOf(t, turns) : ""]);
  const run = runOf(org, t);
  const branch = run ? h("a", { class: "btn", href: run, "data-nav": "" }, icon("bot"), "Open run")
    : t.repositorySlug && t.branch
      ? h("a", { class: "btn", href: repoLinks(org, { slug: t.repositorySlug }).branchPage(t.branch), "data-nav": "" }, icon("git-branch"), "Open branch") : "";
  return h("header", { class: "page-header agent-header" },
    h("div", { class: "page-header-text" },
      h("div", { class: "app-page-heading-title" }, h("span", { class: "task-number" }, "#" + t.number),
        h("h1", { class: "page-header-title" }, t.title), badge(t)),
      h("p", { class: "page-header-description task-meta" }, facts)),
    h("div", { class: "page-header-actions" }, branch,
      mayCancel(t, can) ? h("button", { class: "btn btn-danger", type: "button", onclick: cancel }, icon("x"), "Cancel task") : ""));
}

// outcome is how t ended, that its pod can't start, or that it waits for an answer, as a Banner in its tone; nothing
// while it is queued or runs.
function outcome(t) {
  if (cantStart(t)) return banner("warning", null, cantStartText(t.startProblem));
  if (t.state === "succeeded") return banner("success", "Finished", t.summaryHTML ? rendered(t.summaryHTML) : t.summary);
  if (t.state === "failed") return banner("danger", "Failed", t.reason && capitalized(t.reason));
  // The Console's Cancel task gives no reason of its own, which the API records as "Cancelled".
  const why = t.reason && t.reason.toLowerCase() !== "cancelled" ? capitalized(t.reason) : "";
  if (t.state === "cancelled") return banner("info", ["Cancelled", t.cancelledBy ? [" by ", principal(t.cancelledBy)] : null], why);
  if (t.state === "waiting") return banner("warning", "Waiting for an answer", "It asked in its thread and carries on once someone answers.");
  return "";
}

// factsCard is what t is (Task): its agent and kind, the run whose task it is, the branch it works on, or its
// repository when it works on neither, who assigned it, and when it started, or was queued.
// Copy branch name follows the branch.
function factsCard(org, t) {
  const moment = (at) => h("span", { title: whenExactly(at) }, ago(at));
  const links = t.repositorySlug ? repoLinks(org, { slug: t.repositorySlug }) : null;
  const rows = [fact("Agent", principal(t.agent, { agent: true, org })), fact("Kind", kindOf(t))];
  const run = runOf(org, t);
  if (run) rows.push(fact("Run", h("a", { href: run, "data-nav": "" }, (t.assignedBy ? t.assignedBy.displayName + " " : "") + "#" + t.run), true));
  else if (links && t.branch) rows.push(fact("Branch", [h("a", { href: links.branchPage(t.branch), "data-nav": "", title: t.repositorySlug + " " + t.branch }, t.branch), copyBranchName(t.branch)], true));
  else if (links) rows.push(fact("Repository", h("a", { href: base + org.slug + "/" + t.repositorySlug, "data-nav": "" }, t.repositorySlug), true));
  rows.push(fact("Assigned by", t.assignedBy ? assigner(t) : "Someone since gone"));
  rows.push(t.startedAt ? fact("Started", moment(t.startedAt)) : fact("Queued", moment(t.createdAt)));
  return card("Task", "", h("div", { class: "agent-facts" }, rows));
}

// spendCard is what t spent (Spend): against its agent's cap on a Meter, warning from 80% of it and danger once
// reached, which fails the task; then the tokens its model read, those of them it read from and wrote to its provider's
// cache, and those it wrote, and the tools it called and the turns it took, which only its transcript's readers know.
function spendCard(t, turns, calls) {
  const spentMicros = micros(t.spentUSD);
  const cap = t.cap ? micros(t.cap) : 0;
  const share = cap ? spentMicros / cap : 0;
  const tone = !cap ? "" : share >= 1 ? " meter-danger" : share >= 0.8 ? " meter-warning" : "";
  const row = (key, value) => h("div", { class: "task-spend-row" }, h("dt", {}, key), h("dd", {}, value));
  const count = (n) => n === null ? "–" : n.toLocaleString("en-US");
  return card("Spend", "",
    h("div", { class: "task-spend meter" + tone }, h("div", { class: "meter-head" }, h("span", { class: "meter-label" }, "Spend"),
      h("span", { class: "meter-value" }, cap ? dollars(t.spentUSD) + " of " + dollars(t.cap) : dollars(t.spentUSD) + " · no cap")),
    cap ? h("span", { class: "meter-track", title: Math.round(share * 100) + "% of its cap" }, h("span", { class: "meter-bar", style: "width: " + Math.min(100, share * 100).toFixed(1) + "%" })) : ""),
    h("dl", { class: "task-spend-facts" }, row("Input tokens", count(t.inputTokens)), row("Read from the cache", count(t.cacheReadTokens)),
      row("Written to the cache", count(t.cacheWriteTokens)), row("Output tokens", count(t.outputTokens)),
      row("Tool calls", count(calls)), row("Turns", count(turns))));
}

// transcriptCard is t's transcript (Transcript): its steps, read a page at a time from the API and then from its
// stream while t works, how many turns it took and what it spent, and Follow while t hasn't ended, which keeps the
// newest step in view. Its assigner, org.principals.manage and its repository's readers read it; anyone else sees a
// note that says so. A step that names the commit t works at links its page in t's repository of org.
export function transcriptCard(t, org) {
  const at = org && t.repositorySlug ? repoLinks(org, { slug: t.repositorySlug }) : null;
  const entries = [];
  const opened = new Set();
  const drawn = new Map();
  let task = t;
  let readable = null;
  let following = false;
  const list = h("ol", { class: "task-steps" });
  const meta = h("span", { class: "card-meta" });
  const toggle = h("button", { class: "btn btn-ghost btn-sm", type: "button", "aria-pressed": "false", onclick: () => {
    following = !following;
    toggle.setAttribute("aria-pressed", String(following));
    toggle.className = "btn btn-sm" + (following ? "" : " btn-ghost");
    toggle.replaceChildren(...(following ? [icon("check"), "Following"] : ["Follow"]));
    if (following) newest();
  } }, "Follow");
  const body = h("div", { class: "task-transcript" }, list);
  const el = h("section", { class: "card" }, h("header", { class: "card-header" }, h("h2", { class: "card-title" }, "Transcript"), meta, toggle), body);
  const newest = () => { if (list.lastElementChild) list.lastElementChild.scrollIntoView({ block: "end" }); };
  const turns = () => readable ? entries.filter((e) => e.kind === "turn").length : null;
  const calls = () => readable ? entries.reduce((n, e) => n + (e.kind === "turn" && Array.isArray(e.body.calls) ? e.body.calls.length : 0), 0) : null;
  // redraw draws the card again for task now. Its steps keep their items, and only those new or changed draw.
  const redraw = (now) => {
    task = now;
    const spend = task.cap ? dollars(task.spentUSD) + " of " + dollars(task.cap) : dollars(task.spentUSD);
    meta.textContent = readable ? [turnsOf(task, turns()), spend].join(" · ") : "";
    toggle.hidden = !activeTask(task) || !readable;
    if (readable === false) return body.replaceChildren(emptyState("eye", "Not yours to read", "Its assigner, the organization's admins and whoever reads its repository read its transcript."));
    if (readable && !entries.length) {
      return body.replaceChildren(activeTask(task) ? emptyState("clock", "Nothing yet", "The agent records each step here as it works.")
        : emptyState("clock", "Nothing recorded", "It ended before " + task.agent.displayName + " recorded a step."));
    }
    drawInPlace(list, drawn, steps(entries, task).map((s) => ({ ...s, look: stepLook(s, task) })), (s) => stepItem(s, task, opened, at));
    if (body.firstChild !== list) body.replaceChildren(list);
    if (following) newest();
  };
  // readEntries appends the entries after the last one read, a page at a time, and answers whether there were any; once the
  // API refuses the viewer them, it reads no more.
  const readEntries = async (path) => {
    if (readable === false) return false;
    let more = false;
    for (;;) {
      let page;
      try {
        page = await api("GET", path + "/transcript?" + new URLSearchParams({ after: entries.length ? entries[entries.length - 1].seq : 0, limit: 500 }));
      } catch (err) {
        if (err.status !== 403) throw err;
        readable = false;
        return false;
      }
      readable = true;
      entries.push(...page.entries);
      more = more || page.entries.length > 0;
      if (page.entries.length < 500) return more;
    }
  };
  // follow follows the task through its transcript's stream (lib/stream.js) until the task ends. The stream starts
  // after the last entry read, and each time it opens again, after the last entry it sent. follow keeps each entries
  // event's new entries. It calls onChange with the task each time the task or its transcript changes: the page then
  // draws again, and the card with it, which adds the new steps in place. It answers once the task ended or signal
  // aborts, and rejects when the API refuses the stream for good.
  const follow = (path, onChange, signal) => followStream(path + "/transcript-stream", (kind, data) => {
    if (kind !== "entries") {
      onChange(data);
      return kind === "end";
    }
    // Only a viewer who reads the transcript gets its entries.
    readable = true;
    const added = newEntries(entries, data.entries);
    entries.push(...added);
    if (added.length) onChange(task);
    return false;
  }, signal, entries.length ? String(entries[entries.length - 1].seq) : null);
  return { el, read: readEntries, redraw, follow, turns, calls };
}

// steps are a transcript's entries as its page shows them: what the task was given, each move of its state, what the
// model said, and each tool it called, with what the call answered once it did. Each step's key names it among them by
// its entry's number: a turn's text, and each of its calls by its place in the turn.
function steps(entries, t) {
  const out = [];
  const calls = new Map();
  let inputs = 0;
  for (const e of entries) {
    const b = e.body || {};
    if (e.kind === "result" && calls.has(b.callId)) {
      calls.get(b.callId).result = b;
    } else if (e.kind === "turn") {
      if (typeof b.text === "string" && b.text.trim()) out.push({ key: e.seq + " say", at: e.createdAt, kind: "say", text: b.text, html: e.html });
      (Array.isArray(b.calls) ? b.calls : []).forEach((c, place) => {
        const s = { key: e.seq + " call " + place, at: e.createdAt, kind: "call", call: c, seq: e.seq };
        calls.set(c.id, s);
        out.push(s);
      });
    } else {
      out.push({ key: String(e.seq), at: e.createdAt, kind: e.kind, body: b, html: e.html, first: e.kind === "input" && b.by !== "harness" && inputs++ === 0, seq: e.seq });
    }
  }
  return out.map((s) => ({ ...s, offset: offset(s.at, t.startedAt || t.createdAt) }));
}

// offset is how long after its task started a step came, in minutes and seconds: 0:02, 12:40, 75:10.
function offset(at, from) {
  const s = Math.max(0, Math.floor((new Date(at) - new Date(from)) / 1000));
  return Math.floor(s / 60) + ":" + String(s % 60).padStart(2, "0");
}

// rendered is Markdown's rendered HTML as the page's elements, drawn as a chat message's body is.
const rendered = (html) => h("div", { class: "chat-message-body" }, messageBody(html));

// stepItem draws a step of the transcript (Turn): when it came, its icon, who or what it was with a note, and its text,
// what it says in Markdown rendered; a tool's call opens to what it answered, and stays open, by its call's ID, while
// the page draws again.
function stepItem(s, t, opened, at) {
  const [glyph, tone, name, note, text, code] = stepParts(s, t, at);
  const said = s.html ? h("div", { class: "task-step-body task-step-markdown chat-message-body" }, messageBody(s.html)) : "";
  const row = (tag, attrs) => h(tag, { class: "task-step", ...attrs },
    h("span", { class: "task-step-time", title: whenExactly(s.at) }, s.offset),
    h("span", { class: "task-step-icon tone-" + tone }, icon(glyph)),
    h("span", { class: "task-step-text" },
      h("span", { class: "task-step-head" }, h("span", { class: "task-step-name" }, name), note ? h("span", { class: "task-step-note" + (s.result && s.result.error ? " tone-danger" : "") }, note) : ""),
      text ? h("span", { class: code ? "task-step-code" : "task-step-body" }, text) : "", said));
  if (s.kind !== "call" || !s.result) return h("li", {}, row("div", {}));
  const id = s.call.id || String(s.seq);
  const output = h("div", { class: "task-step-more" }, h("pre", { class: "task-step-output" }, s.result.text || "No output."),
    s.result.cut ? h("span", { class: "task-step-cut" }, "Cut to its first 64 KiB, of " + Number(s.result.size).toLocaleString("en-US") + " bytes.") : "");
  return h("li", {}, h("details", { open: opened.has(id) || null, ontoggle: (e) => { if (e.currentTarget.open) opened.add(id); else opened.delete(id); } },
    row("summary", {}), output));
}

// stateWords are what a state entry says its task did: started, or went on after an answer, waited, finished or failed.
const stateWords = { running: ["clock", "neutral", "Started"], waiting: ["circle-pause", "warning", "Waiting for an answer"],
  succeeded: ["circle-check", "success", "Finished"], failed: ["circle-x", "danger", "Failed"] };

// stepParts are what step s shows: its icon and the icon's tone, its name and note, and its text, in code type when code;
// no text where the step's rendered Markdown says it all, and only the move of a state entry whose summary it renders.
// A state entry's commit links its page through at.
function stepParts(s, t, at) {
  const b = s.body;
  const plain = (text) => s.html ? "" : text;
  if (s.kind === "say") return ["sparkles", "ai", principal(t.agent, { agent: true }), "", plain(s.text)];
  if (s.kind === "call") return ["command", "neutral", String(s.call.name || "?"), callNote(s, t), firstText(s.call.arguments), true];
  if (s.kind === "input" && b.by === "harness") return ["info", "neutral", "Cobranch", "told it", plain(b.text)];
  if (s.kind === "input") return s.first ? ["user", "neutral", t.assignedBy ? assigner(t) : "Its assigner", "assigned", plain(b.text)]
    : ["message-square", "neutral", "Its thread", "answered", plain(b.text)];
  if (s.kind === "state") {
    const [glyph, tone, word] = stateWords[b.state] || ["info", "neutral", capitalized(String(b.state))];
    const where = b.state === "running" && t.repositorySlug ? [" on ", placeParts(at, t, " · ")] : "";
    const summary = s.html ? "" : b.summary || (b.reason && capitalized(b.reason));
    return [glyph, tone, "Task", "", [word, where, s.html ? ":" : summary ? ": " + summary : ""]];
  }
  return ["info", "neutral", capitalized(s.kind), "", typeof b.text === "string" ? b.text : JSON.stringify(b)];
}

// placeOf is where t works, as a step that says it started names it: its repository at its commit for a job's run,
// else its repository and branch.
const placeOf = (t) => t.kind === "job" && t.sha ? t.repositorySlug + " at " + t.sha.slice(0, 7) : [t.repositorySlug, t.branch].filter(Boolean).join(" · ");
// placeParts is where t works, as placeOf says it, in parts: the commit links its page through at. between joins the
// repository and the branch.
const placeParts = (at, t, between) => t.kind === "job" && t.sha ? [t.repositorySlug + " at ", commitLink(at, t.sha)]
  : [t.repositorySlug, t.branch].filter(Boolean).join(between);

// stepLook is what step s's item shows that can change once it is drawn, as text: when it came, which moves once its
// task starts; how a tool's call went, which changes once it answers or its task ends; and where its task works, which
// a step that says it started names.
const stepLook = (s, t) => [s.offset, s.kind === "call" ? callNote(s, t) : "", s.kind === "state" ? placeOf(t) : ""].join("\n");

// callNote says how a tool's call went: running while its task waits on it, failed, how many lines it answered, or
// that its output was cut.
function callNote(s, t) {
  const r = s.result;
  if (!r) return activeTask(t) ? "running" : "no answer";
  if (r.error) return "failed";
  const lines = r.text ? r.text.split("\n").length : 0;
  return (lines ? plural(lines, "line") : "no output") + (r.cut ? " · cut" : "");
}

// firstText is a call's first argument that is text, shortened to 160 characters, as its step's line shows it.
function firstText(args) {
  const first = args && typeof args === "object" ? Object.values(args).find((v) => typeof v === "string") : null;
  return first && first.length > 160 ? first.slice(0, 160) + "…" : first || "";
}
