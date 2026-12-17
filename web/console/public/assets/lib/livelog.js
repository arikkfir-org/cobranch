// livelog.js keeps count of a log that a run's stream fills (lib/run.js): which lines of a batch the log lacks.

// newLines are the lines of batch, a stream's lines event, that a log holding count lines lacks, with their times.
// The batch's first line is line fromLine of the log. A batch that repeats lines the log already holds gives only the
// rest, and one the log holds whole gives none.
export function newLines(count, batch) {
  const known = Math.max(0, count - (batch.fromLine - 1));
  return { texts: batch.lines.slice(known), times: batch.times.slice(known) };
}
