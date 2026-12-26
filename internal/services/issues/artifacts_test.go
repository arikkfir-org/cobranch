package issues_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/orgs/orgstest"
)

// attachFixture is fixture with an issue about website, ACME-1, one about secret, ACME-2, and Max's plan, an artifact
// that reaches nobody else. Gwen reads website's issues through a repository role of Acme's.
type attachFixture struct {
	*fixture
	website, secret issues.Issue
	planID          uuid.UUID
}

func newAttachFixture(t *testing.T) attachFixture {
	t.Helper()
	f := newFixture(t)
	triager := orgs.Role{ID: uuid.New(), Name: "Triager", OrgID: f.acme.ID, Permissions: []string{issues.PermRead}}
	f.orgs.RepositoryRoles = append(f.orgs.RepositoryRoles, triager)
	f.orgs.Grant(f.gwen.ID, triager.ID, auth.ScopeRepository, f.website.ID)
	return attachFixture{fixture: f,
		website: f.create(t, f.olivia, issues.Input{Title: "Website", RepositoryID: f.website.ID}),
		secret:  f.create(t, f.olivia, issues.Input{Title: "Secret", RepositoryID: f.secret.ID}),
		planID:  f.store.AddArtifact(orgstest.ArtifactScope{OrgID: f.acme.ID, OwnerID: f.max.ID}, "Plan")}
}

// attach puts Max's plan on the issue, and answers it as Max sees it.
func (f attachFixture) attach(t *testing.T, issue issues.Issue, openToReaders bool) issues.AttachedArtifact {
	t.Helper()
	a, err := f.service.Attach(context.Background(), f.max, f.acme.ID, issue.Number, f.planID, &openToReaders)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAttach(t *testing.T) {
	open, closed := true, false
	for _, tc := range []struct {
		name   string
		viewer func(f attachFixture) issues.Viewer
		open   *bool
		// prepare changes the fixture first, and artifact names another artifact than Max's plan.
		prepare  func(t *testing.T, f attachFixture)
		artifact func(f attachFixture) uuid.UUID
		want     error
	}{
		{name: "its owner, open", viewer: func(f attachFixture) issues.Viewer { return f.max }, open: &open},
		{name: "its owner, closed", viewer: func(f attachFixture) issues.Viewer { return f.max }, open: &closed},
		{name: "without the answer", viewer: func(f attachFixture) issues.Viewer { return f.max },
			want: &orgs.ValidationError{Code: "artifact.open_to_readers_required"}},
		{name: "who may not read the artifact", viewer: func(f attachFixture) issues.Viewer { return f.olivia }, open: &closed,
			want: issues.ErrArtifactNotFound},
		{name: "who reads the artifact, closed", viewer: func(f attachFixture) issues.Viewer { return f.olivia }, open: &closed,
			prepare: func(_ *testing.T, f attachFixture) {
				f.orgs.Grant(f.olivia.ID, auth.RoleArtifactViewer, auth.ScopeArtifact, f.planID)
			}},
		{name: "who reads the artifact, open", viewer: func(f attachFixture) issues.Viewer { return f.olivia }, open: &open,
			prepare: func(_ *testing.T, f attachFixture) {
				f.orgs.Grant(f.olivia.ID, auth.RoleArtifactViewer, auth.ScopeArtifact, f.planID)
			}, want: auth.ErrForbidden},
		{name: "a guest, who may not write issues", viewer: func(f attachFixture) issues.Viewer { return f.gwen }, open: &closed, want: auth.ErrForbidden},
		{name: "no member", viewer: func(f attachFixture) issues.Viewer { return f.nia }, open: &closed, want: orgs.ErrNotFound},
		{name: "an artifact on the issue already", viewer: func(f attachFixture) issues.Viewer { return f.max }, open: &open,
			prepare: func(t *testing.T, f attachFixture) { f.attach(t, f.website, false) }, want: issues.ErrArtifactAttached},
		{name: "an unknown artifact", viewer: func(f attachFixture) issues.Viewer { return f.max }, open: &closed,
			artifact: func(attachFixture) uuid.UUID { return uuid.New() }, want: issues.ErrArtifactNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAttachFixture(t)
			if tc.prepare != nil {
				tc.prepare(t, f)
			}
			id := f.planID
			if tc.artifact != nil {
				id = tc.artifact(f)
			}
			v := tc.viewer(f)
			a, err := f.service.Attach(context.Background(), v, f.acme.ID, f.website.Number, id, tc.open)
			if failed(t, "Attach", err, tc.want) {
				return
			}
			if a.ID != f.planID || a.Title != "Plan" || a.OpenToReaders != *tc.open || !a.Readable || a.AttachedBy.ID != v.ID || a.Version != 1 {
				t.Errorf("Attach = %+v", a)
			}
		})
	}
}

