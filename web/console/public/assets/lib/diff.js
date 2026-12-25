// A diff, as the Commit and Branch screens draw it: a line counting the files and lines it changes beside the Unified
// and Split switch, then a card of each file's change (Diff card), its hunks' lines in one column, or the old beside
// the new, with more of the unchanged lines around them, or the whole file, on its viewer's request. A branch's lists
// its files first, in a card its viewer can collapse, and draws its chat's threads under the lines they are on, and its viewer's Viewed marks, which
// fold the files they hold, with how many files they marked, and shows all of them, those not viewed or those with unresolved comments. A commit's lets its viewer collapse each file, and keeps which in this browser. A Markdown
// file's card shows its lines (Source) or the document rendered, with what changed marked on it (Preview).

import { api } from "./api.js";
import { linkedMessage } from "./chat.js";
import { keptChoice, keptText } from "./choice.js";
import { copyIcon } from "./code.js";
import { fileGaps, fileLines, gapControls, hiddenLines, rowShows, showLines, shownLines, sizeEnd, step } from "./context.js";
import { lineThreads } from "./diffthreads.js";
import { h } from "./dom.js";
import { draftCard, draftForm } from "./drafts.js";
import { lineChanges } from "./inlinechanges.js";
import { plural } from "./format.js";
import { banner, checkbox } from "./forms.js";
import { icon } from "./icons.js";
import { renderedFrame } from "./markdown.js";
import { chosenView, commentsNote, draftsOn, hasFolds, markStyle, previewable, previewURL, sidesOf, sideStyle, splitSides } from "./mdview.js";
import { popover } from "./menu.js";
import { foldReadingOn } from "./readon.js";
import { resizeHandle } from "./resizehandle.js";
import { chosenWhitespace, whitespaceURL } from "./whitespace.js";

// layoutKey is where this browser keeps how its viewer last read a diff, split or unified, on every page.
const layoutKey = "cobranch.diff.layout";
const savedLayout = () => {
  try {
    return localStorage.getItem(layoutKey) === "split" ? "split" : "unified";
  } catch {
    return "unified";
  }
};

// shownFilesKey is where this browser keeps which files of a branch's diff its viewer shows, on every branch: "all",
// "not-viewed" or "with-comments".
const shownFilesKey = "cobranch.diff.shown";

// filesFoldKey is where this browser keeps whether its viewer collapsed the Files card of a branch's diff, on every
// branch: "collapsed" while they did.
const filesFoldKey = "cobranch.diff.files";

// filesWidthKey is where this browser keeps how wide its viewer made the Files card beside a branch's diff, on every
// branch, in pixels: "" while they left it as it was.
const filesWidthKey = "cobranch.diff.files-width";

// The Files card beside a diff is at least filesMinWidth pixels wide, and takes at most filesMaxShare of the diff's
// width (diff.css bounds it so too, for a window that changes).
const filesMinWidth = 200, filesMaxShare = 0.6;

// longFile is how many lines of a file's change show at once: a longer one waits for its viewer to ask.
const longFile = 500;

// diffView reads the diff at url and answers what shows it: its counts, the layout switch and its files' cards, or
// why it couldn't be read. With drafting, a reviewer drafts comments on its lines. With chat, a branch's conversation
// ({ chat, post, moderate } as its subject has them), a card lists its files first, and the conversation's
// threads show under the lines they are on, or at the top of their files. With viewed, the URL of a signed-in viewer's Viewed marks on the branch,
// each file's card has Viewed, which marks it and folds it, and the counts show how many files are marked. With chat, a
// switcher picks which files show. With missing, a diff the API answers 404 for shows what
// missing answers in place of the failure. With folds, the files its viewer collapsed (lib/folds.js foldedFiles), each
// file's card has Collapse, which folds it to its header, or expands it, and keeps which in folds. Hide whitespace,
// beside the layout switch, reads the diff again without changes of whitespace alone, or with them, and keeps which.
export async function diffView(url, at, drafting, chat, viewed, missing, folds) {
  const parts = h("div", { class: "diff-parts" });
  const choice = chosenWhitespace();
  const whitespace = { get ignored() { return choice.ignored(); }, set: (on) => { choice.set(on); return draw(); } };
  const draw = async () => parts.replaceChildren(...(await diffParts(whitespaceURL(url, choice.ignored()), at, drafting, chat, viewed, missing, folds,
    whitespace)).filter(Boolean));
  await draw();
  return [parts];
}

