// The window a sidebar section shows of its items when it shows them in their own order rather than those the viewer
// opened last, as Repositories does: at most windowItemCount of them, around the item the page shows, with a More...
// row at either end beyond which there are more (lib/sidebar.js).

// shownRange is the part of a section's itemCount items it shows, { start, end } with end past the last: all of them
// while there are at most windowItemCount; otherwise kept, the part it showed last, while kept still fits the items and
// holds the item the page shows (currentIndex, -1 for none), so opening an item it shows moves none of them; otherwise
// the first windowItemCount when they hold that item or the page shows none, and else windowItemCount around it, as
// many before it as fit under half, ending at the last item at most.
export function shownRange(itemCount, currentIndex, kept, windowItemCount) {
  if (itemCount <= windowItemCount) return { start: 0, end: itemCount };
  const keptFits = kept && kept.start >= 0 && kept.end <= itemCount && kept.end - kept.start >= windowItemCount;
  if (keptFits && (currentIndex < 0 || (currentIndex >= kept.start && currentIndex < kept.end))) return kept;
  if (currentIndex < windowItemCount) return { start: 0, end: windowItemCount };
  const start = Math.min(currentIndex - Math.floor((windowItemCount - 1) / 2), itemCount - windowItemCount);
  return { start, end: start + windowItemCount };
}

// revealedRange is the part of its itemCount items a section shows once its viewer presses More... at its start (before
// true) or its end: windowItemCount more items that way, as many as there are.
export function revealedRange(itemCount, range, windowItemCount, before) {
  return before ? { start: Math.max(0, range.start - windowItemCount), end: range.end }
    : { start: range.start, end: Math.min(itemCount, range.end + windowItemCount) };
}
