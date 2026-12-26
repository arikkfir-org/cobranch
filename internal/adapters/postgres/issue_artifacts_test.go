package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/publication"
)

// attachedFixture is an artifactFixture with ACME-1, about website, ACME-2, about secret, and Max's plan, an artifact
// attached to no repository that reaches nobody else. Nia, a Guest, reads website's issues through a role of Acme's.
type attachedFixture struct {
	*artifactFixture
	is      *IssueStore
	website issues.Issue
	secret  issues.Issue
	planID  uuid.UUID
}

func newAttachedFixture(t *testing.T) *attachedFixture {
	t.Helper()
	ctx := context.Background()
	f := &attachedFixture{artifactFixture: newArtifactFixture(t)}
	f.is = NewIssueStore(f.pool)
	about := func(repoID uuid.UUID, title string) issues.Issue {
		issue, err := f.is.Create(ctx, f.olivia, issues.Issue{ID: v7(), OrgID: f.acme.ID, Kind: issues.KindIssue, Title: title, Status: issues.StatusBacklog,
			CreatedBy: &issues.Principal{ID: f.olivia}, CreatedAt: now, UpdatedAt: now, Version: 1, Repository: &issues.Repository{ID: repoID}})
		if err != nil {
			t.Fatal(err)
		}
		return issue
	}
	f.website, f.secret = about(f.repoFixture.website.ID, "Website"), about(f.repoFixture.secret.ID, "Secret")
	f.planID = v7()
	if _, err := f.store.Create(ctx, f.max, artifacts.NewArtifact{Artifact: artifacts.Artifact{ID: f.planID, OrgID: f.acme.ID,
		Owner: artifacts.Principal{ID: f.max}, Title: "Plan", Kind: artifacts.KindDocument, RepositoryAccess: artifacts.ReachNone, OrganizationAccess: artifacts.ReachNone},
		First:  artifacts.VersionInput{ID: f.planID, MediaType: artifacts.MediaMarkdown, Body: "# Plan"},
		Grants: []artifacts.NewGrant{{PrincipalID: f.max, RoleID: auth.RoleArtifactOwner}}}, 0); err != nil {
		t.Fatal(err)
	}
	triager := uuid.New()
	exec(ctx, t, f.pool, "INSERT INTO roles (id, org_id, name, scope, permissions) VALUES ($1, $2, 'Triager', 'repository', '{issues.read}')", triager, f.acme.ID)
	exec(ctx, t, f.pool, "INSERT INTO grants (principal_id, role_id, scope, scope_id, source) VALUES ($1, $2, 'repository', $3, 'grant')",
		f.nia, triager, f.repoFixture.website.ID)
	return f
}

// attach has Max put the plan on issue.
func (f *attachedFixture) attach(t *testing.T, issue issues.Issue, openToReaders bool) {
	t.Helper()
	if err := f.is.Attach(context.Background(), f.max, issue, f.planID, openToReaders); err != nil {
		t.Fatal(err)
	}
}