// storing is issues.Files over what it answers, counting the files it is given; CheckFile refuses with refuses.
type storing struct {
	err, refuses error
	count        int
}

func (s *storing) CheckFile(context.Context, artifacts.Viewer, uuid.UUID, string) error {
	return s.refuses
}

func (s *storing) StoreFile(_ context.Context, v artifacts.Viewer, orgID uuid.UUID, up artifacts.Upload) (artifacts.NewArtifact, int64, error) {
	s.count++
	if s.err != nil {
		return artifacts.NewArtifact{}, 0, s.err
	}
	id := uuid.New()
	return artifacts.NewArtifact{Artifact: artifacts.Artifact{ID: id, OrgID: orgID, Title: up.Name, Kind: artifacts.KindFile, Owner: artifacts.Principal{ID: v.ID}},
		First:  artifacts.VersionInput{ID: id, MediaType: "text/plain", File: artifacts.File{Key: "a", Size: up.Size}},
		Grants: []artifacts.NewGrant{{PrincipalID: v.ID, RoleID: auth.RoleArtifactOwner}}}, 0, nil
}

func TestAddFile(t *testing.T) {
	open, closed := true, false
	for _, tc := range []struct {
		name   string
		viewer func(f attachFixture) issues.Viewer
		number int
		open   *bool
		files  *storing
		want   error
		stored int
	}{
		{name: "open", viewer: func(f attachFixture) issues.Viewer { return f.max }, open: &open, files: &storing{}, stored: 1},
		{name: "closed", viewer: func(f attachFixture) issues.Viewer { return f.max }, open: &closed, files: &storing{}, stored: 1},
		{name: "without the answer", viewer: func(f attachFixture) issues.Viewer { return f.max }, files: &storing{},
			want: &orgs.ValidationError{Code: "artifact.open_to_readers_required"}},
		{name: "a guest, who may not write issues", viewer: func(f attachFixture) issues.Viewer { return f.gwen }, open: &closed, files: &storing{}, want: auth.ErrForbidden},
		{name: "no member", viewer: func(f attachFixture) issues.Viewer { return f.nia }, open: &closed, files: &storing{}, want: orgs.ErrNotFound},
		{name: "an issue that isn't", viewer: func(f attachFixture) issues.Viewer { return f.max }, number: 99, open: &closed, files: &storing{}, want: issues.ErrNotFound},
		{name: "a server without a store", viewer: func(f attachFixture) issues.Viewer { return f.max }, open: &closed, want: artifacts.ErrFilesUnavailable},
		{name: "a file its store refuses", viewer: func(f attachFixture) issues.Viewer { return f.max }, open: &closed,
			files: &storing{err: artifacts.ErrFilesBusy}, want: artifacts.ErrFilesBusy, stored: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAttachFixture(t)
			if tc.files != nil {
				f.service.WithFiles(tc.files)
			}
			number := f.website.Number
			if tc.number != 0 {
				number = tc.number
			}
			v := tc.viewer(f)
			a, err := f.service.AddFile(context.Background(), v, f.acme.ID, number, artifacts.Upload{Name: "crash.log", Size: 9}, tc.open)
			if tc.files != nil && tc.files.count != tc.stored {
				t.Errorf("AddFile stored %d files, want %d", tc.files.count, tc.stored)
			}
			if failed(t, "AddFile", err, tc.want) {
				return
			}
			if a.Title != "crash.log" || a.Kind != artifacts.KindFile || a.Size != 9 || a.OpenToReaders != *tc.open || !a.Readable || !a.Manageable || a.AttachedBy.ID != v.ID {
				t.Errorf("AddFile = %+v", a)
			}
		})
	}
}

