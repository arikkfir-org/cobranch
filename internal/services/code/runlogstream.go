package code

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"reflect"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/live"
)

// logStreamEndWait is how long a run's stream waits for its logs' last lines once the run ended. The page then reads
// the logs the controller kept, so a line that comes later is not lost.
const logStreamEndWait = 5 * time.Second

// RunLogEvent is one event of a run's log stream (FollowRunLog).
type RunLogEvent struct {
	Kind LogEventKind
	// Run is the run as it stands, in a state event, or as it ended, in the end event.
	Run Run
	// Steps are the run's steps, in a steps event.
	Steps []jobs.Step
	// Lines are new lines of one of the run's logs, in a lines event.
	Lines LogLines
	// Sent counts the lines the stream has sent of each log, this event's included, in a lines event. A client gives
	// them back to carry on after them.
	Sent LineCounts
}

// FollowRunLog streams one of the repository's runs while it runs. It takes repo.read. It sends the run at once, and
// again each time it changes. While the run's pod runs, it sends the pod's steps and each log's new lines. Once the
// run ends, it sends the end event and closes the channel. It skips the lines that after counts in each log: those
// the client already has. The channel also closes once ctx ends, or once the run is gone or no longer the viewer's to
// read. A run that isn't there is repos.ErrNotFound. A run's page follows it.
func (s *Service) FollowRunLog(ctx context.Context, v Viewer, repoID uuid.UUID, number int64, after LineCounts) (<-chan RunLogEvent, error) {
	ctx, span := tracer.Start(ctx, "code.Service.FollowRunLog")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.run.number", number))
	var wake <-chan struct{}
	stopWaking := func() {}
	if s.notifier != nil {
		wake, stopWaking = s.notifier.Watch(repoID)
	}
	r, err := s.Run(ctx, v, repoID, number)
	if err != nil {
		stopWaking()
		return nil, recordFailure(span, "reading the run", err)
	}
	out := make(chan RunLogEvent, 1)
	stream := &runLogStream{service: s, viewer: v, run: r, sent: maps.Clone(after), following: map[string]bool{},
		batches: make(chan LogLines), ended: make(chan struct{}), out: out}
	if stream.sent == nil {
		stream.sent = LineCounts{}
	}
	go func() {
		defer close(out)
		defer stopWaking()
		stream.stream(ctx, wake)
	}()
	return out, nil
}

// runLogStream is one run's stream, as FollowRunLog sends it. Only its goroutine reads and changes it. The goroutines
// that follow its logs reach it through batches and ended alone.
type runLogStream struct {
	service *Service
	viewer  Viewer
	// run is the run as the stream sent it last.
	run Run
	// sent counts the lines the stream has sent of each log, the client's own lines included.
	sent LineCounts
	// steps receives the pod's steps once the stream watches the pod, until the pod is gone.
	steps    <-chan []jobs.Step
	watching bool
	// masked are the values the run's logs hide, once maskedRead.
	masked     []string
	maskedRead bool
	// following names the containers whose logs the stream follows, or followed.
	following map[string]bool
	// followers counts the logs the stream still follows. Each sends its lines on batches, and receives on ended once
	// its log ends.
	followers int
	batches   chan LogLines
	ended     chan struct{}
	out       chan<- RunLogEvent
}

// stream sends the run's events until the run ends or ctx ends. It reads the run again each time wake receives, and
// every live.Poll for a change it missed. The pod's watch and the logs' follows stop when it returns.
func (st *runLogStream) stream(ctx context.Context, wake <-chan struct{}) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if !st.send(ctx, RunLogEvent{Kind: LogEventState, Run: st.run}) {
		return
	}
	poll := time.NewTicker(live.Poll)
	defer poll.Stop()
	for st.run.State.Active() {
		if !st.watchPod(ctx) {
			return
		}
		var ok bool
		select {
		case <-ctx.Done():
			return
		case <-wake:
			ok = st.readRun(ctx)
		case <-poll.C:
			ok = st.readRun(ctx)
		case steps, open := <-st.steps:
			ok = st.takeSteps(ctx, steps, open)
		case lines := <-st.batches:
			ok = st.sendLines(ctx, lines)
		case <-st.ended:
			ok, st.followers = true, st.followers-1
		}
		if !ok {
			return
		}
	}
	st.finish(ctx)
}

// finish sends the lines the run's logs still send, for logStreamEndWait at most, and then the end event.
func (st *runLogStream) finish(ctx context.Context) {
	wait := time.NewTimer(logStreamEndWait)
	defer wait.Stop()
	for st.followers > 0 {
		select {
		case <-ctx.Done():
			return
		case <-wait.C:
			st.followers = 0
		case lines := <-st.batches:
			if !st.sendLines(ctx, lines) {
				return
			}
		case <-st.ended:
			st.followers--
		}
	}
	st.send(ctx, RunLogEvent{Kind: LogEventEnd, Run: st.run})
}

