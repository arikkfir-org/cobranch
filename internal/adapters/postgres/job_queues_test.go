package postgres

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/jobs"
)

// queueFile declares two applies that share queue terraform and a build in no queue, each on every push.
const queueFile = `jobs:
  apply/identity:
    on: {push: }
    queue: terraform
    script: ./apply.sh identity
  apply/network:
    on: {push: }
    queue: terraform
    script: ./apply.sh network
  ci/build:
    on: {push: }
    script: make
`

// queueStepsFixture is runFixture with the IDs of the runs the controller claimed, by number.
type queueStepsFixture struct {
	*runFixture
	claimed map[int64]uuid.UUID
}

// mainAt is Olivia's push that moves main from old to sha, a commit whose parent is old, with queueFile at its tip.
func (f *queueStepsFixture) mainAt(t *testing.T, old, sha string) {
	t.Helper()
	f.mainWith(t, old, sha, queueFile)
}

// mainWith is mainAt with file at main's tip.
func (f *queueStepsFixture) mainWith(t *testing.T, old, sha, file string) {
	t.Helper()
	var parents []string
	if old != git.ZeroSHA {
		parents = []string{old}
	}
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-"+sha[:1], []git.RefUpdate{{Name: "refs/heads/main", Old: old, New: sha}},
		commit(sha, person("Olivia", "olivia@example.com"), parents...)), tip(t, "main", "blob-"+sha[:1], file))
}

// claims claims runs until none is left to claim, keeps their IDs, and answers their numbers in the order claimed.
func (f *queueStepsFixture) claims(t *testing.T) []int64 {
	t.Helper()
	var numbers []int64
	for {
		run, ok, err := f.r.Claim(context.Background(), time.Now().Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return numbers
		}
		f.claimed[run.Number] = run.ID
		numbers = append(numbers, run.Number)
	}
}

// queueSteps take two merges to main through queue terraform, one after another, each followed by the runs the
// controller then claims and the repository's runs as they read.
var queueSteps = []struct {
	name   string
	step   func(*testing.T, *queueStepsFixture)
	claims []int64
	want   []string
}{
	{name: "a merge queues the applies in turn", claims: []int64{1, 3},
		step: func(t *testing.T, f *queueStepsFixture) { f.mainAt(t, git.ZeroSHA, shaA) },
		want: []string{"#1 apply/identity main@a queued", "#2 apply/network main@a queued: waits for #1 in queue terraform",
			"#3 ci/build main@a queued"}},
	{name: "the next merge's applies wait behind them, and it supersedes only the build", claims: []int64{6},
		step: func(t *testing.T, f *queueStepsFixture) { f.mainAt(t, shaA, shaB) },
		want: []string{"#1 apply/identity main@a queued", "#2 apply/network main@a queued: waits for #1 in queue terraform",
			"#3 ci/build main@a cancelled: superseded by #6", "#4 apply/identity main@b queued: waits for #2 in queue terraform",
			"#5 apply/network main@b queued: waits for #4 in queue terraform", "#6 ci/build main@b queued"}},
	{name: "the first runs", step: func(t *testing.T, f *queueStepsFixture) {
		if marked, err := f.r.MarkRunning(context.Background(), f.claimed[1]); !marked || err != nil {
			t.Fatalf("MarkRunning() = %t, %v", marked, err)
		}
	}, want: []string{"#1 apply/identity main@a running", "#2 apply/network main@a queued: waits for #1 in queue terraform",
		"#3 ci/build main@a cancelled: superseded by #6", "#4 apply/identity main@b queued: waits for #2 in queue terraform",
		"#5 apply/network main@b queued: waits for #4 in queue terraform", "#6 ci/build main@b queued"}},
	{name: "a failure frees the queue", claims: []int64{2}, step: func(t *testing.T, f *queueStepsFixture) {
		if finished, err := f.r.Finish(context.Background(), f.claimed[1], jobs.StateFailed, "exited 1"); !finished || err != nil {
			t.Fatalf("Finish() = %t, %v", finished, err)
		}
	}, want: []string{"#1 apply/identity main@a failed: exited 1", "#2 apply/network main@a queued",
		"#3 ci/build main@a cancelled: superseded by #6", "#4 apply/identity main@b queued: waits for #2 in queue terraform",
		"#5 apply/network main@b queued: waits for #4 in queue terraform", "#6 ci/build main@b queued"}},
	{name: "cancelling the next frees it too", claims: []int64{4}, step: func(t *testing.T, f *queueStepsFixture) {
		if _, err := f.c.CancelRun(context.Background(), f.olivia, f.website.ID, 2); err != nil {
			t.Fatal(err)
		}
	}, want: []string{"#1 apply/identity main@a failed: exited 1", "#2 apply/network main@a cancelled: cancelled by Alice",
		"#3 ci/build main@a cancelled: superseded by #6", "#4 apply/identity main@b queued",
		"#5 apply/network main@b queued: waits for #4 in queue terraform", "#6 ci/build main@b queued"}},
	{name: "the last runs once the one before it succeeds", claims: []int64{5}, step: func(t *testing.T, f *queueStepsFixture) {
		if finished, err := f.r.Finish(context.Background(), f.claimed[4], jobs.StateSucceeded, "succeeded"); !finished || err != nil {
			t.Fatalf("Finish() = %t, %v", finished, err)
		}
	}, want: []string{"#1 apply/identity main@a failed: exited 1", "#2 apply/network main@a cancelled: cancelled by Alice",
		"#3 ci/build main@a cancelled: superseded by #6", "#4 apply/identity main@b succeeded: succeeded",
		"#5 apply/network main@b queued", "#6 ci/build main@b queued"}},
}

