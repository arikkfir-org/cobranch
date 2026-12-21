package postgres

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/runner"
)

// artifactLimitsFixture is a run of Acme's and one of Globex's, another organization.
type artifactLimitsFixture struct {
	*runFixture
	acme, globex runner.Run
}

func newArtifactLimitsFixture(t *testing.T) *artifactLimitsFixture {
	t.Helper()
	f := &artifactLimitsFixture{runFixture: newRunFixture(t)}
	ctx := context.Background()
	globex := newOrganization("globex")
	site := repos.Repository{ID: uuid.New(), OrgID: globex.ID, Slug: "site", Name: "x", ObjectFormat: "sha1", CreatedBy: f.olivia, CreatedAt: now}
	if err := f.s.Create(ctx, f.olivia, globex, 0); err != nil {
		t.Fatal(err)
	}
	if err := f.repoFixture.r.Create(ctx, f.olivia, site, 0); err != nil {
		t.Fatal(err)
	}
	for i, repo := range []uuid.UUID{f.website.ID, site.ID} {
		f.push(t, pushOf(repo, f.olivia, fmt.Sprintf("pack-%d", i), []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
			commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", jobsFile))
	}
	for range 2 {
		if run := f.claim(t); run.OrgID == globex.ID {
			f.globex = run
		} else {
			f.acme = run
		}
	}
	return f
}

// A registration is weighed against its organization's limit and the installation's, with what every run registered
// and didn't lose since: one refused registers nothing.
func TestRegisterRunArtifactWithinLimits(t *testing.T) {
	t.Parallel()
	f := newArtifactLimitsFixture(t)
	ctx := context.Background()
	steps := []struct {
		name   string
		globex bool
		forget string
		a      code.RunArtifact
		l      limits.Limits
		want   *limits.ExceededError
	}{
		{name: "unlimited by default", a: code.RunArtifact{Name: "image", Size: 50}},
		{name: "under the organization's", a: code.RunArtifact{Name: "report", Size: 30}, l: limits.Limits{RunArtifactsPerOrganization: 100}},
		{name: "at the organization's", a: code.RunArtifact{Name: "cache", Size: 20}, l: limits.Limits{RunArtifactsPerOrganization: 100}},
		{name: "over the organization's", a: code.RunArtifact{Name: "extra", Size: 1}, l: limits.Limits{RunArtifactsPerOrganization: 100},
			want: &limits.ExceededError{Kind: limits.KindRunArtifacts, Limit: 100, Used: 100, Adding: 1}},
		{name: "again, smaller, in place of itself", a: code.RunArtifact{Name: "cache", Size: 10}, l: limits.Limits{RunArtifactsPerOrganization: 100}},
		{name: "another organization's own room", globex: true, a: code.RunArtifact{Name: "image", Size: 100}, l: limits.Limits{RunArtifactsPerOrganization: 100}},
		{name: "at the installation's", a: code.RunArtifact{Name: "extra", Size: 10}, l: limits.Limits{RunArtifactsTotal: 200}},
		{name: "over the installation's, which counts every organization's", globex: true, a: code.RunArtifact{Name: "report", Size: 1},
			l: limits.Limits{RunArtifactsTotal: 200}, want: &limits.ExceededError{Kind: limits.KindRunArtifactsTotal, Limit: 200, Used: 200, Adding: 1}},
		{name: "over both names the organization's", a: code.RunArtifact{Name: "more", Size: 5}, l: limits.Limits{RunArtifactsPerOrganization: 100, RunArtifactsTotal: 200},
			want: &limits.ExceededError{Kind: limits.KindRunArtifacts, Limit: 100, Used: 100, Adding: 5}},
		{name: "one that expired made room", forget: "image", a: code.RunArtifact{Name: "more", Size: 50},
			l: limits.Limits{RunArtifactsPerOrganization: 100, RunArtifactsTotal: 200}},
	}
	for _, step := range steps {
		run := f.acme
		if step.globex {
			run = f.globex
		}
		if step.forget != "" {
			// As maintenance forgets an expired artifact.
			if err := f.r.SettleArtifact(ctx, run.ID, step.forget, false); err != nil {
				t.Fatal(err)
			}
		}
		err := f.c.RegisterRunArtifact(ctx, run.OrgID, run.ID, step.a, step.l)
		if got := exceeded(err); (err == nil) != (step.want == nil) || step.want != nil && (got == nil || *got != *step.want) {
			t.Fatalf("%s: RegisterRunArtifact() = %v, want %v", step.name, err, step.want)
		}
	}
	for org, want := range map[uuid.UUID]int64{f.acme.OrgID: 100, f.globex.OrgID: 100} {
		if usage, _, err := NewRepoStore(f.pool).Usage(ctx, org, nil); err != nil || usage.RunArtifacts != want {
			t.Errorf("Usage() = %+v, %v, want %d bytes of run artifacts", usage, err, want)
		}
	}
}

// Registrations at once can't both fit on one sum: of eight archives of 30 bytes, a limit of 100 admits three.
func TestRegisterRunArtifactRacing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		l    limits.Limits
	}{
		{name: "the organization's limit", l: limits.Limits{RunArtifactsPerOrganization: 100}},
		{name: "the installation's limit", l: limits.Limits{RunArtifactsTotal: 100}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newArtifactLimitsFixture(t)
			ctx := context.Background()
			errs := make([]error, 8)
			var wg sync.WaitGroup
			for i := range errs {
				wg.Go(func() {
					run := []runner.Run{f.acme, f.globex}[i%2]
					if tt.l.RunArtifactsPerOrganization > 0 {
						run = f.acme
					}
					errs[i] = f.c.RegisterRunArtifact(ctx, run.OrgID, run.ID, code.RunArtifact{Name: fmt.Sprintf("a%d", i), Size: 30}, tt.l)
				})
			}
			wg.Wait()
			var registeredCount int
			for _, err := range errs {
				switch {
				case err == nil:
					registeredCount++
				case exceeded(err) == nil:
					t.Fatal(err)
				}
			}
			if n := count(t, f.pool, "SELECT count(*) FROM run_artifacts"); registeredCount != 3 || n != 3 {
				t.Errorf("%d registrations passed and %d are recorded, want 3", registeredCount, n)
			}
		})
	}
}

// TestRunArtifactsNotify checks that an artifact registered or forgotten names its run's organization, whose usage it
// changes: the table has no organization of its own.
func TestRunArtifactsNotify(t *testing.T) {
	t.Parallel()
	f := newArtifactLimitsFixture(t)
	// The steps share the artifact: the first registers it, the second forgets it.
	for _, step := range []struct {
		name string
		sql  string
	}{
		{"an artifact registered", "INSERT INTO run_artifacts (run_id, name, size_bytes) VALUES ($1, 'image', 1)"},
		{"an artifact forgotten", "DELETE FROM run_artifacts WHERE run_id = $1"},
	} {
		t.Run(step.name, func(t *testing.T) {
			hearNotified(t, f.repoFixture, step.sql, []any{f.globex.ID}, f.globex.OrgID)
		})
	}
}
