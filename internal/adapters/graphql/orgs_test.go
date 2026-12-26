package graphql

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/markdown"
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
func emptyOrgs() *orgs.Service {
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
}

func viewerOf(name, email string) auth.Authentication {
	return auth.Authentication{User: auth.User{Principal: auth.Principal{ID: uuid.New(), Kind: auth.KindUser, DisplayName: name},
		Emails: []auth.Email{{Email: email, Verified: true}}}}
}

func newOrgFixture() *orgFixture {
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
	if err := f.repoStore.Create(context.Background(), f.olivia.User.ID, f.website, 0); err != nil {
		panic(err)
	}
	f.codeStore, f.objects = codetest.NewStore(), codetest.NewObjects()
	f.code = code.NewService(f.codeStore, f.objects, markdown.New(nil, nil), auth.NewAuthorizer(store))
	f.setUpSecrets(store)
	f.setUpReviewers(store)
	f.artifactStore = artifactstest.NewStore(store)
	f.artifactStore.Now, f.artifactStore.RepoSlugs[f.website.ID] = now, "website"
	f.artifacts = artifacts.NewService(f.artifactStore, auth.NewAuthorizer(store), markdown.New(nil, nil))
	f.overviewStore = overviewtest.NewStore()
	f.overview = overview.NewService(f.overviewStore, auth.NewAuthorizer(store))
	f.push = code.Push{ID: uuid.New(), Pusher: &code.Principal{ID: f.olivia.User.ID, DisplayName: "Olivia"}, Transport: git.TransportHTTPS, At: now,
		Branches: []string{"main"}}
	f.codeStore.Line(f.website.ID, f.push, shaOf("a"), shaOf("b"), shaOf("c"))
	f.codeStore.Line(f.website.ID, f.push, shaOf("a"), shaOf("d"))
	f.addBranches()
	f.codeStore.TagList[f.website.ID] = []code.Tag{{Name: "v1.0.0", Target: shaOf("b")}}
	f.codeStore.SlugList[f.website.ID] = [2]string{"acme", "website"}
	f.codeStore.ActivityList[f.acme.ID] = websiteActivity(f)
	f.addChats()
	f.addAgents()
	f.commitObjects()
	f.issueStore = issuestest.NewStore(store)
	f.issueStore.Repos[f.website.ID] = f.website
	f.issueStore.Agents[f.scout.ID] = f.acme.ID
	f.issueStore.TaskOf, f.agentStore.IssueOf = issuestest.TasksOf(f.agentStore.KeptTasks), f.issueStore.Named
	store.AddUser(f.scout.ID, f.scout.Name)
	f.issues = issues.NewService(f.issueStore, markdown.New(nil, nil), auth.NewAuthorizer(store)).WithAgents(f.agents, f.agentStore)
	f.issues.SetClock(func() time.Time { return now })
	return f
}

