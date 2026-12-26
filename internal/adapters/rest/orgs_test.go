package rest

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/markdown"
	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/agents/agentstest"
	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/artifacts/artifactstest"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
	"cobranch.dev/internal/services/chats"
	"cobranch.dev/internal/services/chats/chatstest"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/issues/issuestest"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/mirrors/mirrorstest"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/overview"
	"cobranch.dev/internal/services/overview/overviewtest"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/publication/publicationtest"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/repos/repostest"
	"cobranch.dev/internal/services/reviewers"
	"cobranch.dev/internal/services/reviewers/reviewerstest"
	"cobranch.dev/internal/services/secrets"
	"cobranch.dev/internal/services/secrets/secretstest"
	"cobranch.dev/internal/services/webhooks"
	"cobranch.dev/internal/services/webhooks/webhookstest"
)

// emptyOrgs returns the organizations' service over an empty store.
func emptyOrgs(t *testing.T) *orgs.Service {
	t.Helper()
	store := orgstest.NewStore()
	return orgs.NewService(store, auth.NewAuthorizer(store))
}

// orgFixture is Acme, with Olivia its Owner and Max a Member, Nia outside it with a pending invitation and
// permission to create organizations, over the organizations' service; website is Acme's repository, which Olivia
// created, over the repositories', with main at c after a ← b ← c and feature at d on a, all pushed by Olivia, over the
// code's; their secrets are over the secrets' service, which seals with authtest.Sealer, their artifacts over the
// artifacts', and their figures over the overview's.
type orgFixture struct {
	// viewKey is the key of a saved view of Acme's issues, once a case saved one.
	viewKey          string
	store            *orgstest.Store
	service          *orgs.Service
	repoStore        *repostest.Store
	repos            *repos.Service
	acme             orgs.Organization
	olivia, max, nia auth.Authentication
	invitation       orgs.Invitation
	website          repos.Repository
	codeStore        *codetest.Store
	objects          *codetest.Objects
	code             *code.Service
	push             code.Push
	issueStore       *issuestest.Store
	issues           *issues.Service
	chatStore        *chatstest.Store
	notifier         *chatstest.Notifier
	chats            *chats.Service
	agentStore       *agentstest.Store
	agents           *agents.Service
	scout            agents.Agent
	secretStore      *secretstest.Store
	secrets          *secrets.Service
	mirrorStore      *mirrorstest.Store
	mirrors          *mirrors.Service
	publicationStore *publicationtest.Store
	publication      *publication.Service
	artifactStore    *artifactstest.Store
	artifacts        *artifacts.Service
	overviewStore    *overviewtest.Store
	overview         *overview.Service
	webhookStore     *webhookstest.Store
	webhooks         *webhooks.Service
	reviewerStore    *reviewerstest.Store
	reviewers        *reviewers.Service
	// providerKey and deployKey are Acme's own secret and website's, as the agents' store knows them.
	providerKey, deployKey uuid.UUID
	// streamLimits, when set, hold each caller's streams, as the server does.
	streamLimits *server.StreamLimits
}

func viewerOf(name, email string) auth.Authentication {
	return auth.Authentication{User: auth.User{Principal: auth.Principal{ID: uuid.New(), Kind: auth.KindUser, DisplayName: name},
		Emails: []auth.Email{{Email: email, Verified: true}}}}
}

