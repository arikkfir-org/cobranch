package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/jobs"
)

// jobsAndTerraformFile is terraformFile with a job that every push runs.
const jobsAndTerraformFile = "jobs:\n  ci/build:\n    on: {push: }\n    script: make\n" + terraformFile

// TestDeliveryStoreHoldsACommitToItsJobs has a delivery of a commit wait while the commit's job runs, start once it
// succeeded and fail once it failed or was cancelled, and delivers a commit the environment holds again whatever
// became of its jobs since.
func TestDeliveryStoreHoldsACommitToItsJobs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		state       jobs.State
		wantProblem string
	}{
		{name: "its job succeeded", state: jobs.StateSucceeded},
		{name: "its job failed", state: jobs.StateFailed, wantProblem: "job ci/build failed: a commit is delivered once its jobs succeeded"},
		{name: "its job was cancelled", state: jobs.StateCancelled,
			wantProblem: "job ci/build was cancelled: a commit is delivered once its jobs succeeded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newDeliveryFixture(t)
			d, runID := f.endJob(t, tt.state)
			if d.Problem != tt.wantProblem {
				t.Fatalf("Claim() once the job %s = %+v, want problem %q", tt.state, d, tt.wantProblem)
			}
			if tt.wantProblem != "" {
				if d.Terraform != nil || len(f.plannedRoots(t, d.ID)) != 0 {
					t.Errorf("Claim() once the job %s planned %+v, want nothing planned", tt.state, d.Terraform)
				}
				return
			}
			if d.Terraform == nil || len(f.plannedRoots(t, d.ID)) != 2 {
				t.Fatalf("Claim() once the job succeeded planned %+v, want its two Terraform roots", d.Terraform)
			}
			f.redeliverHeld(t, d, runID)
		})
	}
}

// endJob has Olivia push main with jobsAndTerraformFile, checks that the push's delivery waits for job ci/build,
// ends the job's run in state, and answers the delivery as it is claimed next, with the run's ID.
func (f *deliveryFixture) endJob(t *testing.T, state jobs.State) (deliverer.Delivery, uuid.UUID) {
	t.Helper()
	ctx, runs := context.Background(), NewRunStore(f.pool)
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", jobsAndTerraformFile))
	waiting := f.claim(t)
	if waiting.Awaits != "waits for job ci/build" || waiting.Problem != "" || waiting.Terraform != nil {
		t.Fatalf("Claim() while the job is queued = %+v, want it to wait for job ci/build, nothing planned", waiting)
	}
	if got := f.plannedRoots(t, waiting.ID); len(got) != 0 {
		t.Errorf("roots planned while the job is queued = %q, want none", got)
	}
	if d, ok, err := f.d.Claim(ctx, time.Now().Add(time.Hour)); ok || err != nil {
		t.Fatalf("Claim() right after = %+v, %t, %v, want none: the delivery waits before it is looked at again", d, ok, err)
	}
	run, ok, err := runs.Claim(ctx, time.Now().Add(time.Hour))
	if err != nil || !ok {
		t.Fatalf("claiming the run = %t, %v", ok, err)
	}
	if finished, err := runs.Finish(ctx, run.ID, state, ""); !finished || err != nil {
		t.Fatalf("Finish(%s) = %t, %v", state, finished, err)
	}
	exec(ctx, t, f.pool, "UPDATE deliveries SET lease_until = now() - interval '1 second' WHERE id = $1", waiting.ID)
	d := f.claim(t)
	if d.ID != waiting.ID || d.Awaits != "" {
		t.Fatalf("Claim() once the job %s = %+v, want delivery #%d, waiting no more", state, d, waiting.Number)
	}
	return d, run.ID
}

// redeliverHeld takes claimed delivery d to its end, fails the run of its commit's job behind its back, and has a
// member redeliver the commit, which the environment now holds: it is delivered again.
func (f *deliveryFixture) redeliverHeld(t *testing.T, d deliverer.Delivery, runID uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	f.endTerraform(t, d)
	exec(ctx, t, f.pool, "UPDATE job_runs SET state = 'failed' WHERE id = $1", runID)
	envs, err := f.c.Environments(ctx, d.RepoID, "")
	if err != nil || len(envs) != 1 {
		t.Fatalf("Environments() = %+v, %v", envs, err)
	}
	if _, err := f.c.Redeliver(ctx, f.olivia, d.RepoID, envs[0].ID); err != nil {
		t.Fatalf("Redeliver() = %v", err)
	}
	again := f.claim(t)
	if again.Kind != code.DeliverCommit || again.Awaits != "" || again.Problem != "" {
		t.Errorf("Claim() of a commit the environment holds = %+v, want it delivered again", again)
	}
}

// TestDeliveryStoreHoldsACommitToItsPush has a redelivery of a head whose push is recorded but not yet processed wait
// for the push, and then for the job the push queued: a branch's head moves before its runs exist, and a delivery
// that didn't wait would deliver a commit no job had checked, or fail a root that takes a job's artifact.
func TestDeliveryStoreHoldsACommitToItsPush(t *testing.T) {
	t.Parallel()
	f, ctx := newDeliveryFixture(t), context.Background()
	first, _ := f.endJob(t, jobs.StateSucceeded)
	p := pushOf(f.website.ID, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}},
		commit(shaB, person("Olivia", "olivia@example.com"), shaA))
	p.Settings = []git.TipSettings{tip(t, "main", "blob-1", jobsAndTerraformFile)}
	if err := f.g.Record(ctx, p); err != nil {
		t.Fatal(err)
	}
	envs, err := f.c.Environments(ctx, first.RepoID, "")
	if err != nil || len(envs) != 1 {
		t.Fatalf("Environments() = %+v, %v", envs, err)
	}
	if _, err := f.c.Redeliver(ctx, f.olivia, first.RepoID, envs[0].ID); err != nil {
		t.Fatalf("Redeliver() = %v", err)
	}
	tests := []struct {
		name, wantAwaits string
		before           func()
	}{
		{name: "its push is recorded", wantAwaits: "waits for its commit's push to be processed", before: func() {}},
		{name: "its push is processed", wantAwaits: "waits for job ci/build", before: func() { f.process(t) }},
	}
	for _, tt := range tests {
		tt.before()
		exec(ctx, t, f.pool, "UPDATE deliveries SET lease_until = now() - interval '1 second' WHERE state = 'queued'")
		d := f.claim(t)
		if d.SHA != shaB || d.Awaits != tt.wantAwaits || d.Problem != "" || len(f.plannedRoots(t, d.ID)) != 0 {
			t.Fatalf("Claim() once %s = %+v, want the delivery of %s to say it %s, nothing planned", tt.name, d, shaB, tt.wantAwaits)
		}
	}
}
