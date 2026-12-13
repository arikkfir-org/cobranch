// How the shell swaps one page for the next (lib/layout.js frame): the page shown stays until the next one has drawn,
// then the next one shows at once, so moving between pages, or between a page's tabs, never shows the content blank, or
// a part the two pages share (a tab bar, a header) gone and back.
//
// It imports only lib/progress.js, which imports nothing, so its tests run in Node (web/console/tests/swap.test.js).

import { currentMove, endProgress } from "./progress.js";

// pageLongestMillis is how long, in milliseconds, showPage keeps the page shown while the next one draws nothing: a
// page that takes longer has stalled, and shows as it is.
const pageLongestMillis = 5000;
// pendingPage drops the page showPage holds back until it draws, when another page takes its place first; pendingMove
// is the move (lib/progress.js) that page is for.
let pendingPage = null;
let pendingMove = 0;

// showPage shows a page's parts, its heading and main, in content in place of the page shown: at once when none is
// shown (shown is false for a shell drawn anew), else once main has something in it. Until then the parts wait in
// content, hidden (app-pending) but connected, so the page draws into them as into a page shown; after longestMillis
// they show as they are. A page that another takes the place of before it drew never shows. Showing a page ends the
// line that shows the move to it (lib/progress.js), unless a newer move is in flight.
export function showPage(content, parts, main, shown, longestMillis = pageLongestMillis) {
  if (pendingPage) pendingPage();
  const move = currentMove();
  if (!shown || !content.childElementCount) {
    content.replaceChildren(...parts);
    content.scrollTop = 0;
    endProgress(move);
    return;
  }
  const before = [...content.children];
  let timer = 0;
  const observer = new MutationObserver(() => main.childNodes.length && swap());
  const settle = () => {
    observer.disconnect();
    clearTimeout(timer);
    pendingPage = null;
  };
  const swap = () => {
    settle();
    before.forEach((el) => el.remove());
    parts.forEach((el) => el.classList.remove("app-pending"));
    content.scrollTop = 0;
    endProgress(move);
  };
  parts.forEach((el) => el.classList.add("app-pending"));
  content.append(...parts);
  observer.observe(main, { childList: true });
  timer = setTimeout(swap, longestMillis);
  pendingMove = move;
  pendingPage = () => {
    settle();
    parts.forEach((el) => el.remove());
  };
}

// pagePending is whether showPage holds back, until it draws, a page of the latest move.
export const pagePending = () => pendingPage !== null && pendingMove === currentMove();
