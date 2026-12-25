package graphql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
)

// Run is one run of a repository's job as the schema shows it, with the repository it is of, from which its logs
// resolve.
type Run struct {
	ID         string        `json:"id"`
	Number     int           `json:"number"`
	Job        *PrincipalRef `json:"job"`
	Sha        string        `json:"sha"`
	Ref        string        `json:"ref"`
	Trigger    *RunTrigger   `json:"trigger"`
	CauseRun   *int          `json:"causeRun,omitempty"`
	Attempt    int           `json:"attempt"`
	RerunOf    *int          `json:"rerunOf,omitempty"`
	Definition *Job          `json:"definition"`
	Candidate  *CandidateRef `json:"candidate,omitempty"`
	TaskNumber *int          `json:"taskNumber,omitempty"`
	// IDTokensIssued and IDTokenAudiences are how many ID tokens it was issued, and for whom.
	IDTokensIssued   int           `json:"idTokensIssued"`
	IDTokenAudiences []string      `json:"idTokenAudiences,omitempty"`
	State            RunState      `json:"state"`
	Reason           string        `json:"reason"`
	StartProblem     *StartProblem `json:"startProblem,omitempty"`
	StartedBy        *PrincipalRef `json:"startedBy,omitempty"`
	CausedBy         *Actor        `json:"causedBy,omitempty"`
	QueuedAt         time.Time     `json:"queuedAt"`
	StartedAt        *time.Time    `json:"startedAt,omitempty"`
	StepsStartedAt   *time.Time    `json:"stepsStartedAt,omitempty"`
	EndedAt          *time.Time    `json:"endedAt,omitempty"`
	// Estimate is how its job did over the days Cobranch estimates it from, and Performance how it did over each.
	Estimate    *Performance   `json:"estimate,omitempty"`
	Performance []*Performance `json:"performance,omitempty"`
	Version     int            `json:"version"`
	repoID      uuid.UUID
}

// run is r as the API shows it.
func run(r code.Run) (*Run, error) {
	def, err := job(r.Definition)
	if err != nil {
		return nil, fmt.Errorf("showing run #%d: %w", r.Number, err)
	}
	out := &Run{ID: r.ID.String(), Number: int(r.Number), Job: commitPrincipal(&r.Job), Sha: r.SHA, Ref: r.Ref,
		Trigger: trigger(r.Trigger), Definition: def, State: RunState(strings.ToUpper(string(r.State))), Reason: r.Reason,
		StartProblem: startProblem(r.StartProblem),
		StartedBy:    commitPrincipal(r.StartedBy), CausedBy: actor(r.CausedBy), QueuedAt: r.QueuedAt.UTC(), StartedAt: utc(r.StartedAt),
		StepsStartedAt: utc(r.StepsStartedAt), EndedAt: utc(r.EndedAt), IDTokensIssued: int(r.IDTokensIssued), IDTokenAudiences: r.IDTokenAudiences, Version: int(r.Version), repoID: r.RepoID}
	if r.CauseRun != 0 {
		cause := int(r.CauseRun)
		out.CauseRun = &cause
	}
	out.Attempt = int(max(r.Attempt, 1))
	out.Estimate, out.Performance = estimate(r.Estimate), performances(r.Performance)
	if r.RerunOf != 0 {
		first := int(r.RerunOf)
		out.RerunOf = &first
	}
	if r.TaskNumber != 0 {
		task := int(r.TaskNumber)
		out.TaskNumber = &task
	}
	if c := r.Trigger.Candidate; c != nil {
		out.Candidate = &CandidateRef{Number: int(c.Number), Branch: c.Branch}
	}
	return out, nil
}

// trigger is e as the API shows it.
func trigger(e jobs.Event) *RunTrigger {
	out := &RunTrigger{Kind: string(e.Kind), Sha: e.SHA, Ref: e.Ref, Name: e.Name, State: e.State, ActorID: idOf(e.ActorID),
		Push: idOf(e.PushID)}
	if len(e.Data) > 0 {
		var data any
		if json.Unmarshal(e.Data, &data) == nil {
			out.Data = data
		}
	}
	if !e.Slot.IsZero() {
		slot := e.Slot.UTC()
		out.Slot = &slot
	}
	return out
}