// TestIssueArtifactAccess checks who reads Max's plan through the issues it is on: one open issue they read is enough,
// and closing it there or taking it off ends that at once.
func TestIssueArtifactAccess(t *testing.T) {
	ctx, open, closed := context.Background(), true, false
	f := newAttachFixture(t)
	f.orgs.Grant(f.max.ID, auth.RoleDeveloper, auth.ScopeRepository, f.fixture.secret.ID)
	authz := auth.NewAuthorizer(f.orgs)
	failure := func(_ issues.AttachedArtifact, err error) error { return err }
	// Gwen, a Guest, reads website's issues alone; Olivia reads both.
	for _, step := range []struct {
		name                 string
		do                   func() error
		wantGwen, wantOlivia bool
	}{
		{"on neither", func() error { return nil }, false, false},
		{"closed on website's", func() error {
			return failure(f.service.Attach(ctx, f.max, f.acme.ID, f.website.Number, f.planID, &closed))
		}, false, false},
		{"open on secret's", func() error {
			return failure(f.service.Attach(ctx, f.max, f.acme.ID, f.secret.Number, f.planID, &open))
		}, false, true},
		{"open on both", func() error {
			return failure(f.service.SetArtifactOpen(ctx, f.max, f.acme.ID, f.website.Number, f.planID, 1, &open))
		}, true, true},
		{"off secret's", func() error { return f.service.Detach(ctx, f.max, f.acme.ID, f.secret.Number, f.planID, 1) }, true, true},
		{"closed on website's again", func() error {
			return failure(f.service.SetArtifactOpen(ctx, f.max, f.acme.ID, f.website.Number, f.planID, 2, &closed))
		}, false, false},
	} {
		if err := step.do(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		for _, reader := range []struct {
			v    issues.Viewer
			want bool
		}{{f.gwen, step.wantGwen}, {f.olivia, step.wantOlivia}} {
			permissions, err := authz.Holds(ctx, reader.v.ID, auth.ScopeArtifact, f.planID)
			if err != nil || slices.Contains(permissions, "artifacts.read") != reader.want {
				t.Errorf("%s: %s holds %v, %v, want artifacts.read %t", step.name, reader.v.DisplayName, permissions, err, reader.want)
			}
		}
	}
}

func TestArtifactsSaysWhatOpens(t *testing.T) {
	ctx := context.Background()
	f := newAttachFixture(t)
	f.attach(t, f.website, false)
	for _, tc := range []struct {
		v                    issues.Viewer
		readable, manageable bool
	}{{f.max, true, true}, {f.gwen, false, false}, {f.olivia, false, false}} {
		list, err := f.service.Artifacts(ctx, tc.v, f.acme.ID, f.website.Number)
		if err != nil || len(list) != 1 || list[0].Title != "Plan" || list[0].Readable != tc.readable || list[0].Manageable != tc.manageable {
			t.Errorf("Artifacts for %s = %+v, %v, want readable %t and manageable %t", tc.v.DisplayName, list, err, tc.readable, tc.manageable)
		}
	}
	if _, err := f.service.Artifacts(ctx, f.gwen, f.acme.ID, f.secret.Number); !errors.Is(err, issues.ErrNotFound) {
		t.Errorf("Artifacts of an issue Gwen may not read = %v", err)
	}
}

func TestSetArtifactOpen(t *testing.T) {
	open, closed := true, false
	for _, tc := range []struct {
		name    string
		viewer  func(f attachFixture) issues.Viewer
		version int64
		open    *bool
		want    error
		// wantVersion is the version it then is at.
		wantVersion int64
	}{
		{"its owner opens it", func(f attachFixture) issues.Viewer { return f.max }, 1, &open, nil, 2},
		{"closed already", func(f attachFixture) issues.Viewer { return f.max }, 1, &closed, nil, 1},
		{"no change", func(f attachFixture) issues.Viewer { return f.max }, 1, nil, nil, 1},
		{"a stale version", func(f attachFixture) issues.Viewer { return f.max }, 7, &open, issues.ErrArtifactChanged, 0},
		{"who writes the issue alone", func(f attachFixture) issues.Viewer { return f.olivia }, 1, &open, auth.ErrForbidden, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAttachFixture(t)
			f.attach(t, f.website, false)
			a, err := f.service.SetArtifactOpen(context.Background(), tc.viewer(f), f.acme.ID, f.website.Number, f.planID, tc.version, tc.open)
			if failed(t, "SetArtifactOpen", err, tc.want) {
				return
			}
			if a.Version != tc.wantVersion || a.OpenToReaders != (tc.wantVersion == 2) {
				t.Errorf("SetArtifactOpen = %+v", a)
			}
		})
	}
	f := newAttachFixture(t)
	if _, err := f.service.SetArtifactOpen(context.Background(), f.max, f.acme.ID, f.website.Number, f.planID, 1, &open); !errors.Is(err, issues.ErrArtifactNotFound) {
		t.Errorf("SetArtifactOpen of one that isn't on the issue = %v", err)
	}
}

func TestDetach(t *testing.T) {
	for _, tc := range []struct {
		name    string
		viewer  func(f attachFixture) issues.Viewer
		version int64
		want    error
	}{
		{"who writes the issue and can't open the artifact", func(f attachFixture) issues.Viewer { return f.olivia }, 1, nil},
		{"a stale version", func(f attachFixture) issues.Viewer { return f.max }, 7, issues.ErrArtifactChanged},
		{"a guest", func(f attachFixture) issues.Viewer { return f.gwen }, 1, auth.ErrForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAttachFixture(t)
			f.attach(t, f.website, false)
			if failed(t, "Detach", f.service.Detach(context.Background(), tc.viewer(f), f.acme.ID, f.website.Number, f.planID, tc.version), tc.want) {
				return
			}
			if list, err := f.service.Artifacts(context.Background(), f.max, f.acme.ID, f.website.Number); err != nil || len(list) != 0 {
				t.Errorf("Artifacts after Detach = %+v, %v", list, err)
			}
		})
	}
}

