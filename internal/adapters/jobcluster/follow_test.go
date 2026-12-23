package jobcluster

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/jobs"
)

// received answers what ch sends until it closes, or fails after a few seconds.
func received[T any](t *testing.T, ch <-chan T) []T {
	t.Helper()
	var got []T
	timeout := time.After(5 * time.Second)
	for {
		select {
		case v, ok := <-ch:
			if !ok {
				return got
			}
			got = append(got, v)
		case <-timeout:
			t.Fatalf("the channel never closed; it sent %v", got)
			return nil
		}
	}
}

// next answers what ch sends next, or fails after a few seconds; ok is false once it closed.
func next[T any](t *testing.T, ch <-chan T) (T, bool) {
	t.Helper()
	select {
	case v, ok := <-ch:
		return v, ok
	case <-time.After(5 * time.Second):
		t.Fatal("the channel sent nothing")
		var none T
		return none, false
	}
}

func TestFollowLog(t *testing.T) {
	const first, second = "2026-12-17T08:00:01.5Z", "2026-12-17T08:00:02Z"
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339Nano, s); return v }
	tests := []struct {
		name    string
		log     string
		openErr error
		skip    int
		want    []jobs.LogLine
		wantErr bool
	}{
		{name: "each line with its time, its masked values hidden", log: first + " token cbr_token\n" + second + " s3cret done\n",
			want: []jobs.LogLine{{Text: "token ***", At: at(first)}, {Text: "*** done", At: at(second)}}},
		{name: "a last line without its newline, once the container ends", log: first + " one\n" + second + " two",
			want: []jobs.LogLine{{Text: "one", At: at(first)}, {Text: "two", At: at(second)}}},
		{name: "the lines the client has, skipped", log: first + " one\n" + first + " two\n" + second + " three\n", skip: 2,
			want: []jobs.LogLine{{Text: "three", At: at(second)}}},
		{name: "a line the limit cut before its time takes the time before", log: first + " one\n2026-12",
			want: []jobs.LogLine{{Text: "one", At: at(first)}, {Text: "2026-12", At: at(first)}}},
		{name: "an empty line", log: first + " \n", want: []jobs.LogLine{{Text: "", At: at(first)}}},
		{name: "a pod that is gone has none", openErr: apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, "run"), want: nil},
		{name: "a container that hasn't started has none", openErr: apierrors.NewBadRequest("container main is waiting to start"), want: nil},
		{name: "another failure", openErr: errors.New("down"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			c := New(fake.NewClientset(), config())
			if err := c.Start(ctx, launch(nil)); err != nil {
				t.Fatal(err)
			}
			asked := answerRunLog(t, c, tt.log, tt.openErr)
			masked, err := c.Masked(ctx, org, run)
			if err != nil {
				t.Fatal(err)
			}
			lines, err := c.FollowLog(ctx, org, run, "main", masked, tt.skip, 1<<20)
			if (err != nil) != tt.wantErr {
				t.Fatalf("FollowLog() error = %v, want an error: %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if got := received(t, lines); !slices.Equal(got, tt.want) {
				t.Errorf("FollowLog() sent %v, want %v", got, tt.want)
			}
			if opts := asked(); !followsMain(opts) {
				t.Errorf("FollowLog() asked for %+v, want main's log, followed, with times, at most 1 MiB", opts)
			}
		})
	}
}

// answerRunLog makes c answer log, or openErr, when it opens a log of the run's pod. It answers a function that tells
// what the last open asked for.
func answerRunLog(t *testing.T, c *Cluster, log string, openErr error) func() *corev1.PodLogOptions {
	t.Helper()
	var asked *corev1.PodLogOptions
	c.logStream = func(_ context.Context, namespace, name string, opts *corev1.PodLogOptions) (io.ReadCloser, error) {
		if namespace != ns || name != "run-"+run.String() {
			t.Errorf("opened %s/%s's log, want the run's pod's", namespace, name)
		}
		asked = opts
		return io.NopCloser(strings.NewReader(log)), openErr
	}
	return func() *corev1.PodLogOptions { return asked }
}

