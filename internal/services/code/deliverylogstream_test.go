package code_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/live/livetest"
	"cobranch.dev/internal/services/repos"
)

// rootPodsLive is code.LiveRootLogs over the pods of a delivery's roots, whose steps and lines a test sends, by the
// root's name. It records how each log was followed and each pod watched, and the contexts of the follows and the
// watches, to see them end.
type rootPodsLive struct {
	rootPods
	names map[uuid.UUID]string
	steps map[string]chan []jobs.Step
	lines map[string]chan jobs.LogLine
	mu    sync.Mutex
	// follows say how each log was followed: its root and container, the lines it skipped and the values it hid.
	follows  []string
	watches  []string
	contexts []context.Context
}

// newRootPodsLive is the pods of roots, each with a checkout's log and a log of its own container, terraform.
func newRootPodsLive(roots []code.DeliveryRoot) *rootPodsLive {
	p := &rootPodsLive{names: map[uuid.UUID]string{}, steps: map[string]chan []jobs.Step{}, lines: map[string]chan jobs.LogLine{}}
	for _, r := range roots {
		p.names[r.ID] = r.Name
		p.steps[r.Name] = make(chan []jobs.Step)
		for _, container := range []string{code.CheckoutContainer, "terraform"} {
			p.lines[r.Name+"/"+container] = make(chan jobs.LogLine)
		}
	}
	return p
}

func (p *rootPodsLive) RenderMasked(_ context.Context, _, id uuid.UUID) ([]string, error) {
	return []string{"s3cret-" + p.names[id]}, nil
}

func (p *rootPodsLive) FollowRenderLog(ctx context.Context, _, id uuid.UUID, container string, masked []string, skip int, limit int64) (<-chan jobs.LogLine, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	name := p.names[id] + "/" + container
	p.follows = append(p.follows, fmt.Sprintf("%s after %d hiding %q, at most %d bytes", name, skip, masked, limit))
	p.contexts = append(p.contexts, ctx)
	return p.lines[name], nil
}

func (p *rootPodsLive) WatchRenderPod(ctx context.Context, _, id uuid.UUID) (<-chan []jobs.Step, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.watches = append(p.watches, p.names[id])
	p.contexts = append(p.contexts, ctx)
	return p.steps[p.names[id]], nil
}

// deliveryStream is a delivery's stream under test: the fixture, the delivery, its roots' pods and its notifier, and
// the events it sends.
type deliveryStream struct {
	t        *testing.T
	f        *fixture
	delivery code.Delivery
	pods     *rootPodsLive
	notifier *livetest.Notifier
	events   <-chan code.DeliveryLogEvent
	cancel   context.CancelFunc
}

// deliveryStep is one step of a delivery stream's test: the test plays the delivery's part, or names the event the
// stream sends next.
type deliveryStep struct {
	do   func(s *deliveryStream)
	want string
}

// rootPodIs has the watch of root's pod send its containers' states, each "container:state".
func rootPodIs(root string, steps ...string) deliveryStep {
	return deliveryStep{do: func(s *deliveryStream) {
		var out []jobs.Step
		for _, step := range steps {
			name, state, _ := strings.Cut(step, ":")
			out = append(out, jobs.Step{Name: name, State: jobs.StepState(state)})
		}
		give(s.t, s.pods.steps[root], out)
	}}
}

// rootLogs has a container of a root write texts, each a line.
func rootLogs(root, container string, texts ...string) deliveryStep {
	return deliveryStep{do: func(s *deliveryStream) {
		for _, text := range texts {
			give(s.t, s.pods.lines[root+"/"+container], jobs.LogLine{Text: text})
		}
	}}
}

// rootLogEnds ends the log of a container of a root.
func rootLogEnds(root, container string) deliveryStep {
	return deliveryStep{do: func(s *deliveryStream) { close(s.pods.lines[root+"/"+container]) }}
}

// deliveryChanges changes the delivery's state, when state isn't empty, and the states of its roots that states
// names, by name. It then tells the stream.
func deliveryChanges(state code.DeliveryState, states map[string]code.DeliveryRootState) deliveryStep {
	return deliveryStep{do: func(s *deliveryStream) {
		repo, id := s.f.repo, s.delivery.ID
		if state != "" {
			d := &s.f.store.DeliveryList[repo][s.delivery.Number-1]
			d.State = state
			d.Version++
		}
		roots := slices.Clone(s.f.store.RootList[id])
		for i := range roots {
			if to, ok := states[roots[i].Name]; ok {
				roots[i].State = to
				started := now
				roots[i].StartedAt = &started
			}
		}
		s.f.store.RootList[id] = roots
		s.notifier.Wake(repo)
	}}
}

