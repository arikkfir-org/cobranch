package postgres

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/repos"
)

// repoFixture is Acme's orgFixture with two repositories Olivia created: website and secret.
type repoFixture struct {
	*orgFixture
	r               *RepoStore
	website, secret repos.Repository
}

func newRepoFixture(t *testing.T) *repoFixture {
	t.Helper()
	f := &repoFixture{orgFixture: newOrgFixture(t)}
	f.r = NewRepoStore(f.pool)
	for _, r := range []*repos.Repository{&f.website, &f.secret} {
		*r = repos.Repository{ID: uuid.New(), OrgID: f.acme.ID, Name: "x", ObjectFormat: "sha1", CreatedBy: f.olivia, CreatedAt: now}
	}
	f.website.Slug, f.secret.Slug = "website", "secret"
	for _, r := range []repos.Repository{f.website, f.secret} {
		if err := f.r.Create(context.Background(), f.olivia, r, 0); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func TestRepoStoreCreate(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	ctx := context.Background()
	got, err := f.r.BySlug(ctx, f.acme.ID, "website")
	if err != nil || got.ID != f.website.ID || got.CreatedBy != f.olivia || got.Visibility != repos.VisibilityPrivate || got.ObjectFormat != "sha1" {
		t.Fatalf("BySlug() = %+v, %v", got, err)
	}
	if _, err := f.r.BySlug(ctx, uuid.New(), "website"); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("another organization's BySlug() = %v, want %v", err, repos.ErrNotFound)
	}
	dup := f.website
	dup.ID = uuid.New()
	if err := f.r.Create(ctx, f.olivia, dup, 0); !errors.Is(err, repos.ErrSlugTaken) {
		t.Errorf("Create() of a taken slug = %v, want %v", err, repos.ErrSlugTaken)
	}
	// Olivia's grant on the repository comes before her role at Acme, which reaches it too.
	access, err := f.r.Access(ctx, f.website.ID)
	i := slices.IndexFunc(access, func(a repos.Access) bool { return a.Principal.ID == f.olivia })
	if err != nil || i < 0 || access[i].Principal.Kind != auth.KindUser || len(access[i].Grants) != 2 ||
		access[i].Grants[0].Role.ID != auth.RoleMaintainer || access[i].Grants[0].Through != repos.ThroughRepository || access[i].Grants[0].Since.IsZero() ||
		access[i].Grants[1].Role.ID != auth.RoleOwner || access[i].Grants[1].Through != repos.ThroughOrganization {
		t.Errorf("Access() = %+v, %v, want Olivia as Maintainer on the repository, then as Owner at Acme", access, err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'repo.created' AND org_id = $1", f.acme.ID); n != 2 {
		t.Errorf("%d repo.created events, want 2", n)
	}
	// Each repository, its slug and its creator's grant, all as Olivia.
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name IN ('repositories', 'repository_slugs') AND principal_id = $1", f.olivia); n != 4 {
		t.Errorf("%d audit rows name Olivia for the repositories and their slugs, want 4", n)
	}
}

func TestRepoStoreUpdate(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	ctx := context.Background()
	renamed := f.website
	renamed.Slug, renamed.Name, renamed.Description = "www", "WWW", "The site"
	if err := f.r.Update(ctx, f.olivia, renamed); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"www", "website"} {
		if got, err := f.r.BySlug(ctx, f.acme.ID, slug); err != nil || got.ID != f.website.ID || got.Slug != "www" || got.Description != "The site" {
			t.Errorf("BySlug(%s) = %+v, %v", slug, got, err)
		}
	}
	taken := f.secret
	taken.Slug = "www"
	if err := f.r.Update(ctx, f.olivia, taken); !errors.Is(err, repos.ErrSlugTaken) {
		t.Errorf("Update() to a current slug = %v, want %v", err, repos.ErrSlugTaken)
	}
	// An old slug is free to take: it then names the repository that took it.
	taken.Slug = "website"
	if err := f.r.Update(ctx, f.olivia, taken); err != nil {
		t.Fatal(err)
	}
	if got, err := f.r.BySlug(ctx, f.acme.ID, "website"); err != nil || got.ID != f.secret.ID {
		t.Errorf("BySlug(website) after secret took it = %+v, %v", got, err)
	}
	gone := f.website
	gone.ID = uuid.New()
	if err := f.r.Update(ctx, f.olivia, gone); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("Update() of no repository = %v, want %v", err, repos.ErrNotFound)
	}
}