// diffParts are what diffView shows of the diff at url, as it reads it: its counts, Hide whitespace, which
// whitespace ({ ignored, set(on) }) holds, the layout switch and its files' cards, or why it couldn't be read.
async function diffParts(url, at, drafting, chat, viewed, missing, folds, whitespace) {
  let d, threads, marks;
  try {
    // Threads or marks that can't be read leave the diff without them, and say so.
    [d, threads, marks] = await Promise.all([api("GET", url), chat ? lineThreads(chat, drafting).catch((err) => ({ failed: err })) : null,
      viewed ? viewedMarks(viewed).catch((err) => ({ failed: err })) : null]);
  } catch (err) {
    if (missing && err.status === 404) return missing();
    // A diff that hides whitespace and can't be read keeps Hide whitespace, to show it with whitespace again.
    return [banner("warning", null, err.code === "git.unavailable" ? "This installation runs no Git server, so its changes can't be shown."
      : "The changes couldn't be read: " + err.message),
    whitespace.ignored ? h("div", { class: "diff-stats" }, h("span", { class: "spacer" }), whitespaceBox(whitespace)) : null];
  }
  let layout = savedLayout();
  const cards = h("div", { class: "diff-cards" });
  const unread = threads && threads.failed ? banner("warning", null, "The branch's threads on these lines couldn't be read: " + threads.failed.message) : null;
  if (unread) threads = null;
  if (threads) threads.follow(cards);
  const unmarked = marks && marks.failed ? banner("warning", null, "Your Viewed marks couldn't be read: " + marks.failed.message) : null;
  if (unmarked) marks = null;
  // Why a mark didn't change, once one didn't.
  const problem = h("div", { hidden: true });
  if (marks) {
    marks.fails((err) => { problem.replaceChildren(banner("warning", null, "The Viewed mark couldn't change: " + err.message)); problem.hidden = false; });
    marks.listen(() => { problem.hidden = true; });
  }
  // How far each file's gaps show, kept while the layout changes: the n-th file's under n.
  const repo = url.split("/").slice(0, 5).join("/");
  const expansions = new Map();
  const expansionOf = (f, i) => {
    if (!expansions.has(i)) expansions.set(i, expansion(f, repo, d.head));
    return expansions.get(i);
  };
  // The view its viewer last chose for Markdown files, and each such file's rendered change, read once it first shows.
  const view = chosenView(), previews = new Map();
  const previewFor = (f, i) => {
    if (!previewable(f)) return null;
    if (!previews.has(i)) previews.set(i, { view, rendered: null, read() { return this.rendered ??= api("GET", previewURL(repo, d, f)).catch((err) => { this.rendered = null; throw err; }); } });
    return previews.get(i);
  };
  const draw = () => {
    // The file that a message's link showed stays shown, folded or not as it was.
    const linked = [...cards.children].findIndex((c) => c.classList.contains("diff-card-linked"));
    const folded = linked >= 0 && cards.children[linked].classList.contains("diff-card-viewed");
    cards.replaceChildren(...d.files.map((f, i) => diffCard(f, i, at, d, drafting, threads, layout, marks, folds,
      f.hunks.length ? expansionOf(f, i) : null, previewFor(f, i))));
    if (linked < 0) return;
    cards.children[linked].classList.add("diff-card-linked");
    cards.children[linked].classList.toggle("diff-card-viewed", folded);
  };
  const drawAgain = () => { draw(); if (shown) shown.paint(); };
  const choose = (to) => () => {
    layout = to;
    try {
      localStorage.setItem(layoutKey, to);
    } catch {}
    for (const b of switcher.children) b.setAttribute("aria-pressed", String(b.value === to));
    drawAgain();
  };
  const switcher = h("div", { class: "segmented diff-layout", role: "group", "aria-label": "Layout" },
    [["unified", "Unified"], ["split", "Split"]].map(([value, label]) => h("button", { type: "button", value, "aria-pressed": String(layout === value), onclick: choose(value) }, label)));
  const files = d.files.length + d.filesLeftOut;
  const list = chat && d.files.length ? filesCard(d, cards, marks, threads) : null;
  const progress = marks && d.files.length ? viewedProgress(d.files, marks) : null;
  const shown = list && (marks || threads) ? shownFiles(d.files, marks, threads, cards, list) : null;
  // With Viewed marks, the stats row stays pinned under the top bar, its Viewed meter along its bottom (diff.css).
  const stats = h("div", { class: progress ? "diff-stats diff-stats-pinned" : "diff-stats" },
    h("span", { class: "diff-stats-files" }, files ? plural(files, "file") + " changed" : "No files changed"),
    files ? [h("span", { class: "diff-added" }, "+" + d.additions), h("span", { class: "diff-removed" }, "−" + d.deletions)] : null,
    progress ? progress.count : null,
    h("div", { class: "diff-stats-controls" }, shown ? shown.switcher : null, d.files.length || whitespace.ignored ? whitespaceBox(whitespace) : null, d.files.length ? switcher : null),
    progress ? progress.meter : null);
  if (progress) keepPinnedHeight(stats);
  drawAgain();
  if (threads) revealLinked(threads);
  // With room, the Files card sits left of the cards and scrolls on its own (diff.css); without, it stands above them.
  const body = list ? besideFiles(list, cards) : d.files.length ? cards : null;
  return [stats, unread, unmarked, problem, shown ? shown.note : null, body,
    d.filesLeftOut ? h("p", { class: "diff-left-out" }, plural(d.filesLeftOut, "more file") + " changed past the 3,000 a diff shows.") : null];
}

// revealedAt is the address whose message a diff last brought into view: the page drawn again leaves the viewer where
// they scrolled since.
let revealedAt = "";

// revealLinked brings the message the page's address names into view, when threads (lib/diffthreads.js) hold it, once
// the page shows the diff: it unfolds the file's card, which Viewed folds or the shown files leave out, and shows a Markdown
// file's lines in place of its Preview. Until then each frame looks again, for up to two seconds.
function revealLinked(threads, frames = 120) {
  if (!linkedMessage() || revealedAt === location.href || !threads.linked()) return;
  requestAnimationFrame(() => {
    const el = threads.linked();
    if (!el || !el.isConnected) {
      if (frames) revealLinked(threads, frames - 1);
      return;
    }
    revealedAt = location.href;
    const card = el.closest(".diff-card");
    card.classList.remove("diff-card-viewed");
    card.classList.add("diff-card-linked");
    if (card.querySelector(".diff-source")?.hidden) card.querySelector(".diff-view").show("source");
    el.scrollIntoView({ block: "center" });
  });
}

// whitespaceBox is Hide whitespace, checked while whitespace.ignored: checking it, or clearing it, reads the diff again
// (whitespace.set), the box held until it has.
function whitespaceBox(whitespace) {
  const box = h("input", { type: "checkbox", checked: whitespace.ignored, onchange: () => {
    box.disabled = true;
    whitespace.set(box.checked);
  } });
  return checkbox(box, "Hide whitespace");
}

// viewedProgress shows how far a signed-in viewer has read a diff's files, as marks keeps their Viewed marks. It answers
// two parts. count is "Viewed X / Y": the files they marked, out of the files the diff shows. meter is the same share
// as a bar, which count already says to assistive technology. Each part redraws as a mark changes.
function viewedProgress(files, marks) {
  const count = h("span", { class: "diff-stats-viewed" });
  const bar = h("span", { class: "meter-bar" });
  const meter = h("span", { class: "meter-share meter-success diff-stats-meter", "aria-hidden": "true" }, bar);
  const paint = () => {
    const viewed = files.filter((f) => marks.has(f)).length;
    count.replaceChildren("Viewed " + viewed + " / " + files.length);
    bar.style.width = (viewed / files.length * 100).toFixed(1) + "%";
  };
  marks.listen(paint);
  paint();
  return { count, meter };
}

