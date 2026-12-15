package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/repos"
)

// jobsFile declares a job on every push, one on tags, and one on pushes to docs/ branches.
const jobsFile = `jobs:
  ci/build:
    on: {push: }
    script: make
  release:
    on: {tag: {tags: ["v*"]}}
    script: make release
  docs:
    on: {push: {branches: [docs/*]}}
    script: make docs
`

// tip is the /cobranch.yaml of content at branch, recorded by blob, as the Git server works it out.
func tip(t *testing.T, branch, blob, content string) git.TipSettings {
	t.Helper()
	settings, err := code.ParseSettings([]byte(content))
	if err != nil {
		return git.TipSettings{Branch: branch, Blob: blob, Error: err.Error()}
	}
	encoded, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	return git.TipSettings{Branch: branch, Blob: blob, Settings: encoded}
}

// jobsFixture is gitFixture with the code store, which reads runs.
type jobsFixture struct {
	*gitFixture
	c *CodeStore
}

func newJobsFixture(t *testing.T) *jobsFixture {
	t.Helper()
	f := &jobsFixture{gitFixture: newGitFixture(t)}
	f.c = NewCodeStore(f.pool)
	return f
}

// push records p, with the settings at its branches' tips, and has the push worker process it.
func (f *jobsFixture) push(t *testing.T, p git.Push, settings ...git.TipSettings) {
	t.Helper()
	p.Settings = settings
	if err := f.g.Record(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	f.process(t)
}

// runs lists the repository's runs, oldest first, as "#n job ref@sha state: reason".
func (f *jobsFixture) runs(t *testing.T, repoID uuid.UUID) []string {
	t.Helper()
	list, err := f.c.Runs(context.Background(), repoID, code.RunsQuery{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range slices.Backward(list) {
		ref := strings.TrimPrefix(strings.TrimPrefix(r.Ref, "refs/heads/"), "refs/")
		line := fmt.Sprintf("#%d %s %s@%s %s", r.Number, r.Job.DisplayName, ref, r.SHA[:1], r.State)
		if r.Reason != "" {
			line += ": " + r.Reason
		}
		out = append(out, line)
	}
	return out
}

// note is the annotation of name on the repository's commit, as "status: summary by principal".
func (f *jobsFixture) note(t *testing.T, repoID uuid.UUID, sha, name string) string {
	t.Helper()
	list, err := f.c.Annotations(context.Background(), repoID, sha)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		if a.Name == name {
			by := "nobody"
			if a.Principal != nil {
				by = a.Principal.DisplayName
			}
			return fmt.Sprintf("%s: %s by %s", a.Status, a.Summary, by)
		}
	}
	return "none"
}

func TestGitStoreQueuesRuns(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	repo := f.website.ID
	shaD, shaE := strings.Repeat("d", 40), strings.Repeat("e", 40)
	settings := func(branch string) git.TipSettings { return tip(t, branch, "blob-1", jobsFile) }
	first := []string{"#1 ci/build main@a queued", "#2 release tags/v1@a queued"}
	second := []string{"#1 ci/build main@a cancelled: superseded by #3", "#2 release tags/v1@a queued", "#3 ci/build main@b queued"}
	third := append(slices.Clone(second), "#4 ci/build feature@c waiting: waits for a member to start it")
	fourth := append(slices.Clone(second), "#4 ci/build feature@c cancelled: superseded by #5", "#5 ci/build docs/new@c queued", "#6 docs docs/new@c queued")
	steps := []struct {
		name     string
		push     git.Push
		settings []git.TipSettings
		want     []string
	}{
		{name: "a member creates main and tags it", want: first,
			push: withPeeled(pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA},
				{Name: "refs/tags/v1", Old: git.ZeroSHA, New: shaC}}, commit(shaA, person("Olivia", "olivia@example.com"))), "refs/tags/v1", shaA),
			settings: []git.TipSettings{settings("main")}},
		{name: "a member moves main on", want: second,
			push:     pushOf(repo, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}}, commit(shaB, person("Olivia", "olivia@example.com"), shaA)),
			settings: []git.TipSettings{settings("main")}},
		{name: "an outsider pushes a branch", want: third,
			push:     pushOf(repo, f.nia, "pack-3", []git.RefUpdate{{Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaC}}, commit(shaC, person("Nia", "nia@example.com"), shaB)),
			settings: []git.TipSettings{settings("feature")}},
		{name: "a member pushes the same commit", want: fourth,
			push:     pushOf(repo, f.max, "", []git.RefUpdate{{Name: "refs/heads/docs/new", Old: git.ZeroSHA, New: shaC}}),
			settings: []git.TipSettings{settings("docs/new")}},
		{name: "a commit with a run already", want: fourth,
			push:     pushOf(repo, f.max, "", []git.RefUpdate{{Name: "refs/heads/again", Old: git.ZeroSHA, New: shaB}}),
			settings: []git.TipSettings{settings("again")}},
		{name: "a branch whose file doesn't parse", want: fourth,
			push:     pushOf(repo, f.max, "pack-4", []git.RefUpdate{{Name: "refs/heads/broken", Old: git.ZeroSHA, New: shaD}}, commit(shaD, person("Max", "max@example.com"), shaB)),
			settings: []git.TipSettings{tip(t, "broken", "blob-2", "jobs: [x]\n")}},
		{name: "a branch without the file", want: fourth,
			push:     pushOf(repo, f.max, "pack-5", []git.RefUpdate{{Name: "refs/heads/bare", Old: git.ZeroSHA, New: shaE}}, commit(shaE, person("Max", "max@example.com"), shaB)),
			settings: []git.TipSettings{{Branch: "bare"}}},
	}
	for _, step := range steps {
		f.push(t, step.push, step.settings...)
		if got := f.runs(t, repo); !slices.Equal(got, step.want) {
			t.Fatalf("%s: runs = %q, want %q", step.name, got, step.want)
		}
	}
	f.checkQueued(t)
}