func newOrgFixture(t *testing.T) *orgFixture {
	t.Helper()
	store := orgstest.NewStore()
	f := &orgFixture{store: store, service: orgs.NewService(store, auth.NewAuthorizer(store))}
	f.service.SetClock(func() time.Time { return now })
	f.olivia, f.max, f.nia = viewerOf("Olivia", "olivia@example.com"), viewerOf("Max", "max@example.com"), viewerOf("Nia", "nia@example.com")
	for _, v := range []auth.Authentication{f.olivia, f.max, f.nia} {
		store.AddUser(v.User.ID, v.User.DisplayName, v.User.Emails[0].Email)
	}
	store.Grant(f.nia.User.ID, auth.RoleInstallationUser, auth.ScopeInstallation, uuid.Nil)
	f.acme = orgs.Organization{ID: uuid.New(), Slug: "acme", Name: "Acme", MembershipRoleID: auth.RoleMember, AcceptsJoinRequests: true, IssueKey: "ACME",
		CreatedAt: now, Version: 1}
	store.Orgs[f.acme.ID], store.Slugs["acme"], store.Slugs["acme-corp"] = f.acme, f.acme.ID, f.acme.ID
	store.AddMember(f.acme.ID, f.olivia.User.ID, auth.RoleOwner)
	store.AddMember(f.acme.ID, f.max.User.ID, auth.RoleMember)
	f.invitation = orgs.Invitation{ID: uuid.New(), OrgID: f.acme.ID, OrgSlug: "acme", OrgName: "Acme", Email: "nia@example.com", RoleID: auth.RoleMember,
		InvitedBy: f.olivia.User.ID, State: orgs.StatePending, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
	store.Invites[f.invitation.ID] = f.invitation
	f.repoStore = repostest.NewStore(store)
	f.repos = repos.NewService(f.repoStore, auth.NewAuthorizer(store))
	f.website = repos.Repository{ID: uuid.New(), OrgID: f.acme.ID, Slug: "website", Name: "Website", ObjectFormat: "sha1",
		CreatedBy: f.olivia.User.ID, CreatedAt: now}
	if err := f.repoStore.Create(t.Context(), f.olivia.User.ID, f.website, 0); err != nil {
		t.Fatal(err)
	}
	f.codeStore, f.objects = codetest.NewStore(), codetest.NewObjects()
	f.code = code.NewService(f.codeStore, f.objects, markdown.New(nil, nil), auth.NewAuthorizer(store))
	f.setUpSecrets(store)
	f.setUpWebhooks(store)
	f.setUpReviewers(store)
	f.artifactStore = artifactstest.NewStore(store)
	f.artifactStore.Now, f.artifactStore.RepoSlugs[f.website.ID] = now, "website"
	f.artifacts = artifacts.NewService(f.artifactStore, auth.NewAuthorizer(store), markdown.New(nil, nil)).WithFiles(&artifactstest.Files{})
	f.overviewStore = overviewtest.NewStore()
	f.overview = overview.NewService(f.overviewStore, auth.NewAuthorizer(store))
	f.push = code.Push{ID: uuid.New(), Pusher: &code.Principal{ID: f.olivia.User.ID, DisplayName: "Olivia"}, Transport: git.TransportHTTPS, At: now,
		Branches: []string{"main", "feature"}}
	f.addBranches()
	f.codeStore.TagList[f.website.ID] = []code.Tag{{Name: "v1.0.0", Target: shaOf("b")}}
	f.codeStore.SlugList[f.website.ID] = [2]string{"acme", "website"}
	f.codeStore.ActivityList[f.acme.ID] = websiteActivity(f)
	f.addChats()
	f.addAgents(t)
	f.commitObjects()
	f.addIssues()
	return f
}

// addBranches gives the website its main, a blocked feature merged once before it moved on, and a feature/login whose
// settings are wrong.
func (f *orgFixture) addBranches() {
	f.codeStore.Line(f.website.ID, f.push, shaOf("a"), shaOf("b"), shaOf("c"))
	f.codeStore.Line(f.website.ID, f.push, shaOf("a"), shaOf("d"))
	f.codeStore.SetBranch(f.website.ID, "main", shaOf("c"))
	f.codeStore.SetBranch(f.website.ID, "feature", shaOf("d"))
	f.codeStore.SetBranch(f.website.ID, "feature/login", shaOf("c"))
	f.codeStore.UpdateBranch(f.website.ID, "main", func(b *code.Branch) {
		b.Requirements = &git.Requirements{Branch: "main", Annotations: []string{"ci/build"}, LinkedIssue: true}
	})
	f.codeStore.UpdateBranch(f.website.ID, "feature", func(b *code.Branch) {
		b.Base, b.Status, b.Facts = "main", code.StatusBlocked, &git.Facts{Branch: "feature", Ahead: 1, Behind: 2}
		b.Checks = []code.Check{{Kind: code.CheckAnnotation, Name: "ci/build"}, {Kind: code.CheckApprovals, Count: 1, Required: 2}}
		// Merged once at a, since moved on.
		b.Merge = &code.Merge{Head: shaOf("a"), By: &code.Principal{ID: f.olivia.User.ID, DisplayName: "Olivia"}, At: time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)}
	})
	f.codeStore.UpdateBranch(f.website.ID, "feature/login", func(b *code.Branch) {
		b.Base, b.Status, b.SettingsError = "main", code.StatusProcessing, "/cobranch.yaml line 3: jobs is a map of jobs by name"
	})
}

// logged is a log's entry for the commit letter names, with the parents its other letters name.
func logged(letter string, parents ...string) code.LogEntry {
	e := code.LogEntry{SHA: shaOf(letter), Parents: []string{}}
	for _, p := range parents {
		e.Parents = append(e.Parents, shaOf(p))
	}
	return e
}