// eventInput is the event postEvent posts: its data as JSON.
func eventInput(name string, branch *string, data any) (code.EventInput, error) {
	in := code.EventInput{Name: name}
	if branch != nil {
		in.Branch = *branch
	}
	if data != nil {
		encoded, err := json.Marshal(data)
		if err != nil {
			return in, fmt.Errorf("encoding the event's data: %w", err)
		}
		in.Data = encoded
	}
	return in, nil
}

// job is j as the API shows it: its triggers, pod spec and secrets as JSON objects.
func job(j jobs.Job) (*Job, error) {
	out := &Job{Name: j.Name, Kind: string(j.Kind()), Permissions: j.Permissions, Checkout: j.Checkout,
		Script: nonEmpty(j.Script), Image: nonEmpty(j.Image), Queue: nonEmpty(j.Queue),
		Artifacts: []*JobArtifact{}, Takes: []*JobTakenArtifact{}}
	for _, a := range j.Artifacts {
		artifact := &JobArtifact{Name: a.Name, Source: a.Source, SaveOnFailures: a.SaveOnFailures, Required: a.Required}
		if a.Size != 0 {
			artifact.SizeBytes = &a.Size
		}
		if a.Retention != 0 {
			artifact.Retention = new(time.Duration(a.Retention).String())
		}
		out.Artifacts = append(out.Artifacts, artifact)
	}
	for _, t := range j.Takes {
		out.Takes = append(out.Takes, &JobTakenArtifact{Name: t.Name, Job: t.Job, Target: t.Target, Required: t.Required})
	}
	if g := j.Cloud; g != nil && g.Google != nil {
		out.Cloud = &JobCloud{Google: &JobGoogleCloud{Provider: g.Google.Provider, ServiceAccount: nonEmpty(g.Google.ServiceAccount)}}
	}
	if err := object(j.On, &out.On); err != nil {
		return nil, fmt.Errorf("showing job %s's triggers: %w", j.Name, err)
	}
	if j.Pod != nil {
		if err := json.Unmarshal(j.Pod, &out.Pod); err != nil {
			return nil, fmt.Errorf("showing job %s's pod: %w", j.Name, err)
		}
	}
	if j.Secrets != nil {
		out.Secrets = make(map[string]any, len(j.Secrets))
		for env, id := range j.Secrets {
			out.Secrets[env] = id.String()
		}
	}
	if j.Webhook != nil {
		out.WebhookURL = &j.Webhook.URL
	}
	if j.Agent != nil {
		out.Agent, out.AgentInstructions = &j.Agent.Name, nonEmpty(j.Agent.Instructions)
	}
	if j.Timeout != 0 {
		timeout := time.Duration(j.Timeout).String()
		out.Timeout = &timeout
	}
	return out, nil
}

// object copies in to the JSON object out through JSON.
func object(in any, out *map[string]any) error {
	encoded, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("encoding: %w", err)
	}
	if err := json.Unmarshal(encoded, out); err != nil {
		return fmt.Errorf("decoding: %w", err)
	}
	return nil
}

// runsCursor is the run number a page of runs starts before, as after names it: 0 for the newest, and a
// BAD_USER_INPUT error for anything but a number from 1.
func runsCursor(ctx context.Context, after *string) (int64, error) {
	if after == nil {
		return 0, nil
	}
	before, err := strconv.ParseInt(*after, 10, 64)
	if err != nil || before < 1 {
		return 0, refuse(ctx, badUserInput, "cursor.invalid", "start from the cursor the previous page's nextCursor names")
	}
	return before, nil
}

// runPage is page as the API shows it.
func runPage(page code.RunPage) (*RunPage, error) {
	out := &RunPage{Runs: make([]*Run, 0, len(page.Runs)), Total: page.Total}
	for _, r := range page.Runs {
		apiRun, err := run(r)
		if err != nil {
			return nil, err
		}
		out.Runs = append(out.Runs, apiRun)
	}
	if page.Next != 0 {
		next := strconv.FormatInt(page.Next, 10)
		out.NextCursor = &next
	}
	return out, nil
}

// idOf is id as the API shows it, or nil for none.
func idOf(id uuid.UUID) *string {
	if id == uuid.Nil {
		return nil
	}
	s := id.String()
	return &s
}

// nonEmpty is s, or nil when it is empty.
func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// runLogs is logs as the API shows them, their bytes that aren't UTF-8 replaced.
func runLogs(logs []code.RunLog) []*RunLog {
	out := make([]*RunLog, 0, len(logs))
	for _, l := range logs {
		var times []*time.Time
		for _, at := range l.Times {
			times = append(times, &at)
		}
		out = append(out, &RunLog{Container: l.Container, Text: strings.ToValidUTF8(string(l.Text), "\uFFFD"), Times: times, Live: l.Live})
	}
	return out
}