func TestIssueArtifactWrites(t *testing.T) {
	t.Parallel()
	f := newAttachedFixture(t)
	ctx := context.Background()
	f.attach(t, f.website, false)
	list, err := f.is.Artifacts(ctx, f.website.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("Artifacts() = %+v, %v", list, err)
	}
	if a := list[0]; a.ID != f.planID || a.Title != "Plan" || a.Kind != artifacts.KindDocument || a.Head != 1 || a.MediaType != artifacts.MediaMarkdown ||
		a.Size != 6 || a.OpenToReaders || a.Version != 1 || a.AttachedAt.IsZero() || a.AttachedBy == nil || a.AttachedBy.ID != f.max ||
		wrongUsername(t, f.pool, f.max, a.AttachedBy.Username) {
		t.Errorf("Artifacts() = %+v", a)
	}
	elsewhere := f.website
	elsewhere.OrgID = uuid.New()
	for _, tc := range []struct {
		name string
		call func() error
		want error
	}{
		{"attached twice", func() error { return f.is.Attach(ctx, f.max, f.website, f.planID, true) }, issues.ErrArtifactAttached},
		{"an unknown artifact", func() error { return f.is.Attach(ctx, f.max, f.website, uuid.New(), true) }, issues.ErrArtifactNotFound},
		{"an issue of another organization", func() error { return f.is.Attach(ctx, f.max, elsewhere, f.planID, true) }, issues.ErrArtifactNotFound},
		{"opened at a stale version", func() error { return f.is.SetArtifactOpen(ctx, f.max, f.website.ID, f.planID, 9, true) }, issues.ErrArtifactChanged},
		{"opened where it isn't", func() error { return f.is.SetArtifactOpen(ctx, f.max, f.secret.ID, f.planID, 1, true) }, issues.ErrArtifactNotFound},
		{"closed already", func() error { return f.is.SetArtifactOpen(ctx, f.max, f.website.ID, f.planID, 1, false) }, nil},
		{"opened", func() error { return f.is.SetArtifactOpen(ctx, f.max, f.website.ID, f.planID, 1, true) }, nil},
		{"closed at whichever version", func() error {
			return f.is.SetArtifactOpen(ctx, f.max, f.website.ID, f.planID, artifacts.AnyVersion, false)
		}, nil},
		{"taken off at a stale version", func() error { return f.is.Detach(ctx, f.olivia, f.website.ID, f.planID, 1) }, issues.ErrArtifactChanged},
		{"taken off", func() error { return f.is.Detach(ctx, f.olivia, f.website.ID, f.planID, 3) }, nil},
		{"taken off again", func() error { return f.is.Detach(ctx, f.olivia, f.website.ID, f.planID, 3) }, issues.ErrArtifactNotFound},
	} {
		if err := tc.call(); !errors.Is(err, tc.want) {
			t.Errorf("%s = %v, want %v", tc.name, err, tc.want)
		}
	}
	events, err := f.is.Activity(ctx, f.website.ID)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range events {
		if e.Artifact != nil && *e.Artifact == (issues.EventArtifact{ID: f.planID}) {
			kinds = append(kinds, e.Kind)
		}
	}
	if want := []string{"issue.artifact_added", "issue.artifact_opened", "issue.artifact_closed", "issue.artifact_removed"}; !slices.Equal(kinds, want) {
		t.Errorf("the activity names the plan in %v, want %v", kinds, want)
	}
	var actions []string
	if err := f.pool.QueryRow(ctx, "SELECT array_agg(event ->> 'action' ORDER BY id) FROM recent_events WHERE kind = 'issue.changed' AND event ->> 'action' LIKE 'artifact%'").
		Scan(&actions); err != nil || !slices.Equal(actions, []string{"artifact_added", "artifact_opened", "artifact_closed", "artifact_removed"}) {
		t.Errorf("the webhooks' events say %v, %v", actions, err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'issue_artifacts' AND principal_id IS NOT NULL"); n != 4 {
		t.Errorf("%d audit rows, want 4", n)
	}
}

// newFile is a file of size bytes that Max adds, as the artifacts' service makes it.
func (f *attachedFixture) newFile(name string, size int64) artifacts.NewArtifact {
	id := v7()
	return artifacts.NewArtifact{Artifact: artifacts.Artifact{ID: id, OrgID: f.acme.ID, Owner: artifacts.Principal{ID: f.max}, Title: name, Kind: artifacts.KindFile,
		RepositoryAccess: artifacts.ReachNone, OrganizationAccess: artifacts.ReachNone},
		First:  artifacts.VersionInput{ID: id, MediaType: "image/png", File: artifacts.File{Key: artifacts.FileKey(f.acme.ID, id, 1), Size: size}},
		Grants: []artifacts.NewGrant{{PrincipalID: f.max, RoleID: auth.RoleArtifactOwner}}}
}

func TestAddFile(t *testing.T) {
	t.Parallel()
	f := newAttachedFixture(t)
	ctx := context.Background()
	usedBytes, err := f.store.UsedBytes(ctx, f.acme.ID)
	if err != nil || usedBytes != 6 {
		t.Fatalf("UsedBytes() = %d, %v; want the plan's 6", usedBytes, err)
	}
	picture, large := f.newFile("screen.png", 1000), f.newFile("large.png", 1001)
	if err := f.is.AddFile(ctx, f.max, f.website, picture, 1006, true); err != nil {
		t.Fatal(err)
	}
	want := limits.ExceededError{Kind: limits.KindArtifacts, Limit: 2006, Used: 1006, Adding: 1001}
	if got := exceeded(f.is.AddFile(ctx, f.max, f.website, large, 2006, true)); got == nil || *got != want {
		t.Errorf("AddFile() over the limit = %v, want %v", got, &want)
	}
	if usedBytes, err = f.store.UsedBytes(ctx, f.acme.ID); err != nil || usedBytes != 1006 {
		t.Errorf("UsedBytes() with a file = %d, %v; want 1006", usedBytes, err)
	}
	list, err := f.is.Artifacts(ctx, f.website.ID)
	if err != nil || len(list) != 1 || list[0].ID != picture.Artifact.ID || list[0].Kind != artifacts.KindFile || list[0].MediaType != "image/png" ||
		list[0].Size != 1000 || !list[0].OpenToReaders {
		t.Errorf("Artifacts() = %+v, %v", list, err)
	}
	ver, err := f.store.Version(ctx, picture.Artifact.ID, 1)
	if err != nil || ver.FileKey != picture.First.File.Key || ver.Size != 1000 || ver.Body != "" {
		t.Errorf("Version() = %+v, %v", ver, err)
	}
	f.holds(t, "Nia, who reads the issue it is open on", f.nia, picture.Artifact.ID, "artifacts.read")
	keys := []string{large.First.File.Key, picture.First.File.Key}
	if listed, err := NewObjectRows(f.pool).ListedFiles(ctx, keys); err != nil || !slices.Equal(listed, keys[1:]) {
		t.Errorf("ListedFiles() = %v, %v; want the added file alone", listed, err)
	}
	var file *publication.StoredFile
	err = NewPublicationStore(f.pool).Walk(ctx, f.acme.ID, f.repoFixture.website.ID, []publication.Source{publication.SourceArtifacts}, func(r publication.Row) error {
		if r.File != nil {
			file = r.File
		}
		return nil
	})
	if err != nil || file == nil || *file != (publication.StoredFile{Key: picture.First.File.Key, Size: 1000}) {
		t.Errorf("the publication check's walk reads file %+v, %v", file, err)
	}
	if err := f.store.Delete(ctx, f.max, picture.Artifact.ID, artifacts.AnyVersion); err != nil {
		t.Fatal(err)
	}
	if listed, err := NewObjectRows(f.pool).ListedFiles(ctx, keys); err != nil || len(listed) != 0 {
		t.Errorf("ListedFiles() once it is deleted = %v, %v; want none", listed, err)
	}
}

// TestFilesMigrationDown checks that rolling migration 00182 back deletes the files, keeps the written artifacts, and
// that migrating up again works.
func TestFilesMigrationDown(t *testing.T) {
	t.Parallel()
	f := newAttachedFixture(t)
	ctx := context.Background()
	f.attach(t, f.website, true)
	if err := f.is.AddFile(ctx, f.max, f.website, f.newFile("screen.png", 1000), 0, true); err != nil {
		t.Fatal(err)
	}
	schema := newSchema(t, f.pool, migrations.FS, migrations.Go...)
	if _, err := schema.provider.DownTo(ctx, 181); err != nil {
		t.Fatalf("rolling 00182 back = %v", err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM artifacts WHERE kind = 'file'"); n != 0 {
		t.Errorf("%d files kept, want none", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM artifact_versions WHERE artifact_id = $1 AND body = '# Plan'", f.planID); n != 1 {
		t.Errorf("%d of the plan's versions kept, want 1", n)
	}
	if err := schema.Migrate(ctx); err != nil {
		t.Fatalf("migrating up again = %v", err)
	}
	if err := f.is.AddFile(ctx, f.max, f.website, f.newFile("screen.png", 1000), 0, true); err != nil {
		t.Errorf("AddFile() once migrated again = %v", err)
	}
}

// TestIssueArtifactPermissions follows Max's plan on two issues, in order: whoever reads an issue it is open on reads
// it, until it is closed there, the issue moves, or either is deleted.
func TestIssueArtifactPermissions(t *testing.T) {
	t.Parallel()
	f := newAttachedFixture(t)
	ctx := context.Background()
	read := []string{"artifacts.read"}
	for _, step := range []struct {
		name                string
		do                  func()
		wantNia, wantOlivia []string
	}{
		{name: "on neither", do: func() {}},
		{name: "closed on website's", do: func() { f.attach(t, f.website, false) }},
		{name: "open on secret's", do: func() { f.attach(t, f.secret, true) }, wantOlivia: read},
		{name: "open on both", do: func() {
			must(t, f.is.SetArtifactOpen(ctx, f.max, f.website.ID, f.planID, 1, true))
		}, wantNia: read, wantOlivia: read},
		{name: "website's issue moved to secret", do: func() {
			exec(ctx, t, f.pool, "UPDATE issues SET repo_id = $1 WHERE id = $2", f.repoFixture.secret.ID, f.website.ID)
		}, wantOlivia: read},
		{name: "and back", do: func() {
			exec(ctx, t, f.pool, "UPDATE issues SET repo_id = $1 WHERE id = $2", f.repoFixture.website.ID, f.website.ID)
		}, wantNia: read, wantOlivia: read},
		{name: "website's issue deleted", do: func() { must(t, f.is.Delete(ctx, f.olivia, f.website, f.website.Version+2)) }, wantOlivia: read},
		{name: "taken off secret's", do: func() { must(t, f.is.Detach(ctx, f.olivia, f.secret.ID, f.planID, 1)) }},
	} {
		step.do()
		f.holds(t, step.name+": Nia", f.nia, f.planID, step.wantNia...)
		f.holds(t, step.name+": Olivia", f.olivia, f.planID, step.wantOlivia...)
	}
	if _, err := f.store.Get(ctx, f.planID); err != nil {
		t.Errorf("the plan is gone with the issue it was on: %v", err)
	}
}

func TestIssueArtifactsWith(t *testing.T) {
	t.Parallel()
	f := newAttachedFixture(t)
	f.attach(t, f.website, true)
	for _, tc := range []struct {
		name        string
		principalID uuid.UUID
		permission  string
		want        []uuid.UUID
	}{
		{"its owner reads it", f.max, artifacts.PermRead, []uuid.UUID{f.planID}},
		{"its owner manages it", f.max, artifacts.PermManage, []uuid.UUID{f.planID}},
		{"a reader of the issue reads it", f.nia, artifacts.PermRead, []uuid.UUID{f.planID}},
		{"a reader of the issue doesn't manage it", f.nia, artifacts.PermManage, nil},
	} {
		if got, err := f.is.ArtifactsWith(context.Background(), tc.principalID, f.website.ID, tc.permission); err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: ArtifactsWith() = %v, %v, want %v", tc.name, got, err, tc.want)
		}
	}
}

// TestPublicIssueArtifacts checks that everyone reads an artifact open on an issue of a public repository, in an
// organization that is public, while the installation allows public access, and not one closed there.
func TestPublicIssueArtifacts(t *testing.T) {
	t.Parallel()
	f := newAttachedFixture(t)
	ctx := context.Background()
	exec(ctx, t, f.pool, "UPDATE installation_settings SET public_access = 'allowed'")
	exec(ctx, t, f.pool, "INSERT INTO grants (principal_id, role_id, scope, scope_id, source) VALUES ($1, $2, 'organization', $3, 'grant'), ($1, $4, 'repository', $5, 'grant')",
		auth.AnonymousID, auth.RoleVisitor, f.acme.ID, auth.RolePublicReader, f.repoFixture.website.ID)
	for _, step := range []struct {
		name string
		do   func()
		want []uuid.UUID
	}{
		{"open on the private repository's", func() { f.attach(t, f.secret, true) }, nil},
		{"closed on the public one's", func() { f.attach(t, f.website, false) }, nil},
		{"open on the public one's", func() { must(t, f.is.SetArtifactOpen(ctx, f.max, f.website.ID, f.planID, 1, true)) }, []uuid.UUID{f.planID}},
		{"public access forbidden", func() { exec(ctx, t, f.pool, "UPDATE installation_settings SET public_access = 'forbidden'") }, nil},
	} {
		step.do()
		var wantPermissions []string
		if step.want != nil {
			wantPermissions = []string{"artifacts.list", "artifacts.read"}
		}
		if got, err := f.orgs.Public(ctx, auth.ScopeArtifact, f.planID); err != nil || !slices.Equal(got, wantPermissions) {
			t.Errorf("%s: Public() = %v, %v, want %v", step.name, got, err, wantPermissions)
		}
		if got, err := f.orgs.PublicArtifacts(ctx, f.acme.ID, uuid.Nil); err != nil || !slices.Equal(got, step.want) {
			t.Errorf("%s: PublicArtifacts() = %v, %v, want %v", step.name, got, err, step.want)
		}
	}
}

// TestIssueArtifactsMigrationDown checks that rolling migration 00178 back takes the artifacts off their issues, with
// the access that gave, forgets their events, keeps the artifacts, and that migrating up again works.
func TestIssueArtifactsMigrationDown(t *testing.T) {
	t.Parallel()
	f := newAttachedFixture(t)
	ctx := context.Background()
	f.attach(t, f.website, true)
	schema := newSchema(t, f.pool, migrations.FS, migrations.Go...)
	if _, err := schema.provider.DownTo(ctx, 177); err != nil {
		t.Fatalf("rolling 00178 back = %v", err)
	}
	f.holds(t, "Nia, rolled back", f.nia, f.planID)
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind LIKE 'issue.artifact%'"); n != 0 {
		t.Errorf("%d events of artifacts kept, want none", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM artifacts WHERE id = $1", f.planID); n != 1 {
		t.Errorf("%d plans kept, want 1", n)
	}
	if err := schema.Migrate(ctx); err != nil {
		t.Fatalf("migrating up again = %v", err)
	}
	f.attach(t, f.website, true)
	f.holds(t, "Nia, migrated again", f.nia, f.planID, "artifacts.read")
}