// TestAttachingFollowsTheRepository checks that a role on website changes the artifacts of its issues alone: secret's
// issue isn't there for Max, a Developer of website, until they hold a role there.
func TestAttachingFollowsTheRepository(t *testing.T) {
	ctx, closed := context.Background(), false
	f := newAttachFixture(t)
	for _, step := range []struct {
		name string
		role uuid.UUID
		want error
	}{
		{"no role on secret", uuid.Nil, issues.ErrNotFound},
		{"a Reader of secret", auth.RoleReader, auth.ErrForbidden},
		{"a Developer of secret", auth.RoleDeveloper, nil},
	} {
		if step.role != uuid.Nil {
			f.orgs.Grant(f.max.ID, step.role, auth.ScopeRepository, f.fixture.secret.ID)
		}
		_, err := f.service.Attach(ctx, f.max, f.acme.ID, f.secret.Number, f.planID, &closed)
		failed(t, step.name+": Attach", err, step.want)
		failed(t, step.name+": Detach", f.service.Detach(ctx, f.max, f.acme.ID, f.secret.Number, f.planID, 0), step.want)
	}
}

func TestActivityNamesArtifacts(t *testing.T) {
	ctx, open := context.Background(), true
	f := newAttachFixture(t)
	f.attach(t, f.website, false)
	if _, err := f.service.SetArtifactOpen(ctx, f.max, f.acme.ID, f.website.Number, f.planID, 1, &open); err != nil {
		t.Fatal(err)
	}
	want := func(step string, wantTitle string, wantKinds ...string) {
		t.Helper()
		events, err := f.service.Activity(ctx, f.gwen, f.acme.ID, f.website.Number)
		if err != nil {
			t.Fatal(err)
		}
		var kinds []string
		for _, e := range events {
			if e.Artifact == nil {
				continue
			}
			kinds = append(kinds, e.Kind)
			if e.Artifact.ID != f.planID || e.Artifact.Title != wantTitle {
				t.Errorf("%s: %s names %+v, want title %q", step, e.Kind, e.Artifact, wantTitle)
			}
		}
		if !slices.Equal(kinds, wantKinds) {
			t.Errorf("%s: kinds = %v, want %v", step, kinds, wantKinds)
		}
	}
	want("on the issue", "Plan", "issue.artifact_added", "issue.artifact_opened")
	if err := f.service.Detach(ctx, f.max, f.acme.ID, f.website.Number, f.planID, 2); err != nil {
		t.Fatal(err)
	}
	want("off the issue", "", "issue.artifact_added", "issue.artifact_opened", "issue.artifact_removed")
}

// TestVisitorsReadOpenArtifacts checks what a visitor of a public issue sees: the artifacts open on it, and nothing of
// the others, not even that they were added.
func TestVisitorsReadOpenArtifacts(t *testing.T) {
	visitor, anyone, open := auth.AsVisitor(context.Background()), issues.Viewer{Principal: auth.Anonymous}, true
	f := newAttachFixture(t)
	f.orgs.AllowPublicAccess(true)
	f.orgs.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
	f.orgs.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.fixture.website.ID)
	f.attach(t, f.website, false)
	want := func(step string, wantArtifactCount, wantEventCount int) {
		t.Helper()
		list, err := f.service.Artifacts(visitor, anyone, f.acme.ID, f.website.Number)
		if err != nil || len(list) != wantArtifactCount || (len(list) == 1 && (!list[0].Readable || list[0].Manageable)) {
			t.Errorf("%s: a visitor's Artifacts = %+v, %v, want %d", step, list, err, wantArtifactCount)
		}
		events, err := f.service.Activity(visitor, anyone, f.acme.ID, f.website.Number)
		if err != nil {
			t.Fatal(err)
		}
		if events = slices.DeleteFunc(events, func(e issues.Event) bool { return e.Artifact == nil }); len(events) != wantEventCount {
			t.Errorf("%s: a visitor's Activity names artifacts in %+v, want %d", step, events, wantEventCount)
		}
	}
	want("closed", 0, 0)
	if _, err := f.service.SetArtifactOpen(context.Background(), f.max, f.acme.ID, f.website.Number, f.planID, 1, &open); err != nil {
		t.Fatal(err)
	}
	want("open", 1, 2)
	if err := f.service.Detach(context.Background(), f.max, f.acme.ID, f.website.Number, f.planID, 2); err != nil {
		t.Fatal(err)
	}
	want("taken off", 0, 0)
}
