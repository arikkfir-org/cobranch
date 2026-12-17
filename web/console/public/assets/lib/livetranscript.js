// livetranscript.js keeps a task's transcript that its stream fills (lib/task.js): which entries of an entries event
// the transcript lacks, and which of its steps to draw again.

// newEntries are the entries of an entries event that a transcript holding entries lacks: those numbered after its last
// one. A stream opened after the last entry the page holds repeats none. One opened from an older number may.
export function newEntries(entries, added) {
  const last = entries.length ? entries[entries.length - 1].seq : 0;
  return added.filter((e) => e.seq > last);
}

// drawInPlace makes list show steps in order, each drawn by draw. Each step has a key and a look: a text that changes
// when what its item shows changes. drawn keeps each step's look and element by its key. A step drawn before with the
// same look keeps its element, so it stays open, selected and in place. A step whose look changed is drawn again where
// it is, as a tool's call once it answered. A new step goes at the end of list, since a transcript only grows.
export function drawInPlace(list, drawn, steps, draw) {
  for (const s of steps) {
    const before = drawn.get(s.key);
    if (before && before.look === s.look) continue;
    const el = draw(s);
    if (before) before.el.replaceWith(el);
    else list.append(el);
    drawn.set(s.key, { look: s.look, el });
  }
}
