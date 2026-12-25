package code

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/live"
)

// DeliveryLogEvent is one event of a delivery's log stream (FollowDeliveryLog).
type DeliveryLogEvent struct {
	Kind LogEventKind
	// Delivery is the delivery as it stands, in a state event, or as it ended, in the end event.
	Delivery Delivery
	// Roots are the delivery's roots, in a roots event.
	Roots []DeliveryRoot
	// Lines are new lines of one log of one of the delivery's roots, in a lines event.
	Lines LogLines
	// Sent counts the lines the stream has sent of each log, this event's included, in a lines event. It names each
	// log by its root and its container, such as network/terraform. A client gives them back to carry on after them.
	Sent LineCounts
}

// rootLogName names the log of one container of a delivery's root, as a delivery's stream counts its lines: the
// root's name, a slash, and the container's name. Neither name holds a slash, a comma or a colon.
func rootLogName(root, container string) string { return root + "/" + container }

// FollowDeliveryLog streams one of the repository's deliveries while it runs. It takes repo.read. It sends the delivery
// at once, and again each time it changes. While the delivery runs, it also sends its roots at once, and again each
// time a root changes. While a root runs or applies, the stream follows the root's pod and sends its logs' new lines.
// Several roots can run at once. Once a root ended, the stream sends the lines the controller kept of each of its logs
// after what it sent. Once the delivery ends, the stream sends the end event and closes the channel. A delivery that
// already ended sends its state and its end alone. The stream skips the lines that after counts in each log: those the
// client already has. A visitor gets the delivery's state and its end alone, as a visitor reads no roots and no logs.
// The channel also closes once ctx ends, or once the delivery is gone or no longer the viewer's to read. A delivery
// that isn't there is repos.ErrNotFound. A delivery's page follows it.
func (s *Service) FollowDeliveryLog(ctx context.Context, v Viewer, repoID uuid.UUID, number int64, after LineCounts) (<-chan DeliveryLogEvent, error) {
	ctx, span := tracer.Start(ctx, "code.Service.FollowDeliveryLog")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.delivery.number", number))
	var wake <-chan struct{}
	stopWaking := func() {}
	if s.notifier != nil {
		wake, stopWaking = s.notifier.Watch(repoID)
	}
	read, err := s.followedDelivery(ctx, v, repoID, number)
	if err != nil {
		stopWaking()
		return nil, recordFailure(span, "reading the delivery", err)
	}
	out := make(chan DeliveryLogEvent, 1)
	stream := &deliveryLogStream{service: s, viewer: v, repoID: repoID, number: number, read: read, sent: maps.Clone(after),
		roots: map[uuid.UUID]*rootFollow{}, steps: make(chan rootSteps), follows: newLogFollows(), out: out}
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

// readDelivery is a delivery as its stream reads it: the delivery, its roots, and whether the viewer visits its
// repository. A visitor reads no roots.
type readDelivery struct {
	delivery Delivery
	roots    []DeliveryRoot
	visiting bool
}

// followedDelivery reads one of the repository's deliveries and its roots, as Delivery and DeliveryRoots answer them.
func (s *Service) followedDelivery(ctx context.Context, v Viewer, repoID uuid.UUID, number int64) (readDelivery, error) {
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return readDelivery{}, err
	}
	d, err := s.store.Delivery(ctx, repoID, number)
	if err != nil {
		return readDelivery{}, fmt.Errorf("finding delivery #%d: %w", number, err)
	}
	if err := s.readDeliveryPerformance(ctx, repoID, &d); err != nil {
		return readDelivery{}, err
	}
	if visiting {
		err := s.visitorDeliveries(ctx, repoID, []*Delivery{&d})
		return readDelivery{delivery: d, visiting: true}, err
	}
	roots, err := s.store.DeliveryRoots(ctx, repoID, number)
	if err != nil {
		return readDelivery{}, fmt.Errorf("listing delivery #%d's roots: %w", number, err)
	}
	return readDelivery{delivery: d, roots: roots}, nil
}

// deliveryLogStream is one delivery's stream, as FollowDeliveryLog sends it. Only its goroutine reads and changes it.
// The goroutines that watch its roots' pods reach it through steps alone, and those that follow its logs through
// follows alone.
type deliveryLogStream struct {
	service *Service
	viewer  Viewer
	repoID  uuid.UUID
	number  int64
	// read is the delivery and its roots as the stream sent them last.
	read readDelivery
	// sent counts the lines the stream has sent of each log, the client's own lines included.
	sent LineCounts
	// roots are what the stream did with each root, by the root's ID.
	roots map[uuid.UUID]*rootFollow
	// steps receives the steps of each root's pod the stream watches, until the pod is gone.
	steps   chan rootSteps
	follows *logFollows
	out     chan<- DeliveryLogEvent
}

