package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/admin"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/webhooks"
)

// clusterError is an error a cluster answers a start with, which names what only the installation knows.
const clusterError = `namespaces "cobranch-jobs-acme" is forbidden: admission webhook "pss.internal.example" denied the request`

// failedStart is a start that failed attemptCount times since since for clusterError, as members read reason.
func failedStart(reason string, since time.Time, attemptCount int, stalled bool) jobs.FailedStart {
	return jobs.FailedStart{Error: "preparing the namespace: " + clusterError, StartProblem: jobs.StartProblem{Reason: reason, Since: since,
		AttemptCount: attemptCount, RetryAt: time.Now().Add(-time.Second), Stalled: stalled}}
}

// stalls reads the website's run.stalled and delivery.stalled events, oldest first: each event's kind and action, a
// delivery's root when it names one, and the reason it gives.
func (f *jobsFixture) stalls(t *testing.T) []string {
	t.Helper()
	store := NewWebhookStore(f.pool)
	settleTransactions(t, f.gitFixture, store)
	snapshot, err := store.TransactionSnapshot(context.Background(), f.acme.ID)
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := store.RecentEvents(context.Background(), f.acme.ID, webhooks.RecentQuery{RepoID: f.website.ID,
		Kinds: []webhooks.Kind{webhooks.KindRunStalled, webhooks.KindDeliveryStalled}, Horizon: snapshot.OldestRunningID, Limit: webhooks.MaxPageSize})
	if err != nil {
		t.Fatal(err)
	}
	lines := make([]string, 0, len(recorded))
	for _, e := range recorded {
		var event webhooks.Event
		if err := json.Unmarshal(e.Event, &event); err != nil {
			t.Fatalf("event %s = %v", e.Event, err)
		}
		if strings.Contains(string(e.Event), "forbidden") {
			t.Errorf("event %s says the cluster's own error", e.Event)
		}
		line := string(event.Kind) + " " + event.Action
		switch {
		case event.Run != nil && event.Run.Job != nil:
			line += " " + event.Run.Job.Name + ": " + event.Run.Reason
		case event.Delivery != nil:
			line += " " + strings.TrimSpace("#1 "+event.Delivery.Root) + ": " + event.Delivery.Reason
		}
		lines = append(lines, line)
	}
	return lines
}

// startProblems reads what operators list of the starts that fail in Acme's website: each one's subject, name and
// whether it is stalled, having checked that it has the error itself beside what members read.
func (f *jobsFixture) startProblems(t *testing.T) []string {
	t.Helper()
	// The list spans every organization, those of the tests running beside this one too.
	all, err := NewOrgStore(f.pool).AllStartProblems(context.Background(), admin.Page{Limit: 10000})
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, p := range all {
		if p.OrgSlug != f.acme.Slug {
			continue
		}
		if p.RepoSlug != "website" || p.Number != 1 || !strings.Contains(p.Error, clusterError) || strings.Contains(p.Reason, "forbidden") || p.AttemptCount < 1 ||
			p.Since.IsZero() || p.RetryAt.IsZero() {
			t.Errorf("AllStartProblems() has %+v, want website's #1 with the cluster's error and Cobranch's reason", p)
		}
		line := p.Subject + " " + p.Name
		if p.Stalled {
			line += " stalled"
		}
		lines = append(lines, line)
	}
	slices.Sort(lines)
	return lines
}

