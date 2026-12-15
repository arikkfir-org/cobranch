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

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/reviewers"
)

// reviewStatus is the branch's status and its review checks: approvals as " count/required", with the state of the
// review task it waits for, and each required reviewer's as " username:state", with its reason.
func reviewStatus(t *testing.T, f *jobsFixture, repoID uuid.UUID, branch string) string {
	t.Helper()
	b, err := f.c.Branch(context.Background(), repoID, branch)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b.Status)
	for _, c := range b.Checks {
		switch c.Kind {
		case code.CheckApprovals:
			out += fmt.Sprintf(" %d/%d", c.Count, c.Required)
			if c.Reviewer != "" {
				out += " " + string(c.Reviewer)
			}
		case code.CheckReviewer:
			out += " " + c.Name + ":" + string(c.Reviewer)
			if c.Reason != "" {
				out += ": " + c.Reason
			}
		}
	}
	return out
}

// reviewing changes the reviews and review tasks of the website's branch feature, which agent reviews.
type reviewing struct {
	f     *jobsFixture
	t     *testing.T
	a     *AgentStore
	agent agents.Agent
}

// newReviewing makes agent an organization reviewer of every branch, required where required says, and has the
// website's main require reviews.
func newReviewing(t *testing.T, f *jobsFixture, agent string, required bool, reviews git.ReviewRequirements) reviewing {
	t.Helper()
	s := reviewing{f: f, t: t, a: NewAgentStore(f.pool), agent: reviewAgent(t, f, agent)}
	grantReviews(t, f, s.agent.ID)
	in := reviewerInput(t, agent, reviewers.Rules{})
	in.Required = required
	if _, err := NewReviewerStore(f.pool).Create(context.Background(), f.olivia, f.acme.ID, uuid.New(), in); err != nil {
		t.Fatal(err)
	}
	s.requires(reviews)
	return s
}

// grantReviews grants the agent Automation at Acme, which reviewers hold to review its repositories.
func grantReviews(t *testing.T, f *jobsFixture, agentID uuid.UUID) {
	t.Helper()
	exec(context.Background(), t, f.pool, "INSERT INTO grants (principal_id, role_id, scope, scope_id, source) VALUES ($1, $2, 'organization', $3, 'grant')",
		agentID, auth.RoleOrgAutomation, f.acme.ID)
}

// requires has main require reviews: created at shaA, then moved on to shaB, with what that says of the branches based
// on it.
func (s reviewing) requires(reviews git.ReviewRequirements, facts ...git.Facts) {
	olivia := person("Olivia", "olivia@example.com")
	p := refs(s.f.website.ID, s.f.olivia, []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, olivia))
	if n := count(s.t, s.f.pool, "SELECT count(*) FROM refs WHERE repo_id = $1 AND name = 'refs/heads/main'", s.f.website.ID); n == 1 {
		p = refs(s.f.website.ID, s.f.olivia, []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}}, commit(shaB, olivia, shaA))
	}
	p.Requirements, p.Facts = []git.Requirements{{Branch: "main", Reviews: &reviews}}, facts
	s.f.push(s.t, p)
}

// push pushes feature from old to head, ahead of main by ahead.
func (s reviewing) push(old, head string, ahead int) func() {
	return func() {
		p := refs(s.f.website.ID, s.f.olivia, []git.RefUpdate{{Name: "refs/heads/feature", Old: old, New: head}},
			commit(head, person("Olivia", "olivia@example.com"), shaA))
		p.Facts = []git.Facts{{Branch: "feature", Ahead: ahead}}
		s.f.push(s.t, p)
	}
}

// request has Olivia ask the agent for another review of feature.
func (s reviewing) request() {
	if _, err := s.f.c.RequestReview(context.Background(), s.f.olivia, s.f.website.ID, "feature", s.agent.Name); err != nil {
		s.t.Fatal(err)
	}
}

// review has the agent review sha.
func (s reviewing) review(sha string, state code.ReviewState) func() {
	return func() {
		if _, err := s.f.c.SubmitReview(context.Background(), s.agent.ID, s.f.website.ID, sha, code.ReviewInput{State: state, Body: "Looked."}); err != nil {
			s.t.Fatal(err)
		}
	}
}

