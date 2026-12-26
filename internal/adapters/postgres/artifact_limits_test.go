package postgres

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/admin"
	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/limits"
)

// A version is weighed against its organization's limit with every version of every artifact there: one refused writes
// nothing.
func TestArtifactStoreLimit(t *testing.T) {
	t.Parallel()
	f := newArtifactFixture(t)
	ctx := context.Background()
	plan := f.create(t, f.olivia, "Plan", artifacts.ReachNone, uuid.Nil) // 7 bytes, "# Plan\n"
	version := func(body string) artifacts.VersionInput {
		return artifacts.VersionInput{ID: v7(), MediaType: artifacts.MediaMarkdown, Body: body}
	}
	steps := []struct {
		name  string
		made  bool // a new artifact, not a version of plan
		body  string
		limit int64
		want  *limits.ExceededError
	}{
		{name: "a version up to the limit", body: "123", limit: 10},
		{name: "a version over it, with the earlier versions", body: "é", limit: 11, want: &limits.ExceededError{Kind: limits.KindArtifacts, Limit: 11, Used: 10, Adding: 2}},
		{name: "an artifact over it", made: true, body: "12", limit: 11, want: &limits.ExceededError{Kind: limits.KindArtifacts, Limit: 11, Used: 10, Adding: 2}},
		{name: "an artifact up to it", made: true, body: "12", limit: 12},
		{name: "a version of another artifact over it", body: "1", limit: 12, want: &limits.ExceededError{Kind: limits.KindArtifacts, Limit: 12, Used: 12, Adding: 1}},
		{name: "no limit", body: "1"},
	}
	for _, step := range steps {
		var err error
		if step.made {
			a := artifacts.Artifact{ID: v7(), OrgID: f.acme.ID, Title: "Note", Kind: artifacts.KindDocument, RepositoryAccess: artifacts.ReachNone, OrganizationAccess: artifacts.ReachNone}
			_, err = f.store.Create(ctx, f.olivia, artifacts.NewArtifact{Artifact: a, First: version(step.body)}, step.limit)
		} else {
			_, err = f.store.AddVersion(ctx, f.olivia, plan.ID, artifacts.AnyVersion, version(step.body), uuid.Nil, step.limit)
		}
		if got := exceeded(err); (err == nil) != (step.want == nil) || step.want != nil && (got == nil || *got != *step.want) {
			t.Fatalf("%s: %v, want %v", step.name, err, step.want)
		}
	}
	if usage, _, err := NewRepoStore(f.pool).Usage(ctx, f.acme.ID, nil); err != nil || usage.Artifacts != 13 {
		t.Errorf("Usage() = %+v, %v, want 13 bytes of artifacts", usage, err)
	}
	if all, err := f.orgs.AllOrganizations(ctx, admin.Page{Limit: 10}); err != nil || len(all) != 1 || all[0].Usage.Artifacts != 13 {
		t.Errorf("AllOrganizations() = %+v, %v, want Acme's 13 bytes of artifacts", all, err)
	}
}

// Versions at once can't both fit on one sum: beside a plan of 7 bytes, a limit of 100 admits three of 30.
func TestArtifactStoreLimitRacing(t *testing.T) {
	t.Parallel()
	f := newArtifactFixture(t)
	ctx := context.Background()
	plan := f.create(t, f.olivia, "Plan", artifacts.ReachNone, uuid.Nil)
	errs := make([]error, 8)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			in := artifacts.VersionInput{ID: v7(), MediaType: artifacts.MediaMarkdown, Body: "123456789012345678901234567890"}
			if i%2 == 0 {
				_, errs[i] = f.store.AddVersion(ctx, f.olivia, plan.ID, artifacts.AnyVersion, in, uuid.Nil, 100)
				return
			}
			a := artifacts.Artifact{ID: v7(), OrgID: f.acme.ID, Title: "Note", Kind: artifacts.KindDocument, RepositoryAccess: artifacts.ReachNone, OrganizationAccess: artifacts.ReachNone}
			_, errs[i] = f.store.Create(ctx, f.olivia, artifacts.NewArtifact{Artifact: a, First: in}, 100)
		})
	}
	wg.Wait()
	var writtenCount int
	for _, err := range errs {
		switch {
		case err == nil:
			writtenCount++
		case exceeded(err) == nil:
			t.Fatal(err)
		}
	}
	if n := count(t, f.pool, "SELECT count(*) FROM artifact_versions"); writtenCount != 3 || n != 4 {
		t.Errorf("%d versions passed and %d are written, want 3 beside the plan's first", writtenCount, n)
	}
}