// sent names the event the delivery's stream sends next: "closed" once it closed.
func sent(event string) deliveryStep {
	return deliveryStep{want: event}
}

// deliveryEventName names e: its kind and what it holds.
func deliveryEventName(e code.DeliveryLogEvent) string {
	switch e.Kind {
	case code.LogEventRoots:
		var roots []string
		for _, r := range e.Roots {
			roots = append(roots, r.Name+":"+string(r.State))
		}
		return "roots " + strings.Join(roots, " ")
	case code.LogEventLines:
		var texts []string
		for _, line := range e.Lines.Lines {
			texts = append(texts, line.Text)
		}
		return fmt.Sprintf("lines %s/%s from %d %q, sent %s", e.Lines.Root, e.Lines.Container, e.Lines.FromLine, texts, e.Sent)
	}
	return string(e.Kind) + " " + string(e.Delivery.State)
}

// next names the event the stream sends next, or "closed" once it closed. It fails after a few seconds.
func (s *deliveryStream) next() string {
	s.t.Helper()
	select {
	case e, open := <-s.events:
		if !open {
			return "closed"
		}
		return deliveryEventName(e)
	case <-time.After(10 * time.Second):
		s.t.Fatal("the stream sent nothing")
		return ""
	}
}

// deliveryStreamCase is a case of TestFollowDeliveryLog: a delivery in state with roots, read by viewer (max, who
// reads the repository, or anyone, who visits it), whose stream opens after the lines that after counts, and goes
// through steps. Kept holds the logs the controller kept, by root and container. It follows the logs wantFollows names,
// and watches the pods of the roots wantWatches names.
type deliveryStreamCase struct {
	name        string
	viewer      string
	state       code.DeliveryState
	roots       map[string]code.DeliveryRootState
	kept        map[string]map[string]string
	after       code.LineCounts
	steps       []deliveryStep
	wantFollows []string
	wantWatches []string
}

func TestFollowDeliveryLog(t *testing.T) {
	for _, tt := range deliveryStreamCases() {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := openDeliveryStream(t, tt)
			for _, step := range tt.steps {
				if step.do != nil {
					step.do(s)
				} else if got := s.next(); got != step.want {
					t.Fatalf("the stream sent %s, want %s", got, step.want)
				}
			}
			s.close()
			slices.Sort(s.pods.watches)
			if !slices.Equal(s.pods.follows, tt.wantFollows) || !slices.Equal(s.pods.watches, tt.wantWatches) {
				t.Errorf("followed %q and watched %q, want %q and %q", s.pods.follows, s.pods.watches, tt.wantFollows, tt.wantWatches)
			}
		})
	}
}

// following is how a stream follows a container's log of a root: after the lines it skips, hiding the root's own
// masked value.
func following(root, container string, skip int) string {
	return fmt.Sprintf(`%s/%s after %d hiding ["s3cret-%s"], at most 1048576 bytes`, root, container, skip, root)
}

// runningNetwork is a delivery's roots while its one root, network, runs.
var runningNetwork = map[string]code.DeliveryRootState{"network": code.RootRunning}

// deliveryStreamCases are TestFollowDeliveryLog's cases.
func deliveryStreamCases() []deliveryStreamCase {
	return append(followedRootCases(), endingCases()...)
}

