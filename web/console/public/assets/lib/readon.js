// Where a diff's viewer reads on once they fold a file they had scrolled into: its header was pinned at the top over its
// lines, so folding them away moves every file after it up by as much, and the next would show from its middle.

// foldReadingOn folds card, as fold does, and, when its header was pinned over the card's lines, scrolled past the
// card's top, brings the card after it to the top, so its viewer reads on from the next file's first line; after the
// last file, it brings the folded card itself as near the top as the page's end lets it come. It passes over cards that
// don't show, such as files hidden once viewed; when no card after it shows and the folded card doesn't either, it
// scrolls nothing. A card whose top shows folds where it is, the cards after it moving up. It answers what takes the
// fold back: it unfolds card, as unfold does, and returns its viewer to where they were reading.
export function foldReadingOn(card, header, fold, unfold) {
  // A header sits on its card's top border, unless it is pinned below it: then the card's top is above the screen.
  const pinned = header.getBoundingClientRect().top - card.getBoundingClientRect().top > card.clientTop + 0.5;
  const scroller = scrollerOf(card);
  const scrollTop = scroller ? scroller.scrollTop : 0;
  unanchored(scroller, fold);
  if (pinned) {
    let next = card.nextElementSibling;
    while (next && !shows(next)) next = next.nextElementSibling;
    if (next || shows(card)) (next || card).scrollIntoView({ block: "start" });
  }
  return () => {
    unfold();
    if (scroller) scroller.scrollTop = scrollTop;
  };
}

// unanchored makes change with scroller's scroll anchoring off: for a card that leaves the page, the browser would hold
// the next card still instead, scrolling the page up by the card's height, to its top for a short one.
function unanchored(scroller, change) {
  if (!scroller) return change();
  scroller.style.overflowAnchor = "none";
  change();
  void scroller.offsetHeight; // lays the change out while anchoring is off
  scroller.style.overflowAnchor = "";
}

// shows tells whether el takes a place on the page: an element that isn't drawn has no boxes.
const shows = (el) => el.getClientRects().length > 0;

// scrollerOf is what scrolls el's lines: the nearest of its ancestors scrolled down, as the one that scrolls a card
// past its top under its pinned header is; none when none is.
function scrollerOf(el) {
  let ancestor = el.parentElement;
  while (ancestor && !(ancestor.scrollTop > 0)) ancestor = ancestor.parentElement;
  return ancestor;
}
