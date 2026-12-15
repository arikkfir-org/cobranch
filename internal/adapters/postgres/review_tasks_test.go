package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/reviewers"
)

// reviewAgent records an agent of Acme's called name, which reviews only where a reviewer names it.
func reviewAgent(t *testing.T, f *jobsFixture, name string) agents.Agent {
	t.Helper()
	a := agents.Agent{ID: v7(), OrgID: f.acme.ID, Name: name}
	if err := NewAgentStore(f.pool).CreateAgent(context.Background(), f.olivia, a); err != nil {
		t.Fatal(err)
	}
	return a
}

// orgReviewer makes agent an organization reviewer of Acme's by rules.
func orgReviewer(t *testing.T, f *jobsFixture, agent string, rules reviewers.Rules) {
	t.Helper()
	if _, err := NewReviewerStore(f.pool).Create(context.Background(), f.olivia, f.acme.ID, uuid.New(), reviewerInput(t, agent, rules)); err != nil {
		t.Fatal(err)
	}
}

// reviewTasks lists the repository's review tasks, oldest first, as "#n branch@sha agent state: reason".
func reviewTasks(t *testing.T, f *jobsFixture, repoID uuid.UUID) []string {
	t.Helper()
	rows, err := f.pool.Query(context.Background(), `SELECT t.number, b.name, t.sha, a.name, t.state, t.reason FROM agent_tasks t
		JOIN branches b ON b.id = t.branch_id JOIN agents a ON a.principal_id = t.agent_id WHERE t.repo_id = $1 AND t.kind = 'review' ORDER BY t.number`, repoID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var number int64
		var branch, sha, agent, state, reason string
		if err := rows.Scan(&number, &branch, &sha, &agent, &state, &reason); err != nil {
			t.Fatal(err)
		}
		line := fmt.Sprintf("#%d %s@%s %s %s", number, branch, sha[:1], agent, state)
		if reason != "" {
			line += ": " + reason
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// refs is a push by pusher into repo of updates, bringing commits.
func refs(repo, pusher uuid.UUID, updates []git.RefUpdate, commits ...git.Commit) git.Push {
	pack := ""
	if len(commits) > 0 {
		pack = "pack-" + commits[0].SHA[:1]
	}
	return pushOf(repo, pusher, pack, updates, commits...)
}

// changing is p, saying that branch changes paths against main.
func changing(p git.Push, branch string, paths ...string) git.Push {
	p.Changes = append(p.Changes, git.Change{Branch: branch, Paths: paths})
	return p
}

// reviewStep is a push into the fixture's repository and the review tasks it leaves, after its setup.
type reviewStep struct {
	name   string
	before func()
	push   git.Push
	want   []string
}

// reviewSteps are pushes into the website that queue, supersede, hold, cancel and skip reviews, one after another:
// Critic reviews every branch but skip/* as the organization's reviewer, and main's file adds Docs on docs/* branches'
// changes to docs/**, and Critic there too.
func reviewSteps(t *testing.T, f *jobsFixture) []reviewStep {
	t.Helper()
	repo := f.website.ID
	shaD, shaE, shaF := strings.Repeat("d", 40), strings.Repeat("e", 40), strings.Repeat("f", 40)
	olivia := person("Olivia", "olivia@example.com")
	queued := []string{"#1 feature@c Critic queued"}
	moved := []string{"#1 feature@c Critic cancelled: A newer push to the branch superseded it.", "#2 feature@d Critic queued"}
	outside := append(slices.Clone(moved), "#3 outside@e Critic waiting: "+outsideReason)
	deleted := []string{moved[0], "#2 feature@d Critic cancelled: The branch was archived.", outside[2]}
	again := append(slices.Clone(deleted), "#4 again@d Critic queued")
	joined := append(slices.Clone(again), "#5 docs/new@f Critic queued", "#6 docs/new@f Docs queued")
	outsidePaths := append(slices.Clone(joined), "#7 docs/src@f Critic queued")
	unknown := append(slices.Clone(outsidePaths), "#8 docs/big@f Critic queued", "#9 docs/big@f Docs queued")
	file := "reviewers:\n  - agent: Docs\n    branches: [\"docs/*\"]\n    paths: [\"docs/**\"]\n  - agent: critic\n    branches: [\"docs/*\"]\n"
	settingsPush := refs(repo, f.olivia, []git.RefUpdate{{Name: "refs/heads/main", Old: shaC, New: shaB}}, commit(shaB, olivia, shaA))
	settingsPush.Settings = []git.TipSettings{tip(t, "main", "blob-reviewers", file)}
	branch := func(name, sha string) git.Push {
		return refs(repo, f.olivia, []git.RefUpdate{{Name: "refs/heads/" + name, Old: git.ZeroSHA, New: sha}})
	}
	return []reviewStep{
		{name: "nothing reviews without a reviewer",
			push: refs(repo, f.olivia, []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}, {Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaA}},
				commit(shaA, olivia))},
		{name: "a push to a branch queues the review of its reviewer's agent", want: queued,
			before: func() { orgReviewer(t, f, "critic", reviewers.Rules{Branches: []string{"!skip/*"}}) },
			push:   refs(repo, f.olivia, []git.RefUpdate{{Name: "refs/heads/feature", Old: shaA, New: shaC}}, commit(shaC, olivia, shaA))},
		{name: "main's pushes are never reviewed", want: queued,
			push: refs(repo, f.olivia, []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaC}})},
		{name: "a newer push supersedes the open review", want: moved,
			push: refs(repo, f.max, []git.RefUpdate{{Name: "refs/heads/feature", Old: shaC, New: shaD}}, commit(shaD, olivia, shaC))},
		{name: "an outsider's push waits for a member", want: outside,
			push: refs(repo, f.nia, []git.RefUpdate{{Name: "refs/heads/outside", Old: git.ZeroSHA, New: shaE}}, commit(shaE, olivia, shaC))},
		{name: "deleting the branch cancels its review", want: deleted,
			push: refs(repo, f.olivia, []git.RefUpdate{{Name: "refs/heads/feature", Old: shaD, New: git.ZeroSHA}})},
		{name: "another branch at a reviewed commit gets its own review", want: again, push: branch("again", shaD)},
		{name: "a branch the reviewer leaves out", want: again, push: branch("skip/this", shaD)},
		{name: "main's file that names reviewers queues nothing itself", want: again, push: settingsPush},
		{name: "two reviewers naming one agent give it one task", want: joined,
			push: changing(refs(repo, f.olivia, []git.RefUpdate{{Name: "refs/heads/docs/new", Old: git.ZeroSHA, New: shaF}}, commit(shaF, olivia, shaB)),
				"docs/new", "docs/a.md", "README.md")},
		{name: "a change outside a reviewer's paths", want: outsidePaths, push: changing(branch("docs/src", shaF), "docs/src", "src/main.go")},
		{name: "a change whose paths aren't known", want: unknown, push: changing(branch("docs/big", shaF), "docs/big")},
	}
}