// checkQueued checks what TestGitStoreQueuesRuns's pushes left beside the runs: the jobs' annotations, their
// principals, and the recorded files.
func (f *jobsFixture) checkQueued(t *testing.T) {
	t.Helper()
	repo, shaD := f.website.ID, strings.Repeat("d", 40)
	for _, check := range []struct{ sha, name, want string }{
		{shaA, "ci/build", "failed: Superseded by #3 by ci/build"},
		{shaA, "release", "pending: Queued by release"},
		{shaB, "ci/build", "pending: Queued by ci/build"},
		{shaC, "ci/build", "pending: Queued by ci/build"},
		{shaD, "ci/build", "none"},
	} {
		if got := f.note(t, repo, check.sha, check.name); got != check.want {
			t.Errorf("annotation %s at %s = %q, want %q", check.name, check.sha[:1], got, check.want)
		}
	}
	if n := count(t, f.pool, "SELECT count(*) FROM principals p JOIN jobs j ON j.principal_id = p.id WHERE p.kind = 'job' AND p.org_id = $1", f.acme.ID); n != 3 {
		t.Errorf("%d job principals, want ci/build, release and docs", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM settings_files WHERE repo_id = $1 AND error <> ''", repo); n != 1 {
		t.Errorf("%d recorded files that don't parse, want broken's", n)
	}
	broken, err := f.c.Branch(context.Background(), repo, "broken")
	if err != nil || !strings.Contains(broken.SettingsError, "line 1") {
		t.Errorf("broken's settings error = %q, %v, want its line", broken.SettingsError, err)
	}
	if main, err := f.c.Branch(context.Background(), repo, "main"); err != nil || main.SettingsError != "" {
		t.Errorf("main's settings error = %q, %v, want none", main.SettingsError, err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM branches WHERE repo_id = $1 AND settings_blob IS NULL AND archived_at IS NULL", repo); n != 1 {
		t.Errorf("%d branches without a file, want bare", n)
	}
}

// withPeeled is p, its tag ref naming commit sha.
func withPeeled(p git.Push, ref, sha string) git.Push {
	p.Peeled = map[string]string{ref: sha}
	return p
}

func TestGitStoreRunsCeiling(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	repo := f.website.ID
	file := "repository:\n  outsidePushes: run\njobs:\n  pusher:\n    on: {push: }\n    script: git push\n    permissions: [repo.push]\n"
	f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, person("Olivia", "olivia@example.com"))),
		tip(t, "main", "blob-1", file))
	f.push(t, pushOf(repo, f.nia, "pack-2", []git.RefUpdate{{Name: "refs/heads/outside", Old: git.ZeroSHA, New: shaB}}, commit(shaB, person("Nia", "nia@example.com"), shaA)),
		tip(t, "outside", "blob-2", strings.ReplaceAll(file, "repo.push", "repo.read")))
	want := []string{"#1 pusher main@a failed: the job lists repo.push, beyond its ceiling, Automation", "#2 pusher outside@b queued"}
	if got := f.runs(t, repo); !slices.Equal(got, want) {
		t.Errorf("runs = %q, want %q", got, want)
	}
	if got := f.note(t, repo, shaA, "pusher"); got != "failed: The job lists repo.push, beyond its ceiling, Automation by pusher" {
		t.Errorf("annotation = %q", got)
	}
}