// run starts the agent's queued review task, as the controller does when its first pod starts.
func (s reviewing) run() {
	ctx := context.Background()
	var id uuid.UUID
	if err := s.f.pool.QueryRow(ctx, "SELECT id FROM agent_tasks WHERE state = 'queued' AND agent_id = $1", s.agent.ID).Scan(&id); err != nil {
		s.t.Fatal(err)
	}
	if marked, err := NewTaskPodStore(s.f.pool).MarkRunning(ctx, id); !marked || err != nil {
		s.t.Fatalf("MarkRunning() = %t, %v", marked, err)
	}
}

// running is the agent's running review task.
func (s reviewing) running() uuid.UUID {
	var id uuid.UUID
	if err := s.f.pool.QueryRow(context.Background(), "SELECT id FROM agent_tasks WHERE state = 'running' AND agent_id = $1", s.agent.ID).Scan(&id); err != nil {
		s.t.Fatal(err)
	}
	return id
}

// end has the harness move the running review task as change says.
func (s reviewing) end(change agents.StateChange) func() {
	return func() {
		body, err := json.Marshal(map[string]string{"state": string(change.State)})
		if err != nil {
			s.t.Fatal(err)
		}
		if _, _, err := s.a.Append(context.Background(), s.agent.ID, s.running(), agents.Entry{Seq: 1, Kind: agents.EntryState, Body: body}, &change); err != nil {
			s.t.Fatal(err)
		}
	}
}

// fail has the controller fail the running review task for reason, as it does when its pod fails.
func (s reviewing) fail(reason string) func() {
	return func() {
		if failed, err := NewTaskPodStore(s.f.pool).Fail(context.Background(), s.running(), reason); !failed || err != nil {
			s.t.Fatalf("Fail() = %t, %v", failed, err)
		}
	}
}

// spend has the running review task's model proxy report a call that read input tokens, which reaches its cap.
func (s reviewing) spend(input int64) func() {
	return func() {
		spend, err := s.a.RecordSpend(context.Background(), s.running(), agents.Usage{ID: uuid.New(), Model: "review-1", InputTokens: input})
		if err != nil || !spend.Ended {
			s.t.Fatalf("RecordSpend() = %+v, %v; want the task ended", spend, err)
		}
	}
}

// cancel has Olivia cancel the organization's task.
func (s reviewing) cancel(number int64) func() {
	return func() {
		if _, err := s.a.Cancel(context.Background(), s.f.olivia, s.f.acme.ID, number, agents.AnyVersion); err != nil {
			s.t.Fatal(err)
		}
	}
}

// model puts the agent on a model priced for its cap.
func (s reviewing) model() {
	ctx := context.Background()
	exec(ctx, s.t, s.f.pool, "INSERT INTO model_providers (org_id, provider) VALUES ($1, 'acme-models')", s.f.acme.ID)
	exec(ctx, s.t, s.f.pool, "INSERT INTO models (org_id, provider, model, input_price) VALUES ($1, 'acme-models', 'review-1', 3000000)", s.f.acme.ID)
	exec(ctx, s.t, s.f.pool, "UPDATE agents SET provider = 'acme-models', model = 'review-1', cap = 250000 WHERE principal_id = $1", s.agent.ID)
}

func TestRequiredReviewerStatus(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	s := newReviewing(t, f, "Critic", false, git.ReviewRequirements{Reviewers: []string{"critic"}})
	s.model()
	shaD, failure := strings.Repeat("d", 40), "The model's provider refused the credentials."
	lost, capped := "Its pod was lost.", "It spent $0.30, reaching its cap of $0.25 a task."
	steps := []struct {
		name string
		do   []func()
		want string
	}{
		{name: "its review of a push keeps it Processing", do: []func(){s.push(git.ZeroSHA, shaC, 1)}, want: "processing critic:queued"},
		{name: "its task starts running", do: []func(){s.run}, want: "processing critic:running"},
		{name: "it approves as its task runs", do: []func(){s.review(shaC, code.ReviewApproved)}, want: "processing critic:running"},
		{name: "its task succeeds", do: []func(){s.end(agents.StateChange{State: agents.TaskSucceeded, Summary: "Approved"})}, want: "ready critic:approved"},
		{name: "another review, cancelled, leaves the approval standing", do: []func(){s.request, s.cancel(2)}, want: "ready critic:approved"},
		{name: "it requests changes", do: []func(){s.review(shaC, code.ReviewChangesRequested)}, want: "blocked critic:changes_requested"},
		{name: "a newer push queues its review", do: []func(){s.push(shaC, shaD, 2)}, want: "processing critic:queued"},
		{name: "its review fails", do: []func(){s.run, s.end(agents.StateChange{State: agents.TaskFailed, Reason: failure})},
			want: "blocked critic:failed: " + failure},
		{name: "another review, which the controller fails", do: []func(){s.request, s.run, s.fail(lost)}, want: "blocked critic:failed: " + lost},
		{name: "another review, which reaches its cap", do: []func(){s.request, s.run, s.spend(100_000)}, want: "blocked critic:failed: " + capped},
		{name: "an agent no reviewer names", do: []func(){func() {
			s.requires(git.ReviewRequirements{Reviewers: []string{"scout"}}, git.Facts{Branch: "feature", Ahead: 2})
		}},
			want: "blocked scout:missing"},
	}
	for _, step := range steps {
		for _, do := range step.do {
			do()
		}
		if got := reviewStatus(t, f, f.website.ID, "feature"); got != step.want {
			t.Fatalf("%s: feature = %q, want %q", step.name, got, step.want)
		}
	}
}

