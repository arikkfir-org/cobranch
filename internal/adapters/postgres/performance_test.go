package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/jobs"
)

// checkPerformance checks that got says want over each of code.PerformanceDays: something that ended today counts
// in all of them. Its times may run a few seconds over, as long as the test took between its statements.
func checkPerformance(t *testing.T, got []code.Performance, want code.Performance) {
	t.Helper()
	if len(got) != len(code.PerformanceDays) {
		t.Fatalf("performance = %+v, want it over %v days", got, code.PerformanceDays)
	}
	near := func(got, want time.Duration) bool { return got >= want && got < want+5*time.Second }
	for i, days := range code.PerformanceDays {
		p := got[i]
		if p.Days != days || p.SuccessCount != want.SuccessCount || p.FailureCount != want.FailureCount || !near(p.Wait, want.Wait) || !near(p.Run, want.Run) {
			t.Errorf("performance over %d days = %+v, want %+v", days, p, want)
		}
	}
}

// TestPerformanceCountsRunsAsTheyEnd ends a run through the controller's store, and checks what its job's day keeps
// of it.
func TestPerformanceCountsRunsAsTheyEnd(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		state jobs.State
		want  code.Performance
	}{
		{name: "one that succeeded, with how long it waited and ran", state: jobs.StateSucceeded,
			want: code.Performance{SuccessCount: 1, Wait: 40 * time.Second, Run: 60 * time.Second}},
		{name: "one that failed, without its times", state: jobs.StateFailed, want: code.Performance{FailureCount: 1}},
		{name: "one that was cancelled, not at all", state: jobs.StateCancelled},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newRunFixture(t)
			ctx, repo := context.Background(), f.website.ID
			f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
				commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", jobsFile))
			run := f.claim(t)
			if marked, err := f.r.MarkRunning(ctx, run.ID); !marked || err != nil {
				t.Fatalf("MarkRunning() = %t, %v", marked, err)
			}
			checkPerformance(t, f.jobPerformance(t, run.JobID), code.Performance{})
			exec(ctx, t, f.pool, "UPDATE job_runs SET queued_at = now() - interval '100 seconds', steps_started_at = now() - interval '60 seconds' WHERE id = $1", run.ID)
			if finished, err := f.r.Finish(ctx, run.ID, c.state, "ended"); !finished || err != nil {
				t.Fatalf("Finish() = %t, %v", finished, err)
			}
			checkPerformance(t, f.jobPerformance(t, run.JobID), c.want)
			// A later change to a run that ended counts nothing again.
			exec(ctx, t, f.pool, "UPDATE job_runs SET reason = 'said again', state = state WHERE id = $1", run.ID)
			checkPerformance(t, f.jobPerformance(t, run.JobID), c.want)
		})
	}
}

// jobPerformance reads how website's job did.
func (f *jobsFixture) jobPerformance(t *testing.T, jobID uuid.UUID) []code.Performance {
	t.Helper()
	spans, err := f.c.JobPerformance(context.Background(), f.website.ID, []uuid.UUID{jobID})
	if err != nil || len(spans) != 1 {
		t.Fatalf("JobPerformance() = %+v, %v, want the job's", spans, err)
	}
	return spans[jobID]
}

// targetPerformance reads how the target of website's environment did.
func (f *jobsFixture) targetPerformance(t *testing.T, environmentID uuid.UUID) []code.Performance {
	t.Helper()
	spans, err := f.c.TargetPerformance(context.Background(), f.website.ID, []uuid.UUID{environmentID})
	if err != nil || len(spans) != 1 {
		t.Fatalf("TargetPerformance() = %+v, %v, want the environment's", spans, err)
	}
	return spans[environmentID]
}