// keepPinnedHeight tells the parts of the diff that stick below its pinned stats row how tall the row is, as it wraps
// in a narrow window.
function keepPinnedHeight(stats) {
  new ResizeObserver(() => {
    if (stats.isConnected) stats.parentElement.style.setProperty("--diff-pinned-height", stats.getBoundingClientRect().height + "px");
  }).observe(stats);
}

// shownFiles picks which of a diff's files show, each its card in cards and its row in list, the Files card: all of
// them; with marks, those its viewer has not marked Viewed; with threads, those with unresolved comments. It answers
// three parts. switcher picks one of these, and this browser keeps the choice. note says why no file shows once the
// choice leaves out every file; list hides then. paint shows the choice again on cards drawn anew. A file comes and
// goes as its mark or its threads change.
function shownFiles(files, marks, threads, cards, list) {
  const options = [["all", "All"], marks ? ["not-viewed", "Not viewed"] : null, threads ? ["with-comments", "With comments"] : null].filter(Boolean);
  const kept = keptText(shownFilesKey);
  const choice = () => options.some(([value]) => value === kept.value()) ? kept.value() : "all";
  const note = h("p", { class: "diff-left-out", hidden: true });
  const paint = () => {
    const chosen = choice();
    const commented = files.map((f) => !!threads && threads.tally(pathsOf(f)).open > 0);
    const leftOut = chosen === "not-viewed" ? files.every((f) => marks.has(f)) : chosen === "with-comments" && !commented.includes(true);
    options.forEach(([value], i) => switcher.children[i].setAttribute("aria-pressed", String(value === chosen)));
    for (const el of [cards, list]) {
      el.classList.toggle("diff-hide-viewed", chosen === "not-viewed");
      el.classList.toggle("diff-only-commented", chosen === "with-comments");
    }
    commented.forEach((on, i) => {
      list.rows[i].classList.toggle("diff-files-row-commented", on);
      showCommented(cards.children[i], on, chosen === "with-comments");
    });
    list.hidden = leftOut;
    note.hidden = !leftOut;
    note.replaceChildren(chosen === "not-viewed" ? "You viewed every file. Choose All to see them again." : "No file has unresolved comments. Choose All to see every file.");
  };
  const switcher = h("div", { class: "segmented diff-shown", role: "group", "aria-label": "Files shown" },
    options.map(([value, label]) => h("button", { type: "button", value, onclick: () => {
      kept.set(value);
      for (const card of cards.children) card.classList.remove("diff-card-linked");
      paint();
    } }, label)));
  if (marks) marks.listen(paint);
  if (threads) threads.listen("shown", paint);
  return { switcher, note, paint };
}

// showCommented marks card as a file with unresolved comments, or no longer one. A card that this hides, while only
// files with comments show, leaves its place to the next file, as one that Viewed hides does.
function showCommented(card, on, only) {
  const mark = (is) => card.classList.toggle("diff-card-commented", is);
  if (only && !on && card.classList.contains("diff-card-commented")) foldReadingOn(card, card.children[0], () => mark(false), () => mark(true));
  else mark(on);
}

// besideFiles is list, the Files card, and cards, the files' changes, which sit side by side where there is room
// (diff.css), with a handle between them that sets how wide list is. This browser keeps the width.
function besideFiles(list, cards) {
  const width = keptText(filesWidthKey);
  const show = (px) => body.style.setProperty("--diff-files-width", px ? px + "px" : "");
  const handle = resizeHandle("Width of Files", {
    range: () => ({ min: filesMinWidth, max: body.clientWidth * filesMaxShare, width: list.getBoundingClientRect().width }),
    resize: show, kept: (px) => width.set(String(px)), reset: () => { width.set(""); show(0); },
  });
  const body = h("div", { class: "diff-body" }, list, handle, cards);
  show(Number.parseInt(width.value(), 10));
  return body;
}

// expansion is how far the gaps of file f of a diff show (lib/context.js), and its text at the diff's head, read from
// repository repo (the API's path) once its viewer first asks for more: read() answers the text, as fileLines splits
// it, and sizes the gap after the last hunk; a file whose text the API doesn't answer rejects, and a read that failed
// is tried again.
function expansion(f, repo, head) {
  const ex = { gaps: fileGaps(f.hunks), file: null, reading: null };
  // A binary or cut-short file's text can't fill its gaps, so it shows its hunks alone.
  if (f.binary || f.truncated) for (const g of ex.gaps) g.size = 0;
  ex.read = () => ex.reading ??= api("GET", repo + "/blob?ref=" + encodeURIComponent(head) + "&path=" + encodeURIComponent(f.path)).then((b) => {
    if (b.binary || b.truncated || typeof b.text !== "string") throw new Error("it is too large to show here");
    ex.file = fileLines(b.text);
    sizeEnd(ex.gaps, ex.file.lines.length);
    return ex.file;
  }).catch((err) => {
    ex.reading = null;
    throw err;
  });
  return ex;
}

// pathOf is how a file's change names it: its path, after the one it had for a renamed file.
const pathOf = (f) => f.oldPath ? f.oldPath + " → " + f.path : f.path;

// viewedMarks reads a viewer's Viewed marks on a branch at url and answers what keeps them: has(f) tells whether the
// diff's file f is marked at the content it shows, so a file changed since its mark shows unviewed again; set(f, on)
// marks it there, or takes its mark off, then tells each of listen's listeners; fail(err) and fails(listener) say why
// a mark didn't change.
async function viewedMarks(url) {
  let files = (await api("GET", url)).files;
  const listeners = [], failures = [];
  return {
    has: (f) => !!files[f.path] && (files[f.path].object || "") === (f.object || ""),
    listen: (fn) => listeners.push(fn),
    fails: (fn) => failures.push(fn),
    fail: (err) => failures.forEach((fn) => fn(err)),
    async set(f, on) {
      // A file the branch deletes has no object: its mark holds none.
      const mark = on ? (f.object ? { object: f.object } : {}) : null;
      files = (await api("PATCH", url, { files: { [f.path]: mark } }, { "Content-Type": "application/merge-patch+json", "If-Match": "*" })).files;
      listeners.forEach((fn) => fn());
    },
  };
}

