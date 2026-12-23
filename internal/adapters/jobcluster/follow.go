package jobcluster

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/watch"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"

	"cobranch.dev/internal/services/jobs"
)

// The pauses before WatchPod lists and watches the pod again after a failure: a second, then twice as long each time,
// at most this long.
const (
	firstWatchPause = time.Second
	lastWatchPause  = 30 * time.Second
)

// openLog opens one container's log in Kubernetes. A test replaces it.
type openLog func(ctx context.Context, ns, name string, opts *corev1.PodLogOptions) (io.ReadCloser, error)

// clientLog opens a log through client.
func clientLog(client podsGetter) openLog {
	return func(ctx context.Context, ns, name string, opts *corev1.PodLogOptions) (io.ReadCloser, error) {
		stream, err := client.Pods(ns).GetLogs(name, opts).Stream(ctx)
		if err != nil {
			return nil, fmt.Errorf("opening pod %s's %s log: %w", name, opts.Container, err)
		}
		return stream, nil
	}
}

// podsGetter is the part of the client that reaches pods.
type podsGetter interface {
	Pods(namespace string) typedcorev1.PodInterface
}

// Masked reads the values the run's logs hide, from its Secret. It answers none once the Secret is gone (code.LiveLogs).
func (c *Cluster) Masked(ctx context.Context, orgID, runID uuid.UUID) ([]string, error) {
	return c.masked(ctx, orgID, runs, runID)
}

// RenderMasked reads the values the logs of a delivery's root hide, from its pod's Secret, by the root's ID. It answers
// none once the Secret is gone (code.LiveRootLogs).
func (c *Cluster) RenderMasked(ctx context.Context, orgID, rootID uuid.UUID) ([]string, error) {
	return c.masked(ctx, orgID, renders, rootID)
}

// masked reads the values the logs of the workload's pod of id hide, from the pod's Secret.
func (c *Cluster) masked(ctx context.Context, orgID uuid.UUID, w workload, id uuid.UUID) (_ []string, err error) {
	ctx, span := tracer.Start(ctx, "jobcluster.Cluster.Masked", w.attrs(orgID, id))
	defer span.End()
	defer func() { record(span, err) }()
	return c.maskedValues(ctx, c.namespace(orgID), w.name(id))
}

// FollowLog sends the lines of one container of the run's pod (code.LiveLogs). It skips the first skip lines. Each line
// comes with its time, and with the values in masked hidden. The channel closes once the container ends, its log
// passes limit bytes, or ctx ends. A pod that is gone, or a container that hasn't started, has no lines to send.
func (c *Cluster) FollowLog(ctx context.Context, orgID, runID uuid.UUID, container string, masked []string, skip int, limit int64) (<-chan jobs.LogLine, error) {
	return c.followLog(ctx, orgID, runs, runID, container, logRead{masked: masked, skip: skip, limit: limit, stamped: true})
}

// WatchPod sends the steps of the run's pod (code.LiveLogs). It sends them at once, and none while the pod isn't there
// yet. Then it sends them again each time one of its containers starts or ends. The channel closes once the pod is
// deleted or ctx ends.
func (c *Cluster) WatchPod(ctx context.Context, orgID, runID uuid.UUID) (<-chan []jobs.Step, error) {
	return c.watchPod(ctx, orgID, runs, runID)
}

// FollowRenderLog sends the lines of one container of the pod of a delivery's root, by the root's ID, as FollowLog does
// a run's, but without their times (code.LiveRootLogs).
func (c *Cluster) FollowRenderLog(ctx context.Context, orgID, rootID uuid.UUID, container string, masked []string, skip int, limit int64) (<-chan jobs.LogLine, error) {
	return c.followLog(ctx, orgID, renders, rootID, container, logRead{masked: masked, skip: skip, limit: limit})
}

// WatchRenderPod sends the containers of the pod of a delivery's root as steps, by the root's ID, as WatchPod does a
// run's (code.LiveRootLogs).
func (c *Cluster) WatchRenderPod(ctx context.Context, orgID, rootID uuid.UUID) (<-chan []jobs.Step, error) {
	return c.watchPod(ctx, orgID, renders, rootID)
}