// addBranches gives the website its main, a blocked feature merged once before it moved on, and a feature/login whose
// settings are wrong.
func (f *orgFixture) addBranches() {
	f.codeStore.SetBranch(f.website.ID, "main", shaOf("c"))
	f.codeStore.SetBranch(f.website.ID, "feature", shaOf("d"))
	f.codeStore.SetBranch(f.website.ID, "feature/login", shaOf("c"))
	f.codeStore.UpdateBranch(f.website.ID, "main", func(b *code.Branch) {
		b.Requirements = &git.Requirements{Branch: "main", Annotations: []string{"ci/build"}}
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

// addChats gives the fixture the chats' service, with the Console at https://cobranch.test, over a store that knows the
// people, website's commits and the chat of its feature/login branch, at c, and that of Acme's first issue, ACME-1, once
// a test creates it.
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
	f.chatStore.SetIssue(chats.Subject{OrgID: f.acme.ID, Number: 1, IssueIdentifier: "ACME-1", IssueRepoID: f.website.ID, OrgSlug: "acme"})
	f.chats = chats.NewService(f.chatStore, f.notifier, markdown.New(nil, nil), auth.NewAuthorizer(f.store)).
		WithLines(&chatstest.Lines{Head: shaOf("c")}).WithConsoleURL("https://cobranch.test")
}

// setUpSecrets gives the fixture the secrets' and webhooks' services, on stores that see the organizations', sealing in
// plain sight, and the webhooks' naming things under https://api.example.com.
func (f *orgFixture) setUpSecrets(store *orgstest.Store) {
	f.secretStore = secretstest.NewStore(store)
	f.secrets = secrets.NewService(f.secretStore, auth.NewAuthorizer(store), authtest.Sealer{})
	f.mirrorStore = mirrorstest.NewStore(store)
	f.publicationStore = publicationtest.NewStore(store)
	f.publication = publication.NewService(f.publicationStore, auth.NewAuthorizer(store))
	f.mirrors = mirrors.NewService(f.mirrorStore, auth.NewAuthorizer(store)).WithChecks(f.publication)
	f.service.WithChecks(f.publication)
	f.repos.WithChecks(f.publication)
	f.webhookStore = webhookstest.NewStore(store)
	f.webhooks = webhooks.NewService(f.webhookStore, auth.NewAuthorizer(store), authtest.Sealer{}).WithRESTURL("https://api.example.com")
}

// shaOf is the object name of 40 letter's.
func shaOf(letter string) string { return strings.Repeat(letter, 40) }

// query serves one GraphQL document as viewer and returns the response's body.
func (f *orgFixture) query(viewer *auth.Authentication, document string) string {
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"query":`+jsonString(document)+`}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	as(viewer, NewHandler("v1", "", nil, f.service, f.repos, f.code, f.issues, f.chats, f.agents, f.secrets, f.mirrors, f.publication, f.artifacts, f.overview,
		WithWebhooks(f.webhooks), WithReviewers(f.reviewers))).ServeHTTP(rec, req)
	return rec.Body.String()
}

type orgCase struct {
	name     string
	viewer   func(f *orgFixture) *auth.Authentication
	document func(f *orgFixture) string
	// want are substrings of the response; wantCode an error's code, wantReason its reason.
	want                 []string
	wantCode, wantReason string
	// check, when set, checks what else the case expects once the response is in.
	check func(t *testing.T, f *orgFixture, body string)
	// before, when set, readies the fixture before the query.
	before func(f *orgFixture)
}

func runOrgCases(t *testing.T, cases []orgCase) {
	t.Helper()
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) { runOrgCase(t, tt) })
	}
}

// runOrgCase runs one case on a fixture of its own.
func runOrgCase(t *testing.T, tt orgCase) {
	t.Helper()
	f := newOrgFixture()
	if tt.before != nil {
		tt.before(f)
	}
	var viewer *auth.Authentication
	if tt.viewer != nil {
		viewer = tt.viewer(f)
	}
	body := f.query(viewer, tt.document(f))
	if tt.wantCode == "" && tt.wantReason == "" && strings.Contains(body, `"errors"`) {
		t.Errorf("body = %s, want no errors", body)
	}
	for _, w := range tt.wanted() {
		if !strings.Contains(body, w) {
			t.Errorf("body = %s, want %s in it", body, w)
		}
	}
	if tt.check != nil {
		tt.check(t, f, body)
	}
}

// wanted is every substring the response must hold: want, plus the error's code and reason when the case expects one.
func (tt orgCase) wanted() []string {
	want := tt.want
	if tt.wantCode != "" {
		want = append(want, `"code":"`+tt.wantCode+`"`)
	}
	if tt.wantReason != "" {
		want = append(want, `"reason":"`+tt.wantReason+`"`)
	}
	return want
}

func olivia(f *orgFixture) *auth.Authentication { return &f.olivia }
func maxim(f *orgFixture) *auth.Authentication  { return &f.max }
func nia(f *orgFixture) *auth.Authentication    { return &f.nia }