func TestGitStoreRunsTakenAnnotation(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	repo := f.website.ID
	f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, person("Olivia", "olivia@example.com"))))
	if _, err := f.c.SetAnnotation(context.Background(), f.max, repo, shaA, code.AnnotationInput{Name: "ci/build", Status: code.AnnotationSuccessful}); err != nil {
		t.Fatal(err)
	}
	f.push(t, pushOf(repo, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaA}}), tip(t, "feature", "blob-1", jobsFile))
	runs := f.runs(t, repo)
	if len(runs) != 1 || !strings.HasPrefix(runs[0], "#1 ci/build feature@a failed: another principal, ") || !strings.HasSuffix(runs[0], ", holds annotation ci/build on this commit") {
		t.Errorf("runs = %q, want ci/build failed for Max's annotation", runs)
	}
}

// TestGitStoreQueuesTagRunsOfItsLatestPush processes two pushes that move a tag out of order, as two push workers
// can: the later push's run stands, and the earlier one, whose tag moved on, queues nothing.
func TestGitStoreQueuesTagRunsOfItsLatestPush(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	repo := f.website.ID
	f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, person("Olivia", "olivia@example.com"))),
		tip(t, "main", "blob-1", jobsFile))
	f.push(t, pushOf(repo, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/next", Old: git.ZeroSHA, New: shaB}}, commit(shaB, person("Olivia", "olivia@example.com"), shaA)),
		tip(t, "next", "blob-1", jobsFile))
	tagA, tagB := strings.Repeat("1", 40), strings.Repeat("2", 40)
	earlier := withPeeled(pushOf(repo, f.olivia, "", []git.RefUpdate{{Name: "refs/tags/v2", Old: git.ZeroSHA, New: tagA}}), "refs/tags/v2", shaA)
	later := withPeeled(pushOf(repo, f.olivia, "", []git.RefUpdate{{Name: "refs/tags/v2", Old: tagA, New: tagB}}), "refs/tags/v2", shaB)
	for _, p := range []git.Push{earlier, later} {
		if err := f.g.Record(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}
	execAll(t, f.pool, "UPDATE pushes SET retry_at = now() + interval '1 hour' WHERE id = '"+earlier.ID.String()+"'")
	f.process(t)
	execAll(t, f.pool, "UPDATE pushes SET retry_at = now() WHERE id = '"+earlier.ID.String()+"'")
	if n := f.process(t); n != 1 {
		t.Fatalf("processed %d pushes, want the earlier one", n)
	}
	want := []string{"#1 ci/build main@a queued", "#2 ci/build next@b queued", "#3 release tags/v2@b queued"}
	if got := f.runs(t, repo); !slices.Equal(got, want) {
		t.Errorf("runs = %q, want %q", got, want)
	}
}

// TestGitStoreQueuesNothingForATagThatMovedWhileItWaited has a push worker wait for the repository's runs with a push
// that set a tag, while a later push moves the tag again: once it gets them, it sees the tag moved on and queues
// nothing, and the later push queues the tag's run.
func TestGitStoreQueuesNothingForATagThatMovedWhileItWaited(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, person("Olivia", "olivia@example.com"))),
		tip(t, "main", "blob-1", jobsFile))
	f.push(t, pushOf(repo, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/next", Old: git.ZeroSHA, New: shaB}}, commit(shaB, person("Olivia", "olivia@example.com"), shaA)),
		tip(t, "next", "blob-1", jobsFile))
	tagA, tagB := strings.Repeat("1", 40), strings.Repeat("2", 40)
	if err := f.g.Record(ctx, withPeeled(pushOf(repo, f.olivia, "", []git.RefUpdate{{Name: "refs/tags/v2", Old: git.ZeroSHA, New: tagA}}), "refs/tags/v2", shaA)); err != nil {
		t.Fatal(err)
	}
	gate, err := acquire(t, f.pool).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gate.Exec(ctx, "SELECT last FROM run_numbers WHERE repo_id = $1 FOR UPDATE", repo); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.g.Process(ctx, git.RetryAfter)
		done <- err
	}()
	for i := 0; count(t, f.pool, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
		AND wait_event_type = 'Lock' AND query LIKE '%run_numbers%'`) < 1; i++ {
		if i == 500 {
			t.Fatal("the push worker doesn't wait for the repository's runs")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := f.g.Record(ctx, withPeeled(pushOf(repo, f.olivia, "", []git.RefUpdate{{Name: "refs/tags/v2", Old: tagA, New: tagB}}), "refs/tags/v2", shaB)); err != nil {
		t.Fatal(err)
	}
	if err := gate.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Process() = %v", err)
	}
	want := []string{"#1 ci/build main@a queued", "#2 ci/build next@b queued"}
	if got := f.runs(t, repo); !slices.Equal(got, want) {
		t.Errorf("runs once the overtaken push is processed = %q, want %q", got, want)
	}
	f.process(t)
	want = append(want, "#3 release tags/v2@b queued")
	if got := f.runs(t, repo); !slices.Equal(got, want) {
		t.Errorf("runs = %q, want %q", got, want)
	}
}

// TestGitStoreQueuesRunsOneRepositoryAtATime has two push workers process two pushes of a commit at once, while the
// repository's runs are locked: both wait, and then one run of the job is queued there, not two.
func TestGitStoreQueuesRunsOneRepositoryAtATime(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, person("Olivia", "olivia@example.com"))),
		tip(t, "main", "blob-1", jobsFile))
	for _, p := range []git.Push{
		pushOf(repo, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/one", Old: git.ZeroSHA, New: shaB}}, commit(shaB, person("Olivia", "olivia@example.com"), shaA)),
		pushOf(repo, f.max, "", []git.RefUpdate{{Name: "refs/heads/two", Old: git.ZeroSHA, New: shaB}}),
	} {
		branch := strings.TrimPrefix(p.Updates[0].Name, "refs/heads/")
		p.Settings = []git.TipSettings{tip(t, branch, "blob-1", jobsFile)}
		if err := f.g.Record(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	gate, err := acquire(t, f.pool).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gate.Exec(ctx, "SELECT last FROM run_numbers WHERE repo_id = $1 FOR UPDATE", repo); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := f.g.Process(ctx, git.RetryAfter)
			done <- err
		}()
	}
	for i := 0; count(t, f.pool, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
		AND wait_event_type = 'Lock' AND query LIKE '%run_numbers%'`) < 2; i++ {
		if i == 500 {
			t.Fatal("the push workers don't wait for the repository's runs")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := gate.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatalf("Process() = %v", err)
		}
	}
	if n := count(t, f.pool, "SELECT count(*) FROM job_runs WHERE repo_id = $1 AND sha = $2", repo, shaB); n != 1 {
		t.Errorf("%d runs at the commit both pushes reached, want 1", n)
	}
}

