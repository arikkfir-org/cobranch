// Drawing a page again without losing what its viewer did to it. A page draws itself again whole, with new elements,
// once a list it shows changes (lib/live.js); replaceKeeping puts them in place of those shown in one step, and
// carries over what the elements shown held that the new ones would lose: a frame's loaded document, how far a part
// was scrolled, and the focus.
//
// It keeps the page's new elements, not the old ones that look the same: each draw's handlers know the elements and
// the data of that draw, so a page of some old elements and some new would filter, follow or save the wrong ones.
//
// It imports nothing, so its tests run in Node (web/console/tests/keepstate.test.js).

// keyOf is what tells an element from its siblings across two draws: its data-key, else its id, else none.
const keyOf = (el) => el.getAttribute("data-key") || el.id || "";

// pairsOf pairs each of the elements olds with the one of news that stands for the same thing: the one of its name
// with its key, or, without a key, the one of its name and class at its place among those, as long as the two draws
// hold as many of them. Where they don't, one was added or removed, a row of a list or a banner above a section, and
// place no longer tells which is which: those pair with none, and what they held is lost, not given to another.
export function pairsOf(olds, news) {
  const kindOf = (el) => el.nodeName + (keyOf(el) ? "#" + keyOf(el) : "." + (el.getAttribute("class") || ""));
  const byKind = (els) => Map.groupBy(els, kindOf);
  const newKinds = byKind(news);
  return [...byKind(olds)].flatMap(([kind, alike]) => {
    const others = newKinds.get(kind) || [];
    return alike.length === others.length ? alike.map((old, i) => [old, others[i]]) : [];
  });
}

// keeps is whether old, an element shown, stays in place of now, the one a draw made for it: a frame of the same
// document, which would load again, or an element the page marks as its own to keep with data-keep, of the same value.
export function keeps(old, now) {
  const same = (name) => old.getAttribute(name) === now.getAttribute(name);
  if (old.nodeName === "IFRAME") return same("src") && same("srcdoc");
  return old.getAttribute("data-keep") !== null && same("data-keep");
}

// stateOf is what the elements olds hold that the elements news, drawn in their place, would lose: kept, each element
// that stays with the one it stays in place of; scrolled, each new element with how far its old one was scrolled; and
// focused, the new element of the one that had the focus, active.
export function stateOf(olds, news, active) {
  const state = { kept: [], scrolled: [], focused: null };
  const walk = (oldEls, newEls) => {
    for (const [old, now] of pairsOf(oldEls, newEls)) {
      if (old === now) continue;
      if (keeps(old, now)) { state.kept.push([old, now]); continue; }
      if (old.scrollTop || old.scrollLeft) state.scrolled.push([now, old.scrollTop, old.scrollLeft]);
      if (old === active) state.focused = now;
      walk([...old.children], [...now.children]);
    }
  };
  walk(olds, news);
  return state;
}

// replaceKeeping replaces el's children with nodes, as replaceChildren does, in one step, and keeps what stateOf finds
// in those shown, and how far el's parent, which scrolls the page, was scrolled. An element stays only where the
// browser can move it without loading it again (moveBefore); elsewhere its new one takes its place, as before.
export function replaceKeeping(el, nodes) {
  const replace = Object.getPrototypeOf(el).replaceChildren;
  const before = [...el.childNodes];
  const scroller = el.parentNode;
  const top = scroller ? scroller.scrollTop : 0;
  const state = stateOf([...el.children], nodes.filter((n) => n.nodeType === 1), el.ownerDocument.activeElement);
  if (state.kept.length && typeof el.moveBefore === "function") {
    el.append(...nodes);
    for (const [old, now] of state.kept) {
      now.parentNode.moveBefore(old, now);
      now.remove();
    }
    const staying = new Set([...nodes, ...state.kept.map(([old]) => old)]);
    before.filter((n) => !staying.has(n)).forEach((n) => n.remove());
  } else {
    replace.call(el, ...nodes);
  }
  for (const [now, scrollTop, scrollLeft] of state.scrolled) Object.assign(now, { scrollTop, scrollLeft });
  if (state.focused && state.focused.isConnected) state.focused.focus({ preventScroll: true });
  if (scroller && before.length) scroller.scrollTop = top;
}
