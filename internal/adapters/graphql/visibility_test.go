package graphql

import (
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/publication"
)

// allowPublicAccess has the installation allow public access, and gives Acme's own content and the website a clean
// and current publication check, which clears making them public.
func allowPublicAccess(f *orgFixture) {
	f.store.AllowPublicAccess(true)
	for _, repoID := range []uuid.UUID{uuid.Nil, f.website.ID} {
		f.publicationStore.Add(publication.Check{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID, RepoID: repoID, State: publication.StateDone,
			ScannedAt: now, ReaderVersion: publication.ReaderVersion})
	}
}

// publicAcme has the installation allow public access and turns Acme public.
func publicAcme(f *orgFixture) {
	allowPublicAccess(f)
	f.store.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
}

// turnWebsitePublic turns Acme public, and the website with it.
func turnWebsitePublic(f *orgFixture) {
	publicAcme(f)
	f.store.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
}

// checkedAgain gives Acme's own content and the website a newer publication check, still running, which clears
// making neither public.
func checkedAgain(f *orgFixture) {
	for _, repoID := range []uuid.UUID{uuid.Nil, f.website.ID} {
		f.publicationStore.Add(publication.Check{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID, RepoID: repoID, State: publication.StatePending})
	}
}

// setOrganization is the mutation that turns Acme to visibility, with the arguments args adds.
func setOrganization(visibility, args string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		return `mutation { setOrganizationVisibility(id: "` + f.acme.ID.String() + `", visibility: ` + visibility + args + `) { visibility version } }`
	}
}

// setRepository is the mutation that turns the website to visibility.
func setRepository(visibility string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		return `mutation { setRepositoryVisibility(id: "` + f.website.ID.String() + `", visibility: ` + visibility + `) { visibility } }`
	}
}

func TestInstallationQuery(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "public access forbidden by default", viewer: nia, document: fixed(`{ installation { publicAccess } }`),
			want: []string{`{"data":{"installation":{"publicAccess":"FORBIDDEN"}}}`}},
		{name: "public access allowed", viewer: nia, before: allowPublicAccess, document: fixed(`{ installation { publicAccess } }`),
			want: []string{`{"data":{"installation":{"publicAccess":"ALLOWED"}}}`}},
		{name: "anonymous", document: fixed(`{ installation { publicAccess } }`), wantCode: unauthenticated},
	})
}

func TestOrganizationVisibility(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "private by default", viewer: maxim, document: fixed(`{ organization(slug: "acme") { visibility } }`),
			want: []string{`"visibility":"PRIVATE"`}},
		{name: "an Owner turns it public", viewer: olivia, before: allowPublicAccess, document: setOrganization("PUBLIC", ", expectedVersion: 1"),
			want: []string{`{"visibility":"PUBLIC","version":2}`}},
		{name: "and private again", viewer: olivia, before: publicAcme, document: setOrganization("PRIVATE", ""),
			want: []string{`{"visibility":"PRIVATE","version":2}`}},
		{name: "a version it changed since", viewer: olivia, before: allowPublicAccess, document: setOrganization("PUBLIC", ", expectedVersion: 2"),
			wantCode: conflict, wantReason: "precondition.failed"},
		{name: "the installation forbids public access", viewer: olivia, document: setOrganization("PUBLIC", ""),
			wantCode: forbidden, wantReason: "public_access.forbidden"},
		{name: "nothing checked what it would publish", viewer: olivia, before: func(f *orgFixture) { f.store.AllowPublicAccess(true) },
			document: setOrganization("PUBLIC", ""), wantCode: conflict, wantReason: "visibility.check_required"},
		{name: "its newest check is still running", viewer: olivia, before: func(f *orgFixture) {
			allowPublicAccess(f)
			checkedAgain(f)
		}, document: setOrganization("PUBLIC", ""), wantCode: conflict, wantReason: "visibility.check_required"},
		{name: "a Member", viewer: maxim, before: allowPublicAccess, document: setOrganization("PUBLIC", ""), wantCode: forbidden},
		{name: "an outsider", viewer: nia, before: allowPublicAccess, document: setOrganization("PUBLIC", ""), wantCode: notFound},
	})
}

func TestRepositoryVisibility(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "a Maintainer turns it public in a public organization", viewer: olivia, before: publicAcme, document: setRepository("PUBLIC"),
			want: []string{`{"visibility":"PUBLIC"}`}},
		{name: "a read of it agrees", viewer: olivia, before: turnWebsitePublic, document: fixed(`{ organization(slug: "acme") { repository(slug: "website") { visibility } } }`), want: []string{`"visibility":"PUBLIC"`}},
		{name: "in a private organization", viewer: olivia, before: allowPublicAccess, document: setRepository("PUBLIC"),
			wantCode: conflict, wantReason: "visibility.organization_private"},
		{name: "the installation forbids public access", viewer: olivia,
			before: func(f *orgFixture) {
				f.store.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
			},
			document: setRepository("PUBLIC"), wantCode: forbidden, wantReason: "public_access.forbidden"},
		{name: "its newest check is still running", viewer: olivia, before: func(f *orgFixture) {
			publicAcme(f)
			checkedAgain(f)
		}, document: setRepository("PUBLIC"), wantCode: conflict, wantReason: "visibility.check_required"},
		{name: "internal, which nobody sets", viewer: olivia, before: publicAcme, document: setRepository("INTERNAL"),
			wantCode: badUserInput, wantReason: "visibility.invalid"},
		{name: "an outsider", viewer: nia, before: publicAcme, document: setRepository("PUBLIC"), wantCode: notFound},
	})
}
