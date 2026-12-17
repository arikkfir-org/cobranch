// livelog.js keeps count of a log that a stream fills (lib/run.js, lib/delivery.js): which lines of a batch the log
// lacks. It also picks which of a delivery root's logs the delivery's page shows.

// setupContainers are the containers every delivery root's pod runs before its own. The page shows their logs only
// when the root's own container logged nothing.
export const setupContainers = ["cobranch-checkout", "cobranch-tools"];

// newLines are the lines of batch, a stream's lines event, that a log holding count lines lacks, with their times.
// The batch's first line is line fromLine of the log. A batch that repeats lines the log already holds gives only the
// rest, and one the log holds whole gives none. A delivery's batch has no times, and gives none.
export function newLines(count, batch) {
  const known = Math.max(0, count - (batch.fromLine - 1));
  return { texts: batch.lines.slice(known), times: (batch.times || []).slice(known) };
}

// shownLog is the log of a delivery's root that its page shows, of the root's logs in the order its pod ran their
// containers. It is the log of the root's own container. When that logged nothing, it is the last log before it that
// did, which says why the root never reached its own container. logged says whether a log holds lines. With no log
// that holds lines, it is the last log, and with no logs at all, null.
export function shownLog(logs, logged) {
  return logs.find((l) => !setupContainers.includes(l.container) && logged(l)) || [...logs].reverse().find(logged) || logs[logs.length - 1] || null;
}