// TestRunStoreFailsStarts keeps a queued run's failed start, which members read without the cluster's error and
// operators with it, says so on the commit and in an event only once it is stalled, tries the run again when its
// time comes, and forgets all of it once the run starts.
func TestRunStoreFailsStarts(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	ctx, repo := context.Background(), f.website.ID
	f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", jobsFile))
	run, since := f.claim(t), time.Now().Add(-11*time.Minute).Truncate(time.Microsecond)
	if run.StartFailedAt != nil || run.StartAttemptCount != 0 || f.runOf(ctx, t, 1).StartProblem != nil {
		t.Fatalf("Claim() = %+v, want a run with no failed start", run)
	}
	if err := f.r.FailStart(ctx, run.ID, failedStart(jobs.CouldNotPrepareNamespace, since, 1, false)); err != nil {
		t.Fatal(err)
	}
	read := f.runOf(ctx, t, 1)
	if p := read.StartProblem; read.State != jobs.StateQueued || read.Reason != jobs.CouldNotPrepareNamespace || p == nil ||
		p.Reason != jobs.CouldNotPrepareNamespace || !p.Since.Equal(since) || p.AttemptCount != 1 || p.Stalled || p.RetryAt.IsZero() {
		t.Fatalf("a run whose start failed = %+v with %+v, want it queued with the failure", read, p)
	}
	if got := f.note(t, repo, shaA, "ci/build"); strings.Contains(got, "start") {
		t.Errorf("annotation of a run whose start failed once = %q, want nothing of it yet", got)
	}
	if got, want := f.startProblems(t), []string{"run ci/build"}; !slices.Equal(got, want) {
		t.Errorf("operators list %q, want %q", got, want)
	}
	again := f.claim(t)
	if again.ID != run.ID || again.StartFailedAt == nil || !again.StartFailedAt.Equal(since) || again.StartAttemptCount != 1 {
		t.Fatalf("Claim() once its time came = %+v, want the run with its failed start", again)
	}
	f.checkRunStalls(t, run.ID, since)
	if marked, err := f.r.MarkRunning(ctx, run.ID); !marked || err != nil {
		t.Fatalf("MarkRunning() = %t, %v", marked, err)
	}
	if read := f.runOf(ctx, t, 1); read.StartProblem != nil || len(f.startProblems(t)) != 0 {
		t.Errorf("a run that started = %+v, want no failed start, and none listed", read.StartProblem)
	}
	want := []string{"run.stalled stalled ci/build: " + jobs.CouldNotPrepareNamespace, "run.stalled resumed ci/build: "}
	if got := f.stalls(t); !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
}

// checkRunStalls fails the start of website's queued run #1 twice more, stalled, and checks that its members read so,
// on the run and in its job's annotation, and operators in their list.
func (f *runFixture) checkRunStalls(t *testing.T, runID uuid.UUID, since time.Time) {
	t.Helper()
	ctx := context.Background()
	for attemptCount := 2; attemptCount <= 3; attemptCount++ {
		if err := f.r.FailStart(ctx, runID, failedStart(jobs.CouldNotPrepareNamespace, since, attemptCount, true)); err != nil {
			t.Fatal(err)
		}
		f.claim(t)
	}
	if p := f.runOf(ctx, t, 1).StartProblem; p == nil || !p.Stalled || p.AttemptCount != 3 {
		t.Errorf("a run stalled = %+v, want it stalled after three failures", p)
	}
	if got, want := f.note(t, f.website.ID, shaA, "ci/build"), "pending: Can't start yet: "+jobs.CouldNotPrepareNamespace+" by ci/build"; got != want {
		t.Errorf("annotation of a stalled run = %q, want %q", got, want)
	}
	if got, want := f.startProblems(t), []string{"run ci/build stalled"}; !slices.Equal(got, want) {
		t.Errorf("operators list %q, want %q", got, want)
	}
}