// runSteps are a run's steps as the API shows them.
func runSteps(steps []jobs.Step) []*RunStep {
	out := make([]*RunStep, 0, len(steps))
	for _, s := range steps {
		out = append(out, &RunStep{Name: s.Name, State: RunStepState(strings.ToUpper(string(s.State))), ExitCode: int(s.ExitCode), Reason: s.Reason,
			StartedAt: utc(s.StartedAt), EndedAt: utc(s.EndedAt)})
	}
	return out
}

// openStream opens a stream for the caller of the subscription ctx belongs to. It answers the stream's context, which
// ends once the server stops, and the function that closes it. Past the caller's limit of streams, it refuses with
// RATE_LIMITED.
func openStream(ctx context.Context) (context.Context, func(), error) {
	release, err := server.OpenStream(ctx)
	if errors.Is(err, server.ErrTooManyStreams) {
		return nil, nil, refuse(ctx, rateLimited, "log_stream.limit", "close one of your streams, or wait for one to end")
	}
	if err != nil {
		return nil, nil, fmt.Errorf("opening a stream: %w", err)
	}
	streamCtx, stop := server.UntilStopping(ctx)
	return streamCtx, func() {
		stop()
		release()
	}, nil
}

// shownEvents sends each of a stream's events as show shows it, until the events end or ctx ends, and then closes the
// stream. An event it can't show ends the stream, and it logs it, naming what the stream follows.
func shownEvents[E, S any](ctx context.Context, events <-chan E, closeStream func(), show func(E) (S, error), followed string) <-chan S {
	out := make(chan S)
	go func() {
		defer close(out)
		defer closeStream()
		for e := range events {
			shown, err := show(e)
			if err != nil {
				slog.ErrorContext(ctx, "Showing a stream's event failed", "error", err, "followed", followed)
				return
			}
			select {
			case out <- shown:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out
}

// streamCursor reads the cursor a subscription carries on after: the lines a client has of each log. Without one, it
// has none. A cursor no stream sends refuses the subscription with BAD_USER_INPUT.
func streamCursor(ctx context.Context, after *string) (code.LineCounts, error) {
	var cursor string
	if after != nil {
		cursor = *after
	}
	counts, err := code.ParseLineCounts(cursor)
	if err != nil {
		return nil, refuse(ctx, badUserInput, "cursor.invalid", "subscribe after the cursor of the last LINES event")
	}
	return counts, nil
}

// runLogEvent is one event of a run's stream as the API shows it.
func runLogEvent(e code.RunLogEvent) (*RunLogEvent, error) {
	out := &RunLogEvent{Kind: RunLogEventKind(strings.ToUpper(string(e.Kind)))}
	switch e.Kind {
	case code.LogEventState, code.LogEventEnd:
		r, err := run(e.Run)
		if err != nil {
			return nil, err
		}
		out.Run = r
	case code.LogEventSteps:
		out.Steps = runSteps(e.Steps)
	case code.LogEventLines:
		cursor := e.Sent.String()
		out.Lines, out.Cursor = runLogLines(e.Lines), &cursor
	default:
		return nil, fmt.Errorf("a run's stream has no event %q", e.Kind)
	}
	return out, nil
}

// runLogLines are a log's new lines as the API shows them: their text as UTF-8, and their times in UTC.
func runLogLines(l code.LogLines) *RunLogLines {
	out := &RunLogLines{Container: l.Container, FromLine: l.FromLine, Lines: make([]string, 0, len(l.Lines)), Times: make([]*time.Time, 0, len(l.Lines))}
	for _, line := range l.Lines {
		out.Lines = append(out.Lines, strings.ToValidUTF8(line.Text, "\uFFFD"))
		out.Times = append(out.Times, utc(&line.At))
	}
	return out
}

// startProblem is a failed start as the API answers it: nil for none.
func startProblem(p *jobs.StartProblem) *StartProblem {
	if p == nil {
		return nil
	}
	return &StartProblem{Reason: p.Reason, Since: p.Since.UTC(), AttemptCount: p.AttemptCount, RetryAt: p.RetryAt.UTC(), Stalled: p.Stalled}
}
