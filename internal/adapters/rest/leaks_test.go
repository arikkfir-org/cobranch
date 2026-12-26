package rest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/postgrestest"
	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/adapters/stacktest"
)

// TestMain runs the package's tests, then drops the template database the leak tests copy.
func TestMain(m *testing.M) {
	os.Exit(postgrestest.Main(m))
}

// leakStack is the API over a seeded database (stacktest) in which Acme and website are public, with code pushed to
// website, to handbook, Acme's private repository, and to Globex's ledger, and the callers that read it.
type leakStack struct {
	*stacktest.Stack
	handler http.Handler
	// tokens are the bearer tokens of the callers, by name: Nia, who belongs to no organization, and Max, a Member of
	// Acme and Globex's Owner. A caller not named here has no credential.
	tokens map[string]string
	// archived are website's archived branches.
	archived stacktest.Archived
}

// newLeakStack returns the API over a new stack with code pushed to it (stacktest.Stack.PushCode).
func newLeakStack(t *testing.T) *leakStack {
	t.Helper()
	s := &leakStack{Stack: stacktest.New(t)}
	s.archived = s.PushCode(t)
	s.tokens = map[string]string{"nia": s.Token(t, stacktest.Nia), "max": s.Token(t, stacktest.Max), "olivia": s.Token(t, stacktest.Olivia)}
	s.handler = server.Authenticate("cobranch-session", s.Sessions, "", NewHandler("v1", s.Sessions, s.Orgs, s.Repos, s.Code, s.Issues, s.Chats,
		s.Agents, s.Secrets, s.Mirrors, s.Publication, s.Artifacts, s.Overview))
	return s
}

// call answers method at path for caller, named in tokens or anyone without a credential.
func (s *leakStack) call(caller, method, path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	if token, ok := s.tokens[caller]; ok {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, r)
	return rec
}

// leak is a request and what each caller gets: anyone with no credential, and Nia, signed in and a member of nothing.
type leak struct {
	method, path string
	anyone, nia  int
}

// read is a GET of path that both callers read.
func read(path string) leak {
	return leak{method: http.MethodGet, path: path, anyone: http.StatusOK, nia: http.StatusOK}
}

// hidden is a GET of path, marked for visitors, of what isn't public: not found for both.
func hidden(path string) leak {
	return leak{method: http.MethodGet, path: path, anyone: http.StatusNotFound, nia: http.StatusNotFound}
}

// closed is a request to an operation not marked for visitors: sign in first, and for Nia, who visits there, as if
// it weren't there.
func closed(method, path string) leak {
	return leak{method: method, path: path, anyone: http.StatusUnauthorized, nia: http.StatusNotFound}
}

// The paths of the seeded repositories.
const (
	websitePath  = "/v1/orgs/acme/repos/website"
	handbookPath = "/v1/orgs/acme/repos/handbook"
	ledgerPath   = "/v1/orgs/globex/repos/ledger"
)

// TestVisitorsReadOrganizationsAndCode checks what a visitor reads of organizations and code through the API: Acme and
// its public repository website, but no commit of it that no live ref reaches, and nothing of handbook, of Globex, or
// of what no visitor reads anywhere.
func TestVisitorsReadOrganizationsAndCode(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	s.check(t, append(organizationAndCodeReads(), closedToVisitors()...))
	old, gone := websitePath+"/archived-branches/"+s.archived.Old.String(), websitePath+"/archived-branches/"+s.archived.Gone.String()
	s.check(t, []leak{read(websitePath + "/archived-branches"), read(old), read(old + "/diff"), read(old + "/diff-counts"), read(gone),
		hidden(gone + "/diff"), hidden(gone + "/diff-counts")})
	t.Run("a visitor reads no commit of an archived head that no live ref reaches", s.checkArchivedCommits)
	t.Run("a visitor reads a branch with the issue it works on", s.checkBranchIssues)
	t.Run("a visitor lists the public repositories alone", func(t *testing.T) {
		var body struct{ Repositories []Repository }
		decodeInto(t, s.call("anyone", http.MethodGet, "/v1/orgs/acme/repos"), &body)
		if len(body.Repositories) != 1 || body.Repositories[0].Slug != "website" {
			t.Errorf("repositories = %+v, want website alone", body.Repositories)
		}
	})
	t.Run("a visitor holds what everyone does", func(t *testing.T) {
		var org Organization
		decodeInto(t, s.call("nia", http.MethodGet, "/v1/orgs/acme"), &org)
		var repo Repository
		decodeInto(t, s.call("anyone", http.MethodGet, websitePath), &repo)
		if !slices.Equal(org.ViewerPermissions, []string{"org.view"}) || !slices.Equal(repo.ViewerPermissions, []string{"issues.read", "repo.read"}) ||
			org.MembershipRoleID != nil {
			t.Errorf("organization = %+v, repository = %+v; want org.view alone and no settings, then issues.read and repo.read", org, repo)
		}
	})
	t.Run("a member reads their private repository, and what no live ref reaches", func(t *testing.T) {
		for _, path := range []string{handbookPath + "/branches", websitePath + "/commits/" + stacktest.SHA("e")} {
			if rec := s.call("max", http.MethodGet, path); rec.Code != http.StatusOK {
				t.Errorf("%s: status = %d, want 200: %s", path, rec.Code, rec.Body)
			}
		}
	})
}