// pushTwoRuns has Olivia push main, queueing run #1 of ci/build, then Nia, an outsider, push feature, whose run #2
// waits for a member.
func (f *jobsFixture) pushTwoRuns(t *testing.T) {
	t.Helper()
	repo := f.website.ID
	f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, person("Olivia", "olivia@example.com"))),
		tip(t, "main", "blob-1", jobsFile))
	f.push(t, pushOf(repo, f.nia, "pack-2", []git.RefUpdate{{Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaB}}, commit(shaB, person("Nia", "nia@example.com"), shaA)),
		tip(t, "feature", "blob-1", jobsFile))
}

func TestCodeStoreStartAndCancelRuns(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	f.pushTwoRuns(t)

	if _, err := f.c.StartRun(ctx, f.olivia, repo, 1); !errors.Is(err, code.ErrRunNotWaiting) {
		t.Errorf("StartRun(a queued run) = %v, want %v", err, code.ErrRunNotWaiting)
	}
	started, err := f.c.StartRun(ctx, f.olivia, repo, 2)
	if err != nil || started.State != jobs.StateQueued || started.StartedBy == nil || started.StartedBy.ID != f.olivia || started.Version != 2 {
		t.Fatalf("StartRun() = %+v, %v; want it queued for Olivia", started, err)
	}
	if got := f.note(t, repo, shaB, "ci/build"); got != "pending: Queued by ci/build" {
		t.Errorf("a started run's annotation = %q", got)
	}
	cancelled, err := f.c.CancelRun(ctx, f.max, repo, 2)
	if err != nil || cancelled.State != jobs.StateCancelled || !strings.HasPrefix(cancelled.Reason, "cancelled by ") || cancelled.EndedAt == nil {
		t.Fatalf("CancelRun() = %+v, %v", cancelled, err)
	}
	if got := f.note(t, repo, shaB, "ci/build"); !strings.HasPrefix(got, "failed: Cancelled by ") {
		t.Errorf("a cancelled run's annotation = %q", got)
	}
	if _, err := f.c.CancelRun(ctx, f.max, repo, 2); !errors.Is(err, code.ErrRunEnded) {
		t.Errorf("CancelRun(again) = %v, want %v", err, code.ErrRunEnded)
	}
	for kind, actor := range map[string]uuid.UUID{"run.started": f.olivia, "run.cancelled": f.max} {
		if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = $1 AND actor_id = $2", kind, actor); n != 1 {
			t.Errorf("%d %s events, want 1", n, kind)
		}
	}
}

