package code

import (
	"bytes"
	"time"

	"cobranch.dev/internal/services/orgs"
)

// LineRange is the part of a log to read, by its lines counted from 1: Count lines from line From, the last Count lines
// when From is 0, or every line from From when Count is 0. The zero LineRange is the whole log. Readers of logs take
// one so that a client that wants a log's end, such as a model reading why a run failed, needn't fetch all of it.
type LineRange struct {
	From  int
	Count int
}

// NewLineRange is the range of a log's lines that from and count ask for, each left out when nil: from the line from
// counts from 1, and at most count lines. It refuses either below 1.
func NewLineRange(from, count *int) (LineRange, error) {
	var r LineRange
	if from != nil {
		if *from < 1 {
			return LineRange{}, &orgs.ValidationError{Field: "fromLine", Code: "lines.invalid", Message: "fromLine counts a log's lines from 1"}
		}
		r.From = *from
	}
	if count != nil {
		if *count < 1 {
			return LineRange{}, &orgs.ValidationError{Field: "lineCount", Code: "lines.invalid", Message: "lineCount is at least 1"}
		}
		r.Count = *count
	}
	return r, nil
}

// cut is the part of text, a log, that r names, its lines being text split after each newline, with times cut alike
// when it holds one time for each line, and none otherwise.
func (r LineRange) cut(text []byte, times []time.Time) ([]byte, []time.Time) {
	if r == (LineRange{}) {
		return text, times
	}
	lines := bytes.SplitAfter(text, []byte("\n"))
	if len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	start, end := 0, len(lines)
	switch {
	case r.From > 0:
		start = min(r.From-1, len(lines))
		if r.Count > 0 {
			end = start + min(r.Count, len(lines)-start) // Count may be as large as an int holds: no sum may overflow
		}
	case r.Count > 0:
		start = max(len(lines)-r.Count, 0)
	}
	if len(times) == len(lines) {
		times = times[start:end]
	} else {
		times = nil
	}
	return bytes.Join(lines[start:end], nil), times
}