// filesCard is the card that lists a diff's files (Files), each with Copy path, what it adds and removes, and a link down to its
// change among cards, the n-th file's the n-th card; with marks, a file marked Viewed shows muted, with a check, and its
// row hides while the viewer shows the files not viewed. With threads, a file that holds review threads counts them.
// Clicking its header collapses the card to the header, or expands it again, and this browser keeps which. The card's
// rows hold the files' rows, in the diff's order.
function filesCard(d, cards, marks, threads) {
  const down = (i) => (e) => {
    e.preventDefault();
    const card = cards.children[i];
    if (card) card.scrollIntoView({ block: "start" });
  };
  const rows = d.files.map((f, i) => {
    const link = h("a", { class: "diff-files-path", href: "#file-" + (i + 1), title: pathOf(f), onclick: down(i) }, h("bdi", {}, pathOf(f)));
    const check = h("span", { class: "diff-files-viewed", role: "img", "aria-label": "Viewed", title: "Viewed", hidden: true }, icon("check"));
    const paint = () => {
      const on = !!marks && marks.has(f);
      link.classList.toggle("diff-files-path-viewed", on);
      check.hidden = !on;
      row.classList.toggle("diff-files-row-viewed", on);
    };
    const row = h("li", { class: "diff-files-row" }, icon("file-code"), link, copyPath(f), h("span", { class: "spacer" }),
      threads ? threadsBadge(f, threads, "files") : null, f.binary ? h("span", { class: "diff-files-binary" }, "binary") : [h("span", { class: "diff-added" }, "+" + f.additions), h("span", { class: "diff-removed" }, "−" + f.deletions)],
      check);
    paint();
    return { paint, el: row };
  });
  if (marks) marks.listen(() => rows.forEach((r) => r.paint()));
  const card = h("section", { class: "card diff-files", "aria-label": "Files" }, null,
    h("ul", { class: "diff-files-list", id: "diff-files-list" }, rows.map((r) => r.el)));
  card.prepend(filesHeader(card));
  card.rows = rows.map((r) => r.el);
  return card;
}

// filesHeader is the header of the Files card: a chevron and the card's title, which say whether card shows its list. A
// click anywhere on it collapses card to it, or expands card again, and keeps which in this browser. Its button lets the
// keyboard do the same.
// Beside the cards, the header shows the title and a side button instead (diff.css): Collapse files, which narrows card
// to a strip that holds Expand files alone. Both buttons flip the same choice. There, a click elsewhere on the header
// flips nothing.
function filesHeader(card) {
  const choice = keptChoice(filesFoldKey, "collapsed", "expanded");
  const toggle = h("button", { class: "diff-files-toggle", type: "button", "aria-controls": "diff-files-list" });
  const side = h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm diff-files-side", type: "button", "aria-controls": "diff-files-list" });
  const paint = () => {
    const folded = choice.on();
    card.classList.toggle("diff-files-folded", folded);
    toggle.setAttribute("aria-expanded", String(!folded));
    toggle.replaceChildren(icon(folded ? "chevron-right" : "chevron-down"), "Files");
    side.setAttribute("aria-expanded", String(!folded));
    side.setAttribute("aria-label", folded ? "Expand files" : "Collapse files");
    side.title = folded ? "Expand files" : "Collapse files";
    side.replaceChildren(icon(folded ? "panel-left-open" : "panel-left-close"));
  };
  paint();
  const flip = () => {
    choice.set(!choice.on());
    paint();
  };
  // Beside the cards only the side button flips it, so a click elsewhere on the header does nothing there.
  side.addEventListener("click", (e) => {
    e.stopPropagation();
    flip();
  });
  return h("div", { class: "card-header diff-files-header", onclick: () => {
    if (getComputedStyle(toggle).display !== "none") flip();
  } }, h("h2", { class: "card-title" }, toggle, h("span", { class: "diff-files-title" }, "Files")), side);
}

// pathsOf are the paths file f's threads name: its own, and for a renamed file its old one.
const pathsOf = (f) => f.oldPath ? [f.path, f.oldPath] : [f.path];

// threadsBadge counts the review threads on file f (Badge/Threads): open / resolved, after a speech bubble. It is
// amber while any is open, grey once all are resolved, and hidden while f holds none. It counts again as threads
// resolve or reopen. A renamed file counts the threads on its old path too. place names where the badge sits, the
// Files card or the file's own card, so a badge drawn again in its place takes over from the one before it.
function threadsBadge(f, threads, place) {
  const paths = pathsOf(f);
  const label = h("span", {});
  const badge = h("span", { role: "img" }, icon("message-square"), label);
  const paint = () => {
    const { open, resolved } = threads.tally(paths);
    badge.className = "badge-threads " + (open ? "tone-warning" : "tone-neutral");
    badge.hidden = !open && !resolved;
    label.replaceChildren(open + " / " + resolved);
    badge.title = plural(open, "open thread") + ", " + plural(resolved, "resolved thread");
    badge.setAttribute("aria-label", badge.title);
  };
  paint();
  threads.listen(place + "\n" + f.path, paint);
  return badge;
}

// viewedBox is a file's Viewed checkbox in its card's header, which folds card while the viewer has f marked Viewed in
// marks, and marks it, or takes the mark off, when they check it; a mark that doesn't change unfolds it again. Checked
// while header is pinned over the file's lines, it brings the next file to the top, to read on from its first line,
// and a mark that then doesn't change returns its viewer to where they were.
function viewedBox(f, card, header, marks) {
  const fold = (on) => card.classList.toggle("diff-card-viewed", on);
  const box = h("input", { type: "checkbox", checked: marks.has(f), "aria-label": "Viewed " + f.path, onchange: () => {
    const on = box.checked;
    box.disabled = true;
    // undo takes back what checking it, or clearing it, showed: its viewer folds the file and reads on, or unfolds it.
    const undo = on ? foldReadingOn(card, header, () => fold(true), () => fold(false)) : () => fold(true);
    if (!on) fold(false);
    marks.set(f, on).then(() => { box.disabled = false; }, (err) => {
      box.disabled = false;
      box.checked = !on;
      undo();
      marks.fail(err);
    });
  } });
  fold(box.checked);
  return checkbox(box, "Viewed");
}