// followsMain is whether opts follow main's log, with times, up to 1 MiB.
func followsMain(opts *corev1.PodLogOptions) bool {
	return opts != nil && opts.Container == "main" && opts.Follow && opts.Timestamps && opts.LimitBytes != nil && *opts.LimitBytes == 1<<20
}

// waitingLog is a log stream that sends what the test writes, and waits for more until it is closed.
type waitingLog struct {
	*io.PipeReader
	mu     sync.Mutex
	closed bool
}

func (l *waitingLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if err := l.PipeReader.Close(); err != nil {
		return fmt.Errorf("closing the log: %w", err)
	}
	return nil
}

func (l *waitingLog) isClosed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closed
}

func TestFollowLogStopsWithItsStream(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := New(fake.NewClientset(), config())
	reader, writer := io.Pipe()
	stream := &waitingLog{PipeReader: reader}
	c.logStream = func(context.Context, string, string, *corev1.PodLogOptions) (io.ReadCloser, error) {
		return stream, nil
	}
	lines, err := c.FollowLog(ctx, org, run, "main", nil, 0, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = io.WriteString(writer, "2026-12-17T08:00:01Z building\n2026-12-17T08:00:02Z still") }()
	if line, ok := next(t, lines); !ok || line.Text != "building" {
		t.Fatalf("FollowLog() sent %v, %v first, want the whole line", line, ok)
	}
	cancel()
	if got := received(t, lines); len(got) != 0 {
		t.Errorf("FollowLog() sent %v once its stream closed, want nothing more: the line it held never ended", got)
	}
	if !stream.isClosed() {
		t.Error("the log's stream is still open once the stream that followed it closed")
	}
}

// runPod is the run's pod with containers, each in state.
func runPod(states map[string]corev1.ContainerState, containers ...string) *corev1.Pod {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "run-" + run.String(), Namespace: ns}}
	for _, name := range containers {
		pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: name})
		pod.Status.ContainerStatuses = append(pod.Status.ContainerStatuses, corev1.ContainerStatus{Name: name, State: states[name]})
	}
	return pod
}

// stepStates names each step's state, as WatchPod sends them.
func stepStates(steps []jobs.Step) string {
	out := []string{}
	for _, s := range steps {
		out = append(out, s.Name+":"+string(s.State))
	}
	return strings.Join(out, ",")
}