func TestJobQueuesRunInTurn(t *testing.T) {
	t.Parallel()
	f := &queueStepsFixture{runFixture: newRunFixture(t), claimed: map[int64]uuid.UUID{}}
	for _, step := range queueSteps {
		step.step(t, f)
		if got := f.claims(t); !slices.Equal(got, step.claims) {
			t.Fatalf("%s: claimed %v, want %v", step.name, got, step.claims)
		}
		if got := f.runs(t, f.website.ID); !slices.Equal(got, step.want) {
			t.Fatalf("%s: runs = %q, want %q", step.name, got, step.want)
		}
	}
	for _, check := range []struct{ sha, name, want string }{
		{shaA, "apply/identity", "failed: Exited 1 by apply/identity"},
		{shaA, "apply/network", "failed: Cancelled by Alice by apply/network"},
		{shaB, "apply/identity", "successful: Succeeded by apply/identity"},
		{shaB, "apply/network", "pending: Waits its turn in queue terraform by apply/network"},
	} {
		if got := f.note(t, f.website.ID, check.sha, check.name); got != check.want {
			t.Errorf("annotation %s at %s = %q, want %q", check.name, check.sha[:1], got, check.want)
		}
	}
}

// TestJobQueuesClaimNothingBehindALockedRun locks the first run of a queue, as a replica does while it claims it, and
// claims from another connection: that claim skips the locked run, and claims no other run of its queue, which it
// still sees queued ahead of them, but claims the build beside them.
func TestJobQueuesClaimNothingBehindALockedRun(t *testing.T) {
	t.Parallel()
	f := &queueStepsFixture{runFixture: newRunFixture(t), claimed: map[int64]uuid.UUID{}}
	ctx := context.Background()
	f.mainAt(t, git.ZeroSHA, shaA)
	replica, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = replica.Rollback(ctx) }() // it only locked the run
	if _, err := replica.Exec(ctx, "SELECT 1 FROM job_runs WHERE repo_id = $1 AND number = 1 FOR UPDATE", f.website.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.claims(t); !slices.Equal(got, []int64{3}) {
		t.Errorf("claimed %v while #1 is locked, want only the build, #3", got)
	}
	if err := replica.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.claims(t); !slices.Equal(got, []int64{1}) {
		t.Errorf("claimed %v once #1 is free, want #1", got)
	}
}

// TestJobQueuesTakeAStartedRunAtTheBack has a member start a run that waited for a member, after a merge queued runs
// in its queue: it joins the queue behind them, though its number is lower.
func TestJobQueuesTakeAStartedRunAtTheBack(t *testing.T) {
	t.Parallel()
	f := &queueStepsFixture{runFixture: newRunFixture(t), claimed: map[int64]uuid.UUID{}}
	ctx, repo := context.Background(), f.website.ID
	f.push(t, pushOf(repo, f.nia, "pack-c", []git.RefUpdate{{Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaC}},
		commit(shaC, person("Nia", "nia@example.com"))), tip(t, "feature", "blob-1", queueFile))
	f.mainAt(t, git.ZeroSHA, shaA)
	if _, err := f.c.StartRun(ctx, f.olivia, repo, 1); err != nil {
		t.Fatal(err)
	}
	want := []string{"#1 apply/identity feature@c queued: waits for #5 in queue terraform", "#2 apply/network feature@c waiting: waits for a member to start it",
		"#3 ci/build feature@c waiting: waits for a member to start it", "#4 apply/identity main@a queued",
		"#5 apply/network main@a queued: waits for #4 in queue terraform", "#6 ci/build main@a queued"}
	if got := f.runs(t, repo); !slices.Equal(got, want) {
		t.Errorf("runs = %q, want %q", got, want)
	}
	if got, want := f.note(t, repo, shaC, "apply/identity"), "pending: Waits its turn in queue terraform by apply/identity"; got != want {
		t.Errorf("annotation of the started run = %q, want %q", got, want)
	}
	if got := f.claims(t); !slices.Equal(got, []int64{4, 6}) {
		t.Errorf("claimed %v, want main's first apply and its build", got)
	}
}