// TestRequiredPersonStatus checks that a person main requires by username blocks the branch until they approve its
// head, and that a username nobody holds, or someone who can't approve the head, blocks it too, saying so.
func TestRequiredPersonStatus(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	exec(ctx, t, f.pool, "UPDATE principals SET username = NULL WHERE username IN ('max', 'nia', 'olivia', 'ghost')")
	exec(ctx, t, f.pool, "UPDATE principals SET username = CASE id WHEN $1 THEN 'max' WHEN $2 THEN 'nia' ELSE 'olivia' END WHERE id IN ($1, $2, $3)",
		f.max, f.nia, f.olivia)
	exec(ctx, t, f.pool, "INSERT INTO grants (principal_id, role_id, scope, scope_id, source) VALUES ($1, $2, 'repository', $3, 'grant')",
		f.max, auth.RoleDeveloper, f.website.ID)
	s := reviewing{f: f, t: t}
	s.requires(git.ReviewRequirements{Reviewers: []string{"Max"}})
	by := func(id uuid.UUID, state code.ReviewState) func() {
		return func() {
			if _, err := f.c.SubmitReview(ctx, id, f.website.ID, shaC, code.ReviewInput{State: state, Body: "Looked."}); err != nil {
				t.Fatal(err)
			}
		}
	}
	steps := []struct {
		name string
		do   []func()
		want string
	}{
		{name: "waiting for the person blocks", do: []func(){s.push(git.ZeroSHA, shaC, 1)}, want: "blocked Max:unreviewed"},
		{name: "another's approval isn't theirs", do: []func(){by(f.olivia, code.ReviewApproved)}, want: "blocked Max:unreviewed"},
		{name: "they comment", do: []func(){by(f.max, code.ReviewNeutral)}, want: "blocked Max:not_approved"},
		{name: "they request changes", do: []func(){by(f.max, code.ReviewChangesRequested)}, want: "blocked Max:changes_requested"},
		{name: "they approve", do: []func(){by(f.max, code.ReviewApproved)}, want: "ready Max:approved"},
		{name: "main requires the pusher, someone who may not review, and nobody", do: []func(){func() {
			s.requires(git.ReviewRequirements{Reviewers: []string{"max", "olivia", "nia", "ghost"}}, git.Facts{Branch: "feature", Ahead: 1})
		}},
			want: "blocked max:approved olivia:cannot_approve: wrote or pushed this head nia:cannot_approve: lacks reviews.submit on this repository ghost:missing"},
	}
	for _, step := range steps {
		for _, do := range step.do {
			do()
		}
		if got := reviewStatus(t, f, f.website.ID, "feature"); got != step.want {
			t.Fatalf("%s: feature = %q, want %q", step.name, got, step.want)
		}
	}
}

