package gitserver_test

import (
	"context"
	"strings"
	"testing"

	"cobranch.dev/internal/adapters/postgres"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
)

// requireQueue is a /cobranch.yaml whose main requires ci/build and the merge queue.
const requireQueue = requireAnnotation + "      mergeQueue: true\n"

// queueSetup is a repository whose main requires the merge queue, with feature a commit ahead of where main was, Ready
// and queued by Olivia's auto-merge: the stack, the clone, feature's head and main's tip.
type queueSetup struct {
	s       *stack
	dir     string
	feature string
	main    string
}

// queueFeature sets up a queueSetup. When mainMoves is true, main gets a commit of its own after feature branched, of
// mainFile, so that feature's candidate holds files its head lacks.
func queueFeature(t *testing.T, mainMoves bool, mainFile string) queueSetup {
	t.Helper()
	s := newStack(t)
	dir := clone(t, s.websiteURL(s.base, olivia))
	mustGit(t, dir, "checkout", "-q", "-b", "main")
	commit(t, dir, "README.md", "# Website\n")
	commit(t, dir, "cobranch.yaml", requireQueue)
	mustGit(t, dir, "push", "-q", "origin", "main")
	mustGit(t, dir, "checkout", "-q", "-b", "feature")
	feature := commit(t, dir, "feature.txt", "a feature\n")
	mustGit(t, dir, "push", "-q", "origin", "feature")
	if mainMoves {
		mustGit(t, dir, "checkout", "-q", "main")
		commit(t, dir, mainFile, "main moved on\n")
		mustGit(t, dir, "push", "-q", bypassURL(s), "main")
	}
	s.process()
	main := mainTip(t, s)
	store := postgres.NewCodeStore(s.pool)
	if _, _, err := store.EnableAutoMerge(t.Context(), oliviaHolder, website, "feature", 0, code.MethodMerge); err != nil {
		t.Fatal(err)
	}
	annotate(t, s, feature, code.AnnotationSuccessful) // feature stands Ready, which queues it
	return queueSetup{s: s, dir: dir, feature: feature, main: main}
}

// oliviaHolder is Olivia as she holds an auto-merge.
var oliviaHolder = auth.Principal{ID: olivia, Kind: auth.KindUser, DisplayName: "Olivia"}

// bypassURL is Acme's website with a token of Olivia's that holds repo.bypass.
func bypassURL(s *stack) string {
	return s.url(s.base, s.token(olivia, "repo.read", "repo.push", "repo.bypass"), "acme/website.git")
}

// mainTip reads main's tip in Acme's website.
func mainTip(t *testing.T, s *stack) string {
	t.Helper()
	return query[string](t, s.pool, "SELECT sha FROM refs WHERE repo_id = $1 AND name = 'refs/heads/main'", website)
}

// next takes the merge queue's next step, which must find one, and processes the pushes it made.
func (q queueSetup) next(t *testing.T) {
	t.Helper()
	queuer := code.NewMergeQueuer(postgres.NewCodeStore(q.s.pool), q.s.server(t.TempDir()))
	if claimed, err := queuer.Next(t.Context()); !claimed || err != nil {
		t.Fatalf("Next() = %v, %v; want a step taken", claimed, err)
	}
	q.s.process()
}

// candidate reads candidate #number's commit, outcome and message, and whether its hidden branch is live.
func (q queueSetup) candidate(t *testing.T, number int) (sha, outcome, message string, live bool) {
	t.Helper()
	var ended *string
	if err := q.s.pool.QueryRow(context.Background(), "SELECT sha, outcome, message FROM merge_queue_candidates WHERE repo_id = $1 AND number = $2",
		website, number).Scan(&sha, &ended, &message); err != nil {
		t.Fatalf("reading candidate #%d: %v", number, err)
	}
	if ended != nil {
		outcome = *ended
	}
	live = query[bool](t, q.s.pool, "SELECT EXISTS (SELECT 1 FROM branches WHERE repo_id = $1 AND name = $2)", website,
		git.CandidateBranch(int64(number)))
	return sha, outcome, message, live
}

