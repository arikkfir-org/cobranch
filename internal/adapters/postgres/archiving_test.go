package postgres

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
)

// archiveFixture is jobsFixture with branches for every case of the archive policy: in website, merged (merged into
// main at its head), idle, discussed (a message ten days after the push), reviewed (a review of its head twenty days
// after), release (named under branches) and busy (an agent task on it at work); in secret, shipped, merged.
type archiveFixture struct {
	*jobsFixture
	// pushedAt is when the branches were last pushed to, and merge the push that merged merged into main.
	pushedAt time.Time
	merge    git.Push
}

func newArchiveFixture(t *testing.T) *archiveFixture {
	t.Helper()
	f := &archiveFixture{jobsFixture: newJobsFixture(t)}
	ada := person("Ada Author", "ada@example.com")
	sha := func(c string) string { return strings.Repeat(c, 40) }
	main := pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, ada))
	main.Requirements = []git.Requirements{{Branch: "release"}}
	f.push(t, main)
	branches := map[string]string{"merged": "b", "idle": "c", "discussed": "d", "reviewed": "e", "release": "f", "busy": "1"}
	var updates []git.RefUpdate
	var commits []git.Commit
	for name, c := range branches {
		updates = append(updates, git.RefUpdate{Name: "refs/heads/" + name, Old: git.ZeroSHA, New: sha(c)})
		commits = append(commits, commit(sha(c), ada, shaA))
	}
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-2", updates, commits...))
	f.merge = pushOf(f.website.ID, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}})
	f.merge.Brought = []git.Brought{{Branch: git.DefaultBranch, Heads: []git.Head{{Branch: "merged", SHA: shaB}}}}
	f.merge.Requirements = main.Requirements
	f.push(t, f.merge)
	f.push(t, pushOf(f.secret.ID, f.olivia, "pack-3", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA},
		{Name: "refs/heads/shipped", Old: git.ZeroSHA, New: sha("3")}}, commit(shaA, ada), commit(sha("3"), ada, shaA)))
	shipped := pushOf(f.secret.ID, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: sha("3")}})
	shipped.Brought = []git.Brought{{Branch: git.DefaultBranch, Heads: []git.Head{{Branch: "shipped", SHA: sha("3")}}}}
	f.push(t, shipped)
	f.pushedAt = f.updatedAt(t, "idle")
	f.activity(t, sha("e"))
	return f
}

// updatedAt is when website's live branch of name was last pushed to.
func (f *archiveFixture) updatedAt(t *testing.T, name string) time.Time {
	t.Helper()
	var at time.Time
	if err := f.pool.QueryRow(context.Background(), "SELECT updated_at FROM branches WHERE repo_id = $1 AND name = $2 AND archived_at IS NULL",
		f.website.ID, name).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return at
}

// activity writes what keeps website's branches from idling: a message on discussed, a review of reviewed's head,
// an agent task at work on busy and one that ended on idle, which keeps it from nothing.
func (f *archiveFixture) activity(t *testing.T, reviewedHead string) {
	t.Helper()
	ctx := context.Background()
	builder, thread := v7(), v7()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := f.pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO principals (id, kind, display_name, org_id) VALUES ($1, 'agent', 'Builder', $2)", builder, f.acme.ID)
	exec("INSERT INTO agents (principal_id, org_id, name) VALUES ($1, $2, 'Builder')", builder, f.acme.ID)
	exec(`INSERT INTO chat_threads (id, org_id, repo_id, branch_id, created_by, created_at)
		SELECT $1, org_id, repo_id, id, $3, $4 FROM branches WHERE repo_id = $2 AND name = 'discussed'`, thread, f.website.ID, f.olivia, f.pushedAt)
	exec("INSERT INTO chat_messages (id, thread_id, org_id, author_id, body, created_at) VALUES ($1, $2, $3, $4, 'Still on it', $5)",
		v7(), thread, f.acme.ID, f.olivia, f.pushedAt.Add(10*24*time.Hour))
	exec(`INSERT INTO reviews (id, org_id, repo_id, sha, reviewer_id, state, submitted_at) VALUES ($1, $2, $3, $4, $5, 'neutral', $6)`,
		v7(), f.acme.ID, f.website.ID, reviewedHead, f.olivia, f.pushedAt.Add(20*24*time.Hour))
	for number, task := range map[int]string{1: "busy", 2: "idle"} {
		state, ended := "running", (*time.Time)(nil)
		if task == "idle" {
			state, ended = "succeeded", &f.pushedAt
		}
		exec(`INSERT INTO agent_tasks (id, org_id, number, agent_id, title, state, started_at, ended_at, repo_id, branch_id)
			SELECT $1, org_id, $2, $3, 'Build it', $4, $5, $6, repo_id, id FROM branches WHERE repo_id = $7 AND name = $8 AND archived_at IS NULL`,
			v7(), number, builder, state, f.pushedAt, ended, f.website.ID, task)
	}
}