func TestCodeStoreReadsRuns(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	f.pushTwoRuns(t)
	for _, number := range []int64{3, 0} {
		if _, err := f.c.CancelRun(ctx, f.max, repo, number); !errors.Is(err, repos.ErrNotFound) {
			t.Errorf("CancelRun(#%d) = %v, want %v", number, err, repos.ErrNotFound)
		}
		if _, err := f.c.Run(ctx, repo, number); !errors.Is(err, repos.ErrNotFound) {
			t.Errorf("Run(#%d) = %v, want %v", number, err, repos.ErrNotFound)
		}
	}
	if _, err := f.c.Run(ctx, f.secret.ID, 1); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("another repository's Run(#1) = %v, want %v", err, repos.ErrNotFound)
	}
	run, err := f.c.Run(ctx, repo, 1)
	if err != nil || run.Trigger.Kind != jobs.EventPush || run.Trigger.ActorID != f.olivia || run.Definition.Script != "make" || run.Job.DisplayName != "ci/build" {
		t.Errorf("Run(#1) = %+v, %v", run, err)
	}
	if run.CausedBy == nil || run.CausedBy.ID != f.olivia || run.CausedBy.DisplayName == "" || run.CausedBy.Kind != "user" ||
		wrongUsername(t, f.pool, f.olivia, run.CausedBy.Username) {
		t.Errorf("Run(#1) caused by %+v, want Olivia, who pushed it", run.CausedBy)
	}
}