// foldButton is a file's Collapse button, first in its card's header: chevron-down while card shows the file's change,
// chevron-right while it is folded to its header. Pressing it folds card, or expands it, and keeps which in folds.
function foldButton(f, card, folds) {
  const button = h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button" });
  const paint = () => {
    const folded = folds.has(f.path);
    card.classList.toggle("diff-card-folded", folded);
    button.setAttribute("aria-expanded", String(!folded));
    button.setAttribute("aria-label", (folded ? "Expand " : "Collapse ") + f.path);
    button.title = folded ? "Expand" : "Collapse";
    button.replaceChildren(icon(folded ? "chevron-right" : "chevron-down"));
  };
  button.onclick = () => {
    folds.set(f.path, !folds.has(f.path));
    paint();
  };
  paint();
  return button;
}

// copyPath is a file's Copy path button, beside its path: it copies the path the file has in the diff's head.
const copyPath = (f) => copyIcon(f.path, "Copy path " + f.path);

// diffCard is d's i-th file's change (Diff card): Collapse with folds, its path, Copy path, what it adds and removes, Full file
// with ex, a menu to its file, and Viewed with marks, last, over its hunks, laid out as layout says, or why it shows none;
// threads draws the threads on its lines under them. With ex (expansion), each hunk's header row, and a row after the
// last hunk while the file goes on, show more of the unchanged lines around the changes, and Full file shows them all,
// or the changes alone again. With preview (a Markdown file's rendered change and its viewer's chosen view), its header
// has Source and Preview, and Preview shows the document in place of the lines, the old beside the new when layout is
// split, with a Full file of its own, which opens the document's folds.
function diffCard(f, i, at, d, drafting, threads, layout, marks, folds, ex, preview) {
  const file = f.status === "deleted" ? (d.base ? at.blob(d.base, f.path) : null) : at.blob(d.head, f.path);
  const more = h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", "aria-label": "More for " + f.path, title: "More", "aria-haspopup": "menu",
    onclick: () => fileMenu(more, f, file) }, icon("ellipsis"));
  const header = h("div", { class: "diff-card-header" }, icon("file-code"),
    h("span", { class: "diff-card-path", title: pathOf(f) }, pathOf(f)), copyPath(f),
    f.binary ? null : [h("span", { class: "diff-added" }, "+" + f.additions), h("span", { class: "diff-removed" }, "−" + f.deletions)],
    threads ? threadsBadge(f, threads, "card") : null, h("span", { class: "spacer" }));
  const notes = [];
  if (f.oldMode && f.mode && f.oldMode !== f.mode) notes.push("Mode " + f.oldMode + " → " + f.mode + ".");
  if (f.binary) notes.push("A binary file: its lines don't show.");
  else if (f.truncated) notes.push("Too large to show here: " + plural(f.additions + f.deletions, "line") + " changed.");
  else if (!f.hunks.length && !notes.length) notes.push(f.status === "renamed" ? "Renamed without changes." : f.status === "added" ? "An empty file, added." : "An empty file.");
  const drafter = drafting ? lineDrafter(f, d, drafting) : null;
  // What shows under a line: the threads on it, then the comments drafted on it.
  const below = (l, row) => [...(threads ? threads.under(anchorOf(f, d, l), row) : []), ...(drafter ? drafter.drafted(l) : [])];
  // The file's threads head its card, and each line drawn takes its own from there.
  const top = threads ? () => threads.top(pathsOf(f)) : null;
  const rowsOf = (lines) => layout === "split" ? splitRows(lines, drafter, below) : unifiedRows(lines, drafter, below);
  const loose = top ? top() : null;
  const { body, problem, fullButton } = f.hunks.length ? hunksView(f, ex, layout, rowsOf, top) : {};
  // A file with a Preview keeps its lines apart, so that Preview hides them whole.
  const source = preview ? h("div", { class: "diff-source" }, problem, body) : null;
  const card = h("section", { class: "card diff-card", id: "file-" + (i + 1), "aria-label": f.path }, header, notes.map((n) => h("p", { class: "diff-note" }, n)),
    loose, source || [problem, body]);
  // Full file shows on every file, so the header's buttons stay in the same places. It is disabled when the change
  // already shows the whole file, or shows no lines.
  const full = fullButton || noFullFileButton(f);
  if (folds) header.prepend(foldButton(f, card, folds));
  if (preview) header.append(...viewSwitch(f, d, preview, card, [source, full], { threads, drafting }, layout));
  header.append(full, more);
  if (marks) header.append(viewedBox(f, card, header, marks));
  return card;
}

// viewSwitch is a Markdown file's Source and Preview switch in its card's header (View), with Preview's own Full file
// after it. Preview's Full file takes the place of Source's. It is disabled while the document has no folds.
// Source shows the file's lines, which are source (the elements that hold its hunks and Full file). Preview
// hides them and shows, at the card's end, the document as the API rendered its change (preview.read), with the marks
// drawn on it, laid out as layout says, under a line that counts the threads and drafted comments its lines carry
// (comments: the diff's threads and drafting), which only Source shows. While the document folds blocks, Full file
// opens every fold, or closes them again. A change that leaves the document as it was says so, and one that couldn't
// be rendered says why and goes back to Source. Its viewer's choice is kept for every Markdown file (preview.view).
function viewSwitch(f, d, preview, card, source, comments, layout) {
  const pane = h("div", { class: "diff-preview", hidden: true });
  // Why the preview didn't show, once it didn't.
  const failed = h("p", { class: "diff-note", hidden: true });
  card.append(failed, pane);
  const button = (value, label) => h("button", { type: "button", value, "aria-pressed": "false", onclick: () => choose(value) }, label);
  const switcher = h("div", { class: "segmented diff-view", role: "group", "aria-label": "View of " + f.path }, button("source", "Source"), button("preview", "Preview"));
  // folds are the document's folds as the pane shows them, set once it shows a document that has any.
  let folds = null;
  const fullButton = h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", hidden: true, onclick: () => folds.toggle() });
  const paint = (value) => {
    for (const b of switcher.children) b.setAttribute("aria-pressed", String(b.value === value));
    for (const el of source) if (el) el.hidden = value === "preview";
    pane.hidden = value !== "preview";
    fullButton.hidden = value !== "preview";
    if (!folds) paintNoFullFile(fullButton, f);
  };
  // choose keeps the view its viewer asked for, from the header or from Preview's own way to Source, and shows it.
  const choose = (value) => { preview.view.set(value); show(value); };
  // shown is the view the card shows now: a rendered change that arrives after its viewer left Preview draws nothing.
  let shown = "source";
  const show = async (value) => {
    shown = value;
    folds = null;
    paint(value);
    if (value !== "preview") return;
    failed.hidden = true;
    pane.replaceChildren(h("p", { class: "diff-note" }, "Rendering…"));
    try {
      const rendered = await preview.read();
      if (shown !== "preview") return;
      const documents = rendered.changed ? renderedChange(rendered.html, layout, f.status) : null;
      if (documents && hasFolds(rendered.html)) folds = foldsOf(documents.frames, (on) => paintFullButton(fullButton, f, on));
      pane.replaceChildren(...previewContent(f, d, documents, comments, () => choose("source")));
      paint(value);
    } catch (err) {
      if (shown !== "preview") return;
      failed.textContent = "The preview couldn't be made: " + err.message;
      show("source");
      failed.hidden = false;
    }
  };
  show(preview.view.get());
  // A thread a link names shows its lines (revealLinked), leaving the viewer's choice as it is.
  switcher.show = show;
  return [switcher, fullButton];
}