func TestWatchPod(t *testing.T) {
	ctx := t.Context()
	client := fake.NewClientset()
	pods := client.CoreV1().Pods(ns)
	steps, err := New(client, config()).WatchPod(ctx, org, run)
	if err != nil {
		t.Fatal(err)
	}
	expect := func(when, want string) {
		t.Helper()
		got, ok := next(t, steps)
		if !ok || stepStates(got) != want {
			t.Errorf("%s: WatchPod() sent %q, %v, want %q", when, stepStates(got), ok, want)
		}
	}
	expect("before the pod", "")
	running := corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.Now()}}
	pod, err := pods.Create(ctx, runPod(nil, "main"), metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	expect("once the pod is made", "main:waiting")
	pod.Labels = map[string]string{"example.com/seen": "yes"}
	if _, err := pods.Update(ctx, pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := pods.Update(ctx, runPod(map[string]corev1.ContainerState{"main": running}, "main"), metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	expect("once main starts, and nothing for a change that moves no step", "main:running")
	if err := pods.Delete(ctx, pod.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := received(t, steps); len(got) != 0 {
		t.Errorf("WatchPod() sent %v once the pod was deleted, want it closed", got)
	}
}

func TestWatchPodStopsItsWatch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := fake.NewClientset(runPod(nil, "main"))
	watcher := watch.NewRaceFreeFake()
	client.PrependWatchReactor("pods", func(k8stesting.Action) (bool, watch.Interface, error) { return true, watcher, nil })
	steps, err := New(client, config()).WatchPod(ctx, org, run)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := next(t, steps); !ok || stepStates(got) != "main:waiting" {
		t.Fatalf("WatchPod() sent %q first, want main waiting", stepStates(got))
	}
	cancel()
	if got := received(t, steps); len(got) != 0 {
		t.Errorf("WatchPod() sent %v once its stream closed, want nothing", got)
	}
	if !watcher.IsStopped() {
		t.Error("the pod's watch goes on once the stream that watched it closed")
	}
}

func TestWatchPodWatchesAgain(t *testing.T) {
	ctx := t.Context()
	client := fake.NewClientset(runPod(nil, "main"))
	var mu sync.Mutex
	var watchers []*watch.RaceFreeFakeWatcher
	client.PrependWatchReactor("pods", func(k8stesting.Action) (bool, watch.Interface, error) {
		mu.Lock()
		defer mu.Unlock()
		w := watch.NewRaceFreeFake()
		watchers = append(watchers, w)
		return true, w, nil
	})
	steps, err := New(client, config()).WatchPod(ctx, org, run)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := next(t, steps); stepStates(got) != "main:waiting" {
		t.Fatalf("WatchPod() sent %q first, want main waiting", stepStates(got))
	}
	running := map[string]corev1.ContainerState{"main": {Running: &corev1.ContainerStateRunning{StartedAt: metav1.Now()}}}
	// Kubernetes ends the watch, and the pod changes before the next one starts.
	if err := client.Tracker().Update(schema.GroupVersionResource{Version: "v1", Resource: "pods"}, runPod(running, "main"), ns); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	watchers[0].Stop()
	mu.Unlock()
	if got, ok := next(t, steps); !ok || stepStates(got) != "main:running" {
		t.Errorf("WatchPod() sent %q, %v after its watch ended, want main running, which it lists again", stepStates(got), ok)
	}
}

// TestFollowRender follows the pod of a delivery's root, by the root's ID: its masked values from its own Secret, its
// log without times, and its containers as steps. A run's pod beside it is left alone.
func TestFollowRender(t *testing.T) {
	ctx := t.Context()
	root := uuid.MustParse("0193a8c0-0000-7000-8000-0000000000df")
	client := fake.NewClientset()
	c := New(client, config())
	if err := c.StartRender(ctx, deliverer.Render{ID: root, OrgID: org, Args: []string{"render"}, Checkout: true,
		Env: map[string]string{"COBRANCH_TOKEN": "cbd_token"}, MaskedValues: []string{"cbd_token"}, Timeout: time.Minute}); err != nil {
		t.Fatalf("StartRender() = %v", err)
	}
	var asked *corev1.PodLogOptions
	c.logStream = func(_ context.Context, namespace, name string, opts *corev1.PodLogOptions) (io.ReadCloser, error) {
		if namespace != ns || name != "render-"+root.String() {
			t.Errorf("opened %s/%s's log, want the root's pod's", namespace, name)
		}
		asked = opts
		return io.NopCloser(strings.NewReader("token cbd_token\nplan: 1 to add")), nil
	}
	masked, err := c.RenderMasked(ctx, org, root)
	if err != nil || !slices.Equal(masked, []string{"cbd_token"}) {
		t.Fatalf("RenderMasked() = %v, %v, want the root's own", masked, err)
	}
	lines, err := c.FollowRenderLog(ctx, org, root, "render", masked, 0, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	want := []jobs.LogLine{{Text: "token ***"}, {Text: "plan: 1 to add"}}
	if got := received(t, lines); !slices.Equal(got, want) {
		t.Errorf("FollowRenderLog() sent %v, want %v", got, want)
	}
	if asked == nil || asked.Container != "render" || !asked.Follow || asked.Timestamps {
		t.Errorf("FollowRenderLog() asked for %+v, want render's log, followed, without times", asked)
	}
	steps, err := c.WatchRenderPod(ctx, org, root)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := next(t, steps); !ok || stepStates(got) != "cobranch-checkout:waiting,render:waiting" {
		t.Errorf("WatchRenderPod() sent %q, %v, want the root's containers", stepStates(got), ok)
	}
}
