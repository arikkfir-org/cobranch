// The unchanged lines a diff leaves out of a file around its hunks (gaps), as a Diff card shows more of them on its
// viewer's request: a gap before each hunk, and one after the last, which the card fills from the file's text at the
// diff's head.

// step is how many lines one press shows of a gap: a gap with no more left than that shows them all at once.
export const step = 20;

// contextLines is how many unchanged lines the Git server's diffs keep around a change (git diff --unified=3).
const contextLines = 3;

// firstLine is where a hunk's range starts in one side of the file: a range of no lines names the line before it.
const firstLine = (start, count) => count ? start : start + 1;

// fileGaps answers the gaps of a file whose diff has hunks: before each hunk, where it starts in the new file and the
// old and its size, then the one after the last hunk, whose size is the file's to tell, unknown (null) until its text
// is read, or none when the last hunk shows the file ends there. Each starts with none of its lines shown: top counts
// those shown under the change above it, bottom those over the change below it.
export function fileGaps(hunks) {
  const gaps = [];
  let newFrom = 1, oldFrom = 1;
  for (const hk of hunks) {
    const newFirst = firstLine(hk.newStart, hk.newLines);
    gaps.push({ newFrom, oldFrom, size: newFirst - newFrom, top: 0, bottom: 0 });
    newFrom = newFirst + hk.newLines;
    oldFrom = firstLine(hk.oldStart, hk.oldLines) + hk.oldLines;
  }
  gaps.push({ newFrom, oldFrom, size: endsFile(hunks[hunks.length - 1]) ? 0 : null, top: 0, bottom: 0 });
  return gaps;
}

// endsFile tells whether a file's last hunk ends where the file does: it keeps fewer unchanged lines after its last
// change than a diff keeps around one, or its last line is the file's last, without a newline.
function endsFile(hk) {
  let trailing = 0;
  for (let i = hk.lines.length - 1; i >= 0 && hk.lines[i].kind === "context"; i--) trailing++;
  const last = hk.lines[hk.lines.length - 1];
  return trailing < contextLines || !!(last && last.noNewline);
}

// fileLines splits a file's text into its lines, and tells whether its last line ends without a newline.
export function fileLines(text) {
  const lines = text.split("\n");
  const noNewline = lines[lines.length - 1] !== "";
  if (!noNewline) lines.pop();
  return { lines, noNewline: noNewline && text !== "" };
}

// sizeEnd sets the size of the gap after the last hunk, gaps' last, to the lines left of a file count lines long.
export function sizeEnd(gaps, count) {
  const end = gaps[gaps.length - 1];
  if (end.size === null) end.size = Math.max(0, count - end.newFrom + 1);
}

// hiddenLines is how many of gap g's lines don't show: null while its size is unknown.
export const hiddenLines = (g) => g.size === null ? null : g.size - g.top - g.bottom;

// rowShows tells whether a gap's row shows, the gap before hunk i of a file's count hunks, or after them all for i
// equal to count: before a hunk, its header, until every line of a gap that had some shows and the change joins the
// one above it, or the file's start; after them all, while any line is left to show.
export function rowShows(g, i, count) {
  const hidden = hiddenLines(g);
  return i < count ? !(g.size > 0 && hidden === 0) : hidden !== 0;
}

// gapControls names what a gap's row offers, the gap before hunk i of a file's count hunks, or after them all for i
// equal to count: none once every line shows; all of them at once when no more than a step is left between changes;
// otherwise more over the change below it ("up"), and, between two changes, more under the change above it ("down").
// The gap after the last change offers only more under it.
export function gapControls(g, i, count) {
  const hidden = hiddenLines(g);
  if (hidden === 0) return [];
  if (i === count) return ["down"];
  if (hidden <= step) return ["all"];
  return i === 0 ? ["up"] : ["down", "up"];
}

// showLines shows up to n more of gap g's lines from file, as fileLines split it, on side: "top" under the change
// above it, "bottom" over the change below it. It answers the lines it shows, in their order in the file.
export function showLines(g, file, side, n) {
  const count = Math.min(n, hiddenLines(g));
  if (count <= 0) return [];
  const from = side === "top" ? g.newFrom + g.top : g.newFrom + g.size - g.bottom - count;
  if (side === "top") g.top += count;
  else g.bottom += count;
  return gapLines(g, file, from, count);
}

// shownLines answers the lines of gap g that show on side, in their order in the file, for a card drawn again.
export function shownLines(g, file, side) {
  if (!file) return [];
  return side === "top" ? gapLines(g, file, g.newFrom, g.top) : gapLines(g, file, g.newFrom + g.size - g.bottom, g.bottom);
}

// gapLines are count of gap g's lines from file, from line from of the new file: each unchanged, with its numbers in
// the old file and the new, and the file's last marked when it ends without a newline.
function gapLines(g, file, from, count) {
  const lines = [];
  for (let newLine = from; newLine < from + count; newLine++) {
    const l = { kind: "context", oldLine: newLine - g.newFrom + g.oldFrom, newLine, text: file.lines[newLine - 1] ?? "" };
    if (file.noNewline && newLine === file.lines.length) l.noNewline = true;
    lines.push(l);
  }
  return lines;
}
