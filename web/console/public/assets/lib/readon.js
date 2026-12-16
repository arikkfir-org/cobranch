// Where a diff's viewer reads on once they fold a file they had scrolled into: its header was pinned at the top over its
// lines, so folding them away moves every file after it up by as much, and the next would show from its middle.

// foldReadingOn folds card, as fold does, and, when its header was pinned over the card's lines, scrolled past the
// card's top, brings the card after it to the top, so its viewer reads on from the next file's first line; after the
// last file, the folded card itself comes to the top. A card whose top shows folds where it is.
export function foldReadingOn(card, header, fold) {
  // A header sits on its card's top border, unless it is pinned below it: then the card's top is above the screen.
  const pinned = header.getBoundingClientRect().top - card.getBoundingClientRect().top > card.clientTop + 0.5;
  fold();
  if (pinned) (card.nextElementSibling || card).scrollIntoView({ block: "start" });
}
