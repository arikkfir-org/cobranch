package code

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"cobranch.dev/internal/services/jobs"
)

// LogEventKind names what one event of a log stream holds. A page that shows a running job opens one stream, which
// sends everything the page needs while the job runs
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/live-logs.mdx, "Events").
type LogEventKind string

// The kinds of event a log stream sends.
const (
	// LogEventState holds the job as it stands. A stream sends it when it opens, and each time the job changes.
	LogEventState LogEventKind = "state"
	// LogEventSteps holds a run's steps. A stream sends them when the run's pod is there, and each time a container
	// starts or ends.
	LogEventSteps LogEventKind = "steps"
	// LogEventRoots holds a delivery's roots. A stream sends them when it opens, and each time a root changes.
	LogEventRoots LogEventKind = "roots"
	// LogEventLines holds new lines of one log.
	LogEventLines LogEventKind = "lines"
	// LogEventEnd holds the job as it ended. It is a stream's last event.
	LogEventEnd LogEventKind = "end"
)

// logStreamEndWait is how long a job's stream waits for its logs' last lines once the job ended. The page then reads
// the logs the controller kept, so a line that comes later is not lost.
const logStreamEndWait = 5 * time.Second

// The batches of a log stream: it gathers the lines a log writes for a moment, and sends them as one event.
const (
	// logBatchWait is how long a stream gathers a log's lines before it sends them.
	logBatchWait = 100 * time.Millisecond
	// logBatchLines and logBatchBytes are the most lines, and the most bytes of text, one event holds. A log's lines
	// so far, which a stream reads at once when it opens, then go out as several events.
	logBatchLines = 1000
	logBatchBytes = 256 << 10
)

// LogLines are new lines of one of a job's logs, as a log stream sends them.
type LogLines struct {
	// Root names the delivery's root whose pod wrote the log. It is empty for a run's log.
	Root string
	// Container names the log: the container that wrote it.
	Container string
	// FromLine is the number of the first of Lines in the log, counted from 1.
	FromLine int
	// Lines are the new lines, each whole.
	Lines []jobs.LogLine
}

// LineCounts count the lines a log stream sent of each of its logs, by the log's name. A client that has those lines
// gives them back to carry on where it stopped, and the stream skips them.
type LineCounts map[string]int

// ErrInvalidLineCounts is what ParseLineCounts answers for text that String never writes.
var ErrInvalidLineCounts = errors.New("not the line counts of a log stream")

// String writes the counts as a log stream's event ID: each log's name and count, by name, such as
// cobranch-checkout:14,main:120.
func (c LineCounts) String() string {
	names := make([]string, 0, len(c))
	for name := range c {
		names = append(names, name)
	}
	slices.Sort(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, name+":"+strconv.Itoa(c[name]))
	}
	return strings.Join(parts, ",")
}

// ParseLineCounts reads counts that String wrote. Empty text reads as none: the client has no lines yet. Anything else
// String never writes is ErrInvalidLineCounts.
func ParseLineCounts(text string) (LineCounts, error) {
	counts := LineCounts{}
	if text == "" {
		return counts, nil
	}
	for part := range strings.SplitSeq(text, ",") {
		at := strings.LastIndex(part, ":")
		if at < 1 {
			return nil, ErrInvalidLineCounts
		}
		count, err := strconv.Atoi(part[at+1:])
		if err != nil || count < 0 {
			return nil, ErrInvalidLineCounts
		}
		counts[part[:at]] = count
	}
	return counts, nil
}

// take counts lines as sent of the log called name, and answers those it hadn't counted yet. It reports false when it
// had counted them all. A delivery's stream can read a log's lines twice: from the root's pod, and from what the
// controller kept of it.
func (c LineCounts) take(name string, lines LogLines) (LogLines, bool) {
	known := max(0, c[name]-(lines.FromLine-1))
	if known >= len(lines.Lines) {
		return LogLines{}, false
	}
	lines.FromLine += known
	lines.Lines = lines.Lines[known:]
	c[name] = lines.FromLine - 1 + len(lines.Lines)
	return lines, true
}