// policy points both repositories' main at a /cobranch.yaml kept as settings JSON, with error when it didn't parse; a
// settings of "" is no file.
func (f *archiveFixture) policy(ctx context.Context, t *testing.T, blob, settings, parseErr string) {
	t.Helper()
	for _, repo := range []uuid.UUID{f.website.ID, f.secret.ID} {
		var kept, at *string
		if settings != "" || parseErr != "" {
			at = &blob
			if settings != "" {
				kept = &settings
			}
			if _, err := f.pool.Exec(ctx, `INSERT INTO settings_files (repo_id, blob, org_id, settings, error) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT DO NOTHING`, repo, blob, f.acme.ID, kept, parseErr); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := f.pool.Exec(ctx, "UPDATE branches SET settings_blob = $2 WHERE repo_id = $1 AND name = 'main' AND archived_at IS NULL", repo, at); err != nil {
			t.Fatal(err)
		}
	}
}

// keptSettings is the settings JSON a store keeps of a /cobranch.yaml of content.
func keptSettings(t *testing.T, content string) string {
	t.Helper()
	s := tip(t, "main", "", content)
	if s.Error != "" {
		t.Fatalf("ParseSettings(%q) = %s", content, s.Error)
	}
	return string(s.Settings)
}

// dueCase is a policy of both repositories' main, kept as settings or failed with parseErr, and the branches due under
// it at a time, by repository.
type dueCase struct {
	name          string
	settings      string
	parseErr      string
	at            time.Time
	perRepository int
	// merging asks MergedDue of the push that merged merged instead.
	merging bool
	want    map[string][]string
}

// dueCases are TestGitStoreDueBranches' policies, in the order it applies them to f.
func dueCases(t *testing.T, f *archiveFixture) []dueCase {
	t.Helper()
	day := 24 * time.Hour
	soon, far := time.Now().Add(time.Minute), f.pushedAt.Add(3650*day)
	return []dueCase{
		{name: "no /cobranch.yaml archives merged branches at once", at: far, perRepository: 5,
			want: map[string][]string{"website": {"merged merged"}, "secret": {"shipped merged"}}},
		{name: "a file kept before Cobranch read the key", settings: "{}", at: far, perRepository: 5,
			want: map[string][]string{"website": {"merged merged"}, "secret": {"shipped merged"}}},
		{name: "a file without the key", settings: keptSettings(t, "branches:\n  release:\n"), at: far, perRepository: 5,
			want: map[string][]string{"website": {"merged merged"}, "secret": {"shipped merged"}}},
		{name: "before the wait for idle ones", settings: keptSettings(t, "archive:\n  inactive: 90d\n"), at: f.pushedAt.Add(89 * day), perRepository: 5,
			want: map[string][]string{"website": {"merged merged"}, "secret": {"shipped merged"}}},
		{name: "past the last push", settings: keptSettings(t, "archive:\n  inactive: 90d\n"), at: f.pushedAt.Add(91 * day), perRepository: 5,
			want: map[string][]string{"website": {"merged merged", "idle inactive"}, "secret": {"shipped merged"}}},
		{name: "past the last message", settings: keptSettings(t, "archive:\n  inactive: 90d\n"), at: f.pushedAt.Add(101 * day), perRepository: 5,
			want: map[string][]string{"website": {"merged merged", "idle inactive", "discussed inactive"}, "secret": {"shipped merged"}}},
		{name: "past the last review of its head", settings: keptSettings(t, "archive:\n  inactive: 90d\n"), at: f.pushedAt.Add(111 * day), perRepository: 5,
			want: map[string][]string{"website": {"merged merged", "idle inactive", "discussed inactive", "reviewed inactive"}, "secret": {"shipped merged"}}},
		{name: "longest due first", settings: keptSettings(t, "archive:\n  merged: 2d\n  inactive: 1d\n"), at: f.pushedAt.Add(30 * day), perRepository: 5,
			want: map[string][]string{"website": {"idle inactive", "merged merged", "discussed inactive", "reviewed inactive"}, "secret": {"shipped merged"}}},
		{name: "at most so many a repository", settings: keptSettings(t, "archive:\n  merged: 2d\n  inactive: 1d\n"), at: f.pushedAt.Add(30 * day), perRepository: 2,
			want: map[string][]string{"website": {"idle inactive", "merged merged"}, "secret": {"shipped merged"}}},
		{name: "a merge only what it merged", settings: keptSettings(t, "archive:\n  inactive: 1d\n"), at: soon, merging: true,
			want: map[string][]string{"website": {"merged merged"}}},
		{name: "a merge under a wait for merged ones", settings: keptSettings(t, "archive:\n  merged: 12h\n"), at: soon, merging: true, want: map[string][]string{}},
		{name: "merged ones never", settings: keptSettings(t, "archive:\n  merged: never\n  inactive: 1d\n"), at: far, perRepository: 5,
			want: map[string][]string{"website": {"idle inactive", "discussed inactive", "reviewed inactive"}}},
		{name: "a file that doesn't parse", parseErr: "line 2: archive.merged must be a whole number of days or hours", at: far, perRepository: 5,
			want: map[string][]string{}},
	}
}

// TestGitStoreDueBranches checks which branches each policy names, and when: merged ones after their merge, the others
// after their last push, message or review, longest due first, at most so many a repository, never main, a protected
// branch or one at work, and none of a repository whose file doesn't parse or of an organization being deleted.
func TestGitStoreDueBranches(t *testing.T) {
	t.Parallel()
	f := newArchiveFixture(t)
	ctx := context.Background()
	for i, tt := range dueCases(t, f) {
		t.Run(tt.name, func(t *testing.T) {
			f.policy(ctx, t, "blob-"+string(rune('a'+i)), tt.settings, tt.parseErr)
			var due []git.DueBranch
			var err error
			if tt.merging {
				due, err = f.g.MergedDue(ctx, f.merge.ID, tt.at)
			} else {
				due, err = f.g.DueBranches(ctx, tt.at, tt.perRepository)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := f.dueLines(due); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("due = %v, want %v", got, tt.want)
			}
		})
	}
	t.Run("an organization being deleted", func(t *testing.T) {
		f.policy(ctx, t, "blob-deleting", "", "")
		if _, err := f.pool.Exec(ctx, "UPDATE organizations SET deleting_at = now() WHERE id = $1", f.acme.ID); err != nil {
			t.Fatal(err)
		}
		if due, err := f.g.DueBranches(ctx, f.pushedAt.Add(3650*24*time.Hour), 5); err != nil || len(due) != 0 {
			t.Errorf("DueBranches() = %+v, %v, want none", due, err)
		}
	})
}

// dueLines is due by repository, as "branch cause" in order, checking each head is the branch's.
func (f *archiveFixture) dueLines(due []git.DueBranch) map[string][]string {
	slugs := map[uuid.UUID]string{f.website.ID: "website", f.secret.ID: "secret"}
	out := map[string][]string{}
	for _, b := range due {
		line := b.Branch + " " + string(b.Cause)
		if len(b.Head) != 40 {
			line += " at " + b.Head
		}
		out[slugs[b.RepoID]] = append(out[slugs[b.RepoID]], line)
	}
	return out
}

// TestGitServiceArchivesByPolicy checks both roads of the default policy end to end: the push worker archives the branch
// a push merged as it processes the push, and maintenance a branch merged before; each recorded as Cobranch's push
// with cause merged, its event naming Cobranch.
func TestGitServiceArchivesByPolicy(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	ada := person("Ada Author", "ada@example.com")
	f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA},
		{Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaB}, {Name: "refs/heads/stray", Old: git.ZeroSHA, New: shaC}},
		commit(shaA, ada), commit(shaB, ada, shaA), commit(shaC, ada, shaB)))
	svc := git.NewService(f.g).WithArchiving(f.g)

	merge := pushOf(repo, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}})
	merge.Brought = []git.Brought{{Branch: git.DefaultBranch, Heads: []git.Head{{Branch: "feature", SHA: shaB}}}}
	if err := f.g.Record(ctx, merge); err != nil {
		t.Fatal(err)
	}
	processAll(ctx, t, svc)
	checkArchivedByPolicy(t, f, "feature", shaB)
	if n := count(t, f.pool, "SELECT count(*) FROM branches WHERE repo_id = $1 AND name = 'stray' AND archived_at IS NULL", repo); n != 1 {
		t.Errorf("stray is archived too, want it live")
	}

	// A branch merged while no push worker archived what pushes merged waits for maintenance.
	late := pushOf(repo, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/main", Old: shaB, New: shaC}})
	late.Brought = []git.Brought{{Branch: git.DefaultBranch, Heads: []git.Head{{Branch: "stray", SHA: shaC}}}}
	f.push(t, late)
	for _, want := range []git.ArchiveResult{{ArchivedCount: 1}, {}} {
		if got, err := svc.Archive(ctx); err != nil || got != want {
			t.Errorf("Archive() = %+v, %v, want %+v", got, err, want)
		}
	}
	checkArchivedByPolicy(t, f, "stray", shaC)
}

