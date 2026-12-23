// A Markdown file's change in a diff, read as its lines (Source) or as the document rendered with what changed marked
// on it (Preview): which files have a Preview, where the API answers one, the view this browser's viewer last chose,
// and how a rendered document's frame draws the marks.

// markdownExtensions are the extensions of the files the API renders as Markdown.
const markdownExtensions = [".md", ".markdown", ".mdown", ".mkd", ".mkdn"];

// isMarkdown tells whether the file at path renders as Markdown, by its extension, whatever its case.
export function isMarkdown(path) {
  const name = path.slice(path.lastIndexOf("/") + 1).toLowerCase(), dot = name.lastIndexOf(".");
  return dot >= 0 && markdownExtensions.includes(name.slice(dot));
}

// previewable tells whether a diff's file f has a Preview: a Markdown file, before and after a rename, whose lines the
// diff shows, so not a binary file, one too large, or one whose text didn't change.
export function previewable(f) {
  return isMarkdown(f.path) && isMarkdown(f.oldPath || f.path) && !f.binary && !f.truncated && f.hunks.length > 0;
}

// previewURL is where the API answers the rendered change of file f of diff d, in repository repo (the API's path): from
// d's base, when it has one, to its head, at the file's path and the one it had before a rename.
export function previewURL(repo, d, f) {
  const query = new URLSearchParams();
  if (d.base) query.set("base", d.base);
  query.set("head", d.head);
  query.set("path", f.path);
  if (f.oldPath) query.set("oldPath", f.oldPath);
  return repo + "/markdown-diff?" + query;
}

// viewKey is where this browser keeps how its viewer last read a Markdown file's change, on every page.
const viewKey = "cobranch.diff.markdown";

// chosenView reads the view kept in storage and answers what keeps it: get() is "preview" once its viewer chose it,
// and "source" otherwise, and set(view) keeps their choice. Storage that can't be read shows Source, and storage that
// can't be written keeps the choice only while the page is open. Without storage, it keeps it in this browser's local
// storage.
export function chosenView(storage = localStorageOrNone()) {
  let view = "source";
  try {
    if (storage.getItem(viewKey) === "preview") view = "preview";
  } catch {
    // No storage, or none that can be read: Source.
  }
  return {
    get: () => view,
    set(to) {
      view = to === "preview" ? "preview" : "source";
      try {
        storage.setItem(viewKey, view);
      } catch {
        // The page still shows the choice; only the next visit won't.
      }
    },
  };
}

// localStorageOrNone is this browser's local storage, or null where reading it throws.
function localStorageOrNone() {
  try {
    return globalThis.localStorage ?? null;
  } catch {
    return null;
  }
}

// sidesOf are the sides of file f's change in diff d that comments sit on, each a commit and the file's path there: the
// head, and the base when the diff has one, where the file has the path it had before a rename.
export function sidesOf(d, f) {
  return [[d.head, f.path], ...(d.base ? [[d.base, f.oldPath || f.path]] : [])];
}

// draftsOn counts the drafted comments among drafts whose anchor is on one of sides.
export function draftsOn(drafts, sides) {
  return drafts.filter((c) => sides.some(([sha, path]) => c.anchor.sha === sha && c.anchor.path === path)).length;
}

// commentsNote says how many threads, drafted comments and drafted replies to the threads a file's lines carry, which
// only Source shows; empty when they carry none.
export function commentsNote(threadCount, draftCount, replyCount = 0) {
  const parts = [];
  if (threadCount) parts.push(threadCount === 1 ? "1 thread" : threadCount + " threads");
  if (draftCount) parts.push(draftCount === 1 ? "1 drafted comment" : draftCount + " drafted comments");
  if (replyCount) parts.push(replyCount === 1 ? "1 drafted reply" : replyCount + " drafted replies");
  return parts.length ? parts.slice(0, -1).join(", ") + (parts.length > 1 ? " and " : "") + parts.at(-1) + " on this file's lines." : "";
}

// row draws what kind marks as a row across the frame: a 3px bar of colour bar at the frame's left edge, over fill.
// The row's background is fixed to the frame, so the bar sits at its edge however deep the block is.
const row = (kind, bar, fill) => ".md-" + kind + ":not(" + inlineOrCell + ")::before{background:linear-gradient(to right," + bar + " 0 3px," + fill + " 3px) fixed}";

// inlineOrCell are the marked elements that aren't rows of their own: words, links, and a table's parts.
const inlineOrCell = "ins,del,a,tr,td,th,thead,tbody,tfoot";

// blocks selects what sel matches among a rendered change's blocks: the document's own, and those a fold holds.
const blocks = (sel) => ":is(body,details.md-fold)>" + sel;

// glyph draws the icon whose paths are d (Lucide's, 24px) as a mask, which takes the colour of the text around it.
const glyph = (d) => "url('data:image/svg+xml," + encodeURIComponent('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="#000" ' +
  'stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="' + d + '"/></svg>') + "') center/contain no-repeat";