func TestRepoStorePermissions(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	ctx := context.Background()
	held := func(principal, repo uuid.UUID) []string {
		t.Helper()
		p, err := f.s.Permissions(ctx, principal, auth.ScopeRepository, repo)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	// Olivia is Owner and Maintainer; Max, a Member, holds no repository permission at Acme but issues.read, which at
	// the organization reads the issues of every repository.
	if got := held(f.olivia, f.secret.ID); !slices.Equal(got, slices.Sorted(slices.Values(auth.RepositoryPermissions))) {
		t.Errorf("Olivia holds %v on secret, want every repository permission and no organization one", got)
	}
	if got := held(f.max, f.website.ID); !slices.Equal(got, []string{"issues.read"}) {
		t.Errorf("Max holds %v on website, want issues.read alone", got)
	}
	if err := f.r.Grant(ctx, f.olivia, f.website, f.max, auth.RoleDeveloper); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Grant(ctx, f.olivia, f.website, f.max, auth.RoleDeveloper); !errors.Is(err, repos.ErrGranted) {
		t.Errorf("Grant() again = %v, want %v", err, repos.ErrGranted)
	}
	if got := held(f.max, f.website.ID); !slices.Contains(got, "repo.push") || slices.Contains(got, "repo.manage") {
		t.Errorf("Max holds %v on website, want Developer's", got)
	}
	if got := held(f.max, f.secret.ID); !slices.Equal(got, []string{"issues.read"}) {
		t.Errorf("Max holds %v on secret, want issues.read alone", got)
	}
	ids, err := f.s.Repositories(ctx, f.max, f.acme.ID, "repo.read")
	if err != nil || !slices.Equal(ids, []uuid.UUID{f.website.ID}) {
		t.Errorf("Max reads %v (%v), want website alone", ids, err)
	}
	ids, err = f.s.Repositories(ctx, f.olivia, f.acme.ID, "repo.read")
	if err != nil || !slices.Equal(ids, []uuid.UUID{f.secret.ID, f.website.ID}) {
		t.Errorf("Olivia reads %v (%v), want both, by slug", ids, err)
	}
	list, err := f.r.Among(ctx, f.acme.ID, ids)
	if err != nil || len(list) != 2 || list[0].Visibility != repos.VisibilityPrivate || list[1].Visibility != repos.VisibilityInternal {
		t.Errorf("Among() = %+v, %v, want secret Private and website Internal", list, err)
	}
	if err := f.r.Revoke(ctx, f.olivia, f.website, f.max, auth.RoleDeveloper); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Revoke(ctx, f.olivia, f.website, f.max, auth.RoleDeveloper); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("Revoke() again = %v, want %v", err, repos.ErrNotFound)
	}
	if got := held(f.max, f.website.ID); !slices.Equal(got, []string{"issues.read"}) {
		t.Errorf("Max holds %v on website after the revocation, want issues.read alone", got)
	}
}