// TestPerformanceCountsDeliveriesAsTheyEnd ends production's first delivery, and checks what its target's day keeps
// of it: only a delivery that renders a commit and applies it counts.
func TestPerformanceCountsDeliveriesAsTheyEnd(t *testing.T) {
	t.Parallel()
	ended := "started_at = queued_at + interval '20 seconds', ended_at = queued_at + interval '50 seconds'"
	cases := []struct {
		name string
		set  string
		want code.Performance
	}{
		{name: "one that succeeded, with how long it waited and ran", set: "state = 'succeeded', " + ended,
			want: code.Performance{SuccessCount: 1, Wait: 20 * time.Second, Run: 30 * time.Second}},
		{name: "one that succeeded without starting waited all along", set: "state = 'succeeded', ended_at = queued_at + interval '50 seconds'",
			want: code.Performance{SuccessCount: 1, Wait: 50 * time.Second}},
		{name: "one that failed, without its times", set: "state = 'failed', " + ended, want: code.Performance{FailureCount: 1}},
		{name: "one that was cancelled, not at all", set: "state = 'cancelled', " + ended},
		{name: "a resync, not at all", set: "kind = 'resync', state = 'succeeded', " + ended},
		{name: "a dry delivery, not at all", set: "dry_run = true, state = 'succeeded', " + ended},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newJobsFixture(t)
			production, preview := f.pushTwoDeliveries(t)
			exec(context.Background(), t, f.pool, "UPDATE deliveries SET "+c.set+" WHERE repo_id = $1 AND number = 1", f.website.ID)
			checkPerformance(t, f.targetPerformance(t, production.ID), c.want)
			checkPerformance(t, f.targetPerformance(t, preview.ID), code.Performance{})
		})
	}
}

// TestPerformanceOfATargetAcrossItsEnvironments delivers to one of previews' environments through the deliverer's
// store, and checks that each of the target's environments says it, and production's doesn't.
func TestPerformanceOfATargetAcrossItsEnvironments(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx, repo := context.Background(), f.website.ID
	production, login := f.pushTwoDeliveries(t)
	f.push(t, pushOf(repo, f.nia, "pack-3", []git.RefUpdate{{Name: "refs/heads/feature/search", Old: git.ZeroSHA, New: shaC}}, commit(shaC, person("Nia", "nia@example.com"), shaA)),
		tip(t, "feature/search", "blob-1", deliveryFile))
	envs, err := f.c.Environments(ctx, repo, "feature/search")
	if err != nil || len(envs) != 1 {
		t.Fatalf("Environments() of feature/search = %+v, %v", envs, err)
	}
	if d := f.deliverOnce(t, code.DeliverySucceeded); d.EnvironmentID != production.ID {
		t.Fatalf("the first delivery claimed = %+v, want production's", d)
	}
	checkPerformance(t, f.targetPerformance(t, production.ID), code.Performance{SuccessCount: 1})
	checkPerformance(t, f.targetPerformance(t, login.ID), code.Performance{})
	exec(ctx, t, f.pool, "UPDATE deliveries SET state = 'failed', ended_at = now() WHERE environment_id = $1", login.ID)
	for _, e := range []code.Environment{login, envs[0]} {
		checkPerformance(t, f.targetPerformance(t, e.ID), code.Performance{FailureCount: 1})
	}
	checkPerformance(t, f.targetPerformance(t, production.ID), code.Performance{SuccessCount: 1})
}