// commitObjects gives the Git server's objects the files of the website's commits, its main and v1.0.0, and their
// history.
func (f *orgFixture) commitObjects() {
	f.objects.Commit(shaOf("c"), map[string]string{"README.md": "# Website\n", "docs/guide.md": "Read me.\n", "docs/deep/notes.txt": "Notes\n",
		"logo.png": "\x89PNG\x00\x01", "latest" + codetest.Symlink: "docs/guide.md", "vendor/lib" + codetest.Submodule: shaOf("e")}, "main")
	f.objects.Commit(shaOf("b"), map[string]string{"README.md": "# Old\n"}, "v1.0.0")
	f.objects.History(shaOf("c"), []code.LogEntry{logged("c", "b"), logged("b", "a"), logged("a")})
	f.objects.History(shaOf("b"), []code.LogEntry{logged("b", "a"), logged("a")})
	f.objects.Commit(shaOf("a"), map[string]string{"README.md": "# First\n"})
	f.objects.Commit(shaOf("d"), map[string]string{"README.md": "# First\n", "feature.txt": "A feature\n"})
}

// addIssues gives the fixture the issues' service, over a store that knows website, which hands issues to the agents'
// service: Scout may be assigned them.
func (f *orgFixture) addIssues() {
	f.issueStore = issuestest.NewStore(f.store)
	f.issueStore.Repos[f.website.ID] = f.website
	f.issueStore.Agents[f.scout.ID] = f.acme.ID
	f.issueStore.TaskOf, f.agentStore.IssueOf = issuestest.TasksOf(f.agentStore.KeptTasks), f.issueStore.Named
	f.store.AddUser(f.scout.ID, f.scout.Name)
	f.issues = issues.NewService(f.issueStore, markdown.New(nil, nil), auth.NewAuthorizer(f.store)).WithAgents(f.agents, f.agentStore).WithFiles(f.artifacts)
	f.issues.SetClock(func() time.Time { return now })
}

// addChats gives the fixture the chats' service, with the Console at https://cobranch.test, over a store that knows the
// people, website's commits and the chat of its feature/login branch, at c, and that of Acme's issue ACME-7.
func (f *orgFixture) addChats() {
	f.chatStore, f.notifier = chatstest.NewStore(), &chatstest.Notifier{}
	f.chatStore.Now = now
	for _, v := range []auth.Authentication{f.olivia, f.max, f.nia} {
		f.chatStore.Names[v.User.ID] = v.User.DisplayName
	}
	for _, letter := range []string{"a", "b", "c", "d"} {
		f.chatStore.AddCommit(f.website.ID, shaOf(letter))
	}
	f.chatStore.SetBranch(chats.Subject{OrgID: f.acme.ID, RepoID: f.website.ID, Branch: "feature/login", Head: shaOf("c"), OrgSlug: "acme", RepoSlug: "website"})
	f.chatStore.SetIssue(chats.Subject{OrgID: f.acme.ID, Number: 7, IssueIdentifier: "ACME-7", IssueRepoID: f.website.ID, OrgSlug: "acme"})
	f.chats = chats.NewService(f.chatStore, f.notifier, markdown.New(nil, nil), auth.NewAuthorizer(f.store)).
		WithLines(&chatstest.Lines{Head: shaOf("c")}).WithConsoleURL("https://cobranch.test")
}

// setUpSecrets gives the fixture the secrets' service, on a store that sees the organizations', sealing in plain sight,
// and the mirrors' and the publication checks' on others, which the visibility switches ask too.
func (f *orgFixture) setUpSecrets(store *orgstest.Store) {
	f.secretStore = secretstest.NewStore(store)
	f.secrets = secrets.NewService(f.secretStore, auth.NewAuthorizer(store), authtest.Sealer{})
	f.mirrorStore = mirrorstest.NewStore(store)
	f.publicationStore = publicationtest.NewStore(store)
	f.publication = publication.NewService(f.publicationStore, auth.NewAuthorizer(store))
	f.mirrors = mirrors.NewService(f.mirrorStore, auth.NewAuthorizer(store)).WithChecks(f.publication)
	f.service.WithChecks(f.publication)
	f.repos.WithChecks(f.publication)
}

// shaOf is the object name of 40 letter's.
func shaOf(letter string) string { return strings.Repeat(letter, 40) }

// call serves one request to the API as viewer and returns the recorder.
func (f *orgFixture) call(viewer *auth.Authentication, method, path, body string) *httptest.ResponseRecorder {
	return f.callWith(viewer, method, path, body, nil)
}