// logBatch gathers the lines of one log for a log stream. It holds them until a moment passes after the first, or
// until it holds as much as one event may.
type logBatch struct {
	lines LogLines
	bytes int
	timer *time.Timer
}

// newLogBatch is the batch of the log of container, of root when it is a delivery's, whose next line is line number
// from.
func newLogBatch(root, container string, from int) *logBatch {
	return &logBatch{lines: LogLines{Root: root, Container: container, FromLine: from}}
}

// add adds line, and reports whether the batch is full.
func (b *logBatch) add(line jobs.LogLine) bool {
	b.lines.Lines = append(b.lines.Lines, line)
	b.bytes += len(line.Text)
	if b.timer == nil {
		b.timer = time.NewTimer(logBatchWait)
	}
	return len(b.lines.Lines) >= logBatchLines || b.bytes >= logBatchBytes
}

// due receives once the batch has waited long enough: never while it is empty.
func (b *logBatch) due() <-chan time.Time {
	if b.timer == nil {
		return nil
	}
	return b.timer.C
}

// take answers the lines the batch holds, and empties it for the lines after them.
func (b *logBatch) take() LogLines {
	taken := b.lines
	if b.timer != nil {
		b.timer.Stop()
	}
	*b = logBatch{lines: LogLines{Root: taken.Root, Container: taken.Container, FromLine: taken.FromLine + len(taken.Lines)}}
	return taken
}

// logFollows are the logs a stream follows. A goroutine of its own reads each log. It passes the log's lines to the
// stream in batches, and says when the log ended. Only the stream's goroutine changes count.
type logFollows struct {
	// count counts the logs still followed.
	count   int
	batches chan LogLines
	ended   chan struct{}
}

// newLogFollows is a stream's follows, before it follows any log.
func newLogFollows() *logFollows {
	return &logFollows{batches: make(chan LogLines), ended: make(chan struct{})}
}

// follow gathers lines into batch, the batch of their log, in a goroutine of its own. It stops once the log ends or
// ctx ends.
func (f *logFollows) follow(ctx context.Context, batch *logBatch, lines <-chan jobs.LogLine) {
	f.count++
	go f.gather(ctx, batch, lines)
}

// gather gathers a log's lines into batches, and passes each to the stream, until the log ends or ctx ends.
func (f *logFollows) gather(ctx context.Context, batch *logBatch, lines <-chan jobs.LogLine) {
	defer func() {
		select {
		case f.ended <- struct{}{}:
		case <-ctx.Done():
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case line, open := <-lines:
			if !open {
				f.pass(ctx, batch)
				return
			}
			if batch.add(line) && !f.pass(ctx, batch) {
				return
			}
		case <-batch.due():
			if !f.pass(ctx, batch) {
				return
			}
		}
	}
}

// pass passes the lines batch holds to the stream, if any, and reports whether it could before ctx ended.
func (f *logFollows) pass(ctx context.Context, batch *logBatch) bool {
	if len(batch.lines.Lines) == 0 {
		return true
	}
	select {
	case f.batches <- batch.take():
		return true
	case <-ctx.Done():
		return false
	}
}

// drain hands send the lines the logs still send once the job ended, for logStreamEndWait at most. The stream then
// sends its end. It reports false once ctx ended or send failed.
func (f *logFollows) drain(ctx context.Context, send func(LogLines) bool) bool {
	wait := time.NewTimer(logStreamEndWait)
	defer wait.Stop()
	for f.count > 0 {
		select {
		case <-ctx.Done():
			return false
		case <-wait.C:
			f.count = 0
		case lines := <-f.batches:
			if !send(lines) {
				return false
			}
		case <-f.ended:
			f.count--
		}
	}
	return true
}