// developer is Max, who develops website and so reads and writes its issues.
func developer(f *orgFixture) *auth.Authentication {
	f.store.Grant(f.max.User.ID, auth.RoleDeveloper, auth.ScopeRepository, f.website.ID)
	return &f.max
}
func fixed(document string) func(*orgFixture) string {
	return func(*orgFixture) string { return document }
}

func TestOrganizationQueries(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "the viewer's organizations and permissions", viewer: olivia,
			document: fixed(`{ viewer { permissions organizations { slug name viewerPermissions acceptsJoinRequests } } }`),
			want:     []string{`"permissions":[]`, `"slug":"acme"`, `"org.manage"`, `"acceptsJoinRequests":true`}},
		{name: "Nia may create organizations", viewer: nia, document: fixed(`{ viewer { permissions organizations { slug } invitations { organizationSlug email } } }`),
			want: []string{`"permissions":["orgs.create"]`, `"organizations":[]`, `"organizationSlug":"acme","email":"nia@example.com"`}},
		{name: "an organization by a former slug", viewer: maxim, document: fixed(`{ organization(slug: "acme-corp") { slug members { displayName roles { name } } } }`),
			want: []string{`"slug":"acme"`, `"displayName":"Max","roles":[{"name":"Member"}]`, `"displayName":"Olivia","roles":[{"name":"Owner"}]`}},
		{name: "an organization the viewer isn't in", viewer: nia, document: fixed(`{ organization(slug: "acme") { slug } }`), want: []string{`{"data":{"organization":null}}`}},
		{name: "a public organization a visitor reads without its settings", viewer: nia,
			before: func(f *orgFixture) {
				f.store.AllowPublicAccess(true)
				f.store.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
			},
			document: fixed(`{ organization(slug: "acme") { slug issueKey viewerPermissions membershipRoleID acceptsJoinRequests providers } }`),
			want:     []string{`{"slug":"acme","issueKey":null,"viewerPermissions":["org.view"],"membershipRoleID":null,"acceptsJoinRequests":null,"providers":null}`}},
		{name: "a member reads its settings", viewer: maxim, document: fixed(`{ organization(slug: "acme") { membershipRoleID acceptsJoinRequests } }`),
			want: []string{`"acceptsJoinRequests":true`, `"membershipRoleID":"` + auth.RoleMember.String() + `"`}},
		{name: "a member may not list invitations", viewer: maxim, document: fixed(`{ organization(slug: "acme") { invitations { email } } }`), wantCode: forbidden},
		{name: "an Owner lists invitations", viewer: olivia, document: fixed(`{ organization(slug: "acme") { invitations { email roleID } joinRequests { id } } }`),
			want: []string{`"email":"nia@example.com"`, `"joinRequests":[]`}},
		{name: "roles and permissions", viewer: maxim, document: fixed(`{ permissions(scope: ORGANIZATION) organization(slug: "acme") { roles { name builtIn organizationID } } }`),
			want: []string{`"permissions":["org.view","org.read","org.manage"`, `{"name":"Owner","builtIn":true,"organizationID":null}`, `{"name":"Manager","builtIn":false,"organizationID":null}`}},
		{name: "anonymous, of a private organization", document: fixed(`{ organization(slug: "acme") { slug } }`), want: []string{`{"data":{"organization":null}}`}},
		{name: "anonymous, of a public organization's members", before: publicAcme, document: fixed(`{ organization(slug: "acme") { slug members { displayName } } }`),
			wantCode: unauthenticated},
	})
}

