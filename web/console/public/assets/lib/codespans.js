// Inline code in Markdown text, kept apart from the DOM: the code marks (lib/codemarks.js) draw it, and the @ menu
// (lib/mentiondata.js) stays out of it.

// codeSpans finds the inline code of Markdown text as a person types it: each run of backticks that a run of as many
// closes, backticks included, as [start, end) offsets into text. A run after a backslash opens nothing, as in Markdown,
// and a run nothing closes is plain text. Fenced code, three backticks to three, marks the same way.
export function codeSpans(text) {
  const spans = [];
  const runs = [...text.matchAll(/`+/g)];
  for (let i = 0; i < runs.length; i++) {
    const open = runs[i];
    if (open.index > 0 && text[open.index - 1] === "\\") continue;
    const close = runs.findIndex((r, j) => j > i && r[0].length === open[0].length);
    if (close < 0) continue;
    spans.push([open.index, runs[close].index + runs[close][0].length]);
    i = close;
  }
  return spans;
}