func TestRepoStoreLeave(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	ctx := context.Background()
	if err := f.r.Grant(ctx, f.olivia, f.website, f.max, auth.RoleDeveloper); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Leave(ctx, f.olivia, f.acme.ID, f.max, now); err != nil {
		t.Fatal(err)
	}
	if p, err := f.s.Permissions(ctx, f.max, auth.ScopeRepository, f.website.ID); err != nil || len(p) != 0 {
		t.Errorf("Max holds %v (%v) on website after his removal, want nothing", p, err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM grants WHERE principal_id = $1", f.max); n != 0 {
		t.Errorf("Max keeps %d grants after his removal, want none", n)
	}
	// Olivia's own grants on the repositories stay.
	access, err := f.r.Access(ctx, f.website.ID)
	if err != nil || slices.ContainsFunc(access, func(a repos.Access) bool { return a.Principal.ID == f.max }) ||
		!slices.ContainsFunc(access, func(a repos.Access) bool { return a.Principal.ID == f.olivia }) {
		t.Errorf("Access() = %+v, %v, want Olivia and not Max", access, err)
	}
}

func TestRepoStorePrincipalsAndRoles(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	ctx := context.Background()
	key, _ := deployKey(t, f.orgFixture)
	for _, tt := range []struct {
		id   uuid.UUID
		kind auth.Kind
		err  error
	}{{f.max, auth.KindUser, nil}, {key.ID, auth.KindAPIKey, nil}, {f.nia, "", repos.ErrNotFound}} {
		p, err := f.r.Principal(ctx, f.acme.ID, tt.id)
		if !errors.Is(err, tt.err) || p.Kind != tt.kind {
			t.Errorf("Principal(%s) = %+v, %v, want kind %q and %v", tt.id, p, err, tt.kind, tt.err)
		}
	}
	roles, err := f.r.Roles(ctx, f.acme.ID)
	if err != nil {
		t.Fatal(err)
	}
	var ids []uuid.UUID
	for _, r := range roles {
		ids = append(ids, r.ID)
	}
	if want := []uuid.UUID{auth.RoleReader, auth.RoleDeveloper, auth.RoleMaintainer, auth.RoleAutomation, auth.RoleSecretReader,
		auth.RoleArtifactViewer, auth.RoleArtifactEditor, auth.RoleArtifactOwner, auth.RoleArtifactLister}; !slices.Equal(ids, want) {
		t.Errorf("Roles() = %v, want the built-in repository roles in order", ids)
	}
}

func TestRepoStoreSummaries(t *testing.T) {
	t.Parallel()
	f := newCodeFixture(t)
	ctx := context.Background()
	// Of website's live branches but main, feature is Ready and stray merged already, so only feature is open.
	for name, status := range map[string]string{"feature": "ready", "stray": "merged"} {
		if _, err := f.pool.Exec(ctx, "UPDATE branches SET status = $1 WHERE repo_id = $2 AND name = $3 AND archived_at IS NULL", status, f.website.ID, name); err != nil {
			t.Fatal(err)
		}
	}
	var lastPush time.Time
	if err := f.pool.QueryRow(ctx, "SELECT max(committed_at) FROM pushes WHERE repo_id = $1", f.website.ID).Scan(&lastPush); err != nil {
		t.Fatal(err)
	}
	// Each step replaces the annotations on main's head, so they run in order.
	for _, tt := range []struct {
		name        string
		annotations map[string]string
		want        repos.MainStatus
	}{
		{name: "none without annotations", want: repos.MainNone},
		{name: "running while one is in progress", annotations: map[string]string{"ci/build": "in_progress", "ci/lint": "successful"}, want: repos.MainRunning},
		{name: "running while one is pending", annotations: map[string]string{"ci/build": "pending"}, want: repos.MainRunning},
		{name: "failing once one failed", annotations: map[string]string{"ci/build": "pending", "ci/lint": "failed"}, want: repos.MainFailing},
		{name: "passing once every one succeeded", annotations: map[string]string{"ci/build": "successful", "ci/lint": "successful"}, want: repos.MainPassing},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f.annotateMain(ctx, t, tt.annotations)
			got, err := f.r.Summaries(ctx, f.acme.ID, []uuid.UUID{f.website.ID, f.secret.ID, uuid.New()})
			if err != nil {
				t.Fatal(err)
			}
			want := map[uuid.UUID]repos.Summary{
				f.website.ID: {OpenBranches: 1, ReadyBranches: 1, LastPushAt: lastPush, Main: tt.want},
				f.secret.ID:  {Main: repos.MainNone},
			}
			if !maps.EqualFunc(got, want, sameSummary) {
				t.Errorf("Summaries() = %+v, want %+v", got, want)
			}
		})
	}
	if got, err := f.r.Summaries(ctx, uuid.New(), []uuid.UUID{f.website.ID}); err != nil || len(got) != 0 {
		t.Errorf("another organization's Summaries() = %v, %v; want none", got, err)
	}
}