// checkArchivedCommits checks that a visitor, and someone signed in who belongs to neither organization, read gone,
// listed and on its own, without the commit at its head, which no live ref reaches, and a member reads it with it.
func (s *leakStack) checkArchivedCommits(t *testing.T) {
	gone := websitePath + "/archived-branches/" + s.archived.Gone.String()
	for caller, wantCommit := range map[string]bool{"anyone": false, "nia": false, "max": true} {
		var b ArchivedBranch
		decodeInto(t, s.call(caller, http.MethodGet, gone), &b)
		var page struct{ Branches []ArchivedBranch }
		decodeInto(t, s.call(caller, http.MethodGet, websitePath+"/archived-branches?name=gone"), &page)
		if (b.Commit != nil) != wantCommit || len(page.Branches) != 1 || (page.Branches[0].Commit != nil) != wantCommit {
			t.Errorf("%s: %+v, listed as %+v; want its commit: %t", caller, b, page.Branches, wantCommit)
		}
	}
}

// checkBranchIssues checks that a visitor, someone signed in who belongs to neither organization and a member read
// feature and old, archived, with the one issue they work on, ACME-2, website's.
func (s *leakStack) checkBranchIssues(t *testing.T) {
	for _, caller := range []string{"anyone", "nia", "max"} {
		var b Branch
		decodeInto(t, s.call(caller, http.MethodGet, websitePath+"/branches/feature"), &b)
		var a ArchivedBranch
		decodeInto(t, s.call(caller, http.MethodGet, websitePath+"/archived-branches/"+s.archived.Old.String()), &a)
		if b.Issues == nil || a.Issues == nil || len(*b.Issues) != 1 || len(*a.Issues) != 1 || (*b.Issues)[0].Identifier != "ACME-2" ||
			(*a.Issues)[0].Identifier != "ACME-2" {
			t.Errorf("%s: feature's issues %+v, old's %+v; want ACME-2 for both", caller, b.Issues, a.Issues)
		}
	}
}

// check runs a subtest of each of cases, which asks it as each caller and checks the status each gets.
func (s *leakStack) check(t *testing.T, cases []leak) {
	t.Helper()
	for _, tt := range cases {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			for caller, want := range map[string]int{"anyone": tt.anyone, "nia": tt.nia} {
				if rec := s.call(caller, tt.method, tt.path); rec.Code != want {
					t.Errorf("%s: status = %d, want %d: %s", caller, rec.Code, want, rec.Body)
				}
			}
		})
	}
}

// organizationAndCodeReads are the reads of organizations and code: Acme and website's, which a visitor reads, but
// for what no live ref of website reaches, and handbook's and Globex's, which they don't.
func organizationAndCodeReads() []leak {
	cases := []leak{
		read("/v1/orgs/acme"), read("/v1/orgs/acme/repos"), read(websitePath),
		hidden("/v1/orgs/globex"), hidden(handbookPath), hidden(ledgerPath), hidden("/v1/orgs/globex/repos"),
	}
	for _, at := range []struct {
		repo   string
		letter string
		read   func(string) leak
	}{{websitePath, "a", read}, {handbookPath, "c", hidden}, {ledgerPath, "d", hidden}} {
		sha := stacktest.SHA(at.letter)
		for _, path := range []string{"/branches", "/branches/main", "/branch-numbers/1", "/commits", "/commits/" + sha, "/commits/" + sha + "/annotations",
			"/commits/" + sha + "/reviews", "/commits/" + sha + "/diff", "/tags", "/tree?ref=main", "/tree/commits?ref=main",
			"/paths?ref=main", "/blob?ref=main&path=README.md", "/raw?ref=main&path=README.md", "/blame?ref=main&path=README.md",
			"/markdown-diff?head=main&path=README.md"} {
			cases = append(cases, at.read(at.repo+path))
		}
	}
	e := stacktest.SHA("e")
	return append(cases, read(websitePath+"/branches/feature/diff"), read(websitePath+"/branches/feature/diff-counts"),
		hidden(websitePath+"/reviews/"+uuid.NewString()), hidden(websitePath+"/commits/"+e), hidden(websitePath+"/commits/"+e+"/annotations"),
		hidden(websitePath+"/commits/"+e+"/reviews"))
}

// closedToVisitors are requests to Acme and website that no visitor reaches: the organization's people, roles, keys,
// secrets, agents, spend, usage, activity and private conversations, every Settings page's data, and every change.
func closedToVisitors() []leak {
	const acme, website = "/v1/orgs/acme", websitePath
	var cases []leak
	for _, path := range []string{"/members", "/roles", "/api-keys", "/secrets", "/agents", "/tasks", "/spend", "/usage", "/overview",
		"/attention", "/activity", "/conversation", "/model-providers", "/models", "/invitations", "/join-requests", "/publication-checks"} {
		cases = append(cases, closed(http.MethodGet, acme+path))
	}
	for _, path := range []string{"/access", "/roles", "/secrets", "/mirrors", "/mirror-connection?url=https://github.com/acme/website", "/publication-checks", "/conversation", "/branches/main/viewed",
		"/deleted-branches/gone"} {
		cases = append(cases, closed(http.MethodGet, website+path))
	}
	return append(cases, closed(http.MethodPatch, acme), closed(http.MethodDelete, acme),
		closed(http.MethodPost, acme+"/repos"), closed(http.MethodPatch, website),
		closed(http.MethodPost, website+"/branches/feature/merge"),
		closed(http.MethodGet, website+"/branches/feature/auto-merge"), closed(http.MethodPut, website+"/branches/feature/auto-merge"),
		closed(http.MethodDelete, website+"/branches/feature/auto-merge"),
		closed(http.MethodDelete, website+"/branches/feature"),
		closed(http.MethodPut, website+"/commits/"+stacktest.SHA("a")+"/annotations/ci"),
		closed(http.MethodPost, website+"/commits/"+stacktest.SHA("a")+"/reviews"))
}

// decodeInto decodes rec's JSON body into v, failing the test unless rec answered 200.
func decodeInto(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatal(err)
	}
}