// TestRestatusNaming checks that a username changing hands works out again the status of the branches that require it,
// the name left behind and the name taken, and leaves the others as they stood.
func TestRestatusNaming(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	exec(ctx, t, f.pool, "UPDATE principals SET username = NULL WHERE username IN ('max', 'maxine', 'ghost')")
	exec(ctx, t, f.pool, "UPDATE principals SET username = 'max' WHERE id = $1", f.max)
	exec(ctx, t, f.pool, "INSERT INTO grants (principal_id, role_id, scope, scope_id, source) VALUES ($1, $2, 'repository', $3, 'grant')",
		f.max, auth.RoleDeveloper, f.website.ID)
	s := reviewing{f: f, t: t}
	s.requires(git.ReviewRequirements{Reviewers: []string{"Max", "Maxine"}})
	s.push(git.ZeroSHA, shaC, 1)()
	if _, err := f.c.SubmitReview(ctx, f.max, f.website.ID, shaC, code.ReviewInput{State: code.ReviewApproved, Body: "Looked."}); err != nil {
		t.Fatal(err)
	}
	restatusNamed := func(usernames ...string) {
		err := f.c.db.Everywhere("a username changes hands").Transact(ctx, "restatus", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
			return restatusNaming(ctx, q, usernames...)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	steps := []struct {
		name string
		do   func()
		want string
	}{
		{name: "before the change", do: func() {}, want: "blocked Max:approved Maxine:missing"},
		{name: "max becomes maxine: another name's change leaves the branch as it stood", do: func() {
			exec(ctx, t, f.pool, "UPDATE principals SET username = 'maxine' WHERE id = $1", f.max)
			restatusNamed("ghost")
		}, want: "blocked Max:approved Maxine:missing"},
		{name: "the name max leaves and the one they take", do: func() { restatusNamed("max", "Maxine") },
			want: "blocked Max:missing Maxine:approved"},
		{name: "max takes their username back", do: func() {
			if _, err := NewAuthStore(f.pool).SetUsername(ctx, f.max, auth.AnyVersion, "max"); err != nil {
				t.Fatal(err)
			}
		}, want: "blocked Max:approved Maxine:missing"},
	}
	for _, step := range steps {
		step.do()
		if got := reviewStatus(t, f, f.website.ID, "feature"); got != step.want {
			t.Fatalf("%s: feature = %q, want %q", step.name, got, step.want)
		}
	}
}

// TestRepositoryAgentUsernames checks that another repository's main, declaring an agent and then dropping it, works
// out again the status of the branches that require the username it takes and then frees.
func TestRepositoryAgentUsernames(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	olivia := person("Olivia", "olivia@example.com")
	s := reviewing{f: f, t: t}
	s.requires(git.ReviewRequirements{Reviewers: []string{"writer"}})
	secretMain := func(old, sha, file string) func() {
		return func() {
			p := refs(f.secret.ID, f.olivia, []git.RefUpdate{{Name: "refs/heads/main", Old: old, New: sha}}, commit(sha, olivia))
			settings := git.TipSettings{Branch: "main"}
			if file != "" {
				settings = tip(t, "main", "blob-"+sha[:1], file)
			}
			f.push(t, p, settings)
		}
	}
	steps := []struct {
		name string
		do   func()
		want string
	}{
		{name: "nobody has the username", do: s.push(git.ZeroSHA, shaC, 1), want: "blocked writer:missing"},
		{name: "secret's main declares writer", do: secretMain(git.ZeroSHA, shaA, "agents:\n  writer:\n    description: Writes\n"),
			want: "blocked writer:cannot_approve: lacks reviews.submit on this repository"},
		{name: "secret's main drops writer, which frees the username", do: secretMain(shaA, shaB, ""), want: "blocked writer:missing"},
	}
	for _, step := range steps {
		step.do()
		if got := reviewStatus(t, f, f.website.ID, "feature"); got != step.want {
			t.Fatalf("%s: feature = %q, want %q", step.name, got, step.want)
		}
	}
}

// TestRepositoryAgentUsernamesLockOrder checks that a push whose agents take a username another repository's branch
// requires holds none of its own repository's locks while it waits for that branch: a transaction that holds the
// branch and then locks the pushed repository's branches, as a push there does, waits for the push instead of
// deadlocking with it.
func TestRepositoryAgentUsernamesLockOrder(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	olivia := person("Olivia", "olivia@example.com")
	s := reviewing{f: f, t: t}
	s.requires(git.ReviewRequirements{Reviewers: []string{"writer"}})
	s.push(git.ZeroSHA, shaC, 1)()
	f.push(t, refs(f.secret.ID, f.olivia, []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, olivia)),
		git.TipSettings{Branch: "main"})

	holder, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }() // a committed transaction has nothing to roll back
	if _, err := holder.Exec(ctx, "SELECT id FROM branches WHERE repo_id = $1 AND name = 'feature' FOR UPDATE", f.website.ID); err != nil {
		t.Fatal(err)
	}
	recorded := make(chan error, 1)
	go func() {
		p := refs(f.secret.ID, f.olivia, []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}}, commit(shaB, olivia, shaA))
		p.Settings = []git.TipSettings{tip(t, "main", "blob-b", "agents:\n  writer:\n    description: Writes\n")}
		recorded <- f.g.Record(ctx, p)
	}()
	waitForLock(t, f.pool, "transactionid", "tuple")
	lockCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := holder.Exec(lockCtx, "SELECT id FROM branches WHERE repo_id = $1 AND archived_at IS NULL ORDER BY id FOR UPDATE", f.secret.ID); err != nil {
		t.Fatalf("locking secret's branches while the push waits for feature: %v", err)
	}
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-recorded:
		if err != nil {
			t.Fatalf("Record() = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Record() still waits once feature is free")
	}
	f.process(t)
	if got, want := reviewStatus(t, f, f.website.ID, "feature"), "blocked writer:cannot_approve: lacks reviews.submit on this repository"; got != want {
		t.Fatalf("feature = %q, want %q", got, want)
	}
}