// TestMergeQueue checks a branch's way through the merge queue: its candidate is built on a hidden branch, which has
// no status, and lands once ci/build passes on it, or is ejected once ci/build fails, leaving main where it was.
func TestMergeQueue(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		status      code.AnnotationStatus
		wantOutcome string
		wantEnded   code.AutoMergeReason
		wantMessage string
	}{
		{name: "lands once ci/build passes", status: code.AnnotationSuccessful, wantOutcome: "landed", wantEnded: code.AutoMergeMerged},
		{name: "ejected once ci/build fails", status: code.AnnotationFailed, wantOutcome: "ejected", wantEnded: code.AutoMergeEjected,
			wantMessage: "ci/build failed on candidate #1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			q := queueFeature(t, true, "news.txt")
			q.next(t) // builds candidate #1
			sha, outcome, _, live := q.candidate(t, 1)
			if outcome != "" || !live || mainTip(t, q.s) != q.main {
				t.Fatalf("candidate #1 = %s, %q, live %v, main moved %v; want open on a live hidden branch", sha, outcome, live, mainTip(t, q.s) != q.main)
			}
			parents := strings.Fields(mustGit(t, q.dir, "ls-remote", bypassURL(q.s), "refs/heads/cobranch/queue/1"))
			if len(parents) == 0 || parents[0] != sha {
				t.Errorf("refs/heads/cobranch/queue/1 = %v, want %s", parents, sha)
			}
			if status := query[*string](t, q.s.pool, "SELECT status FROM branches WHERE repo_id = $1 AND name = 'cobranch/queue/1'", website); status != nil {
				t.Errorf("the hidden branch's status = %s, want none", *status)
			}
			q.next(t) // finds ci/build not yet on it: waits
			if _, outcome, _, _ := q.candidate(t, 1); outcome != "" {
				t.Fatalf("candidate #1 ended %q before ci/build was set on it", outcome)
			}
			annotate(t, q.s, sha, tt.status)
			q.next(t)
			_, outcome, message, live := q.candidate(t, 1)
			landed := mainTip(t, q.s) == sha
			if outcome != tt.wantOutcome || live || landed != (tt.wantOutcome == "landed") || message != tt.wantMessage {
				t.Errorf("candidate #1 = %q (%q), live %v, landed %v; want %q (%q), gone", outcome, message, live, landed, tt.wantOutcome, tt.wantMessage)
			}
			checkQueueEnded(t, q, tt.wantEnded, tt.wantMessage, sha)
		})
	}
}

// checkQueueEnded checks that feature's auto-merge went off for wantEnded, with wantMessage, naming candidate #1 at sha.
func checkQueueEnded(t *testing.T, q queueSetup, wantEnded code.AutoMergeReason, wantMessage, sha string) {
	t.Helper()
	b, err := postgres.NewCodeStore(q.s.pool).Branch(t.Context(), website, "feature")
	if err != nil {
		t.Fatal(err)
	}
	ended := b.AutoMergeEnded
	if b.AutoMerge != nil || ended == nil || ended.Reason != wantEnded || ended.Message != wantMessage || ended.Candidate == nil ||
		ended.Candidate.Number != 1 || ended.Candidate.Commit != sha {
		t.Errorf("feature's auto-merge = %+v, ended %+v; want off, %s, %q, candidate #1 at %s", b.AutoMerge, ended, wantEnded, wantMessage, sha)
	}
	if wantEnded == code.AutoMergeEjected && ended != nil && ended.Annotation != "ci/build" {
		t.Errorf("the ejection names annotation %q, want ci/build", ended.Annotation)
	}
}

// TestMergeQueueSameFiles checks that a branch whose candidate holds the same files as its head lands at once, with no
// hidden branch and no candidate to test.
func TestMergeQueueSameFiles(t *testing.T) {
	t.Parallel()
	q := queueFeature(t, false, "")
	q.next(t)
	if count := query[int](t, q.s.pool, "SELECT count(*) FROM merge_queue_candidates WHERE repo_id = $1", website); count != 0 {
		t.Errorf("%d candidates recorded, want none", count)
	}
	if got := branchMerge(t, q.s, "feature"); got.Status != "merged" || mainTip(t, q.s) == q.main {
		t.Errorf("feature = %+v, main moved %v; want merged", got, mainTip(t, q.s) != q.main)
	}
}

// TestMergeQueueConflict checks that a branch that conflicts with main leaves the queue at once, naming the file, with
// no candidate.
func TestMergeQueueConflict(t *testing.T) {
	t.Parallel()
	q := queueFeature(t, true, "feature.txt")
	q.next(t)
	b, err := postgres.NewCodeStore(q.s.pool).Branch(t.Context(), website, "feature")
	if err != nil {
		t.Fatal(err)
	}
	if b.AutoMerge != nil || b.AutoMergeEnded == nil || b.AutoMergeEnded.Reason != code.AutoMergeEjected ||
		!strings.Contains(b.AutoMergeEnded.Message, "feature.txt") || b.AutoMergeEnded.Candidate != nil {
		t.Errorf("feature's auto-merge = %+v, ended %+v; want ejected, naming feature.txt, with no candidate", b.AutoMerge, b.AutoMergeEnded)
	}
	if mainTip(t, q.s) != q.main {
		t.Error("main moved, want it where it was")
	}
}