// logRead says how to read a log: the values to hide, how many lines to skip, the most bytes to read, and whether its
// lines carry times.
type logRead struct {
	masked  []string
	skip    int
	limit   int64
	stamped bool
}

// followLog follows one container's log of the workload's pod of id. It reads the log with follow=true, so
// Kubernetes sends the log so far and then each new line.
func (c *Cluster) followLog(ctx context.Context, orgID uuid.UUID, w workload, id uuid.UUID, container string, read logRead) (_ <-chan jobs.LogLine, err error) {
	openCtx, span := tracer.Start(ctx, "jobcluster.Cluster.FollowLog", w.attrs(orgID, id), trace.WithAttributes(attribute.String("cobranch.container", container)))
	defer span.End()
	defer func() { record(span, err) }()
	out := make(chan jobs.LogLine, 64)
	opts := &corev1.PodLogOptions{Container: container, Follow: true, LimitBytes: &read.limit, Timestamps: read.stamped}
	stream, err := c.logStream(openCtx, c.namespace(orgID), w.name(id), opts)
	switch {
	case apierrors.IsNotFound(err), apierrors.IsBadRequest(err):
		close(out) // the pod is gone, or the container hasn't started
		return out, nil
	case err != nil:
		return nil, err
	}
	go func() {
		defer close(out)
		sendLines(ctx, stream, read, out)
	}()
	return out, nil
}

