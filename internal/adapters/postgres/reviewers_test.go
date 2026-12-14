package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/reviewers"
)

// reviewerInput is a reviewer of agent, as the domain validates it.
func reviewerInput(t *testing.T, agent string, rules reviewers.Rules) reviewers.Input {
	t.Helper()
	in, err := reviewers.Validate(reviewers.LevelOrganization, reviewers.Input{Agent: agent, Rules: rules})
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func TestReviewerStoreWrites(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t)
	store, ctx := NewReviewerStore(f.pool), context.Background()
	security := f.created(t, "Security")
	created, err := store.Create(ctx, f.olivia, f.acme.ID, uuid.New(), reviewerInput(t, "SECURITY", reviewers.Rules{Repositories: []string{"!secret"},
		Instructions: "Flag wide grants."}))
	if err != nil || created.Agent.ID != security.ID || created.Agent.DisplayName != "Security" ||
		wrongUsername(t, f.pool, security.ID, created.Agent.Username) || created.Version != 1 || created.CreatedBy != f.olivia ||
		!slices.Equal(created.Repositories, []string{"!secret"}) || !slices.Equal(created.Branches, []string{"**"}) || len(created.Include) != 0 ||
		created.MaxDiffLines != reviewers.DefaultMaxDiffLines || created.Instructions != "Flag wide grants." {
		t.Fatalf("Create() = %+v, %v", created, err)
	}
	if _, err := store.Create(ctx, f.olivia, f.acme.ID, uuid.New(), reviewerInput(t, "nobody", reviewers.Rules{})); !errors.Is(err, reviewers.ErrNoSuchAgent) {
		t.Errorf("Create() of no agent = %v, want %v", err, reviewers.ErrNoSuchAgent)
	}
	if list, err := store.List(ctx, f.acme.ID); err != nil || len(list) != 1 || list[0].ID != created.ID {
		t.Errorf("List() = %+v, %v", list, err)
	}
	if _, err := store.Get(ctx, uuid.New(), created.ID); !errors.Is(err, reviewers.ErrNotFound) {
		t.Errorf("Get() in another organization = %v, want %v", err, reviewers.ErrNotFound)
	}
	in := reviewerInput(t, "scout", reviewers.Rules{Paths: []string{"terraform/**"}, Include: []string{"SECURITY.md"}, MaxDiffLines: 300})
	in.Required = true
	changed, err := store.Update(ctx, f.max, f.acme.ID, created.ID, 1, in)
	if err != nil || changed.Agent.ID != f.scout.ID || !changed.Required || changed.Version != 2 || changed.UpdatedBy != f.max || changed.MaxDiffLines != 300 ||
		!slices.Equal(changed.Include, []string{"SECURITY.md"}) || !slices.Equal(changed.Repositories, []string{"**"}) {
		t.Fatalf("Update() = %+v, %v", changed, err)
	}
	if _, err := store.Update(ctx, f.max, f.acme.ID, created.ID, 1, in); !errors.Is(err, reviewers.ErrChanged) {
		t.Errorf("Update() of an old version = %v, want %v", err, reviewers.ErrChanged)
	}
	if err := store.Delete(ctx, f.max, f.acme.ID, created.ID, 1); !errors.Is(err, reviewers.ErrChanged) {
		t.Errorf("Delete() of an old version = %v, want %v", err, reviewers.ErrChanged)
	}
	if err := store.Delete(ctx, f.max, f.acme.ID, created.ID, reviewers.AnyVersion); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(ctx, f.max, f.acme.ID, created.ID, reviewers.AnyVersion); !errors.Is(err, reviewers.ErrNotFound) {
		t.Errorf("Delete() of a deleted one = %v, want %v", err, reviewers.ErrNotFound)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'org_reviewers'"); n != 3 {
		t.Errorf("audited %d changes, want 3", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind LIKE 'reviewer.%' AND org_id = $1", f.acme.ID); n != 3 {
		t.Errorf("recorded %d events, want 3", n)
	}
}

func TestReviewerStoreReadsRepositories(t *testing.T) {
	t.Parallel()
	f := newAgentFixture(t)
	f.addModels(t)
	store, ctx := NewReviewerStore(f.pool), context.Background()
	security := f.created(t, "security")
	created, err := store.Create(ctx, f.olivia, f.acme.ID, uuid.New(), reviewerInput(t, "security", reviewers.Rules{}))
	if err != nil {
		t.Fatal(err)
	}
	file := agentsFile + "reviewers:\n  - agent: Writer\n    branches: [\"staging-*\"]\n  - agent: security\n  - agent: gone\n"
	if err := f.g.Record(ctx, f.mainTo(t, f.shaD, shaB, file)); err != nil {
		t.Fatal(err)
	}
	slug, declared, err := store.Repository(ctx, f.acme.ID, f.website.ID)
	if err != nil || slug != "website" || len(declared) != 3 || declared[0].Agent != "Writer" || declared[0].Line != 9 ||
		!slices.Equal(declared[0].Branches, []string{"staging-*"}) {
		t.Fatalf("Repository() = %q, %+v, %v", slug, declared, err)
	}
	if _, _, err := store.Repository(ctx, uuid.New(), f.website.ID); !errors.Is(err, reviewers.ErrNotFound) {
		t.Errorf("Repository() of another organization = %v, want %v", err, reviewers.ErrNotFound)
	}
	found, err := store.AgentsNamed(ctx, f.website.ID, []string{"writer", "security", "gone"})
	if err != nil || len(found) != 2 || found["writer"].ID != f.writerID(t) || found["security"].ID != security.ID {
		t.Errorf("AgentsNamed() = %+v, %v", found, err)
	}
	if slugs, err := store.RepositorySlugs(ctx, f.acme.ID, []uuid.UUID{f.website.ID, uuid.New()}); err != nil || !slices.Equal(slugs, []string{"website"}) {
		t.Errorf("RepositorySlugs() = %v, %v", slugs, err)
	}
	if err := f.a.DeleteAgent(ctx, f.olivia, f.acme.ID, security.ID, security.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, f.acme.ID, created.ID); !errors.Is(err, reviewers.ErrNotFound) {
		t.Errorf("Get() of a deleted agent's reviewer = %v, want %v", err, reviewers.ErrNotFound)
	}
}