// TestMergeQueueDropped checks that a candidate whose base main moved on from is dropped and built again on the new
// main, with the branch keeping its place.
func TestMergeQueueDropped(t *testing.T) {
	t.Parallel()
	q := queueFeature(t, true, "news.txt")
	q.next(t) // builds candidate #1
	mustGit(t, q.dir, "checkout", "-q", "main")
	commit(t, q.dir, "more.txt", "main moved on again\n")
	mustGit(t, q.dir, "push", "-q", bypassURL(q.s), "main")
	q.s.process()
	q.next(t) // drops candidate #1
	if _, outcome, _, live := q.candidate(t, 1); outcome != "dropped" || live {
		t.Fatalf("candidate #1 = %q, live %v; want dropped", outcome, live)
	}
	q.next(t) // builds candidate #2 on the new main
	sha, outcome, _, live := q.candidate(t, 2)
	if outcome != "" || !live {
		t.Fatalf("candidate #2 = %q, live %v; want open", outcome, live)
	}
	base := strings.TrimSpace(mustGit(t, q.dir, "rev-parse", "HEAD"))
	mustGit(t, q.dir, "fetch", "-q", bypassURL(q.s), "refs/heads/cobranch/queue/2")
	if first := strings.TrimSpace(mustGit(t, q.dir, "rev-parse", "FETCH_HEAD^1")); first != base || sha == "" {
		t.Errorf("candidate #2's first parent = %s, want main's new tip %s", first, base)
	}
	b, err := postgres.NewCodeStore(q.s.pool).Branch(t.Context(), website, "feature")
	if err != nil || b.AutoMerge == nil || b.AutoMerge.Queue == nil || b.AutoMerge.Queue.Position != 1 || b.AutoMerge.Queue.Candidate == nil ||
		b.AutoMerge.Queue.Candidate.Number != 2 {
		t.Errorf("feature's auto-merge = %+v (%v); want first in the queue with candidate #2", b.AutoMerge, err)
	}
}

// TestMergeQueueGate checks that only the queue, or a pusher who may bypass it, moves main once it requires the queue.
func TestMergeQueueGate(t *testing.T) {
	t.Parallel()
	q := queueFeature(t, false, "")
	mustGit(t, q.dir, "checkout", "-q", "main")
	commit(t, q.dir, "direct.txt", "straight into main\n")
	out, err := gitCmd(t, q.dir, "push", "origin", "main")
	if err == nil || !strings.Contains(out, "main merges through its merge queue: add your branch to the queue instead") {
		t.Errorf("a push into main = %v\n%s\nwant it refused, naming the merge queue", err, out)
	}
	mustGit(t, q.dir, "push", "-q", bypassURL(q.s), "main")
	broken := query[string](t, q.s.pool, "SELECT details->'broken'->>0 FROM events WHERE kind = 'branch.bypassed' AND subject_id = $1", website)
	if broken != "main merges through its merge queue: add your branch to the queue instead" {
		t.Errorf("event branch.bypassed breaks %q, want the merge queue", broken)
	}
}

// TestMergeQueueRuns checks that a candidate runs the jobs a push of its branch runs, each knowing the candidate, and
// that its runs are cancelled once it is ejected.
func TestMergeQueueRuns(t *testing.T) {
	t.Parallel()
	q := queueFeature(t, true, "news.txt")
	mustGit(t, q.dir, "checkout", "-q", "main")
	commit(t, q.dir, "cobranch.yaml", requireQueue+"jobs:\n  feature-only:\n    on: {push: {branches: [feature]}}\n    script: make\n"+
		"  main-only:\n    on: {push: {branches: [main]}}\n    script: make\n")
	mustGit(t, q.dir, "push", "-q", bypassURL(q.s), "main")
	q.s.process()
	q.next(t) // builds candidate #1, with main's jobs merged in
	jobsRun := query[string](t, q.s.pool, "SELECT coalesce(string_agg(j.name || ' ' || r.state || ' ' || (r.trigger->'candidate'->>'branch'), ', '), '') "+
		"FROM job_runs r JOIN jobs j ON j.principal_id = r.job_id WHERE r.repo_id = $1 AND r.ref = 'refs/heads/cobranch/queue/1'", website)
	if jobsRun != "feature-only queued feature" {
		t.Fatalf("the candidate's runs = %q, want feature-only queued for feature", jobsRun)
	}
	sha, _, _, _ := q.candidate(t, 1)
	annotate(t, q.s, sha, code.AnnotationFailed)
	q.next(t) // ejects it
	if state := query[string](t, q.s.pool, "SELECT state FROM job_runs WHERE repo_id = $1 AND ref = 'refs/heads/cobranch/queue/1'", website); state != "cancelled" {
		t.Errorf("the candidate's run is %s once it was ejected, want cancelled", state)
	}
}