// processAll has svc process pushes until none waits.
func processAll(ctx context.Context, t *testing.T, svc *git.Service) {
	t.Helper()
	for {
		processed, err := svc.Process(ctx)
		if err != nil {
			t.Fatalf("Process() = %v", err)
		}
		if !processed {
			return
		}
	}
}

// TestAutomaticArchivingMigrationDown checks that rolling migration 00090 back reads the policy's archivings as
// requested and keeps Cobranch, whom their events name, and that migrating up again keeps it once.
func TestAutomaticArchivingMigrationDown(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	ada := person("Ada Author", "ada@example.com")
	f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA},
		{Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaB}}, commit(shaA, ada), commit(shaB, ada, shaA)))
	merge := pushOf(repo, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}})
	merge.Brought = []git.Brought{{Branch: git.DefaultBranch, Heads: []git.Head{{Branch: "feature", SHA: shaB}}}}
	if err := f.g.Record(ctx, merge); err != nil {
		t.Fatal(err)
	}
	processAll(ctx, t, git.NewService(f.g).WithArchiving(f.g))
	checkArchivedByPolicy(t, f, "feature", shaB)
	schema := newSchema(t, f.pool, migrations.FS, migrations.Go...)
	if _, err := schema.provider.DownTo(ctx, 89); err != nil {
		t.Fatalf("rolling 00090 back = %v", err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM branches WHERE archived_by = $1 AND archive_cause = 'request'", auth.CobranchID); n != 1 {
		t.Errorf("%d branches Cobranch archived read as requested, want 1", n)
	}
	if err := schema.Migrate(ctx); err != nil {
		t.Fatalf("migrating up again = %v", err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM principals WHERE id = $1 AND kind = 'installation'", auth.CobranchID); n != 1 {
		t.Errorf("%d principals are Cobranch, want 1", n)
	}
}

// checkArchivedByPolicy checks that website's branch of name is archived at head by Cobranch's push, cause merged, its
// event naming Cobranch.
func checkArchivedByPolicy(t *testing.T, f *jobsFixture, name, head string) {
	t.Helper()
	ctx := context.Background()
	var id uuid.UUID
	var by *uuid.UUID
	var cause, at string
	if err := f.pool.QueryRow(ctx, `SELECT id, archived_by, archive_cause, head FROM branches
		WHERE repo_id = $1 AND name = $2 AND archived_at IS NOT NULL`, f.website.ID, name).Scan(&id, &by, &cause, &at); err != nil {
		t.Fatalf("%s isn't archived: %v", name, err)
	}
	if by == nil || *by != auth.CobranchID || cause != "merged" || at != head {
		t.Errorf("%s archived by %v for %q at %s, want by Cobranch for merged at %s", name, by, cause, at, head)
	}
	if n := count(t, f.pool, `SELECT count(*) FROM pushes WHERE repo_id = $1 AND pusher_id = $2 AND transport = 'api'
		AND ref_updates @> jsonb_build_array(jsonb_build_object('name', 'refs/heads/' || $3::text, 'old', $4::text, 'new', $5::text))`,
		f.website.ID, auth.CobranchID, name, head, git.ZeroSHA); n != 1 {
		t.Errorf("%d of Cobranch's pushes remove %s at %s, want 1", n, name, head)
	}
	if n := count(t, f.pool, `SELECT count(*) FROM events WHERE kind = 'branch.archived' AND actor_id = $1
		AND details->>'branchID' = $2::text AND details->>'cause' = 'merged'`, auth.CobranchID, id); n != 1 {
		t.Errorf("%d events say Cobranch archived %s, want 1", n, name)
	}
}

// TestGitStoreRereadsRefusedSettings checks that a /cobranch.yaml recorded as failing takes a later push's parse of it,
// as after an upgrade that knows a key the release before refused, and that one recorded as parsed stays as it was.
func TestGitStoreRereadsRefusedSettings(t *testing.T) {
	t.Parallel()
	const refused = "line 1: archive isn't a key of /cobranch.yaml"
	parsed := keptSettings(t, "archive:\n  merged: never\n")
	for _, tc := range []struct {
		name string
		// first and then are what two pushes recorded of the file: its settings JSON, or "" for its error.
		first, then, want string
	}{
		{name: "refused, then parsed", then: parsed, want: parsed},
		{name: "parsed, then refused", first: parsed, want: parsed},
		{name: "refused twice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newJobsFixture(t)
			ada := person("Ada Author", "ada@example.com")
			recorded := func(settings string) git.TipSettings {
				if settings == "" {
					return git.TipSettings{Branch: "opt-out", Blob: "blob-1", Error: refused}
				}
				return git.TipSettings{Branch: "main", Blob: "blob-1", Settings: []byte(settings)}
			}
			f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA},
				{Name: "refs/heads/opt-out", Old: git.ZeroSHA, New: shaB}}, commit(shaA, ada), commit(shaB, ada, shaA)), recorded(tc.first))
			f.push(t, pushOf(f.website.ID, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}}), recorded(tc.then))
			var settings *string
			var parseErr string
			if err := f.pool.QueryRow(context.Background(), "SELECT settings::text, error FROM settings_files WHERE repo_id = $1 AND blob = 'blob-1'",
				f.website.ID).Scan(&settings, &parseErr); err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if settings != nil || parseErr != refused {
					t.Errorf("the file reads %v, %q, want refused", settings, parseErr)
				}
				return
			}
			if settings == nil || parseErr != "" || !sameJSON(t, *settings, tc.want) {
				t.Errorf("the file reads %v, %q, want %s", settings, parseErr, tc.want)
			}
		})
	}
}

