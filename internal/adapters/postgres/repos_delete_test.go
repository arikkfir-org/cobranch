package postgres

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// TestRepoStoreDeletes deletes website, as Olivia, while its production holds what main delivered and its preview
// waits for a member: website is gone for everyone at once and its slug free, its schedule tears both environments
// down, and once they're down the purge takes its rows, its jobs' principals and its events, those of an issue that
// name it included, and keeps secret's.
func TestRepoStoreDeletes(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	if err := f.r.Grant(ctx, f.olivia, f.website, f.max, auth.RoleDeveloper); err != nil {
		t.Fatal(err)
	}
	is := NewIssueStore(f.pool)
	var issue issues.Issue
	f.deletingWithEnvironments(t, repoDeletedReason, func() error {
		issue = f.linkedIssue(t, is)
		return f.r.Delete(context.Background(), f.olivia, f.website, time.Now())
	})
	if err := f.r.Delete(ctx, f.olivia, f.website, time.Now()); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("Delete() again = %v, want %v", err, repos.ErrNotFound)
	}
	f.checkRepoDeleting(t)
	jobPrincipals := ids(t, f.pool, "SELECT principal_id FROM jobs WHERE repo_id = $1", f.website.ID)
	if len(jobPrincipals) == 0 {
		t.Fatal("website's jobs have no principals")
	}
	if due, err := f.r.Purgeable(ctx, time.Now().Add(-repos.PurgeWait)); err != nil || len(due) != 0 {
		t.Errorf("Purgeable() = %+v, %v, want none: its environments live", due, err)
	}
	if n, _, err := f.d.Schedule(ctx, time.Hour); n != 2 || err != nil {
		t.Fatalf("Schedule() = %d, %v, want both teardowns", n, err)
	}
	for range 2 {
		f.tearDown(t, false)
	}
	due, err := f.r.Purgeable(ctx, time.Now().Add(-repos.PurgeWait))
	if err != nil || len(due) != 1 || due[0].ID != f.website.ID || due[0].OrgID != f.acme.ID || due[0].LiveEnvironments != 0 {
		t.Fatalf("Purgeable() = %+v, %v, want website, its environments torn down", due, err)
	}
	if purged, err := f.r.Purge(ctx, due[0]); !purged || err != nil {
		t.Fatalf("Purge() = %t, %v", purged, err)
	}
	if purged, err := f.r.Purge(ctx, due[0]); purged || err != nil {
		t.Errorf("Purge() again = %t, %v, want false", purged, err)
	}
	checkRepoPurged(t, f.pool, f.website.ID)
	if n := count(t, f.pool, "SELECT count(*) FROM principals WHERE id = ANY($1)", jobPrincipals); n != 0 {
		t.Errorf("website's jobs' principals after the purge = %d, want none", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE subject_id = $1 OR details ->> 'repo' = $1::text OR details ->> 'repoId' = $1::text",
		f.website.ID); n != 0 {
		t.Errorf("events about website after the purge = %d, want none", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE subject_id = $1", issue.ID); n == 0 {
		t.Error("the issue's own events went with website, want them kept")
	}
	if n := count(t, f.pool, "SELECT count(*) FROM issues WHERE id = $1", issue.ID); n != 0 {
		t.Error("website's issue is left after the purge, want it gone with website")
	}
	if _, err := f.r.ByID(ctx, f.secret.ID); err != nil {
		t.Errorf("ByID(secret) after the purge = %v, want it kept", err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM principals WHERE id = ANY($1)", []uuid.UUID{f.olivia, f.max, f.nia}); n != 3 {
		t.Errorf("people after the purge = %d, want Olivia, Max and Nia", n)
	}
}

// linkedIssue creates an issue of Olivia's and links feature/login to it, by hand, which records an event that names
// website by its ID.
func (f *deliveryFixture) linkedIssue(t *testing.T, is *IssueStore) issues.Issue {
	t.Helper()
	ctx := context.Background()
	issue, err := is.Create(ctx, f.olivia, issues.Issue{ID: v7(), OrgID: f.acme.ID, Repository: &issues.Repository{ID: f.website.ID}, Kind: issues.KindIssue, Title: "Log in", Status: issues.StatusTodo,
		CreatedBy: &issues.Principal{ID: f.olivia}, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	login, err := is.Branch(ctx, f.acme.ID, f.website.ID, "feature/login")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := is.Link(ctx, f.olivia, login, issue.ID, ""); err != nil {
		t.Fatal(err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'issue.branch_linked' AND details ->> 'repoId' = $1::text", f.website.ID); n != 1 {
		t.Fatalf("link events naming website = %d, want 1", n)
	}
	return issue
}

// checkRepoDeleting checks that website is Deleting by Olivia, which the audit log says, gone for everyone with the
// grants on it, and its slug free, while Acme and secret stay.
func (f *deliveryFixture) checkRepoDeleting(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if n := count(t, f.pool, "SELECT count(*) FROM repositories WHERE id = $1 AND deleting_at IS NOT NULL AND deleted_by = $2", f.website.ID, f.olivia); n != 1 {
		t.Errorf("website's rows Deleting by Olivia = %d, want 1", n)
	}
	if n := count(t, f.pool, `SELECT count(*) FROM audit_log WHERE table_name = 'repositories' AND action = 'update' AND principal_id = $1
		AND before->>'id' = $2 AND after->>'deleted_by' = $1::text`, f.olivia, f.website.ID.String()); n != 1 {
		t.Errorf("audit log rows of Olivia deleting website = %d, want 1", n)
	}
	if _, err := f.r.ByID(ctx, f.website.ID); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("ByID() = %v, want %v", err, repos.ErrNotFound)
	}
	if _, err := f.r.BySlug(ctx, f.acme.ID, "website"); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("BySlug() = %v, want %v", err, repos.ErrNotFound)
	}
	o := NewOrgStore(f.pool)
	for _, who := range []uuid.UUID{f.olivia, f.max} {
		if held, err := o.Permissions(ctx, who, auth.ScopeRepository, f.website.ID); err != nil || len(held) != 0 {
			t.Errorf("Permissions() on website = %v, %v, want none", held, err)
		}
	}
	if held, err := o.Permissions(ctx, f.olivia, auth.ScopeRepository, f.secret.ID); err != nil || len(held) == 0 {
		t.Errorf("Permissions() of Olivia on secret = %v, %v, want her Owner's", held, err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM grants WHERE scope = 'repository' AND scope_id = $1", f.website.ID); n != 0 {
		t.Errorf("grants on website = %d, want none", n)
	}
	if err := f.r.Update(ctx, f.olivia, f.website); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("Update() = %v, want %v", err, repos.ErrNotFound)
	}
	again := repos.Repository{ID: uuid.New(), OrgID: f.acme.ID, Slug: "website", Name: "Website", ObjectFormat: "sha1", CreatedBy: f.olivia, CreatedAt: now}
	if err := f.r.Create(ctx, f.olivia, again, 0); err != nil {
		t.Errorf("Create(website) = %v, want its slug free", err)
	}
}

// ids answers the UUIDs query selects.
func ids(t *testing.T, pool *pgxpool.Pool, query string, args ...any) []uuid.UUID {
	t.Helper()
	rows, err := pool.Query(context.Background(), query, args...)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// checkRepoPurged checks that no row of any table names the repository by its id or repo_id.
func checkRepoPurged(t *testing.T, pool *pgxpool.Pool, repoID uuid.UUID) {
	t.Helper()
	if n := count(t, pool, "SELECT count(*) FROM repositories WHERE id = $1", repoID); n != 0 {
		t.Errorf("repositories rows after the purge = %d, want none", n)
	}
	rows, err := pool.Query(context.Background(), `SELECT c.table_name::text FROM information_schema.columns c
		JOIN information_schema.tables t ON t.table_schema = c.table_schema AND t.table_name = c.table_name
		WHERE c.table_schema = current_schema() AND t.table_type = 'BASE TABLE' AND c.column_name = 'repo_id' AND c.data_type = 'uuid'
		ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(names) < 10 {
		t.Fatalf("repo_id columns = %d, %v", len(names), err)
	}
	for _, name := range names {
		query := fmt.Sprintf("SELECT count(*) FROM %s WHERE repo_id = $1", pgx.Identifier{name}.Sanitize())
		if n := count(t, pool, query, repoID); n != 0 {
			t.Errorf("%s rows after the purge = %d, want none", name, n)
		}
	}
}

// TestRepoStoreDeleteRefuses refuses to delete website while main's delivery may be applying Terraform roots to its
// environment infra, and once infra holds them, which a teardown couldn't destroy once website is gone; and refuses
// to delete secret once Acme is being deleted.
func TestRepoStoreDeleteRefuses(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	f.pushTerraform(t)
	d := f.claim(t)
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	if err := f.r.Delete(ctx, f.olivia, f.website, time.Now()); !errors.Is(err, repos.ErrTerraformEnvironments) {
		t.Errorf("Delete() while main's delivery runs = %v, want %v", err, repos.ErrTerraformEnvironments)
	}
	f.endTerraform(t, d)
	if err := f.r.Delete(ctx, f.olivia, f.website, time.Now()); !errors.Is(err, repos.ErrTerraformEnvironments) {
		t.Errorf("Delete() once infra holds its roots = %v, want %v", err, repos.ErrTerraformEnvironments)
	}
	if _, err := f.r.ByID(ctx, f.website.ID); err != nil {
		t.Errorf("ByID() after the refusal = %v, want website live", err)
	}
	if err := NewOrgStore(f.pool).Delete(ctx, f.olivia, f.acme.ID, orgs.AnyVersion, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Delete(ctx, f.olivia, f.secret, time.Now()); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("Delete() in an organization being deleted = %v, want %v", err, repos.ErrNotFound)
	}
}

// TestRepoStoreDeleteWaitsForAHold deletes website while a transaction holds it to start work there: the deletion
// waits for it, pushes into website are recorded meanwhile, and a hold after the deletion finds website gone.
func TestRepoStoreDeleteWaitsForAHold(t *testing.T) {
	t.Parallel()
	f := newGitFixture(t)
	ctx := context.Background()
	hold := func() bool {
		var live bool
		err := f.r.db.In(f.acme.ID).Transact(ctx, "holding website", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
			var err error
			live, err = liveRepository(ctx, q, f.website.ID)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return live
	}
	deleted := make(chan error, 1)
	meanwhile := func() {
		go func() { deleted <- f.r.Delete(context.Background(), f.olivia, f.website, time.Now()) }()
		waitForLockWaiter(t, f.pool)
	}
	push := pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com")))
	err := f.r.db.In(f.acme.ID).Transact(ctx, "starting work on website", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		if live, err := liveRepository(ctx, q, f.website.ID); err != nil || !live {
			return fmt.Errorf("liveRepository() = %t, %v, want website live", live, err)
		}
		meanwhile()
		return f.g.Record(ctx, push)
	})
	if err != nil {
		t.Fatalf("the held work = %v, want a push recorded beside the waiting deletion", err)
	}
	if err := <-deleted; err != nil {
		t.Fatalf("Delete() = %v", err)
	}
	if hold() {
		t.Error("liveRepository() after the deletion = true, want false")
	}
}