// sendLines reads stream line by line and sends each whole line to out, until the stream ends or ctx ends, and then
// closes it. A line is whole once its newline arrives or the stream ends. So a masked value is never split across two
// sends. A line cut off when ctx ends, or when the read fails, is not whole, and is never sent.
func sendLines(ctx context.Context, stream io.ReadCloser, read logRead, out chan<- jobs.LogLine) {
	defer func() { _ = stream.Close() }() // a log read only: nothing to flush
	// A read waits for the container's next line, so closing the stream is what ends it once ctx ends.
	stop := context.AfterFunc(ctx, func() { _ = stream.Close() })
	defer stop()
	lines, count := bufio.NewReader(stream), 0
	var last time.Time
	for {
		raw, err := lines.ReadBytes('\n')
		whole := err == nil || (errors.Is(err, io.EOF) && ctx.Err() == nil)
		if len(raw) > 0 && whole {
			count++
			line := lineOf(raw, read, last)
			last = line.At
			if count > read.skip {
				select {
				case out <- line:
				case <-ctx.Done():
					return
				}
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && ctx.Err() == nil {
				slog.WarnContext(ctx, "Following a container's log ended early", "error", err)
			}
			return
		}
	}
}

// lineOf is one raw line of a log as a log stream sends it: its time taken off when the log is stamped, its newline
// dropped, and the masked values hidden in its text alone. A stamped line without its time takes the time of the line
// before.
func lineOf(raw []byte, read logRead, before time.Time) jobs.LogLine {
	at, text := before, raw
	if read.stamped {
		if stamp, rest, ok := jobs.Stamp(raw); ok {
			at, text = stamp.UTC(), rest
		}
	}
	if n := len(text); n > 0 && text[n-1] == '\n' {
		text = text[:n-1]
	}
	return jobs.LogLine{Text: string(mask(text, read.masked)), At: at}
}

// watchPod watches the workload's pod of id and sends its steps each time they change.
func (c *Cluster) watchPod(ctx context.Context, orgID uuid.UUID, w workload, id uuid.UUID) (_ <-chan []jobs.Step, err error) {
	openCtx, span := tracer.Start(ctx, "jobcluster.Cluster.WatchPod", w.attrs(orgID, id))
	defer span.End()
	defer func() { record(span, err) }()
	pw := podWatch{pods: c.client.CoreV1().Pods(c.namespace(orgID)), name: w.name(id)}
	events, steps, found, err := pw.start(openCtx)
	if err != nil {
		return nil, err
	}
	pw.seen = found
	out := make(chan []jobs.Step, 1)
	out <- steps
	go func() {
		defer close(out)
		pw.follow(ctx, events, steps, out)
	}()
	return out, nil
}

// podWatch watches one pod by its name.
type podWatch struct {
	pods typedcorev1.PodInterface
	name string
	// seen is whether the pod was ever there. A pod that was seen and is then missing is gone.
	seen bool
}

// start lists the pod, then watches it from there. It answers the watch, the pod's steps (none while it isn't there)
// and whether it is there. It watches before it answers, so no change after the list goes unseen.
func (pw *podWatch) start(ctx context.Context) (_ watch.Interface, _ []jobs.Step, found bool, _ error) {
	selector := fields.OneTermEqualSelector("metadata.name", pw.name).String()
	list, err := pw.pods.List(ctx, metav1.ListOptions{FieldSelector: selector})
	if err != nil {
		return nil, nil, false, fmt.Errorf("listing pod %s: %w", pw.name, err)
	}
	events, err := pw.pods.Watch(ctx, metav1.ListOptions{FieldSelector: selector, ResourceVersion: list.ResourceVersion})
	if err != nil {
		return nil, nil, false, fmt.Errorf("watching pod %s: %w", pw.name, err)
	}
	steps := []jobs.Step{}
	for i := range list.Items {
		if list.Items[i].Name == pw.name {
			found, steps = true, stepsOf(&list.Items[i])
		}
	}
	return events, steps, found, nil
}

// follow sends the pod's steps to out each time they differ from last, until the pod is gone or ctx ends. When the
// watch ends, as Kubernetes ends every watch after a while, it lists and watches the pod again.
func (pw *podWatch) follow(ctx context.Context, events watch.Interface, last []jobs.Step, out chan<- []jobs.Step) {
	for events != nil {
		watchedAt := time.Now()
		gone := pw.receive(ctx, events, &last, out)
		events.Stop()
		if gone || ctx.Err() != nil {
			return
		}
		// A watch that ended at once waits a moment before the next, so a failing watch never spins.
		pause := time.Duration(0)
		if time.Since(watchedAt) < firstWatchPause {
			pause = firstWatchPause
		}
		events = pw.restart(ctx, pause, &last, out)
	}
}

// restart lists and watches the pod again after pause, and sends its steps unless they are last. It tries again
// after each failure, waiting twice as long each time. It answers the new watch, or nil once the pod is gone or ctx
// ends.
func (pw *podWatch) restart(ctx context.Context, pause time.Duration, last *[]jobs.Step, out chan<- []jobs.Step) watch.Interface {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pause):
		}
		events, steps, found, err := pw.start(ctx)
		switch {
		case err != nil:
			pause = min(max(2*pause, firstWatchPause), lastWatchPause)
			slog.WarnContext(ctx, "Watching a pod failed; watching it again", "pod", pw.name, "error", err, "after", pause)
			continue
		case pw.seen && !found:
			events.Stop()
			return nil // the pod went while nothing watched it
		}
		pw.seen = pw.seen || found
		if !pw.send(ctx, steps, last, out) {
			events.Stop()
			return nil
		}
		return events
	}
}

// receive sends the steps of each change the watch reports, until the watch ends, the pod is deleted or ctx ends. It
// reports whether the pod is gone.
func (pw *podWatch) receive(ctx context.Context, events watch.Interface, last *[]jobs.Step, out chan<- []jobs.Step) bool {
	for {
		select {
		case <-ctx.Done():
			return false
		case e, ok := <-events.ResultChan():
			if !ok {
				return false
			}
			pod, isPod := e.Object.(*corev1.Pod)
			switch {
			case !isPod || pod.Name != pw.name:
				// an error the watch reports ends it soon after, or another pod, which no field selector of a fake drops
			case e.Type == watch.Deleted:
				return true
			case e.Type == watch.Added || e.Type == watch.Modified:
				pw.seen = true
				if !pw.send(ctx, stepsOf(pod), last, out) {
					return false
				}
			}
		}
	}
}

// send sends steps to out unless they are last, and reports whether ctx is still on.
func (pw *podWatch) send(ctx context.Context, steps []jobs.Step, last *[]jobs.Step, out chan<- []jobs.Step) bool {
	if reflect.DeepEqual(steps, *last) {
		return true
	}
	select {
	case out <- steps:
		*last = steps
		return true
	case <-ctx.Done():
		return false
	}
}