// rootFollow is what a delivery's stream did with one of its roots.
type rootFollow struct {
	root DeliveryRoot
	// watched is whether the stream watches the root's pod, or did.
	watched bool
	// masked are the values the root's logs hide, once maskedRead.
	masked     []string
	maskedRead bool
	// following names the containers whose logs the stream follows, or followed.
	following map[string]bool
	// kept is whether the stream sent the lines the controller kept of the root, once it ended.
	kept bool
}

// rootSteps are the containers of the pod of the root with ID rootID, as steps, as its watch sends them.
type rootSteps struct {
	rootID uuid.UUID
	steps  []jobs.Step
}

// stream sends the delivery's events until the delivery ends or ctx ends. It reads the delivery and its roots again
// each time wake receives, and every live.Poll for a change it missed. The pods' watches and the logs' follows stop
// when it returns.
func (st *deliveryLogStream) stream(ctx context.Context, wake <-chan struct{}) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if !st.send(ctx, DeliveryLogEvent{Kind: LogEventState, Delivery: st.read.delivery}) {
		return
	}
	if st.read.delivery.State.Active() && !st.read.visiting && !st.sendRoots(ctx) {
		return
	}
	poll := time.NewTicker(live.Poll)
	defer poll.Stop()
	for st.read.delivery.State.Active() {
		var ok bool
		select {
		case <-ctx.Done():
			return
		case <-wake:
			ok = st.readAgain(ctx)
		case <-poll.C:
			ok = st.readAgain(ctx)
		case steps := <-st.steps:
			ok = st.takeSteps(ctx, steps)
		case lines := <-st.follows.batches:
			ok = st.sendLines(ctx, lines)
		case <-st.follows.ended:
			ok, st.follows.count = true, st.follows.count-1
		}
		if !ok {
			return
		}
	}
	if st.follows.drain(ctx, func(lines LogLines) bool { return st.sendLines(ctx, lines) }) {
		st.send(ctx, DeliveryLogEvent{Kind: LogEventEnd, Delivery: st.read.delivery})
	}
}

// send sends e, and reports whether it did before ctx ended.
func (st *deliveryLogStream) send(ctx context.Context, e DeliveryLogEvent) bool {
	select {
	case st.out <- e:
		return true
	case <-ctx.Done():
		return false
	}
}

// readAgain reads the delivery and its roots again. It sends the roots if they changed, and follows them. It sends the
// delivery if it changed while it still runs: the end event carries it once it ended. It reports false when the read
// failed, which it logs unless ctx ended or the delivery is gone from the viewer. It reports false too when the viewer
// came to visit the repository, or stopped visiting it: the client then opens the stream again, for what they read now.
func (st *deliveryLogStream) readAgain(ctx context.Context) bool {
	read, err := st.service.followedDelivery(ctx, st.viewer, st.repoID, st.number)
	if err != nil {
		if ctx.Err() == nil && !errors.Is(gone(err), live.ErrGone) {
			slog.ErrorContext(ctx, "Reading a streamed delivery again failed", "error", err)
		}
		return false
	}
	if read.visiting != st.read.visiting {
		return false
	}
	before := st.read
	st.read = read
	if !read.visiting && !reflect.DeepEqual(read.roots, before.roots) && !st.sendRoots(ctx) {
		return false
	}
	if reflect.DeepEqual(read.delivery, before.delivery) {
		return true
	}
	return !read.delivery.State.Active() || st.send(ctx, DeliveryLogEvent{Kind: LogEventState, Delivery: read.delivery})
}

// sendRoots sends the delivery's roots, and follows each: it watches the pod of each root that runs or applies, and
// sends the kept lines of each root that ended. It reports false when it couldn't.
func (st *deliveryLogStream) sendRoots(ctx context.Context) bool {
	if !st.send(ctx, DeliveryLogEvent{Kind: LogEventRoots, Roots: st.read.roots}) {
		return false
	}
	for _, root := range st.read.roots {
		f := st.rootFollow(root)
		switch root.State {
		case RootRunning, RootApplying:
			if !f.watched && !st.watchPod(ctx, f) {
				return false
			}
		case RootSucceeded, RootFailed:
			if !f.kept && root.StartedAt != nil && !st.sendKept(ctx, f) {
				return false
			}
		}
	}
	return true
}

// rootFollow is what the stream did with root so far, as it now stands.
func (st *deliveryLogStream) rootFollow(root DeliveryRoot) *rootFollow {
	f, ok := st.roots[root.ID]
	if !ok {
		f = &rootFollow{following: map[string]bool{}}
		st.roots[root.ID] = f
	}
	f.root = root
	return f
}

