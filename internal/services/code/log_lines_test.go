package code_test

import (
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/orgs"
)

func TestNewLineRange(t *testing.T) {
	t.Parallel()
	of := func(n int) *int { return &n }
	tests := []struct {
		name      string
		from      *int
		count     *int
		want      code.LineRange
		wantField string
	}{
		{name: "the whole log", want: code.LineRange{}},
		{name: "the tail", count: of(200), want: code.LineRange{Count: 200}},
		{name: "from a line to the end", from: of(3), want: code.LineRange{From: 3}},
		{name: "a range", from: of(3), count: of(2), want: code.LineRange{From: 3, Count: 2}},
		{name: "a line before the first", from: of(0), wantField: "fromLine"},
		{name: "no lines", count: of(0), wantField: "lineCount"},
		{name: "fewer than none", count: of(-5), wantField: "lineCount"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := code.NewLineRange(tt.from, tt.count)
			var verr *orgs.ValidationError
			if tt.wantField != "" {
				if !errors.As(err, &verr) || verr.Field != tt.wantField || verr.Code != "lines.invalid" {
					t.Errorf("NewLineRange() error = %v, want lines.invalid of %s", err, tt.wantField)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("NewLineRange() = %+v, %v, want %+v", got, err, tt.want)
			}
		})
	}
}

func TestRunLogLines(t *testing.T) {
	t.Parallel()
	at := func(s int) time.Time { return now.Add(time.Duration(s) * time.Second).UTC() }
	stamped := func(lines ...string) string {
		var log string
		for i, line := range lines {
			log += at(i+1).Format(time.RFC3339Nano) + " " + line
		}
		return log
	}
	log := stamped("one\n", "two\n", "three\n", "four\n", "five\n")
	tests := []struct {
		name      string
		log       string
		lines     code.LineRange
		wantText  string
		wantTimes []time.Time
	}{
		{name: "the whole log", log: log, wantText: "one\ntwo\nthree\nfour\nfive\n", wantTimes: []time.Time{at(1), at(2), at(3), at(4), at(5)}},
		{name: "the tail, with its lines' times", log: log, lines: code.LineRange{Count: 2}, wantText: "four\nfive\n", wantTimes: []time.Time{at(4), at(5)}},
		{name: "a tail longer than the log", log: log, lines: code.LineRange{Count: 50}, wantText: "one\ntwo\nthree\nfour\nfive\n",
			wantTimes: []time.Time{at(1), at(2), at(3), at(4), at(5)}},
		{name: "a range", log: log, lines: code.LineRange{From: 2, Count: 2}, wantText: "two\nthree\n", wantTimes: []time.Time{at(2), at(3)}},
		{name: "from a line to the end", log: log, lines: code.LineRange{From: 4}, wantText: "four\nfive\n", wantTimes: []time.Time{at(4), at(5)}},
		{name: "a range past the end", log: log, lines: code.LineRange{From: 9, Count: 2}, wantText: ""},
		{name: "a range as long as an int holds", log: log, lines: code.LineRange{From: 2, Count: math.MaxInt}, wantText: "two\nthree\nfour\nfive\n",
			wantTimes: []time.Time{at(2), at(3), at(4), at(5)}},
		{name: "a tail as long as an int holds", log: log, lines: code.LineRange{Count: math.MaxInt}, wantText: "one\ntwo\nthree\nfour\nfive\n",
			wantTimes: []time.Time{at(1), at(2), at(3), at(4), at(5)}},
		{name: "a last line without its newline", log: stamped("one\n", "two"), lines: code.LineRange{Count: 1}, wantText: "two", wantTimes: []time.Time{at(2)}},
		{name: "a log kept before logs kept their times", log: "one\ntwo\nthree\n", lines: code.LineRange{Count: 2}, wantText: "two\nthree\n"},
		{name: "an empty log", log: "", lines: code.LineRange{Count: 2}, wantText: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture()
			started := now
			r := f.store.AddRun(f.repo, code.Run{State: jobs.StateFailed, StartedAt: &started, Definition: jobs.Job{Script: "make"}})
			f.service.WithRunLogs(archived{repo: f.repo, logs: map[uuid.UUID]map[string][]byte{r.ID: {"main": []byte(tt.log)}}}, nil, 0)
			l, err := f.service.RunLog(t.Context(), f.max, f.repo, r.Number, "main", tt.lines)
			if err != nil || string(l.Text) != tt.wantText || !slices.EqualFunc(l.Times, tt.wantTimes, time.Time.Equal) {
				t.Errorf("RunLog(%+v) = %q at %v, %v, want %q at %v", tt.lines, l.Text, l.Times, err, tt.wantText, tt.wantTimes)
			}
		})
	}
}

func TestDeliveryLogLines(t *testing.T) {
	t.Parallel()
	f := newFixture()
	started := now
	e := f.store.AddEnvironment(f.repo, code.Environment{Branch: "main"})
	d := f.store.AddDelivery(f.repo, code.Delivery{EnvironmentID: e.ID, Kind: code.DeliverCommit, State: code.DeliveryFailed})
	root := code.DeliveryRoot{ID: uuid.New(), Name: "network", Kind: code.RootTerraform, State: code.RootFailed, StartedAt: &started}
	f.store.RootList[d.ID] = []code.DeliveryRoot{root}
	f.service.WithRunLogs(archived{repo: f.repo, logs: map[uuid.UUID]map[string][]byte{root.ID: {
		"cobranch-checkout": []byte("checking out\nchecked out\n"), "terraform": []byte("Planning\nError: denied\n"),
	}}}, nil, 0)
	tests := []struct {
		name  string
		lines code.LineRange
		want  []string
	}{
		{name: "every log whole", want: []string{"network/cobranch-checkout: checking out\nchecked out\n", "network/terraform: Planning\nError: denied\n"}},
		{name: "each log's tail", lines: code.LineRange{Count: 1}, want: []string{"network/cobranch-checkout: checked out\n", "network/terraform: Error: denied\n"}},
		{name: "each log's first line", lines: code.LineRange{From: 1, Count: 1}, want: []string{"network/cobranch-checkout: checking out\n", "network/terraform: Planning\n"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs, err := f.service.DeliveryLogs(t.Context(), f.max, f.repo, d.Number, tt.lines)
			if got := rootLogLines(logs); err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("DeliveryLogs(%+v) = %q, %v, want %q", tt.lines, got, err, tt.want)
			}
		})
	}
	if l, err := f.service.DeliveryLog(t.Context(), f.max, f.repo, d.Number, "network", "terraform", code.LineRange{Count: 1}); err != nil || string(l.Text) != "Error: denied\n" {
		t.Errorf("DeliveryLog() of the tail = %q, %v, want its last line", l.Text, err)
	}
}