// callWith calls the API as call does, with header's fields too.
func (f *orgFixture) callWith(viewer *auth.Authentication, method, path, body string, header http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		req.Header[k] = v
	}
	rec := httptest.NewRecorder()
	handler := NewHandler("v1", nil, f.service, f.repos, f.code, f.issues, f.chats, f.agents, f.secrets, f.mirrors, f.publication,
		f.artifacts, f.overview, WithWebhooks(f.webhooks), WithReviewers(f.reviewers))
	if f.streamLimits != nil {
		handler = server.LimitStreams(f.streamLimits, handler)
	}
	as(viewer, handler).ServeHTTP(rec, req)
	return rec
}

type orgCase struct {
	name   string
	viewer func(f *orgFixture) *auth.Authentication
	method string
	path   func(f *orgFixture) string
	body   string
	// bodyOf is the body when it names the fixture's IDs, in place of body.
	bodyOf func(f *orgFixture) string
	header http.Header
	// headerFor, when set, gives the header from the fixture instead.
	headerFor  func(f *orgFixture) http.Header
	wantStatus int
	wantCode   string
	check      func(t *testing.T, f *orgFixture, body []byte)
	// wantHeader holds fields the answer must carry, with their values.
	wantHeader http.Header
	// wantTag is what the answer's ETag starts with, for one that digests how its body reads after its version.
	wantTag string
	// before, when set, readies the fixture before the request.
	before func(f *orgFixture)
	// checkAnswer, when set, checks the whole answer, its header included.
	checkAnswer func(t *testing.T, f *orgFixture, rec *httptest.ResponseRecorder)
}

// bodyFor is the case's body for the fixture f.
func (tt orgCase) bodyFor(f *orgFixture) string {
	if tt.bodyOf != nil {
		return tt.bodyOf(f)
	}
	return tt.body
}

func runOrgCases(t *testing.T, cases []orgCase) {
	t.Helper()
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			f := newOrgFixture(t)
			if tt.before != nil {
				tt.before(f)
			}
			var viewer *auth.Authentication
			if tt.viewer != nil {
				viewer = tt.viewer(f)
			}
			body := tt.bodyFor(f)
			header := tt.header
			if tt.headerFor != nil {
				header = tt.headerFor(f)
			}
			tt.verify(t, f, f.callWith(viewer, tt.method, tt.path(f), body, header))
		})
	}
}

// verify checks the answer rec against what the case wants.
func (tt orgCase) verify(t *testing.T, f *orgFixture, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != tt.wantStatus {
		t.Fatalf("status = %d, want %d: %s", rec.Code, tt.wantStatus, rec.Body)
	}
	for k := range tt.wantHeader {
		if got, want := rec.Header().Get(k), tt.wantHeader.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if got := rec.Header().Get("Etag"); tt.wantTag != "" && !strings.HasPrefix(got, tt.wantTag) {
		t.Errorf("Etag = %q, want it to start %q", got, tt.wantTag)
	}
	if tt.wantCode != "" {
		checkBody(t, rec, "", tt.wantCode)
	}
	if tt.check != nil {
		tt.check(t, f, rec.Body.Bytes())
	}
	if tt.checkAnswer != nil {
		tt.checkAnswer(t, f, rec)
	}
}

func olivia(f *orgFixture) *auth.Authentication { return &f.olivia }
func maxim(f *orgFixture) *auth.Authentication  { return &f.max }
func nia(f *orgFixture) *auth.Authentication    { return &f.nia }

// developer is Max, who develops website and so reads and writes its issues.
func developer(f *orgFixture) *auth.Authentication {
	f.store.Grant(f.max.User.ID, auth.RoleDeveloper, auth.ScopeRepository, f.website.ID)
	return &f.max
}
func fixed(p string) func(*orgFixture) string { return func(*orgFixture) string { return p } }

func decode[T any](t *testing.T, body []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("body %s is not JSON: %v", body, err)
	}
	return v
}