// unqueuedFile is queueFile with apply/identity's queue dropped.
const unqueuedFile = `jobs:
  apply/identity:
    on: {push: }
    script: ./apply.sh identity
`

// TestJobQueueChangesSupersedeNothing has main's next commit drop a job's queue, or add one: a new run in no queue
// supersedes none of the job's runs in a queue, and a new run in a queue supersedes none of its runs in no queue.
func TestJobQueueChangesSupersedeNothing(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		first, next string
		want        []string
	}{
		{name: "dropping a queue", first: queueFile, next: unqueuedFile,
			want: []string{"#1 apply/identity main@a queued", "#2 apply/network main@a queued: waits for #1 in queue terraform",
				"#3 ci/build main@a queued", "#4 apply/identity main@b queued"}},
		{name: "adding a queue", first: unqueuedFile, next: queueFile,
			want: []string{"#1 apply/identity main@a queued", "#2 apply/identity main@b queued",
				"#3 apply/network main@b queued: waits for #2 in queue terraform", "#4 ci/build main@b queued"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := &queueStepsFixture{runFixture: newRunFixture(t), claimed: map[int64]uuid.UUID{}}
			f.mainWith(t, git.ZeroSHA, shaA, c.first)
			f.mainWith(t, shaA, shaB, c.next)
			if got := f.runs(t, f.website.ID); !slices.Equal(got, c.want) {
				t.Errorf("runs = %q, want %q", got, c.want)
			}
		})
	}
}

// TestJobQueuesSupersedeWaitingRuns has an outsider push a branch twice: the runs of the first push that wait for a
// member aren't in their queue yet, so the second push's supersede them, as they would in no queue.
func TestJobQueuesSupersedeWaitingRuns(t *testing.T) {
	t.Parallel()
	f := &queueStepsFixture{runFixture: newRunFixture(t), claimed: map[int64]uuid.UUID{}}
	repo, shaD := f.website.ID, "d"+shaC[1:]
	f.push(t, pushOf(repo, f.nia, "pack-c", []git.RefUpdate{{Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaC}},
		commit(shaC, person("Nia", "nia@example.com"))), tip(t, "feature", "blob-1", queueFile))
	f.push(t, pushOf(repo, f.nia, "pack-d", []git.RefUpdate{{Name: "refs/heads/feature", Old: shaC, New: shaD}},
		commit(shaD, person("Nia", "nia@example.com"), shaC)), tip(t, "feature", "blob-1", queueFile))
	want := []string{"#1 apply/identity feature@c cancelled: superseded by #4", "#2 apply/network feature@c cancelled: superseded by #5",
		"#3 ci/build feature@c cancelled: superseded by #6", "#4 apply/identity feature@d waiting: waits for a member to start it",
		"#5 apply/network feature@d waiting: waits for a member to start it", "#6 ci/build feature@d waiting: waits for a member to start it"}
	if got := f.runs(t, repo); !slices.Equal(got, want) {
		t.Errorf("runs = %q, want %q", got, want)
	}
}

// TestJobQueuesQueueNothingForAPushThatMovedOn records two merges to main before the push worker reaches the first:
// the first, whose branch moved on, queues nothing, so the queue never runs main's older commit after its newer one,
// and the second's runs carry both merges' commits.
func TestJobQueuesQueueNothingForAPushThatMovedOn(t *testing.T) {
	t.Parallel()
	f := &queueStepsFixture{runFixture: newRunFixture(t), claimed: map[int64]uuid.UUID{}}
	ctx, repo := context.Background(), f.website.ID
	for _, p := range []git.Push{
		pushOf(repo, f.olivia, "pack-a", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
			commit(shaA, person("Olivia", "olivia@example.com"))),
		pushOf(repo, f.olivia, "pack-b", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}},
			commit(shaB, person("Olivia", "olivia@example.com"), shaA)),
	} {
		p.Settings = []git.TipSettings{tip(t, "main", "blob-1", queueFile)}
		if err := f.g.Record(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	f.process(t)
	want := []string{"#1 apply/identity main@b queued", "#2 apply/network main@b queued: waits for #1 in queue terraform", "#3 ci/build main@b queued"}
	if got := f.runs(t, repo); !slices.Equal(got, want) {
		t.Errorf("runs = %q, want %q", got, want)
	}
}