func TestOrganizationMutations(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "create", viewer: nia, document: fixed(`mutation { createOrganization(slug: "globex", name: "Globex") { slug viewerPermissions } }`),
			want: []string{`"slug":"globex"`, `"org.manage"`}},
		{name: "create without the permission", viewer: maxim, document: fixed(`mutation { createOrganization(slug: "globex", name: "Globex") { slug } }`), wantCode: forbidden},
		{name: "create with a taken slug", viewer: nia, document: fixed(`mutation { createOrganization(slug: "acme-corp", name: "Acme") { slug } }`), wantCode: conflict, wantReason: "slug.taken"},
		{name: "create with a bad slug", viewer: nia, document: fixed(`mutation { createOrganization(slug: "Acme!", name: "Acme") { slug } }`), wantCode: badUserInput, wantReason: "slug.invalid"},
		{name: "update", viewer: olivia, document: func(f *orgFixture) string {
			return `mutation { updateOrganization(id: "` + f.acme.ID.String() + `", input: {slug: "acme-inc", name: "Acme Inc", membershipRoleID: "` + auth.RoleGuest.String() + `", acceptsJoinRequests: false, providers: ["google"]}) { slug name providers acceptsJoinRequests } }`
		}, want: []string{`"slug":"acme-inc","name":"Acme Inc","providers":["google"],"acceptsJoinRequests":false`}},
		{name: "update at its version", viewer: olivia, document: func(f *orgFixture) string {
			return `mutation { updateOrganization(id: "` + f.acme.ID.String() + `", input: {slug: "acme", name: "Acme Inc", membershipRoleID: "` + auth.RoleMember.String() + `", acceptsJoinRequests: true}, expectedVersion: 1) { name version } }`
		}, want: []string{`"name":"Acme Inc","version":2`}},
		{name: "update one that changed", viewer: olivia, document: func(f *orgFixture) string {
			return `mutation { updateOrganization(id: "` + f.acme.ID.String() + `", input: {slug: "acme", name: "Acme Inc", membershipRoleID: "` + auth.RoleMember.String() + `", acceptsJoinRequests: true}, expectedVersion: 2) { name } }`
		}, wantCode: conflict, wantReason: "precondition.failed"},
		{name: "update as a member", viewer: maxim, document: func(f *orgFixture) string {
			return `mutation { updateOrganization(id: "` + f.acme.ID.String() + `", input: {slug: "acme", name: "Acme", membershipRoleID: "` + auth.RoleMember.String() + `", acceptsJoinRequests: true}) { slug } }`
		}, wantCode: forbidden},
		{name: "update nonsense", viewer: olivia, document: fixed(`mutation { updateOrganization(id: "nope", input: {slug: "acme", name: "Acme", membershipRoleID: "x", acceptsJoinRequests: true}) { slug } }`),
			wantCode: notFound, wantReason: "organization.not_found"},
	})
}

// deleteAcme is the mutation that deletes Acme, with args after its ID.
func deleteAcme(args string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		return `mutation { deleteOrganization(id: "` + f.acme.ID.String() + `"` + args + `) }`
	}
}

func TestOrganizationDeletion(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "its version", viewer: maxim, document: fixed(`{ organization(slug: "acme") { version } }`), want: []string{`"version":1`}},
		{name: "delete", viewer: olivia, document: deleteAcme(`, expectedVersion: 1`), want: []string{`"deleteOrganization":true`},
			check: func(t *testing.T, f *orgFixture, _ string) {
				if d, ok := f.store.Deleting[f.acme.ID]; !ok || d.By != f.olivia.User.ID {
					t.Errorf("Deleting = %+v, %t, want Acme for Olivia", d, ok)
				}
				if body := f.query(&f.olivia, `{ organization(slug: "acme") { slug } }`); !strings.Contains(body, `"organization":null`) {
					t.Errorf("a deleted organization = %s, want none", body)
				}
			}},
		{name: "delete whichever version", viewer: olivia, document: deleteAcme(``), want: []string{`"deleteOrganization":true`}},
		{name: "delete one that changed", viewer: olivia, document: deleteAcme(`, expectedVersion: 2`), wantCode: conflict, wantReason: "precondition.failed"},
		{name: "delete as a member", viewer: maxim, document: deleteAcme(``), wantCode: forbidden},
		{name: "delete as an outsider", viewer: nia, document: deleteAcme(``), wantCode: notFound, wantReason: "organization.not_found"},
		{name: "delete nonsense", viewer: olivia, document: fixed(`mutation { deleteOrganization(id: "nope") }`), wantCode: notFound, wantReason: "organization.not_found"},
		{name: "delete as anonymous", document: deleteAcme(``), wantCode: unauthenticated},
	})
}