// TestOtherOrganizationsAgentUsername checks that a username an agent of another organization holds reads as taken
// but unable to approve, without its holder, however the status is worked out (a review here pins the transaction to
// this organization, which reads no other organization's agents), and that the agent's username moving, or the agent
// going, works the status out again here.
func TestOtherOrganizationsAgentUsername(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	globex := orgs.Organization{ID: uuid.New(), Slug: "globex", Name: "Globex", MembershipRoleID: auth.RoleMember, CreatedAt: now}
	if err := f.s.Create(ctx, f.nia, globex, 0); err != nil {
		t.Fatal(err)
	}
	a := NewAgentStore(f.pool)
	writer := agents.Agent{ID: v7(), OrgID: globex.ID, Name: "Writer", Username: "writer"}
	s := reviewing{f: f, t: t}
	s.requires(git.ReviewRequirements{Reviewers: []string{"writer"}})
	changeUsername := func(username string) func() {
		return func() {
			if _, err := a.UpdateAgent(ctx, f.nia, globex.ID, writer.ID, agents.AnyVersion, agents.Change{Username: &username}); err != nil {
				t.Fatal(err)
			}
		}
	}
	const taken = "blocked writer:cannot_approve: lacks reviews.submit on this repository"
	steps := []struct {
		name string
		do   func()
		want string
	}{
		{name: "nobody has the username", do: s.push(git.ZeroSHA, shaC, 1), want: "blocked writer:missing"},
		{name: "Globex's agent takes it", do: func() {
			if err := a.CreateAgent(ctx, f.nia, writer); err != nil {
				t.Fatal(err)
			}
		}, want: taken},
		{name: "a review here works it out in Acme's transaction", do: func() {
			if _, err := f.c.SubmitReview(ctx, f.max, f.website.ID, shaC, code.ReviewInput{State: code.ReviewNeutral, Body: "Looked."}); err != nil {
				t.Fatal(err)
			}
		}, want: taken},
		{name: "the agent changes username", do: changeUsername("scribe"), want: "blocked writer:missing"},
		{name: "the agent takes it back", do: changeUsername("writer"), want: taken},
		{name: "the agent goes", do: func() {
			if err := a.DeleteAgent(ctx, f.nia, globex.ID, writer.ID, agents.AnyVersion); err != nil {
				t.Fatal(err)
			}
		}, want: "blocked writer:missing"},
	}
	for _, step := range steps {
		step.do()
		if got := reviewStatus(t, f, f.website.ID, "feature"); got != step.want {
			t.Fatalf("%s: feature = %q, want %q", step.name, got, step.want)
		}
		if holder := reviewerHolder(t, f, f.website.ID, "feature"); holder != "" {
			t.Fatalf("%s: the check names %s, want no holder", step.name, holder)
		}
	}
}

// reviewerHolder is the kind and ID of the principal the branch's first reviewer check names, "" with none.
func reviewerHolder(t *testing.T, f *jobsFixture, repoID uuid.UUID, branch string) string {
	t.Helper()
	b, err := f.c.Branch(context.Background(), repoID, branch)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(b.Checks, func(c code.Check) bool { return c.Kind == code.CheckReviewer })
	if i < 0 || (b.Checks[i].PrincipalID == uuid.Nil && b.Checks[i].ReviewerKind == "") {
		return ""
	}
	return fmt.Sprintf("%s %s", b.Checks[i].ReviewerKind, b.Checks[i].PrincipalID)
}