// TestPerformanceOverDays checks which of a job's days each of code.PerformanceDays counts, by days in UTC, and that
// it averages how long the successes waited and ran.
func TestPerformanceOverDays(t *testing.T) {
	t.Parallel()
	f := newRunFixture(t)
	ctx, repo := context.Background(), f.website.ID
	f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", jobsFile))
	job := f.claim(t).JobID
	// A day each, this many days before today: a success that waited ten seconds more than the day after it and
	// ran a hundred, and two failures.
	for i, daysBefore := range []int{0, 7, 8, 30, 31, 90, 91} {
		exec(ctx, t, f.pool, `INSERT INTO performance_days (principal_id, day, org_id, repo_id, success_count, failure_count, wait_seconds, run_seconds)
			VALUES ($1, (now() AT TIME ZONE 'UTC')::date - $2::integer, $3, $4, 1, 2, $5, 100)`, job, daysBefore, f.acme.ID, repo, 10*(i+1))
	}
	want := []code.Performance{
		{Days: 7, SuccessCount: 2, FailureCount: 4, Wait: 15 * time.Second, Run: 100 * time.Second},
		{Days: 30, SuccessCount: 4, FailureCount: 8, Wait: 25 * time.Second, Run: 100 * time.Second},
		{Days: 90, SuccessCount: 6, FailureCount: 12, Wait: 35 * time.Second, Run: 100 * time.Second},
	}
	got := f.jobPerformance(t, job)
	if len(got) != len(want) {
		t.Fatalf("JobPerformance() = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("over %d days = %+v, want %+v", want[i].Days, got[i], want[i])
		}
	}
	other := uuid.New()
	spans, err := f.c.JobPerformance(ctx, repo, []uuid.UUID{other})
	if err != nil {
		t.Fatal(err)
	}
	checkPerformance(t, spans[other], code.Performance{})
}

// TestPerformanceMigration checks that migration 00170 counts the runs and deliveries that ended before it as its
// triggers count those that end after it, and that it rolls back.
func TestPerformanceMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newJobsFixture(t)
	schema := newSchema(t, f.pool, migrations.FS, migrations.Go...)
	production, _ := f.pushTwoDeliveries(t)
	repo := f.website.ID
	if _, err := schema.provider.DownTo(ctx, 169); err != nil {
		t.Fatalf("rolling 00170 back = %v", err)
	}
	job := uuid.New()
	exec(ctx, t, f.pool, "INSERT INTO principals (id, kind, display_name, org_id) VALUES ($1, 'job', 'ci/build', $2)", job, f.acme.ID)
	exec(ctx, t, f.pool, "INSERT INTO jobs (principal_id, org_id, repo_id, name) VALUES ($1, $2, $3, 'ci/build')", job, f.acme.ID, repo)
	runs := []struct {
		state            string
		ended, waited    string
		stepsStartedFrom string
	}{
		{state: "succeeded", ended: "1 day", waited: "30 seconds", stepsStartedFrom: "steps_started_at"},
		{state: "succeeded", ended: "2 days", waited: "50 seconds", stepsStartedFrom: "started_at"},
		{state: "failed", ended: "3 days"},
		{state: "cancelled", ended: "3 days"},
		{state: "succeeded", ended: "100 days", waited: "30 seconds", stepsStartedFrom: "steps_started_at"},
	}
	for i, r := range runs {
		exec(ctx, t, f.pool, `INSERT INTO job_runs (id, org_id, repo_id, number, job_id, sha, ref, trigger, definition, state, queued_at, ended_at)
			VALUES ($1, $2, $3, $4, $5, $6, 'refs/heads/main', '{}', '{}', $7, now() - $8::interval - interval '10 minutes', now() - $8::interval)`,
			v7(), f.acme.ID, repo, 100+i, job, shaA, r.state, r.ended)
		if r.stepsStartedFrom != "" {
			exec(ctx, t, f.pool, "UPDATE job_runs SET "+r.stepsStartedFrom+" = queued_at + $3::interval WHERE repo_id = $1 AND number = $2", repo, 100+i, r.waited)
		}
	}
	exec(ctx, t, f.pool, "UPDATE deliveries SET state = 'succeeded', started_at = queued_at + interval '20 seconds', ended_at = queued_at + interval '50 seconds' WHERE environment_id = $1",
		production.ID)
	if err := schema.Migrate(ctx); err != nil {
		t.Fatalf("migrating up = %v", err)
	}
	// Two succeeded within the days it reads: one waited 30 seconds and one 50, and each ran the rest of ten minutes.
	checkPerformance(t, f.jobPerformance(t, job), code.Performance{SuccessCount: 2, FailureCount: 1, Wait: 40 * time.Second, Run: 9*time.Minute + 20*time.Second})
	checkPerformance(t, f.targetPerformance(t, production.ID), code.Performance{SuccessCount: 1, Wait: 20 * time.Second, Run: 30 * time.Second})
}