// watchPod starts to watch the pod of f's root, if the Service reads running roots' pods. Its own goroutine passes each
// of the watch's steps to the stream. It reports false when the watch failed, which it logs.
func (st *deliveryLogStream) watchPod(ctx context.Context, f *rootFollow) bool {
	f.watched = true
	pods := st.service.rootLogs
	if pods == nil {
		return true
	}
	steps, err := pods.WatchRenderPod(ctx, f.root.OrgID, f.root.ID)
	if err != nil {
		slog.ErrorContext(ctx, "Watching a streamed root's pod failed", "error", err, "root", f.root.ID)
		return false
	}
	rootID := f.root.ID
	go func() {
		for s := range steps {
			select {
			case st.steps <- rootSteps{rootID: rootID, steps: s}:
			case <-ctx.Done():
				return
			}
		}
	}()
	return true
}

// takeSteps follows the log of each container of a root's pod that started.
func (st *deliveryLogStream) takeSteps(ctx context.Context, s rootSteps) bool {
	f := st.roots[s.rootID]
	for _, step := range s.steps {
		if step.State != jobs.StepWaiting && !f.following[step.Name] && !st.followLog(ctx, f, step.Name) {
			return false
		}
	}
	return true
}

// followLog follows the log of one container of f's root, after the lines the stream already sent of it. It reads the
// values the root's logs hide first, once. It reports false when either failed, which it logs.
func (st *deliveryLogStream) followLog(ctx context.Context, f *rootFollow, container string) bool {
	pods := st.service.rootLogs
	if !f.maskedRead {
		masked, err := pods.RenderMasked(ctx, f.root.OrgID, f.root.ID)
		if err != nil {
			slog.ErrorContext(ctx, "Reading a streamed root's masked values failed", "error", err, "root", f.root.ID)
			return false
		}
		f.masked, f.maskedRead = masked, true
	}
	skip := st.sent[rootLogName(f.root.Name, container)]
	lines, err := pods.FollowRenderLog(ctx, f.root.OrgID, f.root.ID, container, f.masked, skip, st.service.logs.limit)
	if err != nil {
		slog.ErrorContext(ctx, "Following a streamed root's log failed", "error", err, "root", f.root.ID, "container", container)
		return false
	}
	f.following[container] = true
	st.follows.follow(ctx, newLogBatch(f.root.Name, container, skip+1), lines)
	return true
}

// sendKept sends the lines the controller kept of f's root once it ended, after the lines the stream already sent of
// each log. That covers the logs the stream followed too: a follow can end early, as when the pod was already gone,
// and the kept lines fill what it didn't send. A follow's later lines that the kept ones sent are left out, by their
// count. It sends them once. It reports false when it couldn't read them, which it logs, or couldn't send them.
func (st *deliveryLogStream) sendKept(ctx context.Context, f *rootFollow) bool {
	f.kept = true
	archived := st.service.logs.archived
	if archived == nil {
		return true
	}
	logs, err := archived.Read(ctx, st.repoID, f.root.ID)
	if err != nil {
		slog.ErrorContext(ctx, "Reading a streamed root's kept logs failed", "error", err, "root", f.root.ID)
		return false
	}
	containers := slices.SortedFunc(maps.Keys(logs), func(a, b string) int {
		return cmp.Or(cmp.Compare(rootLogRank(a), rootLogRank(b)), cmp.Compare(a, b))
	})
	for _, container := range containers {
		batch := newLogBatch(f.root.Name, container, 1)
		for _, line := range keptLines(logs[container]) {
			if batch.add(line) && !st.sendLines(ctx, batch.take()) {
				return false
			}
		}
		if len(batch.lines.Lines) > 0 && !st.sendLines(ctx, batch.take()) {
			return false
		}
	}
	return true
}

// keptLines are the lines of a log the controller kept, each without its newline. A last newline ends the last line.
func keptLines(log []byte) []jobs.LogLine {
	if len(log) == 0 {
		return nil
	}
	texts := bytes.Split(bytes.TrimSuffix(log, []byte("\n")), []byte("\n"))
	lines := make([]jobs.LogLine, 0, len(texts))
	for _, text := range texts {
		lines = append(lines, jobs.LogLine{Text: string(text)})
	}
	return lines
}

// sendLines counts lines as sent and sends those it hadn't sent yet.
func (st *deliveryLogStream) sendLines(ctx context.Context, lines LogLines) bool {
	lines, fresh := st.sent.take(rootLogName(lines.Root, lines.Container), lines)
	return !fresh || st.send(ctx, DeliveryLogEvent{Kind: LogEventLines, Lines: lines, Sent: maps.Clone(st.sent)})
}