// renderedChange is a rendered change's HTML in the frames that draw its marks, laid out as layout says: one document
// with everything the change added and removed, or, split, the old document beside the new. A file the change added
// has no old document, and one it deleted no new one: status (the file's) leaves that side empty, as a split's lines
// do. It answers the element that holds them and the frames.
function renderedChange(html, layout, status) {
  if (layout !== "split") {
    const frame = renderedFrame(html, markStyle);
    return { element: frame, frames: [frame] };
  }
  const titles = { old: "Rendered document, before", new: "Rendered document, after" };
  const sides = splitSides(status).map((side) => {
    if (!side) return h("div", { class: "diff-filler" });
    const frame = renderedFrame(html, markStyle + sideStyle(side));
    frame.title = titles[side];
    return frame;
  });
  return { element: h("div", { class: "diff-preview-split" }, sides), frames: sides.filter((el) => el.tagName === "IFRAME") };
}

// foldsOf are the folds of a rendered change that frames show, each frame the same document: toggle() opens them all,
// or closes them once all are open, and a fold its viewer opens or closes in one frame does the same in the others, so
// the sides of a split stay in step. painted(on) hears whether all are open, at first and after each change.
function foldsOf(frames, painted) {
  const all = () => frames.map((frame) => [...(frame.contentDocument ? frame.contentDocument.querySelectorAll("details.md-fold") : [])]);
  const allOpen = () => all().every((folds) => folds.every((fold) => fold.open));
  for (const frame of frames) frame.addEventListener("load", () => {
    // A toggle doesn't bubble, so the document hears it on its way down.
    frame.contentDocument.addEventListener("toggle", (e) => {
      const mine = [...frame.contentDocument.querySelectorAll("details.md-fold")], n = mine.indexOf(e.target);
      if (n < 0) return;
      for (const folds of all()) if (folds[n]) folds[n].open = e.target.open;
      painted(allOpen());
    }, true);
  });
  painted(false);
  return {
    toggle() {
      const open = !allOpen();
      for (const folds of all()) for (const fold of folds) fold.open = open;
      painted(open);
    },
  };
}

// previewContent is what a Markdown file's Preview shows of file f of diff d's change: how many threads, drafted
// comments and drafted replies its lines carry, with a way to Source (toSource), which shows them; then documents, the change as the API
// rendered it, in its frames, or, for a change that leaves the document as it was (none), a line that says so.
function previewContent(f, d, documents, comments, toSource) {
  const sides = sidesOf(d, f);
  const threadCount = comments.threads ? sides.reduce((n, [sha, path]) => n + comments.threads.countAt(sha, path), 0) : 0;
  const draftCount = comments.drafting ? draftsOn(comments.drafting.comments, sides) : 0;
  const replyCount = comments.threads ? sides.reduce((n, [sha, path]) => n + comments.threads.draftsAt(sha, path), 0) : 0;
  const sourceLink = () => h("button", { class: "btn btn-sm btn-ghost", type: "button", onclick: toSource }, "Show Source");
  const note = commentsNote(threadCount, draftCount, replyCount);
  return [...(note ? [h("p", { class: "diff-note" }, h("span", {}, note), sourceLink())] : []),
    documents ? documents.element : h("p", { class: "diff-note" }, h("span", {}, "No visible changes. See Source."))];
}