func TestOrganizations(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "me carries the installation permissions", viewer: nia, method: "GET", path: fixed("/v1/me"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if u := decode[User](t, body); len(u.Permissions) != 1 || u.Permissions[0] != "orgs.create" {
					t.Errorf("me = %+v", u)
				}
			}},
		{name: "my organizations as anonymous", method: "GET", path: fixed("/v1/me/organizations"), wantStatus: 401, wantCode: "auth.unauthenticated"},
		{name: "my organizations", viewer: maxim, method: "GET", path: fixed("/v1/me/organizations"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Organizations []Organization }](t, body)
				if len(got.Organizations) != 1 || got.Organizations[0].Slug != "acme" || got.Organizations[0].ViewerPermissions[0] != "agents.assign" {
					t.Errorf("organizations = %s", body)
				}
			}},
		{name: "create", viewer: nia, method: "POST", path: fixed("/v1/orgs"), body: `{"slug":"initech","name":"Initech"}`, wantStatus: 201,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if o := decode[Organization](t, body); o.Slug != "initech" || o.Providers != nil || len(o.ViewerPermissions) == 0 {
					t.Errorf("organization = %s", body)
				}
			}},
		{name: "create without the permission", viewer: maxim, method: "POST", path: fixed("/v1/orgs"), body: `{"slug":"initech","name":"Initech"}`, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "create with a bad slug", viewer: nia, method: "POST", path: fixed("/v1/orgs"), body: `{"slug":"Initech","name":"Initech"}`, wantStatus: 400, wantCode: "slug.invalid"},
		{name: "create with a taken slug", viewer: nia, method: "POST", path: fixed("/v1/orgs"), body: `{"slug":"acme","name":"Acme"}`, wantStatus: 409, wantCode: "slug.taken"},
		{name: "create without a body", viewer: nia, method: "POST", path: fixed("/v1/orgs"), wantStatus: 400, wantCode: "request.invalid"},
		{name: "get by an old slug", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme-corp"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if o := decode[Organization](t, body); o.Slug != "acme" {
					t.Errorf("organization = %s", body)
				}
			}},
		{name: "get as an outsider", viewer: nia, method: "GET", path: fixed("/v1/orgs/acme"), wantStatus: 404, wantCode: "organization.not_found"},
		{name: "get a public organization as a visitor, without its settings", viewer: nia, method: "GET", path: fixed("/v1/orgs/acme"), wantStatus: 200,
			before: func(f *orgFixture) {
				f.store.AllowPublicAccess(true)
				f.store.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
			},
			check: withoutSettings},
		{name: "update", viewer: olivia, method: "PATCH", path: fixed("/v1/orgs/acme"), body: `{"name":"Acme Inc","acceptsJoinRequests":false,"providers":["google"]}`, header: ifMatchHeader(`"1"`), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if o := decode[Organization](t, body); o.Name != "Acme Inc" || o.Slug != "acme" || o.AcceptsJoinRequests == nil || *o.AcceptsJoinRequests || o.Providers == nil || (*o.Providers)[0] != "google" {
					t.Errorf("organization = %s", body)
				}
			}},
		{name: "update clears the providers with an empty list", viewer: olivia, method: "PATCH", path: fixed("/v1/orgs/acme"), body: `{"providers":[]}`, header: ifMatchHeader("*"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if o := decode[Organization](t, body); o.Providers != nil {
					t.Errorf("organization = %s", body)
				}
			}},
		{name: "update as a Member", viewer: maxim, method: "PATCH", path: fixed("/v1/orgs/acme"), body: `{"name":"Mine"}`, header: ifMatchHeader("*"), wantStatus: 403, wantCode: "auth.forbidden"},
	})
}

// TestOrganizationIssuePermissions checks that an organization says what its viewer may do with its issues, which the
// Console shows its Issues page by.
func TestOrganizationIssuePermissions(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "as an Owner", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme"), wantStatus: 200,
			check: withIssuePermissions("issues.manage", "issues.read", "issues.write")},
		{name: "as a Reader of one repository", viewer: nia, method: "GET", path: fixed("/v1/orgs/acme"), wantStatus: 200,
			before: func(f *orgFixture) {
				f.store.AddMember(f.acme.ID, f.nia.User.ID, auth.RoleMember)
				f.store.Grant(f.nia.User.ID, auth.RoleReader, auth.ScopeRepository, f.website.ID)
			},
			check: withIssuePermissions("issues.read")},
	})
}

// withIssuePermissions checks that a body is an organization whose viewer holds permissions, sorted, on its issues.
func withIssuePermissions(permissions ...string) func(*testing.T, *orgFixture, []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		t.Helper()
		o := decode[Organization](t, body)
		if o.ViewerIssuePermissions == nil || !slices.Equal(slices.Sorted(slices.Values(*o.ViewerIssuePermissions)), permissions) {
			t.Errorf("organization = %s, want issue permissions %v", body, permissions)
		}
	}
}

// withoutSettings checks that body is Acme as a visitor sees it: its name, and none of its settings.
func withoutSettings(t *testing.T, _ *orgFixture, body []byte) {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatalf("decoding %s: %v", body, err)
	}
	for _, setting := range []string{"membershipRoleID", "acceptsJoinRequests", "providers", "issueKey"} {
		if _, shown := fields[setting]; shown {
			t.Errorf("organization shows %s: %s", setting, body)
		}
	}
	if o := decode[Organization](t, body); o.Name != "Acme" || !slices.Equal(o.ViewerPermissions, []string{"org.view"}) {
		t.Errorf("organization = %s", body)
	}
}

