// What changed inside a diff's lines: a removed line paired with the added line that replaced it, and the stretches of
// each that differ, for lib/diff.js to mark on the line's tint (ENG-426).

// tokenPattern splits a line into words, runs of whitespace and single other characters, the units a change is
// found in: a renamed identifier marks as a whole, and an operator or bracket on its own.
const tokenPattern = /[\p{L}\p{N}_]+|\s+|[^\p{L}\p{N}_\s]/gu;

// stepLimit caps the steps one comparison takes: a pair of lines with more differences than it can find shows tinted
// alone, as before. A step is one cell the comparison visits, and the comparison visits about the lines' token count
// times their differences, so two long lines with a few edits take few.
const stepLimit = 250000;

// stepBudget caps the steps the comparisons of one go of drawing (one task) take together: a diff of many pairs that
// differ a lot marks the pairs it draws first, and the rest show tinted alone, rather than holding the page.
const stepBudget = 4000000;
let stepsSpent = 0, budgetRenewing = false;

// stepsLeft is how many steps this task's budget still holds, and starts a new budget for the next task.
function stepsLeft() {
  if (!budgetRenewing) {
    budgetRenewing = true;
    setTimeout(() => {
      stepsSpent = 0;
      budgetRenewing = false;
    });
  }
  return stepBudget - stepsSpent;
}

// sharedShare is how much of the longer line's text outside its whitespace the two lines must share for their
// differences to mark: lines that differ almost entirely show tinted alone, marks over most of them saying nothing.
const sharedShare = 0.5;

// keptShare is how much of the shorter line's text outside its whitespace the longer line must hold for their
// differences to mark though they share less than sharedShare: a line that grew or shrank a lot around text that
// stayed is still that line, changed (ENG-547). keptLength is the least such text, in characters, so a brace or a
// short statement found somewhere in a long line doesn't make the two alike.
const keptShare = 0.8, keptLength = 24;

// tokensOf is text cut into its tokens, each with where it starts.
function tokensOf(text) {
  return [...text.matchAll(tokenPattern)].map((m) => ({ text: m[0], start: m.index, blank: /^\s+$/.test(m[0]) }));
}

// sharedTokens marks the tokens of a and b that a longest common sequence of tokens holds: shared[i] in a and in b. It
// takes at most limit steps, and answers null past them. It follows Myers' diff ("An O(ND) Difference Algorithm and Its
// Variations", 1986): it walks the edit graph one more difference at a time, keeping for each diagonal k (x - y) the
// furthest x it reaches, so its steps grow with the lines' differences, not with their length squared. The furthest
// points of each round are kept, to walk back from the end to the start.
function sharedTokens(a, b, limit) {
  const n = a.length, m = b.length;
  // rounds[d][k + d] is the furthest x on diagonal k after d differences.
  const rounds = [];
  let steps = 0, last = new Int32Array([0]), end = null;
  for (let d = 0; d <= n + m && !end; d++) {
    const round = new Int32Array(2 * d + 1);
    for (let k = -d; k <= d; k += 2) {
      // Down from diagonal k + 1 (an added token) or right from diagonal k - 1 (a removed one), whichever reached further.
      const down = k === -d || (k !== d && last[k - 1 + d - 1] < last[k + 1 + d - 1]);
      let x = d === 0 ? 0 : down ? last[k + 1 + d - 1] : last[k - 1 + d - 1] + 1;
      let y = x - k;
      while (x < n && y < m && a[x].text === b[y].text) {
        x++;
        y++;
        steps++;
      }
      round[k + d] = x;
      if (++steps > limit) return { steps, shared: null };
      if (x >= n && y >= m) {
        end = { d, k };
        break;
      }
    }
    rounds.push(round);
    last = round;
  }
  const inA = new Array(n).fill(false), inB = new Array(m).fill(false);
  let x = n, y = m;
  for (let d = end.d; d > 0; d--) {
    const k = x - y, before = rounds[d - 1];
    const down = k === -d || (k !== d && before[k - 1 + d - 1] < before[k + 1 + d - 1]);
    const fromK = down ? k + 1 : k - 1, fromX = before[fromK + d - 1], fromY = fromX - fromK;
    // The tokens between the end of the difference and x, y are shared.
    const startX = down ? fromX : fromX + 1, startY = down ? fromY + 1 : fromY;
    while (x > startX && y > startY) inA[--x] = inB[--y] = true;
    x = fromX;
    y = fromY;
  }
  while (x > 0 && y > 0) inA[--x] = inB[--y] = true;
  return { steps, shared: [inA, inB] };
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
// list of [start, end); null when the lines differ almost entirely (they share less than sharedShare of the longer, and
// the longer doesn't hold the shorter, keptShare), differ in too much to compare, or come after the
// comparisons of this task used up their budget. Lines that differ in whitespace alone mark the whitespace that changed.
export function changedRanges(before, after) {
  const a = tokensOf(before), b = tokensOf(after);
  const { steps, shared } = sharedTokens(a, b, Math.min(stepLimit, stepsLeft()));
  stepsSpent += steps;
  if (!shared) return null;
  const [inA, inB] = shared;
  const lengths = [textLength(a, () => true), textLength(b, () => true)], sharedLength = textLength(a, (i) => inA[i]);
  const kept = sharedLength >= keptLength && sharedLength >= keptShare * Math.min(...lengths);
  if (Math.max(...lengths) && sharedLength < sharedShare * Math.max(...lengths) && !kept) return null;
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
