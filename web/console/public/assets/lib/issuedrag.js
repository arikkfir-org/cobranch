// Dragging an issue of a view, a row of the issues table (lib/issuetable.js) or a card of the issues board
// (lib/issueboard.js), to another place of the epic whose page shows the view, or to another cell of the board. An epic
// has one order for its issues, the same for everyone, which a view without a sort shows: a line shows where the issue
// would go, and a drop saves its place there. A view with a sort, or one that isn't an epic's, has no such places.

import { api } from "./api.js";
import { moveItem } from "./issuegroups.js";
import { placeAmong } from "./issueviews.js";

// handOrdered is whether the viewer may drag the issues layout t shows into an order: those of an epic, without a sort,
// for a viewer with issues.write on the epic.
export const handOrdered = (t) => Boolean(t.epic) && !t.shown.sort.length && t.can("issues.write", t.epic);

// placeIn is the place in a group that a drop at y gives the issue of number (placeAmong), null where layout t takes none.
export const placeIn = (t, leaf, number, y) => (handOrdered(t) ? placeAmong([...leaf.items].map(([other, { el }]) => {
  const { top, bottom } = el.getBoundingClientRect();
  return { number: other, top, bottom };
}), number, y) : null);

// savePlace puts the issue of number at place, beside another one of the epic of layout t.
export const savePlace = (t, number, { beforeNumber, afterNumber }) => api("PUT", "/orgs/" + t.org.slug + "/issues/" + t.epic.number + "/order/" + number,
  { beforeNumber, afterNumber });

// placeItem puts the issue of number at place in its group at once, and saves it there. When the API refuses, such as for an
// issue that left the epic meanwhile, the issue goes back.
export async function placeItem(t, leaf, number, place) {
  const index = [...leaf.items.keys()].indexOf(number);
  t.busyCount++;
  moveItem(leaf, number, place.index);
  try {
    await savePlace(t, number, place);
  } catch (err) {
    t.fail(err);
    if (!leaf.stop.signal.aborted) moveItem(leaf, number, index);
  } finally {
    t.busyCount--;
  }
}

// takeDrags lets the viewer drag the issues' elements of layout t that are draggable. boxSelector finds a group's box, and
// targetIn(leaf, e) answers what a drop on the group leaf changes, with its place when it has one, or null when nothing.
// showOver(leaf) shows the group that takes the issue, null for none, and drop(drag, target) hears the drop, each target
// with its leaf. draggingClass is the class of the element being dragged, which t.drag holds as { leaf, issue, el }
// while it is.
export function takeDrags(t, { boxSelector, draggingClass, targetIn, showOver = () => null, drop }) {
  const { root } = t;
  t.drag = null;
  // The element that the line shows beside, and the line's class there.
  let line = null;
  const show = (target) => {
    showOver(target?.leaf ?? null);
    const { beforeNumber, afterNumber } = target?.place ?? {};
    line?.[0].classList.remove(line[1]);
    line = target?.place ? [target.leaf.items.get(beforeNumber ?? afterNumber).el, beforeNumber ? "drop-line-before" : "drop-line-after"] : null;
    line?.[0].classList.add(line[1]);
  };
  const targetOf = (e) => {
    const box = t.drag && e.target.closest?.(boxSelector);
    const leaf = box && t.targets.get(box);
    const target = leaf && targetIn(leaf, e);
    return target ? { ...target, leaf } : null;
  };
  // The layout is busy until the drag ends, so what changes meanwhile shows after it, and the element stays in the page.
  // The element fades a moment later, once the browser has drawn the one that follows the pointer.
  const begin = (e) => {
    const el = e.target.closest?.("[data-number]");
    const leaf = el && t.targets.get(el.parentElement);
    if (!leaf || !el.draggable || t.drag) return;
    t.drag = { leaf, issue: leaf.items.get(Number(el.dataset.number)).issue, el };
    t.busyCount++;
    e.dataTransfer.effectAllowed = "move";
    e.dataTransfer.setData("text/plain", t.drag.issue.identifier);
    setTimeout(() => { if (t.drag?.el === el) el.classList.add(draggingClass); });
  };
  const end = () => {
    if (!t.drag) return;
    t.drag.el.classList.remove(draggingClass);
    t.drag = null;
    t.busyCount--;
    show(null);
  };
  root.addEventListener("dragstart", begin);
  for (const over of ["dragenter", "dragover"]) {
    root.addEventListener(over, (e) => {
      const target = targetOf(e);
      show(target);
      if (!target) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = "move";
    });
  }
  root.addEventListener("dragleave", (e) => { if (!root.contains(e.relatedTarget)) show(null); });
  root.addEventListener("drop", (e) => {
    const target = targetOf(e);
    if (!target) return;
    e.preventDefault();
    const { drag } = t;
    end();
    drop(drag, target);
  });
  root.addEventListener("dragend", end);
}