func TestOrganizationVersions(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "get names its version", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme"), wantStatus: 200, wantTag: `"1-`,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if o := decode[Organization](t, body); o.Version != 1 {
					t.Errorf("version = %d, want 1", o.Version)
				}
			}},
		{name: "get unchanged", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme"), wantStatus: 304,
			headerFor: func(f *orgFixture) http.Header {
				return http.Header{"If-None-Match": []string{f.call(&f.max, "GET", "/v1/orgs/acme", "").Header().Get("Etag")}}
			}},
		{name: "update names its version since", viewer: olivia, method: "PATCH", path: fixed("/v1/orgs/acme"), body: `{"name":"Acme Inc"}`, wantStatus: 200, wantTag: `"2-`,
			headerFor: func(f *orgFixture) http.Header {
				return ifMatchHeader(f.call(&f.olivia, "GET", "/v1/orgs/acme", "").Header().Get("Etag"))
			}},
		{name: "update without If-Match", viewer: olivia, method: "PATCH", path: fixed("/v1/orgs/acme"), body: `{"name":"Acme Inc"}`, wantStatus: 428, wantCode: "precondition.required"},
		{name: "update one that changed", viewer: olivia, method: "PATCH", path: fixed("/v1/orgs/acme"), body: `{"name":"Acme Inc"}`, header: ifMatchHeader(`"2-0a"`), wantStatus: 412, wantCode: "precondition.failed"},
		{name: "delete", viewer: olivia, method: "DELETE", path: fixed("/v1/orgs/acme"), wantStatus: 204,
			headerFor: func(f *orgFixture) http.Header {
				return ifMatchHeader(f.call(&f.olivia, "GET", "/v1/orgs/acme", "").Header().Get("Etag"))
			},
			check: func(t *testing.T, f *orgFixture, _ []byte) {
				if d, ok := f.store.Deleting[f.acme.ID]; !ok || d.By != f.olivia.User.ID || !d.At.Equal(now) {
					t.Errorf("Deleting = %+v, %t, want Acme for Olivia", d, ok)
				}
				if rec := f.call(&f.olivia, "GET", "/v1/orgs/acme", ""); rec.Code != http.StatusNotFound {
					t.Errorf("GET of a deleted organization = %d, want 404", rec.Code)
				}
			}},
		{name: "delete whichever version", viewer: olivia, method: "DELETE", path: fixed("/v1/orgs/acme"), header: ifMatchHeader("*"), wantStatus: 204},
		{name: "delete without If-Match", viewer: olivia, method: "DELETE", path: fixed("/v1/orgs/acme"), wantStatus: 428, wantCode: "precondition.required"},
		{name: "delete naming no version", viewer: olivia, method: "DELETE", path: fixed("/v1/orgs/acme"), header: ifMatchHeader(`"v"`), wantStatus: 412, wantCode: "precondition.failed"},
		{name: "delete one that changed", viewer: olivia, method: "DELETE", path: fixed("/v1/orgs/acme"), header: ifMatchHeader(`"2-0a"`), wantStatus: 412, wantCode: "precondition.failed"},
		{name: "delete as a Member", viewer: maxim, method: "DELETE", path: fixed("/v1/orgs/acme"), header: ifMatchHeader("*"), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "delete as an outsider", viewer: nia, method: "DELETE", path: fixed("/v1/orgs/acme"), header: ifMatchHeader("*"), wantStatus: 404, wantCode: "organization.not_found"},
		{name: "delete as anonymous", method: "DELETE", path: fixed("/v1/orgs/acme"), header: ifMatchHeader("*"), wantStatus: 401, wantCode: "auth.unauthenticated"},
	})
}

func TestMembersAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "members", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/members"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Members []Member }](t, body)
				if len(got.Members) != 2 || len(got.Members[0].Roles) != 1 || got.Members[0].Email != nil {
					t.Errorf("members = %s, want two, without emails for a Member", body)
				}
			}},
		{name: "members as their manager", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/members"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Members []Member }](t, body)
				if len(got.Members) != 2 || got.Members[0].Email == nil || *got.Members[0].Email == "" {
					t.Errorf("members = %s, want their emails for an Owner", body)
				}
			}},
		{name: "members as an outsider", viewer: nia, method: "GET", path: fixed("/v1/orgs/acme/members"), wantStatus: 404, wantCode: "organization.not_found"},
		{name: "remove a member", viewer: olivia, method: "DELETE", path: func(f *orgFixture) string { return "/v1/orgs/acme/members/" + f.max.User.ID.String() }, wantStatus: 204},
		{name: "remove as a Member", viewer: maxim, method: "DELETE", path: func(f *orgFixture) string { return "/v1/orgs/acme/members/" + f.olivia.User.ID.String() }, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "remove nobody", viewer: olivia, method: "DELETE", path: func(f *orgFixture) string { return "/v1/orgs/acme/members/" + f.nia.User.ID.String() }, wantStatus: 404, wantCode: "member.not_found"},
		{name: "leave", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/leave"), wantStatus: 204},
		{name: "the last Owner leaves", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/leave"), wantStatus: 409, wantCode: "org.last_owner"},
	})
}

func TestInvitationsAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "invite", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/invitations"), body: `{"email":"New@Example.com"}`, wantStatus: 201,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if i := decode[Invitation](t, body); i.Email != "new@example.com" || i.RoleID != auth.RoleMember || i.OrgSlug != "acme" {
					t.Errorf("invitation = %s", body)
				}
			}},
		{name: "invite an Owner as an Owner", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/invitations"), body: `{"email":"new@example.com","roleID":"` + auth.RoleOwner.String() + `"}`, wantStatus: 201},
		{name: "invite as a Member", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/invitations"), body: `{"email":"new@example.com"}`, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "invite a bad email", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/invitations"), body: `{"email":"nobody"}`, wantStatus: 400, wantCode: "email.invalid"},
		{name: "invite twice", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/invitations"), body: `{"email":"nia@example.com"}`, wantStatus: 409, wantCode: "invitation.exists"},
		{name: "invite a member", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/invitations"), body: `{"email":"max@example.com"}`, wantStatus: 409, wantCode: "member.exists"},
		{name: "list", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/invitations"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[struct{ Invitations []Invitation }](t, body); len(got.Invitations) != 1 {
					t.Errorf("invitations = %s", body)
				}
			}},
		{name: "list as a Member", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/invitations"), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "cancel", viewer: olivia, method: "DELETE", path: func(f *orgFixture) string { return "/v1/orgs/acme/invitations/" + f.invitation.ID.String() }, wantStatus: 204},
		{name: "cancel nothing", viewer: olivia, method: "DELETE", path: func(*orgFixture) string { return "/v1/orgs/acme/invitations/" + uuid.New().String() }, wantStatus: 404, wantCode: "invitation.not_found"},
		{name: "mine", viewer: nia, method: "GET", path: fixed("/v1/me/invitations"), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				if got := decode[struct{ Invitations []Invitation }](t, body); len(got.Invitations) != 1 || got.Invitations[0].Id != f.invitation.ID {
					t.Errorf("invitations = %s", body)
				}
			}},
		{name: "accept", viewer: nia, method: "POST", path: func(f *orgFixture) string { return "/v1/me/invitations/" + f.invitation.ID.String() + "/accept" }, wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if o := decode[Organization](t, body); o.Slug != "acme" || len(o.ViewerPermissions) == 0 {
					t.Errorf("organization = %s", body)
				}
			}},
		{name: "accept someone else's", viewer: maxim, method: "POST", path: func(f *orgFixture) string { return "/v1/me/invitations/" + f.invitation.ID.String() + "/accept" }, wantStatus: 404, wantCode: "invitation.not_found"},
		{name: "accept once the inviter left", viewer: nia, method: "POST", path: func(f *orgFixture) string {
			f.store.Grant(f.max.User.ID, auth.RoleOwner, auth.ScopeOrganization, f.acme.ID)
			_ = f.store.Leave(t.Context(), f.olivia.User.ID, f.acme.ID, f.olivia.User.ID, now)
			return "/v1/me/invitations/" + f.invitation.ID.String() + "/accept"
		}, wantStatus: 409, wantCode: "invitation.inviter_gone"},
		{name: "decline", viewer: nia, method: "POST", path: func(f *orgFixture) string { return "/v1/me/invitations/" + f.invitation.ID.String() + "/decline" }, wantStatus: 204},
	})
}