func TestMembershipMutations(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "invite", viewer: olivia, document: func(f *orgFixture) string {
			return `mutation { inviteMember(organizationID: "` + f.acme.ID.String() + `", email: "Pat@Example.com", roleID: "` + auth.RoleGuest.String() + `") { email organizationSlug } }`
		}, want: []string{`"email":"pat@example.com","organizationSlug":"acme"`}},
		{name: "invite as a member", viewer: maxim, document: func(f *orgFixture) string {
			return `mutation { inviteMember(organizationID: "` + f.acme.ID.String() + `", email: "pat@example.com", roleID: "` + auth.RoleGuest.String() + `") { email } }`
		}, wantCode: forbidden},
		{name: "invite twice", viewer: olivia, document: func(f *orgFixture) string {
			return `mutation { inviteMember(organizationID: "` + f.acme.ID.String() + `", email: "nia@example.com", roleID: "` + auth.RoleGuest.String() + `") { email } }`
		}, wantCode: conflict, wantReason: "invitation.exists"},
		{name: "accept", viewer: nia, document: func(f *orgFixture) string {
			return `mutation { acceptInvitation(id: "` + f.invitation.ID.String() + `") { slug viewerPermissions } }`
		}, want: []string{`"slug":"acme","viewerPermissions":["agents.assign","agents.create","org.read","org.view","repos.create"]`}},
		{name: "accept another's invitation", viewer: maxim, document: func(f *orgFixture) string {
			return `mutation { acceptInvitation(id: "` + f.invitation.ID.String() + `") { slug } }`
		}, wantCode: notFound, wantReason: "invitation.not_found"},
		{name: "decline", viewer: nia, document: func(f *orgFixture) string {
			return `mutation { declineInvitation(id: "` + f.invitation.ID.String() + `") }`
		}, want: []string{`{"data":{"declineInvitation":true}}`}},
		{name: "cancel", viewer: olivia, document: func(f *orgFixture) string {
			return `mutation { cancelInvitation(organizationID: "` + f.acme.ID.String() + `", id: "` + f.invitation.ID.String() + `") }`
		}, want: []string{`{"data":{"cancelInvitation":true}}`}},
		{name: "request to join", viewer: nia, document: fixed(`mutation { requestToJoin(slug: "acme", note: "Hi") { organizationSlug userName note } }`),
			want: []string{`"organizationSlug":"acme","userName":"Nia","note":"Hi"`}},
		{name: "request to join an unknown organization", viewer: nia, document: fixed(`mutation { requestToJoin(slug: "nope") { id } }`), wantCode: notFound},
		{name: "leave", viewer: maxim, document: func(f *orgFixture) string {
			return `mutation { leaveOrganization(id: "` + f.acme.ID.String() + `") }`
		}, want: []string{`{"data":{"leaveOrganization":true}}`}},
		{name: "the last Owner can't leave", viewer: olivia, document: func(f *orgFixture) string {
			return `mutation { leaveOrganization(id: "` + f.acme.ID.String() + `") }`
		}, wantCode: conflict, wantReason: "org.last_owner"},
		{name: "remove a member", viewer: olivia, document: func(f *orgFixture) string {
			return `mutation { removeMember(organizationID: "` + f.acme.ID.String() + `", userID: "` + f.max.User.ID.String() + `") }`
		}, want: []string{`{"data":{"removeMember":true}}`}},
		{name: "remove as a member", viewer: maxim, document: func(f *orgFixture) string {
			return `mutation { removeMember(organizationID: "` + f.acme.ID.String() + `", userID: "` + f.olivia.User.ID.String() + `") }`
		}, wantCode: forbidden},
	})
}