// send sends e, and reports whether it did before ctx ended.
func (st *runLogStream) send(ctx context.Context, e RunLogEvent) bool {
	select {
	case st.out <- e:
		return true
	case <-ctx.Done():
		return false
	}
}

// readRun reads the run again and sends it if it changed while it still runs: the end event carries it once it ended.
// It reports false when the read failed, which it logs unless ctx ended or the run is gone from the viewer.
func (st *runLogStream) readRun(ctx context.Context) bool {
	r, err := st.service.Run(ctx, st.viewer, st.run.RepoID, st.run.Number)
	if err != nil {
		if ctx.Err() == nil && !errors.Is(gone(err), live.ErrGone) {
			slog.ErrorContext(ctx, "Reading a streamed run again failed", "error", err)
		}
		return false
	}
	if reflect.DeepEqual(r, st.run) {
		return true
	}
	st.run = r
	return !r.State.Active() || st.send(ctx, RunLogEvent{Kind: LogEventState, Run: r})
}

// watchPod starts to watch the run's pod once it runs, if the run has one. A webhook's run has none, and nor has an
// agent's: its task runs in a pod of the agent's. It reports false when the watch failed, which it logs.
func (st *runLogStream) watchPod(ctx context.Context) bool {
	pods := st.service.logs.live
	kind := st.run.Definition.Kind()
	if st.watching || pods == nil || st.run.State != jobs.StateRunning || kind == jobs.KindWebhook || kind == jobs.KindAgent {
		return true
	}
	steps, err := pods.WatchPod(ctx, st.run.OrgID, st.run.ID)
	if err != nil {
		slog.ErrorContext(ctx, "Watching a streamed run's pod failed", "error", err, "run", st.run.ID)
		return false
	}
	st.steps, st.watching = steps, true
	return true
}

// takeSteps sends the pod's steps, and follows the log of each container that started. A closed channel says the
// pod is gone: the run's end then comes with its state. It reports false when it couldn't send or follow.
func (st *runLogStream) takeSteps(ctx context.Context, steps []jobs.Step, open bool) bool {
	if !open {
		st.steps = nil
		return true
	}
	if !st.send(ctx, RunLogEvent{Kind: LogEventSteps, Steps: steps}) {
		return false
	}
	for _, step := range steps {
		if step.State != jobs.StepWaiting && !st.following[step.Name] && !st.followLog(ctx, step.Name) {
			return false
		}
	}
	return true
}

// followLog follows one container's log, after the lines the stream already sent of it. It reads the values the
// run's logs hide first, once. It reports false when either failed, which it logs.
func (st *runLogStream) followLog(ctx context.Context, container string) bool {
	pods := st.service.logs.live
	if !st.maskedRead {
		masked, err := pods.Masked(ctx, st.run.OrgID, st.run.ID)
		if err != nil {
			slog.ErrorContext(ctx, "Reading a streamed run's masked values failed", "error", err, "run", st.run.ID)
			return false
		}
		st.masked, st.maskedRead = masked, true
	}
	skip := st.sent[container]
	lines, err := pods.FollowLog(ctx, st.run.OrgID, st.run.ID, container, st.masked, skip, st.service.logs.limit)
	if err != nil {
		slog.ErrorContext(ctx, "Following a streamed run's log failed", "error", err, "run", st.run.ID, "container", container)
		return false
	}
	st.following[container] = true
	st.followers++
	go st.gather(ctx, newLogBatch(container, skip+1), lines)
	return true
}

// gather gathers a log's lines into batches, and passes each to the stream. Its own goroutine runs it, until the log
// ends or ctx ends.
func (st *runLogStream) gather(ctx context.Context, batch *logBatch, lines <-chan jobs.LogLine) {
	defer func() {
		select {
		case st.ended <- struct{}{}:
		case <-ctx.Done():
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case line, open := <-lines:
			if !open {
				st.pass(ctx, batch)
				return
			}
			if batch.add(line) && !st.pass(ctx, batch) {
				return
			}
		case <-batch.due():
			if !st.pass(ctx, batch) {
				return
			}
		}
	}
}

// pass passes the lines batch holds to the stream, if any, and reports whether it could before ctx ended.
func (st *runLogStream) pass(ctx context.Context, batch *logBatch) bool {
	if len(batch.lines.Lines) == 0 {
		return true
	}
	select {
	case st.batches <- batch.take():
		return true
	case <-ctx.Done():
		return false
	}
}

// sendLines counts lines as sent and sends them.
func (st *runLogStream) sendLines(ctx context.Context, lines LogLines) bool {
	st.sent[lines.Container] = lines.FromLine - 1 + len(lines.Lines)
	return st.send(ctx, RunLogEvent{Kind: LogEventLines, Lines: lines, Sent: maps.Clone(st.sent)})
}