func TestJoinRequestsAPI(t *testing.T) {
	t.Parallel()
	ask := func(f *orgFixture) uuid.UUID {
		req, err := f.service.RequestToJoin(t.Context(), f.nia.User, "acme", "hi")
		if err != nil {
			t.Fatal(err)
		}
		return req.ID
	}
	runOrgCases(t, []orgCase{
		{name: "ask", viewer: nia, method: "POST", path: fixed("/v1/orgs/acme/join-requests"), body: `{"note":"Let me in"}`, wantStatus: 201,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if r := decode[JoinRequest](t, body); r.Note != "Let me in" || r.UserName != "Nia" || r.OrgSlug != "acme" {
					t.Errorf("request = %s", body)
				}
			}},
		{name: "ask without a note", viewer: nia, method: "POST", path: fixed("/v1/orgs/acme/join-requests"), body: `{}`, wantStatus: 201},
		{name: "ask an organization that takes none", viewer: nia, method: "POST", path: func(f *orgFixture) string {
			f.acme.AcceptsJoinRequests = false
			f.store.Orgs[f.acme.ID] = f.acme
			return "/v1/orgs/acme/join-requests"
		}, body: `{}`, wantStatus: 404, wantCode: "organization.not_found"},
		{name: "ask as a member", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/join-requests"), body: `{}`, wantStatus: 409, wantCode: "member.exists"},
		{name: "ask twice", viewer: nia, method: "POST", path: func(f *orgFixture) string { ask(f); return "/v1/orgs/acme/join-requests" }, body: `{}`, wantStatus: 409, wantCode: "join_request.exists"},
		{name: "mine", viewer: nia, method: "GET", path: func(f *orgFixture) string { ask(f); return "/v1/me/join-requests" }, wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[struct{ JoinRequests []JoinRequest }](t, body); len(got.JoinRequests) != 1 {
					t.Errorf("requests = %s", body)
				}
			}},
		{name: "list", viewer: olivia, method: "GET", path: func(f *orgFixture) string { ask(f); return "/v1/orgs/acme/join-requests" }, wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[struct{ JoinRequests []JoinRequest }](t, body); len(got.JoinRequests) != 1 || got.JoinRequests[0].UserName != "Nia" {
					t.Errorf("requests = %s", body)
				}
			}},
		{name: "list as a Member", viewer: maxim, method: "GET", path: fixed("/v1/orgs/acme/join-requests"), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "approve", viewer: olivia, method: "POST", path: func(f *orgFixture) string { return "/v1/orgs/acme/join-requests/" + ask(f).String() + "/approve" }, wantStatus: 204,
			check: func(t *testing.T, f *orgFixture, _ []byte) {
				if m, err := f.store.Member(t.Context(), f.acme.ID, f.nia.User.ID); err != nil || m.Roles[0].ID != auth.RoleMember {
					t.Errorf("Nia = %+v, %v", m, err)
				}
			}},
		{name: "approve as an Owner", viewer: olivia, method: "POST", path: func(f *orgFixture) string { return "/v1/orgs/acme/join-requests/" + ask(f).String() + "/approve" },
			body: `{"roleID":"` + auth.RoleOwner.String() + `"}`, wantStatus: 204},
		{name: "approve as a Member", viewer: maxim, method: "POST", path: func(f *orgFixture) string { return "/v1/orgs/acme/join-requests/" + ask(f).String() + "/approve" }, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "approve nothing", viewer: olivia, method: "POST", path: func(*orgFixture) string { return "/v1/orgs/acme/join-requests/" + uuid.New().String() + "/approve" }, wantStatus: 404, wantCode: "join_request.not_found"},
		{name: "decline", viewer: olivia, method: "POST", path: func(f *orgFixture) string { return "/v1/orgs/acme/join-requests/" + ask(f).String() + "/decline" }, wantStatus: 204},
	})
}

func TestFail(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{name: "validation", err: &orgs.ValidationError{Field: "slug", Code: "slug.invalid", Message: "bad"}, wantStatus: 400, wantCode: "slug.invalid"},
		{name: "forbidden", err: auth.ErrForbidden, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "not found", err: orgs.ErrNotFound, wantStatus: 404, wantCode: "thing.not_found"},
		{name: "not a member", err: orgs.ErrNotMember, wantStatus: 404, wantCode: "member.not_found"},
		{name: "a slug taken", err: orgs.ErrSlugTaken, wantStatus: 409, wantCode: "slug.taken"},
		{name: "the last owner", err: orgs.ErrLastOwner, wantStatus: 409, wantCode: "org.last_owner"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var refused *apiError
			if err := fail(tt.err, "thing"); !errors.As(err, &refused) || refused.status != tt.wantStatus || refused.code != tt.wantCode {
				t.Errorf("fail() = %v, want %d %s", err, tt.wantStatus, tt.wantCode)
			}
		})
	}
	if err := fail(errorString("boom"), "thing"); err == nil || err.Error() != "boom" {
		t.Errorf("fail() of another error = %v, want it as it is", err)
	}
	rec := httptest.NewRecorder()
	internalError(rec, httptest.NewRequest(http.MethodGet, "/v1/orgs/x", nil), refuse(418, "tea.pot", "short and stout"))
	if rec.Code != 418 {
		t.Errorf("a refusal's status = %d, want 418", rec.Code)
	}
	checkBody(t, rec, "", "tea.pot")
}