// followedRootCases are TestFollowDeliveryLog's cases of the roots a stream follows while they run.
func followedRootCases() []deliveryStreamCase {
	running := runningNetwork
	return []deliveryStreamCase{
		{name: "a running root's logs, each line naming its root", viewer: "max", state: code.DeliveryRendering, roots: running,
			steps: []deliveryStep{sent("state rendering"), sent("roots network:running"),
				rootPodIs("network", "cobranch-checkout:running", "terraform:waiting"),
				rootLogs("network", "cobranch-checkout", "cloning", "cloned"),
				sent(`lines network/cobranch-checkout from 1 ["cloning" "cloned"], sent network/cobranch-checkout:2`),
				rootLogEnds("network", "cobranch-checkout"), rootPodIs("network", "cobranch-checkout:succeeded", "terraform:running"),
				rootLogs("network", "terraform", "plan"), sent(`lines network/terraform from 1 ["plan"], sent network/cobranch-checkout:2,network/terraform:1`)},
			wantFollows: []string{following("network", "cobranch-checkout", 0), following("network", "terraform", 0)}, wantWatches: []string{"network"}},
		{name: "several roots at once", viewer: "max", state: code.DeliveryRendering,
			roots: map[string]code.DeliveryRootState{"cluster": code.RootRunning, "network": code.RootRunning},
			steps: []deliveryStep{sent("state rendering"), sent("roots cluster:running network:running"),
				rootPodIs("network", "terraform:running"), rootLogs("network", "terraform", "one"),
				sent(`lines network/terraform from 1 ["one"], sent network/terraform:1`),
				rootPodIs("cluster", "terraform:running"), rootLogs("cluster", "terraform", "two"),
				sent(`lines cluster/terraform from 1 ["two"], sent cluster/terraform:1,network/terraform:1`)},
			wantFollows: []string{following("network", "terraform", 0), following("cluster", "terraform", 0)}, wantWatches: []string{"cluster", "network"}},
		{name: "a root that starts while the stream is open is followed", viewer: "max", state: code.DeliveryRendering,
			roots: map[string]code.DeliveryRootState{"network": code.RootWaiting},
			steps: []deliveryStep{sent("state rendering"), sent("roots network:waiting"), deliveryChanges("", running), sent("roots network:running"),
				rootPodIs("network", "terraform:running"), rootLogs("network", "terraform", "plan"),
				sent(`lines network/terraform from 1 ["plan"], sent network/terraform:1`)},
			wantFollows: []string{following("network", "terraform", 0)}, wantWatches: []string{"network"}},
		{name: "the lines a client has, skipped", viewer: "max", state: code.DeliveryRendering, roots: running,
			after: code.LineCounts{"network/terraform": 3},
			steps: []deliveryStep{sent("state rendering"), sent("roots network:running"), rootPodIs("network", "terraform:running"),
				rootLogs("network", "terraform", "four"), sent(`lines network/terraform from 4 ["four"], sent network/terraform:4`)},
			wantFollows: []string{following("network", "terraform", 3)}, wantWatches: []string{"network"}},
	}
}

// endingCases are TestFollowDeliveryLog's cases of roots and deliveries that end, and of streams that end early.
func endingCases() []deliveryStreamCase {
	running := runningNetwork
	return []deliveryStreamCase{
		{name: "an ended delivery: its state, then its end", viewer: "max", state: code.DeliverySucceeded,
			roots: map[string]code.DeliveryRootState{"network": code.RootSucceeded}, kept: map[string]map[string]string{"network": {"terraform": "done\n"}},
			steps: []deliveryStep{sent("state succeeded"), sent("end succeeded"), sent("closed")}},
		{name: "a root that ended before: its kept lines after the client's", viewer: "max", state: code.DeliveryRendering,
			roots: map[string]code.DeliveryRootState{"network": code.RootSucceeded},
			kept:  map[string]map[string]string{"network": {"terraform": "one\ntwo\nthree\n", "cobranch-checkout": "cloned\n"}},
			after: code.LineCounts{"network/terraform": 1},
			steps: []deliveryStep{sent("state rendering"), sent("roots network:succeeded"),
				sent(`lines network/cobranch-checkout from 1 ["cloned"], sent network/cobranch-checkout:1,network/terraform:1`),
				sent(`lines network/terraform from 2 ["two" "three"], sent network/cobranch-checkout:1,network/terraform:3`)}},
		{name: "a root that ends: its kept lines after those its follows sent, and not again", viewer: "max", state: code.DeliveryRendering, roots: running,
			kept: map[string]map[string]string{"network": {"terraform": "plan\napplied\n", "cobranch-checkout": "cloned\n"}},
			steps: []deliveryStep{sent("state rendering"), sent("roots network:running"), rootPodIs("network", "cobranch-checkout:succeeded", "terraform:running"),
				rootLogs("network", "terraform", "plan"), sent(`lines network/terraform from 1 ["plan"], sent network/terraform:1`),
				deliveryChanges("", map[string]code.DeliveryRootState{"network": code.RootSucceeded}), sent("roots network:succeeded"),
				sent(`lines network/cobranch-checkout from 1 ["cloned"], sent network/cobranch-checkout:1,network/terraform:1`),
				sent(`lines network/terraform from 2 ["applied"], sent network/cobranch-checkout:1,network/terraform:2`),
				rootLogs("network", "terraform", "applied", "more"), sent(`lines network/terraform from 3 ["more"], sent network/cobranch-checkout:1,network/terraform:3`)},
			wantFollows: []string{following("network", "cobranch-checkout", 0), following("network", "terraform", 0)}, wantWatches: []string{"network"}},
		{name: "a follow that ended early: the kept lines it didn't send", viewer: "max", state: code.DeliveryRendering, roots: running,
			kept: map[string]map[string]string{"network": {"terraform": "plan\napplied\n"}},
			steps: []deliveryStep{sent("state rendering"), sent("roots network:running"), rootPodIs("network", "terraform:running"),
				rootLogs("network", "terraform", "plan"), sent(`lines network/terraform from 1 ["plan"], sent network/terraform:1`),
				rootLogEnds("network", "terraform"),
				deliveryChanges("", map[string]code.DeliveryRootState{"network": code.RootSucceeded}), sent("roots network:succeeded"),
				sent(`lines network/terraform from 2 ["applied"], sent network/terraform:2`)},
			wantFollows: []string{following("network", "terraform", 0)}, wantWatches: []string{"network"}},
		{name: "the end, after the last lines", viewer: "max", state: code.DeliveryRendering, roots: running,
			steps: []deliveryStep{sent("state rendering"), sent("roots network:running"), rootPodIs("network", "terraform:running"),
				rootLogs("network", "terraform", "done"), sent(`lines network/terraform from 1 ["done"], sent network/terraform:1`),
				rootLogEnds("network", "terraform"),
				deliveryChanges(code.DeliverySucceeded, map[string]code.DeliveryRootState{"network": code.RootSucceeded}),
				sent("roots network:succeeded"), sent("end succeeded"), sent("closed")},
			wantFollows: []string{following("network", "terraform", 0)}, wantWatches: []string{"network"}},
		{name: "a visitor gets the delivery's state and its end alone", viewer: "anyone", state: code.DeliveryRendering, roots: running,
			steps: []deliveryStep{sent("state rendering"), deliveryChanges(code.DeliveryFailed, nil), sent("end failed"), sent("closed")}},
		{name: "a delivery that is gone ends the stream", viewer: "max", state: code.DeliveryRendering, roots: running,
			steps: []deliveryStep{sent("state rendering"), sent("roots network:running"), {do: func(s *deliveryStream) {
				s.f.store.DeliveryList[s.f.repo] = nil
				s.notifier.Wake(s.f.repo)
			}}, sent("closed")},
			wantWatches: []string{"network"}},
	}
}

