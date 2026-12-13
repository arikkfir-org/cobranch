// How the Console shows that a move to another page was taken while that page loads (Figma App/Page progress): a thin
// line along the top of the window, which the router starts as the move starts and the shell ends as the next page
// shows (lib/swap.js), so the page shown stays as it is meanwhile. Its look and growth are .app-page-progress's
// (lib/shell.css), which shows it only after a moment, so a page that shows at once draws no line.
//
// It imports nothing, so its tests run in Node (web/console/tests/progress.test.js).

// line is the line shown, or null while no move is in flight; move numbers the moves, so a page of an older one that
// shows late (lib/swap.js) leaves the line of the move in flight.
let line = null;
let move = 0;

// startProgress shows the line for a move to another page, unless one in flight shows it already: a redirect, or a
// second click before the first page showed, carries on the line rather than start it over. It returns the move's
// number.
export function startProgress() {
  move++;
  if (line) return move;
  line = document.createElement("div");
  line.className = "app-page-progress";
  line.setAttribute("aria-hidden", "true");
  document.body.append(line);
  return move;
}

// currentMove is the number of the latest move.
export const currentMove = () => move;

// endProgress takes the line away once the page of a move shows, or the move ends without one: only for the latest
// move (ofMove, the latest by default), so a page of an older move leaves the line of a newer one in flight.
export function endProgress(ofMove = move) {
  if (ofMove !== move) return;
  line?.remove();
  line = null;
}