func TestJoinRequestMutations(t *testing.T) {
	request := func(f *orgFixture) orgs.JoinRequest {
		req := orgs.JoinRequest{ID: uuid.New(), OrgID: f.acme.ID, OrgSlug: "acme", OrgName: "Acme", UserID: f.nia.User.ID, UserName: "Nia",
			State: orgs.StatePending, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}
		f.store.Reqs[req.ID] = req
		return req
	}
	runOrgCases(t, []orgCase{
		{name: "approve", viewer: olivia, document: func(f *orgFixture) string {
			return `mutation { approveJoinRequest(organizationID: "` + f.acme.ID.String() + `", id: "` + request(f).ID.String() + `", roleID: "` + auth.RoleMember.String() + `") }`
		}, want: []string{`{"data":{"approveJoinRequest":true}}`}},
		{name: "approve as a member", viewer: maxim, document: func(f *orgFixture) string {
			return `mutation { approveJoinRequest(organizationID: "` + f.acme.ID.String() + `", id: "` + request(f).ID.String() + `", roleID: "` + auth.RoleMember.String() + `") }`
		}, wantCode: forbidden},
		{name: "decline", viewer: olivia, document: func(f *orgFixture) string {
			return `mutation { declineJoinRequest(organizationID: "` + f.acme.ID.String() + `", id: "` + request(f).ID.String() + `") }`
		}, want: []string{`{"data":{"declineJoinRequest":true}}`}},
		{name: "decline nonsense", viewer: olivia, document: func(f *orgFixture) string {
			return `mutation { declineJoinRequest(organizationID: "` + f.acme.ID.String() + `", id: "nope") }`
		}, wantCode: notFound, wantReason: "join request.not_found"},
		{name: "the viewer's requests", viewer: func(f *orgFixture) *auth.Authentication { request(f); return &f.nia },
			document: fixed(`{ viewer { joinRequests { organizationSlug userName } } }`), want: []string{`"organizationSlug":"acme","userName":"Nia"`}},
	})
}

func TestOrganizationsSubscription(t *testing.T) {
	t.Parallel()
	f := newOrgFixture()
	notifier := &orgstest.Notifier{}
	f.service.WithNotifier(notifier)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv := httptest.NewServer(as(&f.nia, NewHandler("v1", "https://console.example.com", nil, f.service, f.repos, f.code, f.issues, f.chats, f.agents, f.secrets, f.mirrors, f.publication, f.artifacts, f.overview)))
	defer srv.Close()
	conn, err := dialWS(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), "https://console.example.com")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }() // the test is done with it
	c := &wsClient{t: t, ctx: ctx, conn: conn}
	c.subscribe(`subscription { organizations { slug viewerPermissions } }`)
	if m := c.read(); m.Type != "next" || string(m.Payload) != `{"data":{"organizations":[]}}` {
		t.Fatalf("first list = %s %s, want none", m.Type, m.Payload)
	}
	if body := f.query(&f.nia, `mutation { createOrganization(slug: "initech", name: "Initech") { id } }`); strings.Contains(body, `"errors"`) {
		t.Fatal(body)
	}
	notifier.Wake(f.nia.User.ID)
	if m := c.read(); m.Type != "next" || !strings.Contains(string(m.Payload), `{"slug":"initech","viewerPermissions":[`) {
		t.Fatalf("list after creating one = %s %s, want Initech", m.Type, m.Payload)
	}
}

// TestOrganizationsLeaveOutWhatTheViewerMayNotRead checks that a member whose roles were all revoked gets the list
// without that organization, as the subscription and REST answer it, rather than an error for its permissions.
func TestOrganizationsLeaveOutWhatTheViewerMayNotRead(t *testing.T) {
	t.Parallel()
	f := newOrgFixture()
	f.store.Grants = slices.DeleteFunc(f.store.Grants, func(g orgstest.Grant) bool { return g.Principal == f.max.User.ID })
	if body := f.query(&f.max, `{ viewer { organizations { slug viewerPermissions } } }`); body != `{"data":{"viewer":{"organizations":[]}}}` {
		t.Errorf("organizations of a member who may no longer read Acme = %s, want none", body)
	}
}