// unfoldGlyph and foldGlyph are Lucide's unfold-vertical and fold-vertical, which a fold's row shows while it is
// closed and open, as Full file shows them.
const unfoldGlyph = glyph("M10 12H8M12 16v6M12 2v6M16 12h-2M22 12h-2M4 12H2m7 7 3 3 3-3M9 5l3-3 3 3");
const foldGlyph = glyph("M10 12H8M12 22v-6M12 8V2m3 17-3-3-3 3M15 5l-3 3-3-3M16 12h-2M22 12h-2M4 12H2");

// foldStyle draws a fold (the blocks between two changes that didn't change) as Commit · Markdown preview does: a row
// on bg/selected across the frame, with its icon and how many blocks it holds in Body/Small, fg/muted; open, its
// blocks follow it, laid out as the document's own.
const foldStyle = "body>details.md-fold{padding:0}" +
  "details.md-fold>summary{display:flex;align-items:center;gap:var(--space-8);margin:0;padding:var(--space-6) var(--space-24);list-style:none;" +
  "background:var(--color-bg-selected);color:var(--color-fg-muted);font:var(--text-body-small);cursor:pointer}" +
  "details.md-fold>summary::-webkit-details-marker{display:none}" +
  "details.md-fold>summary::before{content:\"\";flex:none;width:var(--space-16);height:var(--space-16);background:currentColor;mask:" + unfoldGlyph + "}" +
  "details.md-fold[open]>summary::before{mask:" + foldGlyph + "}" +
  "details.md-fold>summary:focus-visible{outline:none;box-shadow:inset 0 0 0 2px var(--color-border-focus)}";

// markStyle draws a rendered change in its frame, on top of a rendered document's style, as Commit · Markdown preview
// does: each block a row, 24px in from the card's sides; an added block on status/success with its bar, a removed one
// struck through in fg/muted on status/danger, a changed one under a status/info bar, with its added words on
// status/success and its removed ones struck through on status/danger; a code block's lines, whole; a drawn diagram
// marked as the code block it was drawn from; and the blocks between changes folded (foldStyle).
export const markStyle = "html{overflow-x:clip}body{padding:var(--space-12) 0}" +
  blocks("*") + "{margin:0;padding:var(--space-4) var(--space-24)}" + blocks("*+*") + "{margin-top:var(--space-4)}" +
  blocks(":is(h1,h2,h3,h4,h5,h6)") + "{padding-top:var(--space-8)}" +
  blocks(":is(ul,ol)") + "{padding-block:0;padding-left:calc(var(--space-24) + var(--space-16))}li{padding-block:var(--space-4)}" +
  blocks(":is(pre,table,blockquote,hr)") + "{margin-inline:var(--space-24)}" + blocks("pre") + "{padding:var(--space-12)}" + blocks(":is(table,hr)") + "{padding:0}" +
  blocks("table") + "{max-width:calc(100% - 2 * var(--space-24))}" + blocks("blockquote") + "{padding-inline:var(--space-16)}" +
  ":is(.md-added,.md-removed,.md-changed):not(" + inlineOrCell + "){position:relative}" +
  ":is(.md-added,.md-removed,.md-changed):not(" + inlineOrCell + ")::before{content:\"\";position:absolute;z-index:-1;inset:0 -100vw}" +
  row("added", "var(--color-status-success-fg)", "var(--color-status-success-bg)") +
  row("removed", "var(--color-status-danger-fg)", "var(--color-status-danger-bg)") +
  row("changed", "var(--color-status-info-fg)", "transparent") +
  ".md-removed{color:var(--color-fg-muted);text-decoration:line-through}.md-removed img{opacity:.5}" +
  ":is(pre,figure.diagram).md-added,:is(tr,td,th).md-added,tr.md-added>*{background:var(--color-status-success-bg)}" +
  ":is(pre,figure.diagram).md-removed,:is(tr,td,th).md-removed,tr.md-removed>*{background:var(--color-status-danger-bg)}" +
  "figure.diagram{margin-inline:var(--space-24)}figure.diagram.md-changed{box-shadow:inset 3px 0 0 var(--color-status-info-fg)}" +
  ":is(td,th).md-changed{box-shadow:inset 3px 0 0 var(--color-status-info-fg)}" +
  ":is(ins,del,a):is(.md-added,.md-removed,.md-changed){padding:0 var(--space-2);border-radius:var(--radius-sm)}" +
  "ins.md-added{background:var(--color-status-success-bg);text-decoration:none}del.md-removed{background:var(--color-status-danger-bg)}" +
  "a.md-changed{background:var(--color-status-info-bg)}pre :is(ins,del){display:block;padding:0;border-radius:0}" + foldStyle;

// sideStyle draws one side of a rendered change laid out Split, after markStyle: the old document ("old"), without
// what the change added, or the new one ("new"), without what it removed.
export const sideStyle = (side) => (side === "old" ? ".md-added" : ".md-removed") + "{display:none}";

// splitSides are the sides a rendered change laid out Split shows, left then right, for a file of this status: "old"
// and "new", with null where the file has no document: the left of one the change added, the right of one it deleted.
export function splitSides(status) {
  return [status === "added" ? null : "old", status === "deleted" ? null : "new"];
}

// hasFolds tells whether a rendered change's HTML folds any of its blocks. No document's own HTML keeps the fold's
// class, so only the API's folds count.
export const hasFolds = (html) => html.includes('<details class="md-fold">');
