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

// commentsNote says how many threads and drafted comments a file's lines carry, which only Source shows; empty when
// they carry none.
export function commentsNote(threadCount, draftCount) {
  const parts = [];
  if (threadCount) parts.push(threadCount === 1 ? "1 thread" : threadCount + " threads");
  if (draftCount) parts.push(draftCount === 1 ? "1 drafted comment" : draftCount + " drafted comments");
  return parts.length ? parts.join(" and ") + " on this file's lines." : "";
}

// row draws what kind marks as a row across the frame: a 3px bar of colour bar at the frame's left edge, over fill.
// The row's background is fixed to the frame, so the bar sits at its edge however deep the block is.
const row = (kind, bar, fill) => ".md-" + kind + ":not(" + inlineOrCell + ")::before{background:linear-gradient(to right," + bar + " 0 3px," + fill + " 3px) fixed}";

// inlineOrCell are the marked elements that aren't rows of their own: words, links, and a table's parts.
const inlineOrCell = "ins,del,a,tr,td,th,thead,tbody,tfoot";

// markStyle draws a rendered change in its frame, on top of a rendered document's style, as Commit · Markdown preview
// does: each block a row, 24px in from the card's sides; an added block on status/success with its bar, a removed one
// struck through in fg/muted on status/danger, a changed one under a status/info bar, with its added words on
// status/success and its removed ones struck through on status/danger; a code block's lines, whole; a drawn diagram
// marked as the code block it was drawn from.
export const markStyle = "html{overflow-x:clip}body{padding:var(--space-12) 0}" +
  "body>*{margin:0;padding:var(--space-4) var(--space-24)}body>*+*{margin-top:var(--space-4)}" +
  "body>:is(h1,h2,h3,h4,h5,h6){padding-top:var(--space-8)}" +
  "body>:is(ul,ol){padding-block:0;padding-left:calc(var(--space-24) + var(--space-16))}li{padding-block:var(--space-4)}" +
  "body>:is(pre,table,blockquote,hr){margin-inline:var(--space-24)}body>pre{padding:var(--space-12)}body>:is(table,hr){padding:0}" +
  "body>table{max-width:calc(100% - 2 * var(--space-24))}body>blockquote{padding-inline:var(--space-16)}" +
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
  "a.md-changed{background:var(--color-status-info-bg)}pre :is(ins,del){display:block;padding:0;border-radius:0}";
