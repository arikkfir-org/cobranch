// What changed inside a diff's lines: a removed line paired with the added line that replaced it, and the stretches of
// each that differ, for lib/diff.js to mark on the line's tint (ENG-426).

// tokenPattern splits a line into words, runs of whitespace and single other characters, the units a change is
// found in: a renamed identifier marks as a whole, and an operator or bracket on its own.
const tokenPattern = /[\p{L}\p{N}_]+|\s+|[^\p{L}\p{N}_\s]/gu;

// tokenPairsLimit caps the table the comparison fills (tokens of one line times the other's): a longer pair of lines
// shows tinted alone, as before.
const tokenPairsLimit = 250000;

// tokenPairsBudget caps the tables the comparisons of one go of drawing (one task) fill together: a diff of many long
// pairs marks the pairs it draws first, and the rest show tinted alone, rather than holding the page.
const tokenPairsBudget = 4000000;
let tokenPairsSpent = 0, budgetRenewing = false;

// spend takes count token pairs from this task's budget: false, and none taken, when too few are left.
function spend(count) {
  if (!budgetRenewing) {
    budgetRenewing = true;
    setTimeout(() => {
      tokenPairsSpent = 0;
      budgetRenewing = false;
    });
  }
  if (tokenPairsSpent + count > tokenPairsBudget) return false;
  tokenPairsSpent += count;
  return true;
}

// sharedShare is how much of the longer line's text outside its whitespace the two lines must share for their
// differences to mark: lines that differ almost entirely show tinted alone, marks over most of them saying nothing.
const sharedShare = 0.5;

// tokensOf is text cut into its tokens, each with where it starts.
function tokensOf(text) {
  return [...text.matchAll(tokenPattern)].map((m) => ({ text: m[0], start: m.index, blank: /^\s+$/.test(m[0]) }));
}

// sharedTokens marks the tokens of a and b that their longest common sequence of tokens holds: shared[i] in a and in b.
function sharedTokens(a, b) {
  const n = a.length, m = b.length;
  const lengths = Array.from({ length: n + 1 }, () => new Uint16Array(m + 1));
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      lengths[i][j] = a[i].text === b[j].text ? lengths[i + 1][j + 1] + 1 : Math.max(lengths[i + 1][j], lengths[i][j + 1]);
    }
  }
  const inA = new Array(n).fill(false), inB = new Array(m).fill(false);
  for (let i = 0, j = 0; i < n && j < m;) {
    if (a[i].text === b[j].text) {
      inA[i++] = true;
      inB[j++] = true;
    } else if (lengths[i + 1][j] >= lengths[i][j + 1]) i++;
    else j++;
  }
  return [inA, inB];
}

// rangesOf are the stretches of a line's text, [start, end) each, that its unshared tokens cover: two stretches with
// only whitespace between them join, so "writing graph for" marks as one, and a stretch that holds more than whitespace
// sheds the whitespace at its ends, which the comparison may have paired either way.
function rangesOf(text, tokens, shared) {
  const ranges = [];
  let gapBlank = false;
  tokens.forEach((t, i) => {
    const end = t.start + t.text.length;
    if (!shared[i]) {
      const last = ranges[ranges.length - 1];
      if (last && (last[1] === t.start || gapBlank)) last[1] = end;
      else ranges.push([t.start, end]);
      gapBlank = false;
    } else if (ranges.length) {
      gapBlank = t.blank && (gapBlank || ranges[ranges.length - 1][1] === t.start);
    }
  });
  return ranges.map(([start, end]) => {
    const part = text.slice(start, end);
    if (!part.trim()) return [start, end];
    return [start + part.length - part.trimStart().length, end - (part.length - part.trimEnd().length)];
  });
}

// textLength is how many characters tokens hold outside whitespace, of those that keep says.
const textLength = (tokens, keep) => tokens.reduce((sum, t, i) => sum + (keep(i) && !t.blank ? t.text.length : 0), 0);

// changedRanges are the stretches of removed line before and added line after that differ, { before, after }, each a
// list of [start, end); null when the lines differ almost entirely, are too long to compare, or come after the
// comparisons of this task used up their budget. Lines that differ in whitespace alone mark the whitespace that changed.
export function changedRanges(before, after) {
  const a = tokensOf(before), b = tokensOf(after);
  if (a.length * b.length > tokenPairsLimit || !spend(a.length * b.length)) return null;
  const [inA, inB] = sharedTokens(a, b);
  const longest = Math.max(textLength(a, () => true), textLength(b, () => true));
  if (longest && textLength(a, (i) => inA[i]) < sharedShare * longest) return null;
  return { before: rangesOf(before, a, inA), after: rangesOf(after, b, inB) };
}

// lineChanges maps each removed and added line of lines (a hunk's, kinds "context", "removed" and "added", in order)
// to the stretches of its text that changed: in each run of removed lines and the run of added lines right after it,
// the n-th removed line pairs with the n-th added line, as Split shows them side by side. A line without a pair, or
// whose pair differs almost entirely, has none.
export function lineChanges(lines) {
  const changes = new Map();
  for (let i = 0; i < lines.length;) {
    if (lines[i].kind !== "removed") {
      i++;
      continue;
    }
    const removedLines = [], addedLines = [];
    while (i < lines.length && lines[i].kind === "removed") removedLines.push(lines[i++]);
    while (i < lines.length && lines[i].kind === "added") addedLines.push(lines[i++]);
    for (let j = 0; j < Math.min(removedLines.length, addedLines.length); j++) {
      const ranges = changedRanges(removedLines[j].text, addedLines[j].text);
      if (!ranges) continue;
      changes.set(removedLines[j], ranges.before);
      changes.set(addedLines[j], ranges.after);
    }
  }
  return changes;
}