// hunksView is the lines of file f's hunks, laid out as layout says, rowsOf drawing lines in it, with what ex (its
// expansion) shows of the lines around them: each hunk's header row, and a row after the last hunk while the file goes
// on, show more of them, in place, so the rest of the card and comments being written in it stay. It answers the body
// (the lines, or a long change folded until its viewer asks), problem (why more of the file didn't show, once it
// didn't) and fullButton (Full file, which shows the whole file or the changes alone again, while the file has lines
// outside its hunks). A hunk's header goes once every line between it and the change above, or the file's start,
// shows, so the two read as one.
function hunksView(f, ex, layout, rowsOf, fresh) {
  // Why more of the file didn't show, once it didn't.
  const problem = h("p", { class: "diff-note", hidden: true });
  // gapRows are the rows of the gaps that show, the n-th gap's under n, each { row, gutter }; drawn tells whether the
  // hunks' lines show yet.
  let gapRows = [], drawn = false, body, fullButton = null;
  const count = f.hunks.length;
  const shows = (n) => rowShows(ex.gaps[n], n, count);
  const paintGap = (n) => {
    if (shows(n)) gapRows[n].gutter.replaceChildren(...gapControls(ex.gaps[n], n, count).map((kind) => expandButton(f, ex.gaps[n], kind, () => showMore(n, kind))));
    else {
      gapRows[n].row.remove();
      gapRows[n] = null;
    }
  };
  const gapRow = (n) => {
    gapRows[n] = gapHead(layout, n < count ? hunkHead(f.hunks[n]) : "");
    paintGap(n);
    return gapRows[n].row;
  };
  // rows are the hunks' lines between their gaps, each gap's lines that show around its row.
  const rows = () => {
    gapRows = [];
    drawn = true;
    if (fresh) fresh();
    const out = [];
    for (let n = 0; n <= count; n++) {
      const g = ex.gaps[n];
      out.push(...rowsOf(shownLines(g, ex.file, "top")));
      if (shows(n)) out.push(gapRow(n));
      out.push(...rowsOf(shownLines(g, ex.file, "bottom")));
      if (n < count) out.push(...rowsOf(f.hunks[n].lines));
    }
    return layout === "split" ? h("div", { class: "diff-lines diff-split" }, out) : h("div", { class: "diff-lines" }, h("div", { class: "diff-rows" }, out));
  };
  const redraw = () => {
    const next = rows();
    body.replaceWith(next);
    body = next;
  };
  // allShown tells whether every unchanged line of the file shows, its whole file.
  const allShown = () => !!ex.file && ex.gaps.every((g) => hiddenLines(g) === 0);
  const paintFull = () => { if (fullButton) paintFullButton(fullButton, f, allShown()); };
  const read = (controls) => readFile(ex, controls, problem);
  // showMore shows more of the n-th gap's lines: a step over the change below it (up), under the change above it
  // (down), or all that are left (all), in place, so the rest of the card, and comments being written in it, stay.
  const showMore = async (n, kind) => {
    const head = gapRows[n];
    if (!await read([...head.gutter.children]) || gapRows[n] !== head) return;
    const g = ex.gaps[n];
    if (kind === "up") head.row.after(...rowsOf(showLines(g, ex.file, "bottom", step)));
    else head.row.before(...rowsOf(showLines(g, ex.file, "top", kind === "all" ? hiddenLines(g) : step)));
    paintGap(n);
    paintFull();
  };
  // toggleFull shows the whole file, or, when it shows, the changes alone again.
  const toggleFull = async () => {
    if (allShown()) {
      for (const g of ex.gaps) g.top = g.bottom = 0;
      redraw();
    } else if (await read([fullButton])) {
      for (let n = 0; n <= count; n++) {
        const g = ex.gaps[n], hidden = hiddenLines(g);
        if (!hidden) continue;
        const lines = showLines(g, ex.file, "top", hidden);
        if (drawn && gapRows[n]) gapRows[n].row.before(...rowsOf(lines));
      }
      if (drawn) gapRows.forEach((head, n) => { if (head) paintGap(n); });
      else redraw();
    }
    paintFull();
  };
  const lineCount = f.hunks.reduce((n, hk) => n + hk.lines.length, 0);
  body = lineCount <= longFile ? rows() : h("div", { class: "diff-note" }, h("span", {}, "A long change, folded."),
    h("button", { class: "btn btn-sm", type: "button", onclick: redraw }, "Show " + plural(lineCount, "line")));
  if (ex.gaps.some((g) => g.size !== 0)) {
    fullButton = h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button", onclick: toggleFull });
    paintFull();
  }
  return { body, problem, fullButton };
}

// readFile reads the text of the file whose expansion is ex, once, with controls disabled meanwhile, and answers
// whether it could; problem says why it couldn't, and hides once it could.
async function readFile(ex, controls, problem) {
  controls.forEach((b) => { b.disabled = true; });
  try {
    await ex.read();
    problem.hidden = true;
    return true;
  } catch (err) {
    problem.textContent = "More of the file couldn't be read: " + err.message;
    problem.hidden = false;
    return false;
  } finally {
    controls.forEach((b) => { b.disabled = false; });
  }
}

// gapHead is the row of a gap, as layout lays it out: its gutter, which holds its buttons over the number columns
// (Expand gutter), then text, the header of the hunk after it; in two halves, text in each and the gutter in the old.
function gapHead(layout, text) {
  const gutter = h("span", { class: "diff-expand" });
  const row = layout === "split" ? h("div", { class: "diff-split-row" }, h("div", { class: "diff-half diff-hunk" }, gutter, h("span", { class: "diff-text" }, text)),
    h("div", { class: "diff-half diff-hunk" }, h("span", { class: "diff-expand" }), h("span", { class: "diff-text" }, text)))
    : h("div", { class: "diff-line diff-hunk" }, gutter, h("span", { class: "diff-text" }, text));
  return { row, gutter };
}

// expandButtons are the icons and labels of a gap's buttons, by what each shows (lib/context.js gapControls).
const expandButtons = { up: ["chevron-up", "Show more lines above"], down: ["chevron-down", "Show more lines below"], all: ["unfold-vertical"] };

// expandButton is the button of gap g of file f that shows what kind names of its lines when pressed.
function expandButton(f, g, kind, press) {
  const label = kind === "all" ? "Show " + plural(hiddenLines(g), "hidden line") : expandButtons[kind][1];
  return h("button", { class: "diff-expand-button", type: "button", title: label, "aria-label": label + " in " + f.path, onclick: press }, icon(expandButtons[kind][0]));
}

// paintFullButton draws file f's Full file button as whether its whole file shows: unfold-vertical, which shows it,
// or fold-vertical, which shows its changes alone again.
function paintFullButton(button, f, on) {
  button.disabled = false;
  button.setAttribute("aria-pressed", String(on));
  button.setAttribute("aria-label", (on ? "Show changes only in " : "Show full file of ") + f.path);
  button.title = on ? "Show changes only" : "Show full file";
  button.replaceChildren(icon(on ? "fold-vertical" : "unfold-vertical"));
}

// paintNoFullFile draws file f's Full file button disabled and dimmed. There is no more of the file to show.
function paintNoFullFile(button, f) {
  button.disabled = true;
  button.removeAttribute("aria-pressed");
  button.setAttribute("aria-label", "No more of " + f.path + " to show");
  button.title = "No more of the file to show";
  button.replaceChildren(icon("unfold-vertical"));
}

// noFullFileButton is file f's Full file button when there is no more of the file to show. It is disabled, and it
// keeps its place in the header.
function noFullFileButton(f) {
  const button = h("button", { class: "icon-btn icon-btn-ghost icon-btn-sm", type: "button" });
  paintNoFullFile(button, f);
  return button;
}