// TestRepoStoreSummariesWorking sums up website as working while one of its job runs is running, or one of its
// deliveries renders, applies or deletes, on any branch.
func TestRepoStoreSummariesWorking(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	f.pushTwoDeliveries(t)
	job := uuid.New()
	exec(ctx, t, f.pool, "INSERT INTO principals (id, kind, display_name, org_id) VALUES ($1, 'job', 'build', $2)", job, f.acme.ID)
	exec(ctx, t, f.pool, "INSERT INTO jobs (principal_id, org_id, repo_id, name) VALUES ($1, $2, $3, 'build')", job, f.acme.ID, f.website.ID)
	exec(ctx, t, f.pool, `INSERT INTO job_runs (id, org_id, repo_id, number, job_id, sha, ref, trigger, definition, state)
		VALUES ($1, $2, $3, 1, $4, $5, 'refs/heads/feature/login', '{}', '{}', 'queued')`, uuid.New(), f.acme.ID, f.website.ID, job, shaB)
	r := NewRepoStore(f.pool)
	// Each step sets the state of website's run and of both its deliveries, so they run in order.
	for _, tt := range []struct {
		name, runState, deliveryState string
		want                          bool
	}{
		{name: "idle while they queue", runState: "queued", deliveryState: "queued"},
		{name: "working while a run runs", runState: "running", deliveryState: "queued", want: true},
		{name: "working while a delivery renders", runState: "succeeded", deliveryState: "rendering", want: true},
		{name: "working while a delivery applies", runState: "succeeded", deliveryState: "applying", want: true},
		{name: "working while a delivery deletes", runState: "failed", deliveryState: "deleting", want: true},
		{name: "idle once they ended", runState: "cancelled", deliveryState: "succeeded"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			exec(ctx, t, f.pool, "UPDATE job_runs SET state = $2 WHERE repo_id = $1", f.website.ID, tt.runState)
			exec(ctx, t, f.pool, "UPDATE deliveries SET state = $2 WHERE repo_id = $1", f.website.ID, tt.deliveryState)
			got, err := r.Summaries(ctx, f.acme.ID, []uuid.UUID{f.website.ID, f.secret.ID})
			if err != nil {
				t.Fatal(err)
			}
			if got[f.website.ID].Working != tt.want || got[f.secret.ID].Working {
				t.Errorf("Summaries() working = %t and %t, want %t and false", got[f.website.ID].Working, got[f.secret.ID].Working, tt.want)
			}
		})
	}
}

// annotateMain replaces the annotations on the head of website's main, shaD, with annotations, by name.
func (f *codeFixture) annotateMain(ctx context.Context, t *testing.T, annotations map[string]string) {
	t.Helper()
	if _, err := f.pool.Exec(ctx, "DELETE FROM annotations WHERE repo_id = $1", f.website.ID); err != nil {
		t.Fatal(err)
	}
	for name, status := range annotations {
		if _, err := f.pool.Exec(ctx, "INSERT INTO annotations (id, org_id, repo_id, sha, name, status) VALUES ($1, $2, $3, $4, $5, $6)",
			uuid.New(), f.acme.ID, f.website.ID, f.shaD, name, status); err != nil {
			t.Fatal(err)
		}
	}
}

// sameSummary is whether two summaries match, their last pushes as instants.
func sameSummary(a, b repos.Summary) bool {
	return a.LastPushAt.Equal(b.LastPushAt) && a.Main == b.Main && a.OpenBranches == b.OpenBranches && a.ReadyBranches == b.ReadyBranches &&
		a.Working == b.Working
}