// sameJSON reports whether a and b are the same JSON value.
func sameJSON(t *testing.T, a, b string) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal([]byte(a), &x); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(b), &y); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(x, y)
}

// TestCodeStoreArchivePolicy checks the policy a repository's main gives: the default without a file or its key, the
// file's waits, and none while the file doesn't parse or without a main.
func TestCodeStoreArchivePolicy(t *testing.T) {
	t.Parallel()
	f := &archiveFixture{jobsFixture: newJobsFixture(t)}
	ctx := context.Background()
	ada := person("Ada Author", "ada@example.com")
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, ada)))
	week, day := int64(7*24*60*60), int64(24*60*60)
	atOnce := int64(0)
	for i, tc := range []struct {
		name, settings, parseErr string
		want                     *code.ArchivePolicy
	}{
		{name: "no file", want: &code.ArchivePolicy{MergedAfterSeconds: &atOnce}},
		{name: "a file kept before Cobranch read the key", settings: "{}", want: &code.ArchivePolicy{MergedAfterSeconds: &atOnce}},
		{name: "a file without the key", settings: keptSettings(t, "branches:\n  release:\n"), want: &code.ArchivePolicy{MergedAfterSeconds: &atOnce}},
		{name: "a file's waits", settings: keptSettings(t, "archive:\n  merged: 7d\n  inactive: 24h\n"),
			want: &code.ArchivePolicy{MergedAfterSeconds: &week, InactiveAfterSeconds: &day}},
		{name: "never", settings: keptSettings(t, "archive:\n  merged: never\n"), want: &code.ArchivePolicy{}},
		{name: "a file that doesn't parse", parseErr: "line 2: archive.merged must be a whole number of days or hours"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.policy(ctx, t, "blob-"+string(rune('a'+i)), tc.settings, tc.parseErr)
			got, err := f.c.ArchivePolicy(ctx, f.website.ID)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ArchivePolicy() = %+v, %v, want %+v", got, err, tc.want)
			}
		})
	}
	t.Run("no main", func(t *testing.T) {
		if got, err := f.c.ArchivePolicy(ctx, f.secret.ID); err != nil || got != nil {
			t.Errorf("ArchivePolicy() = %+v, %v, want none", got, err)
		}
	})
}