// openDeliveryStream adds the case's delivery and its roots, in the order of their names, and opens its stream as the
// case's viewer.
func openDeliveryStream(t *testing.T, tt deliveryStreamCase) *deliveryStream {
	t.Helper()
	f := newFixture()
	if tt.viewer == "anyone" {
		f = publicFixture()
	}
	org := uuid.New()
	e := f.store.AddEnvironment(f.repo, code.Environment{Branch: "main"})
	d := f.store.AddDelivery(f.repo, code.Delivery{EnvironmentID: e.ID, Kind: code.DeliverCommit, State: tt.state})
	kept := map[uuid.UUID]map[string][]byte{}
	for _, name := range slices.Sorted(maps.Keys(tt.roots)) {
		root := code.DeliveryRoot{ID: uuid.New(), OrgID: org, Name: name, Kind: code.RootTerraform, State: tt.roots[name]}
		if root.State != code.RootWaiting {
			started := now
			root.StartedAt = &started
		}
		f.store.RootList[d.ID] = append(f.store.RootList[d.ID], root)
		for container, log := range tt.kept[name] {
			if kept[root.ID] == nil {
				kept[root.ID] = map[string][]byte{}
			}
			kept[root.ID][container] = []byte(log)
		}
	}
	s := &deliveryStream{t: t, f: f, delivery: d, pods: newRootPodsLive(f.store.RootList[d.ID]), notifier: &livetest.Notifier{}}
	f.service.WithRunLogs(archived{repo: f.repo, logs: kept}, nil, 1<<20).WithRootLogs(s.pods).WithNotifier(s.notifier)
	// Nia reads only a public repository, as a visitor.
	if tt.viewer == "max" {
		if _, err := f.service.FollowDeliveryLog(t.Context(), f.nia, f.repo, d.Number, nil); !errors.Is(err, repos.ErrNotFound) {
			t.Fatalf("a viewer who doesn't read the repository follows it: %v, want %v", err, repos.ErrNotFound)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	v := map[string]code.Viewer{"max": f.max, "anyone": anonymous}[tt.viewer]
	events, err := f.service.FollowDeliveryLog(ctx, v, f.repo, d.Number, maps.Clone(tt.after))
	if err != nil {
		t.Fatalf("FollowDeliveryLog() error = %v", err)
	}
	s.events, s.cancel = events, cancel
	return s
}

// close leaves the stream as a client does, and checks that it stopped every pod's watch, every log's follow and its
// wakes.
func (s *deliveryStream) close() {
	s.t.Helper()
	s.cancel()
	for got := s.next(); got != "closed"; got = s.next() {
		s.t.Logf("the stream sent %s as it closed", got)
	}
	s.pods.mu.Lock()
	defer s.pods.mu.Unlock()
	for _, ctx := range s.pods.contexts {
		if ctx.Err() == nil {
			s.t.Error("a follow or a watch goes on once the stream closed")
		}
	}
	if n := s.notifier.Watching(s.f.repo); n != 0 {
		s.t.Errorf("%d wakes go on once the stream closed", n)
	}
}
