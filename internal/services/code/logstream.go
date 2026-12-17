package code

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"cobranch.dev/internal/services/jobs"
)

// LogEventKind names what one event of a log stream holds. A page that shows a running job opens one stream, which
// sends everything the page needs while the job runs
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/live-logs.md, "Events").
type LogEventKind string

// The kinds of event a log stream sends.
const (
	// LogEventState holds the job as it stands. A stream sends it when it opens, and each time the job changes.
	LogEventState LogEventKind = "state"
	// LogEventSteps holds a run's steps. A stream sends them when the run's pod is there, and each time a container
	// starts or ends.
	LogEventSteps LogEventKind = "steps"
	// LogEventLines holds new lines of one log.
	LogEventLines LogEventKind = "lines"
	// LogEventEnd holds the job as it ended. It is a stream's last event.
	LogEventEnd LogEventKind = "end"
)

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

// logBatch gathers the lines of one log for a log stream. It holds them until a moment passes after the first, or
// until it holds as much as one event may.
type logBatch struct {
	lines LogLines
	bytes int
	timer *time.Timer
}

// newLogBatch is the batch of the log of container, whose next line is line number from.
func newLogBatch(container string, from int) *logBatch {
	return &logBatch{lines: LogLines{Container: container, FromLine: from}}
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
	*b = logBatch{lines: LogLines{Container: taken.Container, FromLine: taken.FromLine + len(taken.Lines)}}
	return taken
}
