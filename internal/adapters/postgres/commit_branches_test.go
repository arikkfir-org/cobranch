package postgres

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
)

// TestCodeStoreCommitBranch checks that a push records each commit it brings with the branch it brought it to, which
// the commit keeps once that branch is archived and its name lives again, and once another push brings it again
// (recordSSO); a commit only a tag brought has none.
func TestCodeStoreCommitBranch(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	ctx := context.Background()
	sha := func(c string) string { return strings.Repeat(c, 40) }
	f.recordSSO(t)
	main := &code.CommitBranch{ID: f.branchID(t, "main", false), Name: "main"}
	archived := &code.CommitBranch{ID: f.branchID(t, "add-sso", true), Name: "add-sso", Archived: true}
	live := &code.CommitBranch{ID: f.branchID(t, "add-sso", false), Name: "add-sso"}
	want := map[string]*code.CommitBranch{
		// The first push brought a to main and to old; the default branch comes first.
		shaA: main, f.shaD: main, sha("g"): archived, sha("h"): archived, sha("i"): live, sha("j"): nil,
	}
	shas := make([]string, 0, len(want))
	for s := range want {
		shas = append(shas, s)
	}
	got, err := f.c.CommitsAt(ctx, f.website.ID, shas)
	if err != nil {
		t.Fatal(err)
	}
	for s, branch := range want {
		if c, ok := got[s]; !ok || !sameCommitBranch(c.Branch, branch) {
			t.Errorf("CommitsAt(%s) came with %+v, want %+v", s[:1], got[s].Branch, branch)
		}
	}
	line, err := f.c.FirstParents(ctx, f.website.ID, sha("h"), "", 10)
	if err != nil {
		t.Fatal(err)
	}
	wantLine := []*code.CommitBranch{archived, archived, main, main, main}
	if len(line) != len(wantLine) {
		t.Fatalf("FirstParents(h) = %v, want h, g, d, b, a", names(line))
	}
	for i, c := range line {
		if !sameCommitBranch(c.Branch, wantLine[i]) {
			t.Errorf("FirstParents(h)[%d], %s, came with %+v, want %+v", i, c.SHA[:1], c.Branch, wantLine[i])
		}
	}
}

