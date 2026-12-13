// How the Console shows that a move to another page was taken while that page loads (Figma App/Page progress): a thin
// line along the top of the window, which the router starts as the move starts and which ends once the router has drawn
// the move's page and the shell shows it (lib/swap.js), so the page shown stays as it is meanwhile. Its look and growth
// are .app-page-progress's (lib/shell.css), which shows it only after a moment, so a page that shows at once draws no
// line.
//
// It imports nothing, so its tests run in Node (web/console/tests/progress.test.js).

// line is the line shown, or null while no move is in flight; move numbers the moves; moveDrawn is whether the router
// has drawn the latest one's page. Only the latest move's render ends the line: the shell can't tell whose page it
// shows, and a page of an older move that shows late leaves the line of the move in flight.
let line = null;
let move = 0;
let moveDrawn = true;

// startProgress shows the line for a move to another page, unless one in flight shows it already: a redirect, or a
// second click before the first page showed, carries on the line rather than start it over. It returns the move's
// number.
export function startProgress() {
  move++;
  moveDrawn = false;
  if (line) return move;
  line = document.createElement("div");
  line.className = "app-page-progress";
  line.setAttribute("aria-hidden", "true");
  document.body.append(line);
  return move;
}

// drawnProgress tells that the router drew the page of move ofMove, or failed to: for the latest move, it ends the line
// at once, unless held, when the shell holds the page back until it shows (endProgress).
export function drawnProgress(ofMove, held) {
  if (ofMove !== move) return;
  moveDrawn = true;
  if (!held) removeLine();
}

// endProgress tells that the shell showed a page: it ends the line once the router has drawn the latest move's page.
export function endProgress() {
  if (moveDrawn) removeLine();
}

function removeLine() {
  line?.remove();
  line = null;
}
