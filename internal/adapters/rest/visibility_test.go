package rest

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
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

// checkedAgain gives Acme's own content and the website a newer publication check, still running, which clears
// making neither public.
func checkedAgain(f *orgFixture) {
	for _, repoID := range []uuid.UUID{uuid.Nil, f.website.ID} {
		f.publicationStore.Add(publication.Check{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID, RepoID: repoID, State: publication.StatePending})
	}
}

// etagOf is the header that names, in If-Match, the ETag of what path answers Olivia.
func etagOf(path string) func(f *orgFixture) http.Header {
	return func(f *orgFixture) http.Header {
		return ifMatchHeader(f.call(&f.olivia, "GET", path, "").Header().Get("Etag"))
	}
}

// installationIs checks that the answer is the installation with publicAccess as want.
func installationIs(want InstallationPublicAccess) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		t.Helper()
		if got := decode[Installation](t, body); got.PublicAccess != want {
			t.Errorf("installation = %s, want publicAccess %s", body, want)
		}
	}
}

// organizationIs checks that the answer is Acme at visibility, and that the change recorded events.
func organizationIs(visibility OrganizationVisibility, events ...string) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, f *orgFixture, body []byte) {
		t.Helper()
		if got := decode[Organization](t, body); got.Visibility != visibility || got.Slug != "acme" {
			t.Errorf("organization = %s, want Acme %s", body, visibility)
		}
		if !slices.Equal(f.store.Events, events) {
			t.Errorf("events = %v, want %v", f.store.Events, events)
		}
	}
}

// repositoryIs checks that the answer is the website at visibility, and that a read of it agrees.
func repositoryIs(visibility RepositoryVisibility) func(t *testing.T, f *orgFixture, body []byte) {
	return func(t *testing.T, f *orgFixture, body []byte) {
		t.Helper()
		read := decode[Repository](t, f.call(&f.olivia, "GET", "/v1/orgs/acme/repos/website", "").Body.Bytes())
		if got := decode[Repository](t, body); got.Visibility != visibility || read.Visibility != visibility {
			t.Errorf("repository = %s, read %s, want %s", body, read.Visibility, visibility)
		}
	}
}

func TestInstallationAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "public access forbidden by default", viewer: nia, method: "GET", path: fixed("/v1/installation"), wantStatus: 200,
			check: installationIs(InstallationPublicAccessForbidden)},
		{name: "public access allowed", viewer: nia, method: "GET", path: fixed("/v1/installation"), before: allowPublicAccess, wantStatus: 200,
			check: installationIs(InstallationPublicAccessAllowed)},
		{name: "unchanged since the tag", viewer: nia, method: "GET", path: fixed("/v1/installation"), headerFor: func(f *orgFixture) http.Header {
			return http.Header{"If-None-Match": {f.call(&f.nia, "GET", "/v1/installation", "").Header().Get("Etag")}}
		}, wantStatus: 304},
		{name: "anonymous", method: "GET", path: fixed("/v1/installation"), wantStatus: 401, wantCode: "auth.unauthenticated"},
	})
}

// TestInstallationAddresses checks that the installation names where its Console and Git server answer, those it has.
func TestInstallationAddresses(t *testing.T) {
	t.Parallel()
	console, git := mustParse(t, "https://cobranch.example.com"), mustParse(t, "https://git.cobranch.example.com")
	sshURL := "ssh://git@git.cobranch.example.com:2222"
	tests := []struct {
		name string
		opts []Option
		want Installation
	}{
		{name: "none", want: Installation{PublicAccess: InstallationPublicAccessForbidden}},
		{name: "every one", opts: []Option{WithConsoleURL(console), WithGitURL(git), WithGitSSHURL(sshURL)},
			want: Installation{PublicAccess: InstallationPublicAccessForbidden, ConsoleURL: optional("https://cobranch.example.com"),
				GitURL: optional("https://git.cobranch.example.com"), GitSSHURL: optional(sshURL)}},
		{name: "SSH without a Git server", opts: []Option{WithConsoleURL(console), WithGitSSHURL(sshURL)},
			want: Installation{PublicAccess: InstallationPublicAccessForbidden, ConsoleURL: optional("https://cobranch.example.com")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newOrgFixture(t)
			rec := httptest.NewRecorder()
			as(&f.nia, NewHandler("v1", nil, f.service, f.repos, f.code, f.issues, f.chats, f.agents, f.secrets, f.mirrors, f.publication, f.artifacts,
				f.overview, tt.opts...)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/installation", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /v1/installation = %d %s", rec.Code, rec.Body)
			}
			if got := decode[Installation](t, rec.Body.Bytes()); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("installation = %s, want %+v", rec.Body, tt.want)
			}
		})
	}
}

// mustParse is s as a URL.
func mustParse(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatalf("url.Parse(%q) = %v", s, err)
	}
	return u
}