func TestCodeStoreFiltersRuns(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	repo := f.website.ID
	f.pushTwoRuns(t) // #1 ci/build on main at a, queued, pushed by Olivia; #2 on feature at b, waiting, pushed by Nia
	tests := []struct {
		name  string
		q     code.RunsQuery
		want  []int64
		count int
	}{
		{name: "every run, newest first", q: code.RunsQuery{}, want: []int64{2, 1}, count: 2},
		{name: "at a commit", q: code.RunsQuery{SHA: shaB}, want: []int64{2}, count: 1},
		{name: "before a run, counted whatever the page", q: code.RunsQuery{Before: 2}, want: []int64{1}, count: 2},
		{name: "of a job", q: code.RunsQuery{Job: "ci/build"}, want: []int64{2, 1}, count: 2},
		{name: "of a job that has none", q: code.RunsQuery{Job: "ci"}, count: 0},
		{name: "on a branch", q: code.RunsQuery{Branch: "feature"}, want: []int64{2}, count: 1},
		{name: "in a state", q: code.RunsQuery{States: []jobs.State{jobs.StateWaiting}}, want: []int64{2}, count: 1},
		{name: "in either of two states", q: code.RunsQuery{States: []jobs.State{jobs.StateQueued, jobs.StateRunning}}, want: []int64{1}, count: 1},
		{name: "a query its branch holds, ignoring case", q: code.RunsQuery{Query: "FEAT"}, want: []int64{2}, count: 1},
		{name: "a query its job's name holds", q: code.RunsQuery{Query: "build"}, want: []int64{2, 1}, count: 2},
		{name: "a query its commit starts with", q: code.RunsQuery{Query: shaA[:7]}, want: []int64{1}, count: 1},
		{name: "a query only the ref's prefix holds", q: code.RunsQuery{Query: "refs/"}, count: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := tt.q
			q.Limit = 10
			list, err := f.c.Runs(t.Context(), repo, q)
			if err != nil {
				t.Fatal(err)
			}
			var got []int64
			for _, r := range list {
				got = append(got, r.Number)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("Runs() = %v, want %v", got, tt.want)
			}
			if n, err := f.c.CountRuns(t.Context(), repo, q); err != nil || n != tt.count {
				t.Errorf("CountRuns() = %d, %v, want %d", n, err, tt.count)
			}
		})
	}
	list, err := f.c.Runs(t.Context(), repo, code.RunsQuery{Limit: 10})
	if err != nil || len(list) != 2 || list[0].CausedBy == nil || list[0].CausedBy.ID != f.nia || list[0].CausedBy.Kind != "user" {
		t.Errorf("Runs() = %+v, %v, want #2 caused by Nia, who pushed it", list, err)
	}
}

func TestJobsMigrationRollsBack(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	f.pushTwoRuns(t) // the jobs' annotations are events with a job as their actor, which keep its ID once it's gone
	if n := count(t, f.pool, "SELECT count(*) FROM events e JOIN principals p ON p.id = e.actor_id WHERE p.kind = 'job'"); n == 0 {
		t.Fatal("no events of a job, want the annotations it set")
	}
	schema := newSchema(t, f.pool, migrations.FS, migrations.Go...)
	if _, err := schema.provider.DownTo(ctx, 20); err != nil {
		t.Fatalf("rolling the jobs' migration back: %v", err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM principals WHERE kind NOT IN ('user', 'anonymous', 'agent', 'automation', 'installation', 'api_key')"); n != 0 {
		t.Errorf("%d job principals left after rolling back", n)
	}
	if _, err := schema.provider.Up(ctx); err != nil {
		t.Fatalf("migrating up again: %v", err)
	}
}