// fileMenu opens a file's menu under anchor: View file, at the commit that holds it, and Copy path.
function fileMenu(anchor, f, file) {
  popover(anchor, "end", (close) => [
    file ? h("a", { class: "menu-item", href: file, "data-nav": "", role: "menuitem", onclick: close }, icon("file"), h("span", {}, "View file")) : null,
    h("button", { class: "menu-item", type: "button", role: "menuitem", onclick: () => { close(); navigator.clipboard.writeText(f.path).catch(() => {}); } },
      icon("copy"), h("span", {}, "Copy path"))]);
}

// signs are what a line's sign column shows for each kind of line.
const signs = { context: " ", added: "+", removed: "-" };

// hunkHead is a hunk's header line: its ranges in the old file and the new, and the section it falls in.
const hunkHead = (hk) => "@@ -" + hk.oldStart + "," + hk.oldLines + " +" + hk.newStart + "," + hk.newLines + " @@" + (hk.section ? " " + hk.section : "");

// lineText is a line's text, the stretches of it that changed from the line it pairs with (lib/inlinechanges.js)
// marked, and the mark of a last line without a newline.
const lineText = (l, changed) => h("span", { class: "diff-text" }, changedText(l.text, changed || []),
  l.noNewline ? h("span", { class: "diff-no-newline" }, "  No newline at end of file") : null);

// changedText is text with each of ranges, [start, end) each, in a diff-change.
function changedText(text, ranges) {
  const parts = [];
  let at = 0;
  for (const [start, end] of ranges) {
    parts.push(text.slice(at, start), h("span", { class: "diff-change" }, text.slice(start, end)));
    at = end;
  }
  parts.push(text.slice(at));
  return parts;
}

// unifiedRows are lines in one column: each line under its numbers in the old file and the new, then its sign, and
// below(line) beneath it; with drafter, a line takes a comment. A changed line marks what changed from its pair.
function unifiedRows(lines, drafter, below) {
  const changes = lineChanges(lines);
  return lines.flatMap((l) => {
    const row = h("div", { class: "diff-line diff-" + l.kind }, drafter ? drafter.button(l) : null,
      h("span", { class: "diff-num" }, l.oldLine || ""), h("span", { class: "diff-num" }, l.newLine || ""), h("span", { class: "diff-sign" }, signs[l.kind]),
      lineText(l, changes.get(l)));
    return [row, ...below(l, row)];
  });
}

// splitRows are lines with the old beside the new: context on both sides, and a removed line beside the added line at
// its place in the change (changeRows), as a changed line when its words are marked against it and on their own tints
// otherwise; a line with none at its place has the other side empty. What shows below a line spans both. With drafter, a removed line takes a comment on the old side and every other
// line on the new.
function splitRows(lines, drafter, below) {
  const changes = lineChanges(lines);
  // A changed line, a removed line paired with the added line that replaced it, shows on both sides in its own colour.
  const half = (l, side, changed) => l ? h("div", { class: "diff-half diff-" + l.kind + (changed ? " diff-changed" : "") },
    drafter && (side === "old") === (l.kind === "removed") ? drafter.button(l) : null,
    h("span", { class: "diff-num" }, (side === "old" ? l.oldLine : l.newLine) || ""), h("span", { class: "diff-sign" }, signs[l.kind]), lineText(l, changes.get(l)))
    : h("div", { class: "diff-half diff-filler" });
  const row = (old, now) => {
    const changed = !!old && !!now && changes.has(old);
    const el = h("div", { class: "diff-split-row" }, half(old, "old", changed), half(now, "new", changed));
    return [el, ...(old && old.kind === "removed" ? below(old, el) : []), ...(now ? below(now, el) : [])];
  };
  const out = [];
  for (let i = 0; i < lines.length;) {
    if (lines[i].kind === "context") {
      out.push(...row(lines[i], lines[i]));
      i++;
      continue;
    }
    const removedLines = [], addedLines = [];
    while (i < lines.length && lines[i].kind === "removed") removedLines.push(lines[i++]);
    while (i < lines.length && lines[i].kind === "added") addedLines.push(lines[i++]);
    out.push(...changeRows(removedLines, addedLines, row));
  }
  return out;
}

// changeRows are Split's rows for a run of removed lines and the run of added lines right after it, as row draws an
// old line beside a new one: the n-th removed line and the n-th added line share a row, alike or not, so a line and
// what replaced it read across (ENG-547). The longer run's other lines follow, with nothing on the other side.
function changeRows(removedLines, addedLines, row) {
  const out = [];
  for (let j = 0; j < Math.max(removedLines.length, addedLines.length); j++) out.push(...row(removedLines[j] || null, addedLines[j] || null));
  return out;
}

// anchorOf is where line l of file f of diff d is: an added or unchanged line at its number in d's head, a removed one
// at its number in d's base, where a reviewer saw it.
const anchorOf = (f, d, l) => l.kind === "removed" ? { sha: d.base, path: f.oldPath || f.path, startLine: l.oldLine, endLine: l.oldLine }
  : { sha: d.head, path: f.path, startLine: l.newLine, endLine: l.newLine };

// lineDrafter drafts comments on the lines of file f of diff d into drafting's, each anchored where its line is.
function lineDrafter(f, d, drafting) {
  const same = (a, b) => a.sha === b.sha && a.path === b.path && a.startLine === b.startLine && a.endLine === b.endLine;
  const drafted = (c) => {
    const row = h("div", { class: "diff-draft" }, draftCard(drafting.comments, c, () => drafting.changed(), () => row.remove()));
    return row;
  };
  const open = (line, anchor) => {
    const add = (body) => {
      const c = { anchor, body };
      drafting.comments.push(c);
      row.replaceWith(drafted(c));
      drafting.changed();
    };
    const row = h("div", { class: "diff-draft" }, draftForm("", "What about this line? In Markdown.", "Add comment", add, () => row.remove()));
    line.after(row);
    row.querySelector("textarea").focus();
  };
  return {
    button: (l) => {
      const a = anchorOf(f, d, l);
      return h("button", { class: "diff-comment", type: "button", title: "Comment on this line", "aria-label": "Comment on line " + a.startLine + " of " + a.path,
        onclick: (e) => open(e.currentTarget.closest(".diff-line, .diff-split-row"), a) }, icon("plus"));
    },
    drafted: (l) => drafting.comments.filter((c) => same(c.anchor, anchorOf(f, d, l))).map(drafted),
  };
}
