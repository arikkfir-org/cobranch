package postgres

import (
	"context"
	"errors"
	"maps"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/repos"
)

// branchNumbers is the number of each of the repository's branches by its ID, 0 for one without a number.
func branchNumbers(ctx context.Context, t *testing.T, pool *pgxpool.Pool, repo uuid.UUID) map[uuid.UUID]int {
	t.Helper()
	rows, err := pool.Query(ctx, "SELECT id, coalesce(number, 0) FROM branches WHERE repo_id = $1", repo)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[uuid.UUID]int{}
	for rows.Next() {
		var id uuid.UUID
		var number int
		if err := rows.Scan(&id, &number); err != nil {
			t.Fatal(err)
		}
		out[id] = number
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestBranchNumbersMigrationBackfills checks that migration 00159 numbers each repository's branches, live and
// archived, from 1 in the order they were created, but no live hidden one, and that the next branch takes the number
// after the last.
func TestBranchNumbersMigrationBackfills(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testDatabase(t)
	if err := newSchema(t, pool, migrationsBefore(t, "00159")).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	reposBySlug := insertRepositories(ctx, t, pool, map[string][]string{"website": {"website"}, "handbook": {"handbook"}})
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	insert := func(repo uuid.UUID, name string, hours int, archived bool) uuid.UUID {
		t.Helper()
		id := uuid.New()
		exec(ctx, t, pool, `INSERT INTO branches (id, org_id, repo_id, name, head, created_at, updated_at, archived_at, archive_cause)
			SELECT $1, org_id, id, $3, $4, $5, $5, CASE WHEN $6 THEN $5::timestamptz END, CASE WHEN $6 THEN 'push' END FROM repositories WHERE id = $2`,
			id, repo, name, shaA, at.Add(time.Duration(hours)*time.Hour), archived)
		return id
	}
	website, handbook := reposBySlug["website"], reposBySlug["handbook"]
	// Inserted out of the order they were created in, which the numbers follow.
	want := map[uuid.UUID]int{
		insert(website, "fix", 3, false):                  3,
		insert(website, "main", 1, false):                 1,
		insert(website, "cobranch/merge-queue", 2, false): 0,
		insert(website, "fix", 2, true):                   2,
	}
	wantHandbook := map[uuid.UUID]int{insert(handbook, "main", 5, false): 1}
	if err := newSchema(t, pool, migrations.FS, migrations.Go...).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	want[insert(website, "next", 0, false)] = 4
	want[insert(website, "cobranch/another", 0, false)] = 0
	if got := branchNumbers(ctx, t, pool, website); !maps.Equal(got, want) {
		t.Errorf("website's numbers = %v, want %v", got, want)
	}
	if got := branchNumbers(ctx, t, pool, handbook); !maps.Equal(got, wantHandbook) {
		t.Errorf("handbook's numbers = %v, want %v", got, wantHandbook)
	}
}

// TestBranchKeepsItsNumber checks that a branch keeps its number once archived and restored under another name, that
// one pushed again under an archived one's name is another, with the next number, that a number is never reused once
// its branch is deleted for good, and that a number finds its branch, live or archived.
func TestBranchKeepsItsNumber(t *testing.T) {
	t.Parallel()
	f := newGitFixture(t)
	ctx, store := context.Background(), NewCodeStore(f.pool)
	archived := f.archivedFeature(t)
	olivia := person("Olivia", "olivia@example.com")
	record := func(p git.Push) {
		t.Helper()
		if err := f.g.Record(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	find := func(number int, want code.NumberedBranch, wantErr error) {
		t.Helper()
		got, err := store.NumberedBranch(ctx, f.website.ID, number)
		if want.ID == uuid.Nil {
			got.ID = uuid.Nil
		}
		if !errors.Is(err, wantErr) || got != want {
			t.Errorf("NumberedBranch(%d) = %+v, %v; want %+v, %v", number, got, err, want, wantErr)
		}
	}
	find(1, code.NumberedBranch{Number: 1, Name: "main"}, nil)
	find(2, code.NumberedBranch{Number: 2, ID: archived, Name: "feature", Archived: true}, nil)

	record(pushOf(f.website.ID, f.olivia, "pack-3", []git.RefUpdate{{Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaC}}, commit(shaC, olivia, shaA)))
	find(3, code.NumberedBranch{Number: 3, Name: "feature"}, nil)
	restore := pushOf(f.website.ID, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/feature-again", Old: git.ZeroSHA, New: shaB}})
	restore.RestoredBranchID = archived
	record(restore)
	find(2, code.NumberedBranch{Number: 2, ID: archived, Name: "feature-again"}, nil)
	live, err := store.Branch(ctx, f.website.ID, "feature-again")
	if err != nil || live.Number != 2 {
		t.Errorf("Branch(feature-again) = #%d, %v; want #2", live.Number, err)
	}

	exec(ctx, t, f.pool, "DELETE FROM branches WHERE repo_id = $1 AND number = 3", f.website.ID)
	record(pushOf(f.website.ID, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/later", Old: git.ZeroSHA, New: shaA}}))
	find(3, code.NumberedBranch{}, repos.ErrNotFound)
	find(4, code.NumberedBranch{Number: 4, Name: "later"}, nil)
	find(0, code.NumberedBranch{}, repos.ErrNotFound)
	find(1-1<<32, code.NumberedBranch{}, repos.ErrNotFound)
	find(math.MaxInt32+1, code.NumberedBranch{}, repos.ErrNotFound)
}

// TestHiddenBranchHasNoNumber checks that a push that creates a hidden branch, such as a merge queue's candidate, takes
// no number, so the branch after it gets the next one.
func TestHiddenBranchHasNoNumber(t *testing.T) {
	t.Parallel()
	f := newGitFixture(t)
	ctx, olivia := context.Background(), person("Olivia", "olivia@example.com")
	if err := f.g.Record(ctx, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA},
		{Name: "refs/heads/cobranch/candidate", Old: git.ZeroSHA, New: shaA}, {Name: "refs/heads/fix", Old: git.ZeroSHA, New: shaA}}, commit(shaA, olivia))); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int{"main": 1, "cobranch/candidate": 0, "fix": 2} {
		var got int
		if err := f.pool.QueryRow(ctx, "SELECT coalesce(number, 0) FROM branches WHERE repo_id = $1 AND name = $2", f.website.ID, name).Scan(&got); err != nil || got != want {
			t.Errorf("%s = #%d, %v; want #%d", name, got, err, want)
		}
	}
}

// TestBranchesCreatedAtOnceTakeDifferentNumbers checks that pushes that create branches at the same time each take a
// number of their own, with none left out.
func TestBranchesCreatedAtOnceTakeDifferentNumbers(t *testing.T) {
	t.Parallel()
	f := newGitFixture(t)
	ctx := context.Background()
	if err := f.g.Record(ctx, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com")))); err != nil {
		t.Fatal(err)
	}
	const count = 8
	var wg sync.WaitGroup
	errs := make([]error, count)
	for i := range count {
		wg.Go(func() {
			errs[i] = f.g.Record(ctx, pushOf(f.website.ID, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/fix-" + strings.Repeat("x", i+1), Old: git.ZeroSHA, New: shaA}}))
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	seen := map[int]bool{}
	for _, number := range branchNumbers(ctx, t, f.pool, f.website.ID) {
		seen[number] = true
	}
	for number := 1; number <= count+1; number++ {
		if !seen[number] {
			t.Errorf("no branch is #%d: %v", number, seen)
		}
	}
}