func TestGitStoreQueuesReviews(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	repo := f.website.ID
	reviewAgent(t, f, "Critic")
	reviewAgent(t, f, "Docs")
	for _, step := range reviewSteps(t, f) {
		if step.before != nil {
			step.before()
		}
		f.push(t, step.push, step.push.Settings...)
		if got := reviewTasks(t, f, repo); !slices.Equal(got, step.want) {
			t.Fatalf("%s: reviews = %q, want %q", step.name, got, step.want)
		}
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'task.assigned' AND details->>'kind' = 'review'"); n != 9 {
		t.Errorf("task.assigned events = %d, want 9", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'task.cancelled'"); n != 2 {
		t.Errorf("task.cancelled events = %d, want 2", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM branches WHERE repo_id = $1 AND name = 'docs/new' AND changed_paths = '{docs/a.md,README.md}'", repo); n != 1 {
		t.Errorf("docs/new's changed paths aren't as its push said")
	}
}

func TestCodeStoreRequestReview(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	critic := reviewAgent(t, f, "Critic")
	reviewAgent(t, f, "Docs")
	orgReviewer(t, f, "critic", reviewers.Rules{})
	olivia := person("Olivia", "olivia@example.com")
	f.push(t, refs(repo, f.olivia, []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, olivia)))
	f.push(t, refs(repo, f.nia, []git.RefUpdate{{Name: "refs/heads/outside", Old: git.ZeroSHA, New: shaB}}, commit(shaB, olivia, shaA)))
	got, err := f.c.RequestReview(ctx, f.max, repo, "outside", "CRITIC")
	if err != nil || got.TaskNumber != 2 || got.State != code.ReviewQueued || got.Agent.ID != critic.ID || got.Agent.DisplayName != "Critic" ||
		wrongUsername(t, f.pool, critic.ID, got.Agent.Username) {
		t.Fatalf("RequestReview() = %+v, %v, want task 2 of Critic's, queued", got, err)
	}
	want := []string{"#1 outside@b Critic cancelled: Another review was asked for.", "#2 outside@b Critic queued"}
	if tasks := reviewTasks(t, f, repo); !slices.Equal(tasks, want) {
		t.Errorf("reviews = %q, want %q", tasks, want)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM agent_tasks WHERE number = 1 AND cancelled_by = $1", f.max); n != 1 {
		t.Errorf("tasks cancelled by Max = %d, want 1", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'task.assigned' AND actor_id = $1", f.max); n != 1 {
		t.Errorf("task.assigned events by Max = %d, want 1", n)
	}
	branch, err := f.c.Branch(ctx, repo, "outside")
	if err != nil || len(branch.ReviewTasks) != 1 || branch.ReviewTasks[0] != got {
		t.Errorf("Branch().ReviewTasks = %+v, %v, want [%+v]", branch.ReviewTasks, err, got)
	}
	for _, tt := range []struct {
		name, branch, agent string
		want                error
	}{
		{name: "a branch that isn't", branch: "gone", agent: "Critic", want: repos.ErrNotFound},
		{name: "an agent that isn't", branch: "outside", agent: "nobody", want: code.ErrNoReviewAgent},
		{name: "an agent no reviewer names", branch: "outside", agent: "docs", want: code.ErrReviewOff},
		{name: "main, whose pushes nobody reviews", branch: "main", agent: "Critic", want: code.ErrReviewOff},
	} {
		if _, err := f.c.RequestReview(ctx, f.max, repo, tt.branch, tt.agent); !errors.Is(err, tt.want) {
			t.Errorf("RequestReview() of %s = %v, want %v", tt.name, err, tt.want)
		}
	}
}

func TestCodeStoreRequestReviewUnnamed(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	critic := reviewAgent(t, f, "Critic")
	reviewAgent(t, f, "Docs")
	olivia := person("Olivia", "olivia@example.com")
	f.push(t, refs(repo, f.olivia, []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, olivia)))
	f.push(t, refs(repo, f.olivia, []git.RefUpdate{{Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaB}}, commit(shaB, olivia, shaA)))
	if _, err := f.c.RequestReview(ctx, f.max, repo, "feature", ""); !errors.Is(err, code.ErrReviewOff) {
		t.Errorf("RequestReview() of a head no agent reviews = %v, want %v", err, code.ErrReviewOff)
	}
	orgReviewer(t, f, "critic", reviewers.Rules{})
	orgReviewer(t, f, "Critic", reviewers.Rules{Paths: []string{"docs/**"}})
	got, err := f.c.RequestReview(ctx, f.max, repo, "feature", "")
	if err != nil || got.State != code.ReviewQueued || got.Agent.ID != critic.ID {
		t.Fatalf("RequestReview() of a head that two reviewers of Critic's review = %+v, %v, want a task of Critic's, queued", got, err)
	}
	if _, err := f.c.RequestReview(ctx, f.max, repo, "main", ""); !errors.Is(err, code.ErrReviewOff) {
		t.Errorf("RequestReview() of main = %v, want %v", err, code.ErrReviewOff)
	}
	orgReviewer(t, f, "docs", reviewers.Rules{})
	if _, err := f.c.RequestReview(ctx, f.max, repo, "feature", ""); !errors.Is(err, code.ErrSeveralReviewAgents) {
		t.Errorf("RequestReview() of a head two agents review = %v, want %v", err, code.ErrSeveralReviewAgents)
	}
}