func TestOrganizationVisibilityAPI(t *testing.T) {
	t.Parallel()
	const path = "/v1/orgs/acme/visibility"
	public := `{"visibility":"public"}`
	runOrgCases(t, []orgCase{
		{name: "an Owner turns it public", viewer: olivia, method: "PUT", path: fixed(path), body: public, before: allowPublicAccess,
			headerFor: etagOf("/v1/orgs/acme"), wantStatus: 200, wantTag: `"2-`, check: organizationIs(OrganizationVisibilityPublic, "org.visibility_changed")},
		{name: "and private again", viewer: olivia, method: "PUT", path: fixed(path), body: `{"visibility":"private"}`, before: publicAcme,
			header: ifMatchHeader("*"), wantStatus: 200, wantTag: `"2-`, check: organizationIs(OrganizationVisibilityPrivate, "org.visibility_changed")},
		{name: "public when it is public already", viewer: olivia, method: "PUT", path: fixed(path), body: public, before: publicAcme,
			header: ifMatchHeader("*"), wantStatus: 200, wantTag: `"1-`, check: organizationIs(OrganizationVisibilityPublic)},
		{name: "without If-Match", viewer: olivia, method: "PUT", path: fixed(path), body: public, before: allowPublicAccess,
			wantStatus: 428, wantCode: "precondition.required"},
		{name: "a version it changed since", viewer: olivia, method: "PUT", path: fixed(path), body: public, before: allowPublicAccess,
			header: ifMatchHeader(`"2-0a"`), wantStatus: 412, wantCode: "precondition.failed"},
		{name: "the installation forbids public access", viewer: olivia, method: "PUT", path: fixed(path), body: public, header: ifMatchHeader("*"),
			wantStatus: 403, wantCode: "public_access.forbidden"},
		{name: "nothing checked what it would publish", viewer: olivia, method: "PUT", path: fixed(path), body: public,
			before: func(f *orgFixture) { f.store.AllowPublicAccess(true) }, header: ifMatchHeader("*"), wantStatus: 409, wantCode: "visibility.check_required"},
		{name: "its newest check is still running", viewer: olivia, method: "PUT", path: fixed(path), body: public,
			before: func(f *orgFixture) {
				allowPublicAccess(f)
				checkedAgain(f)
			}, header: ifMatchHeader("*"), wantStatus: 409, wantCode: "visibility.check_required"},
		{name: "public when it is public already, whatever its check", viewer: olivia, method: "PUT", path: fixed(path), body: public,
			before: func(f *orgFixture) {
				publicAcme(f)
				checkedAgain(f)
			}, header: ifMatchHeader("*"), wantStatus: 200, wantTag: `"1-`, check: organizationIs(OrganizationVisibilityPublic)},
		{name: "internal, which an organization isn't", viewer: olivia, method: "PUT", path: fixed(path), body: `{"visibility":"internal"}`,
			before: allowPublicAccess, header: ifMatchHeader("*"), wantStatus: 400, wantCode: "visibility.invalid"},
		{name: "a Member", viewer: maxim, method: "PUT", path: fixed(path), body: public, before: allowPublicAccess, header: ifMatchHeader("*"),
			wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "an outsider", viewer: nia, method: "PUT", path: fixed(path), body: public, before: allowPublicAccess, header: ifMatchHeader("*"),
			wantStatus: 404, wantCode: "organization.not_found"},
		{name: "a visitor to a public organization", viewer: nia, method: "PUT", path: fixed(path), body: `{"visibility":"private"}`, before: publicAcme,
			header: ifMatchHeader("*"), wantStatus: 404, wantCode: "organization.not_found"},
		{name: "anonymous", method: "PUT", path: fixed(path), body: public, header: ifMatchHeader("*"), wantStatus: 401, wantCode: "auth.unauthenticated"},
	})
}

func TestRepositoryVisibilityAPI(t *testing.T) {
	t.Parallel()
	const path = "/v1/orgs/acme/repos/website/visibility"
	public := `{"visibility":"public"}`
	runOrgCases(t, []orgCase{
		{name: "a Maintainer turns it public in a public organization", viewer: olivia, method: "PUT", path: fixed(path), body: public, before: publicAcme,
			headerFor: etagOf("/v1/orgs/acme/repos/website"), wantStatus: 200, check: repositoryIs(RepositoryVisibilityPublic)},
		{name: "and private again", viewer: olivia, method: "PUT", path: fixed(path), body: `{"visibility":"private"}`,
			before: func(f *orgFixture) {
				publicAcme(f)
				f.store.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
			}, header: ifMatchHeader("*"), wantStatus: 200, check: repositoryIs(RepositoryVisibilityPrivate)},
		{name: "in a private organization", viewer: olivia, method: "PUT", path: fixed(path), body: public, before: allowPublicAccess,
			header: ifMatchHeader("*"), wantStatus: 409, wantCode: "visibility.organization_private"},
		{name: "without If-Match", viewer: olivia, method: "PUT", path: fixed(path), body: public, before: publicAcme,
			wantStatus: 428, wantCode: "precondition.required"},
		{name: "a tag it changed since", viewer: olivia, method: "PUT", path: fixed(path), body: public, before: publicAcme,
			header: ifMatchHeader(`"0a"`), wantStatus: 412, wantCode: "precondition.failed"},
		{name: "the installation forbids public access", viewer: olivia, method: "PUT", path: fixed(path), body: public,
			before: func(f *orgFixture) {
				f.store.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
			},
			header: ifMatchHeader("*"), wantStatus: 403, wantCode: "public_access.forbidden"},
		{name: "its newest check is still running", viewer: olivia, method: "PUT", path: fixed(path), body: public,
			before: func(f *orgFixture) {
				publicAcme(f)
				checkedAgain(f)
			}, header: ifMatchHeader("*"), wantStatus: 409, wantCode: "visibility.check_required"},
		{name: "internal, which nobody sets", viewer: olivia, method: "PUT", path: fixed(path), body: `{"visibility":"internal"}`, before: publicAcme,
			header: ifMatchHeader("*"), wantStatus: 400, wantCode: "visibility.invalid"},
		{name: "an outsider", viewer: nia, method: "PUT", path: fixed(path), body: public, before: allowPublicAccess, header: ifMatchHeader("*"),
			wantStatus: 404, wantCode: "organization.not_found"},
		{name: "anonymous", method: "PUT", path: fixed(path), body: public, header: ifMatchHeader("*"), wantStatus: 401, wantCode: "auth.unauthenticated"},
	})
}