// TestRequiredOrganizationReviewer checks that an organization's required reviewer is required wherever it reviews,
// that its approval counts toward approvals, and that changes requested by a reviewer nobody requires don't block.
func TestRequiredOrganizationReviewer(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	s := newReviewing(t, f, "Critic", true, git.ReviewRequirements{Approvals: 1})
	helper := reviewing{f: f, t: t, a: s.a, agent: reviewAgent(t, f, "Helper")}
	orgReviewer(t, f, "helper", reviewers.Rules{})
	endTasks := func() {
		exec(context.Background(), t, f.pool, "UPDATE agent_tasks SET state = 'succeeded', ended_at = now() WHERE kind = 'review'")
	}
	steps := []struct {
		name string
		do   []func()
		want string
	}{
		{name: "both reviews keep it Processing", do: []func(){s.push(git.ZeroSHA, shaC, 1)}, want: "processing 0/1 queued critic:queued"},
		{name: "changes requested by a reviewer nobody requires", do: []func(){endTasks, helper.review(shaC, code.ReviewChangesRequested)},
			want: "blocked 0/1 critic:not_approved"},
		{name: "the required reviewer's approval meets both", do: []func(){s.review(shaC, code.ReviewApproved)}, want: "ready 1/1 critic:approved"},
	}
	for _, step := range steps {
		for _, do := range step.do {
			do()
		}
		if got := reviewStatus(t, f, f.website.ID, "feature"); got != step.want {
			t.Fatalf("%s: feature = %q, want %q", step.name, got, step.want)
		}
	}
}

// TestRequiredAgentChanges checks that renaming or deleting a required agent works the branches' statuses out again:
// main's file requires it by its username, which its display name doesn't change, and its deletion takes its open
// review task with it.
func TestRequiredAgentChanges(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	s := newReviewing(t, f, "Critic", false, git.ReviewRequirements{Reviewers: []string{"critic"}})
	s.model()
	rename := func(name string) func() {
		return func() {
			if _, err := s.a.UpdateAgent(context.Background(), f.olivia, f.acme.ID, s.agent.ID, agents.AnyVersion, agents.Change{Name: &name}); err != nil {
				t.Fatal(err)
			}
		}
	}
	changeUsername := func(username string) func() {
		return func() {
			if _, err := s.a.UpdateAgent(context.Background(), f.olivia, f.acme.ID, s.agent.ID, agents.AnyVersion, agents.Change{Username: &username}); err != nil {
				t.Fatal(err)
			}
		}
	}
	remove := func() {
		if err := s.a.DeleteAgent(context.Background(), f.olivia, f.acme.ID, s.agent.ID, agents.AnyVersion); err != nil {
			t.Fatal(err)
		}
	}
	steps := []struct {
		name string
		do   []func()
		want string
	}{
		{name: "its approval", do: []func(){s.push(git.ZeroSHA, shaC, 1), s.run, s.review(shaC, code.ReviewApproved),
			s.end(agents.StateChange{State: agents.TaskSucceeded, Summary: "Approved"})}, want: "ready critic:approved"},
		{name: "renamed, its username still names it", do: []func(){rename("Judge")}, want: "ready critic:approved"},
		{name: "its username changes: the requirement names no one", do: []func(){changeUsername("judge")}, want: "blocked critic:missing"},
		{name: "its username back", do: []func(){changeUsername("critic")}, want: "ready critic:approved"},
		{name: "asked for another review", do: []func(){s.request}, want: "processing critic:queued"},
		{name: "deleted with its open review task", do: []func(){remove}, want: "blocked critic:missing"},
		{name: "made again under the username, without a grant to review", do: []func(){func() { reviewAgent(t, f, "Critic") }},
			want: "blocked critic:cannot_approve: lacks reviews.submit on this repository"},
	}
	for _, step := range steps {
		for _, do := range step.do {
			do()
		}
		if got := reviewStatus(t, f, f.website.ID, "feature"); got != step.want {
			t.Fatalf("%s: feature = %q, want %q", step.name, got, step.want)
		}
	}
}

func TestAIRequirementMigration(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	_, err := f.pool.Exec(ctx, `INSERT INTO merge_requirements (repo_id, branch, org_id, annotations, linear_history, requires_ai_review)
		VALUES ($1, 'main', $2, '{}', false, true)`, f.website.ID, f.acme.ID)
	if err == nil || !strings.Contains(err.Error(), "merge_requirements_ai_reviews") {
		t.Errorf("requiring the AI reviewer's approval without reviews = %v, want the check to refuse it", err)
	}
}