// TestRunStoreForgetsFailedStarts forgets a run's failed start when the run waits for room instead, which says it
// resumed when it was stalled, and when it ends, which its end alone says.
func TestRunStoreForgetsFailedStarts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		stalled bool
		move    func(f *runFixture, runID uuid.UUID) error
		want    []string
	}{
		{name: "a run that waits for room", move: func(f *runFixture, runID uuid.UUID) error {
			return f.r.Defer(context.Background(), runID, time.Now(), "waits for room in the organization's quota")
		}},
		{name: "a stalled run that waits for room", stalled: true, move: func(f *runFixture, runID uuid.UUID) error {
			return f.r.Defer(context.Background(), runID, time.Now(), "waits for room in the organization's quota")
		}, want: []string{"run.stalled stalled ci/build: " + jobs.CouldNotCreatePod, "run.stalled resumed ci/build: waits for room in the organization's quota"}},
		{name: "a stalled run that fails", stalled: true, move: func(f *runFixture, runID uuid.UUID) error {
			_, err := f.r.Finish(context.Background(), runID, jobs.StateFailed, "this installation runs no pods")
			return err
		}, want: []string{"run.stalled stalled ci/build: " + jobs.CouldNotCreatePod}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			ctx := context.Background()
			f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
				commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", jobsFile))
			run := f.claim(t)
			if err := f.r.FailStart(ctx, run.ID, failedStart(jobs.CouldNotCreatePod, time.Now().Add(-time.Hour), 9, tt.stalled)); err != nil {
				t.Fatal(err)
			}
			if err := tt.move(f, run.ID); err != nil {
				t.Fatal(err)
			}
			if p := f.runOf(ctx, t, 1).StartProblem; p != nil || len(f.startProblems(t)) != 0 {
				t.Errorf("the run keeps %+v, want no failed start, and none listed", p)
			}
			if got := f.stalls(t); !slices.Equal(got, tt.want) {
				t.Errorf("events = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestDeliveryStoreFailsStarts keeps a queued delivery's failed start and a waiting root's, each read without the
// cluster's error by members and with it by operators, says each stalled once and resumed once, and forgets them once
// the delivery renders and the root's pod starts.
func TestDeliveryStoreFailsStarts(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx, repo := context.Background(), f.website.ID
	f.push(t, pushOf(repo, f.max, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Max", "max@example.com"))), tip(t, "main", "blob-1", environmentsFile))
	d, since := f.claim(t), time.Now().Add(-11*time.Minute).Truncate(time.Microsecond)
	if d.StartFailedAt != nil || d.StartAttemptCount != 0 {
		t.Fatalf("Claim() = %+v, want a delivery with no failed start", d)
	}
	for attemptCount := 1; attemptCount <= 3; attemptCount++ {
		if err := f.d.FailStart(ctx, d.ID, failedStart(jobs.CouldNotPrepareNamespace, since, attemptCount, attemptCount > 1)); err != nil {
			t.Fatal(err)
		}
		if again := f.claim(t); again.ID != d.ID || again.StartFailedAt == nil || !again.StartFailedAt.Equal(since) || again.StartAttemptCount != attemptCount {
			t.Fatalf("Claim() once its time came = %+v, want the delivery after %d failed starts", again, attemptCount)
		}
	}
	read, err := f.c.Delivery(ctx, repo, 1)
	if p := read.StartProblem; err != nil || read.State != code.DeliveryQueued || p == nil || p.Reason != jobs.CouldNotPrepareNamespace || !p.Since.Equal(since) ||
		p.AttemptCount != 3 || !p.Stalled || strings.Contains(read.Reason, "forbidden") {
		t.Fatalf("Delivery() = %+v with %+v, %v, want it queued and stalled", read, p, err)
	}
	if got, want := f.startProblems(t), []string{"delivery production stalled"}; !slices.Equal(got, want) {
		t.Errorf("operators list %q, want %q", got, want)
	}
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	if read, err := f.c.Delivery(ctx, repo, 1); err != nil || read.StartProblem != nil {
		t.Errorf("Delivery() once it renders = %+v, %v, want no failed start", read.StartProblem, err)
	}
	f.checkRootFailsStarts(t, d, since)
	want := []string{"delivery.stalled stalled #1: " + jobs.CouldNotPrepareNamespace, "delivery.stalled resumed #1: ",
		"delivery.stalled stalled #1 extra: " + jobs.CouldNotCreatePod, "delivery.stalled resumed #1 extra: "}
	if got := f.stalls(t); !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
}

// TestDeliveryStoreForgetsRootsFailedStarts forgets the failed start of a root that still waits when its delivery
// ends: nothing starts it any more, so it leaves the operators' list and says no resumed.
func TestDeliveryStoreForgetsRootsFailedStarts(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx, repo := context.Background(), f.website.ID
	f.push(t, pushOf(repo, f.max, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Max", "max@example.com"))), tip(t, "main", "blob-1", environmentsFile))
	d, since := f.claim(t), time.Now().Add(-11*time.Minute).Truncate(time.Microsecond)
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	extra := f.hold(t, d.ID)["extra"]
	if err := f.d.FailRootStart(ctx, extra.ID, failedStart(jobs.CouldNotCreatePod, since, 7, true)); err != nil {
		t.Fatal(err)
	}
	if got, want := f.startProblems(t), []string{"root extra stalled"}; !slices.Equal(got, want) {
		t.Fatalf("operators list %q, want %q", got, want)
	}
	// A try whose pod can't be made puts it back to waiting, which forgets nothing and says no resumed.
	if started, err := f.d.StartRoot(ctx, extra.ID); !started || err != nil {
		t.Fatalf("StartRoot() = %t, %v", started, err)
	}
	if err := f.d.UnstartRoot(ctx, extra.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := f.startProblems(t), []string{"root extra stalled"}; !slices.Equal(got, want) {
		t.Fatalf("operators list %q once a try put it back, want %q", got, want)
	}
	if finished, err := f.d.Finish(ctx, d.ID, code.DeliveryFailed, "a root failed"); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	// A controller that was failing the root's start as the delivery ended keeps nothing.
	if err := f.d.FailRootStart(ctx, extra.ID, failedStart(jobs.CouldNotCreatePod, since, 8, true)); err != nil {
		t.Fatal(err)
	}
	roots, err := f.c.DeliveryRoots(ctx, repo, 1)
	if err != nil || len(roots) == 0 {
		t.Fatalf("DeliveryRoots() = %+v, %v", roots, err)
	}
	for _, r := range roots {
		if r.StartProblem != nil {
			t.Errorf("DeliveryRoots() of an ended delivery has root %s with %+v, want no failed start", r.Name, r.StartProblem)
		}
	}
	if got := f.startProblems(t); len(got) != 0 {
		t.Errorf("operators list %q of an ended delivery, want none", got)
	}
	if got, want := f.stalls(t), []string{"delivery.stalled stalled #1 extra: " + jobs.CouldNotCreatePod}; !slices.Equal(got, want) {
		t.Errorf("events = %q, want %q", got, want)
	}
}

// checkRootFailsStarts fails the start of rendering delivery d's root extra, twice, and then starts it.
func (f *deliveryFixture) checkRootFailsStarts(t *testing.T, d deliverer.Delivery, since time.Time) {
	t.Helper()
	ctx := context.Background()
	extra := f.hold(t, d.ID)["extra"]
	for attemptCount := 1; attemptCount <= 2; attemptCount++ {
		if err := f.d.FailRootStart(ctx, extra.ID, failedStart(jobs.CouldNotCreatePod, since, attemptCount, attemptCount > 1)); err != nil {
			t.Fatal(err)
		}
	}
	if held := f.hold(t, d.ID)["extra"]; held.State != deliverer.RootWaiting || held.StartFailedAt == nil || !held.StartFailedAt.Equal(since) ||
		held.StartAttemptCount != 2 || held.StartRetryAt == nil {
		t.Fatalf("HoldRoots() has root extra as %+v, want it waiting with its failed start", held)
	}
	roots, err := f.c.DeliveryRoots(ctx, f.website.ID, 1)
	if err != nil || len(roots) != 2 {
		t.Fatalf("DeliveryRoots() = %+v, %v", roots, err)
	}
	for _, r := range roots {
		p := r.StartProblem
		if (r.Name == "extra") != (p != nil) || (p != nil && (p.Reason != jobs.CouldNotCreatePod || !p.Stalled || p.AttemptCount != 2 || p.RetryAt.IsZero())) {
			t.Errorf("DeliveryRoots() has root %s with %+v, want only extra's failed start, stalled", r.Name, p)
		}
	}
	if got, want := f.startProblems(t), []string{"root extra stalled"}; !slices.Equal(got, want) {
		t.Errorf("operators list %q, want %q", got, want)
	}
	if started, err := f.d.StartRoot(ctx, extra.ID); !started || err != nil {
		t.Fatalf("StartRoot() = %t, %v", started, err)
	}
	if err := f.d.ForgetRootStart(ctx, extra.ID); err != nil {
		t.Fatal(err)
	}
	if held := f.hold(t, d.ID)["extra"]; held.StartFailedAt != nil || held.StartAttemptCount != 0 || held.StartRetryAt != nil || len(f.startProblems(t)) != 0 {
		t.Errorf("root extra once started = %+v, want no failed start, and none listed", held)
	}
}

// nodesMessage is what a cluster says of a pod no node takes, which names what only the installation knows.
const nodesMessage = "0/3 nodes are available: 3 node(s) didn't match Pod's node affinity/selector pool=ci-internal."

// podWait is a pod that has waited for a node since since, as a store keeps it.
func podWait(since time.Time, stalled bool) *jobs.FailedStart {
	return &jobs.FailedStart{Error: nodesMessage, StartProblem: jobs.StartProblem{Reason: jobs.PodUnscheduled, Since: since,
		RetryAt: since.Add(time.Hour), Stalled: stalled}}
}

// podWaits reads what operators list of the pods that wait in Acme's website: each one's subject, name and whether it
// is stalled, having checked that it has the cluster's message beside what members read, and no tries.
func (f *jobsFixture) podWaits(t *testing.T) []string {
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
		if p.Error != nodesMessage || p.Reason != jobs.PodUnscheduled || p.AttemptCount != 0 || p.Since.IsZero() || p.RetryAt.IsZero() {
			t.Errorf("AllStartProblems() has %+v, want a pod that waits with the cluster's message and Cobranch's reason", p)
		}
		line := p.Subject + " " + p.Name
		if p.Stalled {
			line += " stalled"
		}
		lines = append(lines, line)
	}
	return lines
}

// TestRunStoreKeepsPodWaits keeps what a running run's pod waits for, which members read without the cluster's
// message and operators with it, says so on the commit and in an event only once it is stalled, and forgets it once
// the pod starts, which says it resumed, or the run ends, which its end alone says.
func TestRunStoreKeepsPodWaits(t *testing.T) {
	t.Parallel()
	stalled := "run.stalled stalled ci/build: " + jobs.PodUnscheduled
	tests := []struct {
		name string
		move func(f *runFixture, runID uuid.UUID) error
		want []string
	}{
		{name: "a pod that starts", move: func(f *runFixture, runID uuid.UUID) error { return f.r.KeepPodWait(context.Background(), runID, nil) },
			want: []string{stalled, "run.stalled resumed ci/build: "}},
		{name: "a run that ends", move: func(f *runFixture, runID uuid.UUID) error {
			_, err := f.r.Finish(context.Background(), runID, jobs.StateFailed, "timed out after 30m0s without its pod running")
			return err
		}, want: []string{stalled}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			ctx, repo := context.Background(), f.website.ID
			f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
				commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", jobsFile))
			run := f.claim(t)
			if marked, err := f.r.MarkRunning(ctx, run.ID); !marked || err != nil {
				t.Fatalf("MarkRunning() = %t, %v", marked, err)
			}
			f.checkRunPodWaits(t, run.ID)
			if err := tt.move(f, run.ID); err != nil {
				t.Fatal(err)
			}
			if p := f.runOf(ctx, t, 1).StartProblem; p != nil || len(f.podWaits(t)) != 0 {
				t.Errorf("the run keeps %+v, want nothing of its pod, and none listed", p)
			}
			if got := f.note(t, repo, shaA, "ci/build"); strings.Contains(got, "Can't start") {
				t.Errorf("annotation once its pod no longer waits = %q, want nothing of it", got)
			}
			if got := f.stalls(t); !slices.Equal(got, tt.want) {
				t.Errorf("events = %q, want %q", got, tt.want)
			}
		})
	}
}

// checkRunPodWaits keeps what the pod of website's running run #1 waits for, then stalled, and checks that its
// members read so, on the run and, once stalled, in its job's annotation, and operators in their list.
func (f *runFixture) checkRunPodWaits(t *testing.T, runID uuid.UUID) {
	t.Helper()
	ctx, since := context.Background(), time.Now().Add(-11*time.Minute).Truncate(time.Microsecond)
	if err := f.r.KeepPodWait(ctx, runID, podWait(since, false)); err != nil {
		t.Fatal(err)
	}
	read := f.runOf(ctx, t, 1)
	if p := read.StartProblem; read.State != jobs.StateRunning || p == nil || p.Reason != jobs.PodUnscheduled || !p.Since.Equal(since) ||
		p.AttemptCount != 0 || p.Stalled || !p.RetryAt.Equal(since.Add(time.Hour)) || strings.Contains(read.Reason, "nodes") {
		t.Fatalf("a run whose pod waits = %+v with %+v, want it running with what its pod waits for", read, p)
	}
	if got := f.note(t, f.website.ID, shaA, "ci/build"); strings.Contains(got, "start") {
		t.Errorf("annotation of a run whose pod waits = %q, want nothing of it yet", got)
	}
	running, err := f.r.Running(ctx)
	if err != nil || len(running) != 1 || running[0].PodWait == nil || !running[0].PodWait.Since.Equal(since) || running[0].PodWait.Stalled {
		t.Fatalf("Running() = %+v, %v, want the run with what its pod waits for", running, err)
	}
	if err := f.r.KeepPodWait(ctx, runID, podWait(since, true)); err != nil {
		t.Fatal(err)
	}
	if p := f.runOf(ctx, t, 1).StartProblem; p == nil || !p.Stalled {
		t.Errorf("a run whose pod waited ten minutes = %+v, want it stalled", p)
	}
	if got, want := f.note(t, f.website.ID, shaA, "ci/build"), "pending: Can't start yet: "+jobs.PodUnscheduled+" by ci/build"; got != want {
		t.Errorf("annotation of a stalled run = %q, want %q", got, want)
	}
	if got, want := f.podWaits(t), []string{"run ci/build stalled"}; !slices.Equal(got, want) {
		t.Errorf("operators list %q, want %q", got, want)
	}
}

// TestDeliveryStoreKeepsRootPodWaits keeps what a running root's pod waits for, as a run's, and forgets it once the
// pod starts, which says it resumed, or the root ends, which says nothing.
func TestDeliveryStoreKeepsRootPodWaits(t *testing.T) {
	t.Parallel()
	stalled := "delivery.stalled stalled #1 extra: " + jobs.PodUnscheduled
	tests := []struct {
		name string
		move func(f *deliveryFixture, deliveryID, rootID uuid.UUID) error
		want []string
	}{
		{name: "a pod that starts", move: func(f *deliveryFixture, _, rootID uuid.UUID) error {
			return f.d.KeepRootPodWait(context.Background(), rootID, nil)
		}, want: []string{stalled, "delivery.stalled resumed #1 extra: "}},
		{name: "a root whose render came in, which applies", move: (*deliveryFixture).applyExtra,
			want: []string{stalled, "delivery.stalled resumed #1 extra: "}},
		{name: "a root that ends", move: func(f *deliveryFixture, _, rootID uuid.UUID) error {
			return f.d.EndRoot(context.Background(), rootID, deliverer.RootFailed, "its pod timed out after 10m0s without running")
		}, want: []string{stalled}},
		{name: "a delivery that ends, which a controller still following its root doesn't undo", move: func(f *deliveryFixture, deliveryID, rootID uuid.UUID) error {
			if finished, err := f.d.Finish(context.Background(), deliveryID, code.DeliveryCancelled, "a newer push superseded it"); !finished || err != nil {
				return fmt.Errorf("Finish() = %t: %w", finished, err)
			}
			return f.d.KeepRootPodWait(context.Background(), rootID, podWait(time.Now().Add(-time.Hour), true))
		}, want: []string{stalled}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newDeliveryFixture(t)
			f.push(t, pushOf(f.website.ID, f.max, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
				commit(shaA, person("Max", "max@example.com"))), tip(t, "main", "blob-1", environmentsFile))
			d := f.claim(t)
			if marked, err := f.d.MarkRendering(context.Background(), d.ID); !marked || err != nil {
				t.Fatalf("MarkRendering() = %t, %v", marked, err)
			}
			extra := f.checkRootPodWaits(t, d)
			if err := tt.move(f, d.ID, extra.ID); err != nil {
				t.Fatal(err)
			}
			roots, err := f.c.DeliveryRoots(context.Background(), f.website.ID, 1)
			if err != nil || len(roots) != 2 || roots[0].StartProblem != nil || roots[1].StartProblem != nil || len(f.podWaits(t)) != 0 {
				t.Errorf("DeliveryRoots() = %+v, %v, want nothing kept of root extra's pod, and none listed", roots, err)
			}
			if got := f.stalls(t); !slices.Equal(got, tt.want) {
				t.Errorf("events = %q, want %q", got, tt.want)
			}
		})
	}
}

// applyExtra keeps the render of the delivery's root extra and takes its apply.
func (f *deliveryFixture) applyExtra(deliveryID, rootID uuid.UUID) error {
	if err := f.c.KeepRender(context.Background(), deliveryID, "extra", []byte("kind: ConfigMap\n")); err != nil {
		return fmt.Errorf("KeepRender(): %w", err)
	}
	if _, taken, err := f.d.TakeRootApply(context.Background(), rootID, time.Now().Add(time.Hour)); !taken || err != nil {
		return fmt.Errorf("TakeRootApply() = %t: %w", taken, err)
	}
	return nil
}

// checkRootPodWaits starts rendering delivery d's root extra, keeps what its pod waits for, then stalled, and checks
// that the controller, its members and operators read so. It answers the root.
func (f *deliveryFixture) checkRootPodWaits(t *testing.T, d deliverer.Delivery) deliverer.Root {
	t.Helper()
	ctx, since := context.Background(), time.Now().Add(-11*time.Minute).Truncate(time.Microsecond)
	extra := f.hold(t, d.ID)["extra"]
	if started, err := f.d.StartRoot(ctx, extra.ID); !started || err != nil {
		t.Fatalf("StartRoot() = %t, %v", started, err)
	}
	for _, stalled := range []bool{false, true} {
		if err := f.d.KeepRootPodWait(ctx, extra.ID, podWait(since, stalled)); err != nil {
			t.Fatal(err)
		}
	}
	if held := f.hold(t, d.ID)["extra"]; held.State != deliverer.RootRunning || held.PodWait == nil || !held.PodWait.Since.Equal(since) || !held.PodWait.Stalled {
		t.Fatalf("HoldRoots() has root extra as %+v, want it running with what its pod waits for", held)
	}
	roots, err := f.c.DeliveryRoots(ctx, f.website.ID, 1)
	if err != nil || len(roots) != 2 {
		t.Fatalf("DeliveryRoots() = %+v, %v", roots, err)
	}
	for _, r := range roots {
		p := r.StartProblem
		if (r.Name == "extra") != (p != nil) || (p != nil && (p.Reason != jobs.PodUnscheduled || !p.Stalled || p.AttemptCount != 0 || p.RetryAt.IsZero())) {
			t.Errorf("DeliveryRoots() has root %s with %+v, want only extra's pod waiting, stalled", r.Name, p)
		}
	}
	if got, want := f.podWaits(t), []string{"root extra stalled"}; !slices.Equal(got, want) {
		t.Errorf("operators list %q, want %q", got, want)
	}
	return extra
}