// recordSSO records, after the fixture's pushes, add-sso bringing g and h onto d, then archived; add-sso again bringing
// i; a tag bringing j; and feature bringing h again, which a push brought before.
func (f *codeFixture) recordSSO(t *testing.T) {
	t.Helper()
	sha := func(c string) string { return strings.Repeat(c, 40) }
	ada := person("Ada Author", "ada@example.com")
	steps := []git.Push{
		pushOf(f.website.ID, f.olivia, "pack-3", []git.RefUpdate{{Name: "refs/heads/add-sso", Old: git.ZeroSHA, New: sha("h")}},
			commit(sha("g"), ada, f.shaD), commit(sha("h"), ada, sha("g"))),
		pushOf(f.website.ID, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/add-sso", Old: sha("h"), New: git.ZeroSHA}}),
		pushOf(f.website.ID, f.olivia, "pack-4", []git.RefUpdate{{Name: "refs/heads/add-sso", Old: git.ZeroSHA, New: sha("i")}},
			commit(sha("i"), ada, f.shaD)),
		pushOf(f.website.ID, f.olivia, "pack-5", []git.RefUpdate{{Name: "refs/tags/v1", Old: git.ZeroSHA, New: sha("j")}},
			commit(sha("j"), ada, f.shaD)),
		pushOf(f.website.ID, f.olivia, "pack-6", []git.RefUpdate{{Name: "refs/heads/feature", Old: shaC, New: sha("h")}},
			commit(sha("g"), ada, f.shaD), commit(sha("h"), ada, sha("g"))),
	}
	for i, p := range steps {
		if err := f.g.Record(context.Background(), p); err != nil {
			t.Fatalf("push %d: %v", i, err)
		}
	}
}

// branchID is the ID of website's branch of name, archived or live.
func (f *codeFixture) branchID(t *testing.T, name string, archived bool) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := f.pool.QueryRow(context.Background(), "SELECT id FROM branches WHERE repo_id = $1 AND name = $2 AND (archived_at IS NOT NULL) = $3",
		f.website.ID, name, archived).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// sameCommitBranch reports whether a and b name the same branch the same way, or are both nil.
func sameCommitBranch(a, b *code.CommitBranch) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// backfillFixture is a repository of the schema before migration 00089, into which it writes pushes, the commits
// they brought and branches, each at a minute after at.
type backfillFixture struct {
	t         *testing.T
	pool      *pgxpool.Pool
	org, repo uuid.UUID
	at        time.Time
}

// refUpdateRow is a ref update as a push's row holds it.
type refUpdateRow struct {
	Name string `json:"name"`
	Old  string `json:"old"`
	New  string `json:"new"`
}

// filledSHA is an object name of c's alone, or ZeroSHA for "".
func filledSHA(c string) string {
	if c == "" {
		return git.ZeroSHA
	}
	return strings.Repeat(c, 40)
}

// push records a push recorded n minutes in that made updates, each a ref, its old and its new commit, and the commits
// it brought, each with its parents.
func (f *backfillFixture) push(n int, updates [][3]string, commits map[string][]string) {
	f.t.Helper()
	ctx := context.Background()
	moved := make([]refUpdateRow, 0, len(updates))
	for _, u := range updates {
		moved = append(moved, refUpdateRow{Name: u[0], Old: filledSHA(u[1]), New: filledSHA(u[2])})
	}
	encoded, err := json.Marshal(moved)
	if err != nil {
		f.t.Fatal(err)
	}
	id, when := uuid.New(), f.at.Add(time.Duration(n)*time.Minute)
	if _, err := f.pool.Exec(ctx, `INSERT INTO pushes (id, org_id, repo_id, transport, ref_updates, received_at, committed_at)
		VALUES ($1, $2, $3, 'https', $4, $5, $5)`, id, f.org, f.repo, encoded, when); err != nil {
		f.t.Fatal(err)
	}
	for c, parents := range commits {
		shas := make([]string, 0, len(parents))
		for _, p := range parents {
			shas = append(shas, filledSHA(p))
		}
		if _, err := f.pool.Exec(ctx, `INSERT INTO commits (repo_id, sha, org_id, tree, parents, message, author_name, author_email,
			authored_at, author_zone, committer_name, committer_email, committed_at, committer_zone, first_push_id)
			VALUES ($1, $2, $3, $4, $5, 'Change', 'Ada', 'ada@example.com', $6, '+0000', 'Ada', 'ada@example.com', $6, '+0000', $7)`,
			f.repo, filledSHA(c), f.org, filledSHA("0"), shas, when, id); err != nil {
			f.t.Fatal(err)
		}
	}
}

// branch writes a branch of name, created a moment after the push recorded created minutes in, as the push's
// transaction writes it, and archived a moment after the one recorded archived minutes in; -1 keeps it live.
func (f *backfillFixture) branch(name string, created, archived int) uuid.UUID {
	f.t.Helper()
	id := uuid.New()
	var archivedAt *time.Time
	var cause *string
	if archived >= 0 {
		archivedAt, cause = new(f.at.Add(time.Duration(archived)*time.Minute+time.Millisecond)), new("push")
	}
	if _, err := f.pool.Exec(context.Background(), `INSERT INTO branches (id, org_id, repo_id, name, head, created_at, updated_at, archived_at, archive_cause)
		VALUES ($1, $2, $3, $4, $5, $6, $6, $7, $8)`, id, f.org, f.repo, name, filledSHA("0"),
		f.at.Add(time.Duration(created)*time.Minute+time.Millisecond), archivedAt, cause); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// TestCommitBranchesMigrationBackfills checks that migration 00089 gives each commit pushed before it the branch its
// first push brought it to: the branch of the move's name that lived when the push was recorded, the default branch
// first among those a push moved together, and none for a commit only a tag brought.
func TestCommitBranchesMigrationBackfills(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testDatabase(t)
	if err := newSchema(t, pool, migrationsBefore(t, "00089")).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	f := &backfillFixture{t: t, pool: pool, repo: insertRepositories(ctx, t, pool, map[string][]string{"website": {"website"}})["website"],
		at: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)}
	if err := pool.QueryRow(ctx, "SELECT org_id FROM repositories WHERE id = $1", f.repo).Scan(&f.org); err != nil {
		t.Fatal(err)
	}
	main, firstSSO, secondSSO, feature := f.branch("main", 0, -1), f.branch("add-sso", 1, 3), f.branch("add-sso", 4, -1), f.branch("feature", 5, -1)
	f.push(0, [][3]string{{"refs/heads/main", "", "a"}}, map[string][]string{"a": nil})
	// add-sso brings b and c onto a, then d, and is archived; add-sso again brings e.
	f.push(1, [][3]string{{"refs/heads/add-sso", "", "c"}}, map[string][]string{"b": {"a"}, "c": {"b"}})
	f.push(2, [][3]string{{"refs/heads/add-sso", "c", "d"}}, map[string][]string{"d": {"c"}})
	f.push(3, [][3]string{{"refs/heads/add-sso", "d", ""}}, nil)
	f.push(4, [][3]string{{"refs/heads/add-sso", "", "e"}}, map[string][]string{"e": {"a"}})
	// feature and main move together: main's f and g, a merge of a and f, came with main; h, on g, with feature. A tag
	// brings i.
	f.push(5, [][3]string{{"refs/heads/feature", "", "h"}, {"refs/heads/main", "a", "g"}, {"refs/tags/v1", "", "i"}},
		map[string][]string{"f": {"a"}, "g": {"a", "f"}, "h": {"g"}, "i": {"a"}})
	if err := newSchema(t, pool, migrations.FS, migrations.Go...).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for c, want := range map[string]*uuid.UUID{
		"a": &main, "b": &firstSSO, "c": &firstSSO, "d": &firstSSO, "e": &secondSSO, "f": &main, "g": &main, "h": &feature, "i": nil,
	} {
		var got *uuid.UUID
		if err := pool.QueryRow(ctx, "SELECT first_branch_id FROM commits WHERE repo_id = $1 AND sha = $2", f.repo, filledSHA(c)).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if (got == nil) != (want == nil) || (got != nil && *got != *want) {
			t.Errorf("commit %s came with %v, want %v", c, got, want)
		}
	}
}
