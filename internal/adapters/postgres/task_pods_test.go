package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/admin"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/chats"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/secrets"
	"cobranch.dev/internal/services/taskrunner"
	"cobranch.dev/internal/services/webhooks"
)

// taskPodFixture is Acme with Scout on Anthropic's model, which the catalog lists at $3 and $15 a million tokens, with a
// cap of $1 a task, a key for it, and a secret of Scout's.
type taskPodFixture struct {
	*agentFixture
	s          *TaskPodStore
	key, token uuid.UUID
}

func newTaskPodFixture(t *testing.T) *taskPodFixture {
	t.Helper()
	ctx := context.Background()
	f := &taskPodFixture{agentFixture: newAgentFixture(t)}
	f.s = NewTaskPodStore(f.pool)
	f.key, f.token = f.addSecret(t, uuid.Nil, "anthropic-key"), f.addSecret(t, uuid.Nil, "token")
	if _, _, err := f.a.SetModelProvider(ctx, f.olivia, f.acme.ID, "anthropic", f.key, agents.NoVersion); err != nil {
		t.Fatal(err)
	}
	catalogued(t, f.pool, listed("anthropic", "test-model", 3_000_000, 15_000_000))
	if _, err := f.a.SetModel(ctx, f.olivia, f.acme.ID, f.scout.ID, agents.AnyVersion, "anthropic", "test-model"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.UpdateAgent(ctx, f.olivia, f.acme.ID, f.scout.ID, agents.AnyVersion, agents.Change{Cap: new(agents.USD(1_000_000))}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.SetSecrets(ctx, f.olivia, f.acme.ID, f.scout.ID, agents.AnyVersion, map[string]uuid.UUID{"TOKEN": f.token}); err != nil {
		t.Fatal(err)
	}
	return f
}

// claim claims the next queued task, which must be want.
func (f *taskPodFixture) claim(t *testing.T, want uuid.UUID) taskrunner.Task {
	t.Helper()
	got, ok, err := f.s.Claim(context.Background(), time.Now().Add(2*time.Minute))
	if err != nil || !ok || got.ID != want {
		t.Fatalf("Claim() = %+v, %t, %v, want task %s", got, ok, err, want)
	}
	return got
}

func TestTaskPodStoreClaims(t *testing.T) {
	t.Parallel()
	f := newTaskPodFixture(t)
	ctx := context.Background()
	first, second := f.assigned(t, "Look around", false, uuid.Nil), f.assigned(t, "Look again", false, uuid.Nil)
	got := f.claim(t, first.ID)
	want := taskrunner.Task{ID: first.ID, OrgID: f.acme.ID, AgentID: f.scout.ID, Number: first.Number, OrgSlug: "acme", Provider: "anthropic",
		Model: "test-model", KeyID: f.key}
	if got.ID != want.ID || got.OrgID != want.OrgID || got.AgentID != want.AgentID || got.Number != want.Number || got.OrgSlug != want.OrgSlug ||
		got.Provider != want.Provider || got.Model != want.Model || got.KeyID != want.KeyID || !got.Cataloged || got.Image != "" || got.PodCount != 0 ||
		!maps.Equal(got.Secrets, map[string]uuid.UUID{"TOKEN": f.token}) {
		t.Errorf("Claim() = %+v, want %+v with Scout's secret", got, want)
	}
	f.claim(t, second.ID)
	if got, ok, err := f.s.Claim(ctx, time.Now().Add(2*time.Minute)); err != nil || ok {
		t.Fatalf("Claim() while both are claimed = %+v, %t, %v; want none", got, ok, err)
	}
	if err := f.s.Defer(ctx, first.ID, time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	f.claim(t, first.ID)
	if err := NewSecretStore(f.pool).Delete(ctx, f.olivia, f.key, secrets.AnyVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.SetImage(ctx, f.olivia, f.acme.ID, f.scout.ID, agents.AnyVersion, "ghcr.io/acme/site-tools:1.4"); err != nil {
		t.Fatal(err)
	}
	// An installation's agents that ran on a model before it had a catalog may run on one the catalog lacks.
	if _, err := f.pool.Exec(ctx, "DELETE FROM model_catalog WHERE model = 'test-model'"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Defer(ctx, second.ID, time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := f.claim(t, second.ID); got.KeyID != uuid.Nil || got.Provider != "anthropic" || got.Image != "ghcr.io/acme/site-tools:1.4" || got.Cataloged {
		t.Errorf("Claim() once the key and the catalog's model are gone and Scout names an image = %+v, want no key, not cataloged, and the image", got)
	}
}

func TestTaskPodStoreRunsATask(t *testing.T) {
	t.Parallel()
	f := newTaskPodFixture(t)
	ctx := context.Background()
	task, queued := f.assigned(t, "Look around", false, uuid.Nil), f.assigned(t, "Look again", false, uuid.Nil)
	f.claim(t, task.ID)
	if err := f.s.Token(ctx, task.ID, auth.Hash(auth.NewSecret(auth.PrefixTaskToken)), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Token(ctx, uuid.New(), auth.Hash(auth.NewSecret(auth.PrefixTaskToken)), time.Now().Add(time.Hour)); !errors.Is(err, orgs.ErrNotFound) {
		t.Errorf("Token(no task) = %v, want %v", err, orgs.ErrNotFound)
	}
	for i, want := range []bool{true, false} {
		if marked, err := f.s.MarkRunning(ctx, task.ID); err != nil || marked != want {
			t.Fatalf("MarkRunning() #%d = %t, %v, want %t", i+1, marked, err, want)
		}
	}
	f.checkActive(t, task.ID, 1)
	f.checkRestartLease(t, task.ID)
	f.checkActive(t, task.ID, 2)
	if got, err := f.s.Task(ctx, task.ID); err != nil || got.PodCount != 2 || got.KeyID != f.key || got.Secrets["TOKEN"] != f.token {
		t.Errorf("Task() = %+v, %v, want its second pod", got, err)
	}
	if _, err := f.s.Task(ctx, queued.ID); !errors.Is(err, orgs.ErrNotFound) {
		t.Errorf("Task(queued) = %v, want %v", err, orgs.ErrNotFound)
	}
	f.checkFail(t, task.ID, queued.ID)
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind IN ('task.running', 'task.failed') AND actor_id = $1", f.scout.ID); n != 3 {
		t.Errorf("task events = %d, want 3", n)
	}
}

// checkRestartLease checks that of the controllers that race to start task's second pod, one leases it, and that its
// next restart waits for the second pod to start; then starts it.
func (f *taskPodFixture) checkRestartLease(t *testing.T, task uuid.UUID) {
	t.Helper()
	ctx, until := context.Background(), time.Now().Add(time.Minute)
	if leased, err := f.s.LeaseRestart(ctx, task, 2, until); err != nil || leased {
		t.Errorf("LeaseRestart(a pod not started) = %t, %v; want false", leased, err)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			leased, err := f.s.LeaseRestart(ctx, task, 1, until)
			if err != nil {
				t.Errorf("LeaseRestart() = %v", err)
			}
			if leased {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Errorf("LeaseRestart() leased %d times to controllers racing for it, want once", wins.Load())
	}
	if err := f.s.Started(ctx, task, 2); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		pod  int
		want bool
	}{{pod: 1, want: false}, {pod: 2, want: true}} {
		if leased, err := f.s.LeaseRestart(ctx, task, c.pod, until); err != nil || leased != c.want {
			t.Errorf("LeaseRestart(pod %d) after pod 2 started = %t, %v; want %t", c.pod, leased, err, c.want)
		}
	}
}

// checkActive checks that the store lists task alone as active, with its newest pod numbered pod, which started a
// moment ago, and its token.
func (f *taskPodFixture) checkActive(t *testing.T, task uuid.UUID, pod int) {
	t.Helper()
	active, err := f.s.Active(context.Background())
	if err != nil || len(active) != 1 {
		t.Fatalf("Active() = %+v, %v, want one task", active, err)
	}
	a, recent := active[0], time.Now().Add(-time.Minute)
	if a.ID != task || a.OrgID != f.acme.ID || a.State != agents.TaskRunning || a.Pod != pod || a.StartedAt.Before(recent) ||
		a.PodStartedAt.Before(recent) || a.TokenAt.Before(recent) {
		t.Errorf("Active() = %+v, want task %s in pod %d, started and given a token a moment ago", a, task, pod)
	}
}

// checkFail fails the running task, whose transcript ends with its state, and the queued one, and checks their states.
func (f *taskPodFixture) checkFail(t *testing.T, running, queued uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	for i, want := range []bool{true, false} {
		if failed, err := f.s.Fail(ctx, running, "its pod died 4 times"); err != nil || failed != want {
			t.Fatalf("Fail() #%d = %t, %v, want %t", i+1, failed, err, want)
		}
	}
	if failed, err := f.s.Fail(ctx, queued, "this installation runs no pods"); err != nil || !failed {
		t.Fatalf("Fail(queued) = %t, %v", failed, err)
	}
	var kind, state, reason string
	if err := f.pool.QueryRow(ctx, "SELECT kind, body->>'state', body->>'reason' FROM agent_task_entries WHERE task_id = $1 ORDER BY seq DESC LIMIT 1",
		running).Scan(&kind, &state, &reason); err != nil || kind != string(agents.EntryState) || state != "failed" || reason != "its pod died 4 times" {
		t.Errorf("last entry = %s %s %q, %v; want the failure", kind, state, reason, err)
	}
	states, err := f.s.States(ctx, []uuid.UUID{running, queued, uuid.New()})
	if err != nil || len(states) != 2 || states[running] != agents.TaskFailed || states[queued] != agents.TaskFailed {
		t.Errorf("States() = %v, %v", states, err)
	}
	if active, err := f.s.Active(ctx); err != nil || len(active) != 0 {
		t.Errorf("Active() after it failed = %+v, %v; want none", active, err)
	}
}

func TestTaskPodStoreStopsAWaitingTask(t *testing.T) {
	t.Parallel()
	f := newTaskPodFixture(t)
	ctx := context.Background()
	task := f.assigned(t, "Ask around", true, uuid.Nil)
	f.claim(t, task.ID)
	if _, err := f.s.MarkRunning(ctx, task.ID); err != nil {
		t.Fatal(err)
	}
	if stopped, err := f.s.Stop(ctx, task.ID, 1); err != nil || stopped {
		t.Errorf("Stop() while the task runs = %t, %v; want false", stopped, err)
	}
	chat := f.agentFixture.s
	thread, _, err := chat.StartThread(ctx, chats.Poster{ID: f.scout.ID, TaskID: task.ID}, f.feature, v7(), v7(), nil, chats.MessageContent{Body: "Which branch?"})
	if err != nil {
		t.Fatal(err)
	}
	waiting := agents.StateChange{State: agents.TaskWaiting}
	if _, _, err := f.a.Append(ctx, f.scout.ID, task.ID, agents.Entry{Seq: 1, Kind: agents.EntryState, Body: json.RawMessage(`{"state":"waiting"}`)}, &waiting); err != nil {
		t.Fatal(err)
	}
	f.checkIdle(t, "once it waits", false, 0, false)
	if err := f.s.KeepPodWait(ctx, task.ID, 1, podWait(time.Now().Add(-11*time.Minute), true)); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false} {
		if stopped, err := f.s.Stop(ctx, task.ID, 1); err != nil || stopped != want {
			t.Fatalf("Stop() #%d = %t, %v, want %t", i+1, stopped, err, want)
		}
	}
	f.checkIdle(t, "once its pod stopped", true, 1, false)
	if read, err := f.a.Task(ctx, f.acme.ID, task.Number); err != nil || read.StartProblem != nil {
		t.Errorf("a task whose pod stopped = %+v, %v, want nothing kept of what the pod waited for", read.StartProblem, err)
	}
	if got, want := f.taskStalls(t), []string{"stalled #1 on feature: " + jobs.PodUnscheduled, "resumed #1 on feature: "}; !slices.Equal(got, want) {
		t.Errorf("events once its stalled pod stopped = %q, want %q", got, want)
	}
	if _, _, err := chat.Post(ctx, chats.Poster{ID: f.scout.ID, TaskID: task.ID}, f.feature, thread.ID, v7(), chats.MessageContent{Body: "Still here."}); err != nil {
		t.Fatal(err)
	}
	f.checkIdle(t, "after its own message", true, 1, false)
	if _, _, err := chat.Post(ctx, chats.Poster{ID: f.olivia}, f.feature, thread.ID, v7(), chats.MessageContent{Body: "Main."}); err != nil {
		t.Fatal(err)
	}
	f.checkIdle(t, "after an answer", true, 1, true)
	if err := f.s.Started(ctx, task.ID, 2); err != nil {
		t.Fatal(err)
	}
	f.checkIdle(t, "once its next pod started", false, 1, true)
	if stopped, err := f.s.Stop(ctx, task.ID, 1); err != nil || stopped {
		t.Errorf("Stop() of the pod before = %t, %v; want false, its next pod having taken its place", stopped, err)
	}
	f.checkIdle(t, "after a stop of the pod before", false, 1, true)
}

// checkIdle checks that the store lists the one task as waiting since a moment ago, with its pod stopped or not, the
// stops it had, and an answer or not.
func (f *taskPodFixture) checkIdle(t *testing.T, when string, stopped bool, stops int, answered bool) {
	t.Helper()
	active, err := f.s.Active(context.Background())
	if err != nil || len(active) != 1 {
		t.Fatalf("Active() %s = %+v, %v, want one task", when, active, err)
	}
	a := active[0]
	if a.State != agents.TaskWaiting || a.StateAt.Before(time.Now().Add(-time.Minute)) || a.Stopped != stopped || a.Stops != stops || a.Answered != answered {
		t.Errorf("Active() %s = %+v, want it waiting since a moment ago, stopped %t after %d stops, answered %t", when, a, stopped, stops, answered)
	}
}

// TestTaskPodStoreKeepsPodWaits keeps what a task's pod waits for, which members read without the cluster's message
// and operators with it, says so in event task.stalled once stalled, of a task that works in a repository and isn't
// private, and forgets it once the pod starts, which says it resumed, or the task ends, which says nothing more.
func TestTaskPodStoreKeepsPodWaits(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name               string
		onFeature, private bool
		// end ends the waiting pod: it starts, another replaces it, or the task ends.
		end        string
		wantListed string
		wantEvents []string
	}{
		{name: "a task on a branch whose pod starts", onFeature: true, end: "starts", wantListed: "task Scout website",
			wantEvents: []string{"stalled #1 on feature: " + jobs.PodUnscheduled, "resumed #1 on feature: "}},
		{name: "a task on a branch whose pod another replaces", onFeature: true, end: "replaced", wantListed: "task Scout website",
			wantEvents: []string{"stalled #1 on feature: " + jobs.PodUnscheduled, "resumed #1 on feature: "}},
		{name: "a task on a branch that ends", onFeature: true, end: "task ends", wantListed: "task Scout website",
			wantEvents: []string{"stalled #1 on feature: " + jobs.PodUnscheduled}},
		{name: "a task in no repository", end: "starts", wantListed: "task Scout "},
		{name: "a private task", onFeature: true, private: true, end: "starts", wantListed: "task Scout website"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newTaskPodFixture(t)
			ctx := context.Background()
			task := f.running(t, tt.onFeature, tt.private)
			f.checkPodWaits(t, task, tt.wantListed)
			var err error
			switch tt.end {
			case "starts":
				err = f.s.KeepPodWait(ctx, task.ID, 1, nil)
			case "replaced":
				err = f.s.Started(ctx, task.ID, 2)
			case "task ends":
				_, err = f.s.Fail(ctx, task.ID, "timed out after 24h0m0s")
			}
			if err != nil {
				t.Fatal(err)
			}
			if read, err := f.a.Task(ctx, f.acme.ID, task.Number); err != nil || read.StartProblem != nil || len(f.taskWaits(t)) != 0 {
				t.Errorf("the task once its pod no longer waits = %+v, %v, want nothing of its pod, and none listed", read.StartProblem, err)
			}
			var kept bool
			if err := f.pool.QueryRow(ctx, `SELECT wait_since IS NOT NULL OR wait_reason <> '' OR wait_error <> '' OR wait_fails_at IS NOT NULL
				OR wait_stalled_at IS NOT NULL FROM agent_task_pods WHERE task_id = $1`, task.ID).Scan(&kept); err != nil || kept {
				t.Errorf("the pod's row keeps what it waited for = %t, %v, want it forgotten", kept, err)
			}
			if got := f.taskStalls(t); !slices.Equal(got, tt.wantEvents) {
				t.Errorf("events = %q, want %q", got, tt.wantEvents)
			}
		})
	}
}

// running is a task of Scout's that runs in its first pod, perhaps on feature and perhaps private.
func (f *taskPodFixture) running(t *testing.T, onFeature, private bool) agents.Task {
	t.Helper()
	ctx := context.Background()
	task := agents.Task{ID: v7(), OrgID: f.acme.ID, Agent: agents.Principal{ID: f.scout.ID}, Kind: agents.KindAssigned,
		AssignedBy: &agents.Principal{ID: f.max}, Title: "Look around", Instructions: "Look.", Private: private}
	if onFeature {
		task.RepoID, task.BranchID = f.website.ID, f.feature.BranchID
	}
	task, err := f.a.Assign(ctx, f.max, task)
	if err != nil {
		t.Fatal(err)
	}
	f.claim(t, task.ID)
	if marked, err := f.s.MarkRunning(ctx, task.ID); !marked || err != nil {
		t.Fatalf("MarkRunning() = %t, %v", marked, err)
	}
	return task
}

// checkPodWaits keeps what the pod of task, which runs in its first pod, waits for, then stalled, and checks that its
// members read so and operators list it as listed says, while a pod that is no longer its newest keeps nothing.
func (f *taskPodFixture) checkPodWaits(t *testing.T, task agents.Task, listed string) {
	t.Helper()
	ctx, since := context.Background(), time.Now().Add(-11*time.Minute).Truncate(time.Microsecond)
	if err := f.s.KeepPodWait(ctx, task.ID, 2, podWait(since, false)); err != nil {
		t.Fatal(err)
	}
	if read, err := f.a.Task(ctx, f.acme.ID, task.Number); err != nil || read.StartProblem != nil {
		t.Fatalf("a task whose next pod waits = %+v, %v, want nothing kept of a pod it hasn't", read.StartProblem, err)
	}
	if err := f.s.KeepPodWait(ctx, task.ID, 1, podWait(since, false)); err != nil {
		t.Fatal(err)
	}
	read, err := f.a.Task(ctx, f.acme.ID, task.Number)
	if p := read.StartProblem; err != nil || p == nil || p.Reason != jobs.PodUnscheduled || !p.Since.Equal(since) || p.AttemptCount != 0 || p.Stalled ||
		!p.RetryAt.Equal(since.Add(time.Hour)) || read.Reason != "" {
		t.Fatalf("a task whose pod waits = %+v, %v, want what its pod waits for, without the cluster's message", p, err)
	}
	active, err := f.s.Active(ctx)
	if err != nil || len(active) != 1 || active[0].PodWait == nil || !active[0].PodWait.Since.Equal(since) || active[0].PodWait.Stalled {
		t.Fatalf("Active() = %+v, %v, want the task with what its pod waits for", active, err)
	}
	if err := f.s.KeepPodWait(ctx, task.ID, 1, podWait(since, true)); err != nil {
		t.Fatal(err)
	}
	if read, err := f.a.Task(ctx, f.acme.ID, task.Number); err != nil || read.StartProblem == nil || !read.StartProblem.Stalled {
		t.Errorf("a task whose pod waited ten minutes = %+v, %v, want it stalled", read.StartProblem, err)
	}
	if got, want := f.taskWaits(t), []string{listed + " stalled"}; !slices.Equal(got, want) {
		t.Errorf("operators list %q, want %q", got, want)
	}
}

// taskWaits reads what operators list of Acme's tasks whose pods wait: each one's subject, agent, repository and
// whether it is stalled, having checked that it has the cluster's message beside what members read, and no tries.
func (f *taskPodFixture) taskWaits(t *testing.T) []string {
	t.Helper()
	all, err := NewOrgStore(f.pool).AllStartProblems(context.Background(), admin.Page{Limit: 10000})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, p := range all {
		if p.OrgSlug != f.acme.Slug {
			continue
		}
		if p.Error != nodesMessage || p.Reason != jobs.PodUnscheduled || p.AttemptCount != 0 || p.Number != 1 || p.Since.IsZero() || p.RetryAt.IsZero() {
			t.Errorf("AllStartProblems() has %+v, want task #1, whose pod waits, with the cluster's message and Cobranch's reason", p)
		}
		line := p.Subject + " " + p.Name + " " + p.RepoSlug
		if p.Stalled {
			line += " stalled"
		}
		lines = append(lines, line)
	}
	return lines
}

// taskStalls reads Acme's task.stalled events, oldest first: each one's action, its task's number, the branch it names
// and the reason it gives, having checked that none says the cluster's own message.
func (f *taskPodFixture) taskStalls(t *testing.T) []string {
	t.Helper()
	store, ctx := NewWebhookStore(f.pool), context.Background()
	settleTransactions(t, f.gitFixture, store)
	snapshot, err := store.TransactionSnapshot(ctx, f.acme.ID)
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := store.RecentEvents(ctx, f.acme.ID, webhooks.RecentQuery{Kinds: []webhooks.Kind{webhooks.KindTaskStalled},
		Horizon: snapshot.OldestRunningID, Limit: webhooks.MaxPageSize})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, e := range recorded {
		var event webhooks.Event
		if err := json.Unmarshal(e.Event, &event); err != nil || event.Task == nil || event.Branch == nil || event.Actor.ID != f.scout.ID {
			t.Fatalf("event %s = %v, want a task, its branch and its agent", e.Event, err)
		}
		if strings.Contains(string(e.Event), "nodes are available") {
			t.Errorf("event %s says the cluster's own message", e.Event)
		}
		lines = append(lines, fmt.Sprintf("%s #%d on %s: %s", event.Action, event.Task.Number, event.Branch.Name, event.Task.Reason))
	}
	return lines
}
