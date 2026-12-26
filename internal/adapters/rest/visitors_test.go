package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/google/uuid"

	contract "cobranch.dev/api"
	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/auth"
)

// anyoneReaches are the operations that take no credential: they read nothing of an organization's, or take a password
// of their own. One more must be named here, so that taking none is a choice someone made.
var anyoneReaches = []string{"getVersion", "reportPageViews", "getIssuerDiscovery", "getIssuerKeys", "uploadIssueFile"}

// visitorsReachEverywhere are the operations marked for visitors that name no organization, which read what is public
// across them: a caller with no credential reaches one as a visitor, and one with a credential as themselves, since
// there is no organization for them to visit. One more must be named here, as in anyoneReaches.
var visitorsReachEverywhere = []string{"getHome"}

// TestOperationAdmissions holds every operation of api/openapi.yaml to what it admits. One marked for visitors is a GET
// of an organization's path, or one named in visitorsReachEverywhere, and a caller with no credential reaches it as a
// visitor; one that takes no credential is
// named in anyoneReaches; one for whoever doesn't belong yet is an organization's, named in outsidersReach; any other
// answers 401 to a caller with no credential before its handler runs. A caller with a credential at no organization's
// path reaches every operation as themselves, and with a preview only those marked for visitors, previewing, and those
// that take no credential, as themselves; any other answers 403.
func TestOperationAdmissions(t *testing.T) {
	t.Parallel()
	spec, err := contract.REST()
	if err != nil {
		t.Fatal(err)
	}
	gate := api{}.admit(t.Context(), func(context.Context, string) (auth.Preview, error) { return auth.Preview{OrgID: uuid.New()}, nil })
	signedIn := auth.Authentication{User: auth.User{Principal: auth.Principal{ID: uuid.New(), Kind: auth.KindUser, DisplayName: "Nia"}}}
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			t.Run(op.OperationID, func(t *testing.T) {
				visitors := op.Extensions["x-visitor"] == true
				anyone := op.Security != nil && len(*op.Security) == 0
				checkMarks(t, method, path, op.OperationID, visitors, anyone)
				got := answered(gate, httptest.NewRequest(method, BaseURL+path, nil), method+" "+BaseURL+path)
				want := "401"
				switch {
				case visitors:
					want = servedAsVisitor
				case anyone:
					want = ""
				}
				if got != want {
					t.Errorf("with no credential: %q, want %q", got, want)
				}
				r := httptest.NewRequest(method, BaseURL+path, nil)
				if got := answered(gate, r.WithContext(auth.WithViewer(r.Context(), signedIn)), method+" "+BaseURL+path); got != "" {
					t.Errorf("with a credential: %q, want it served as its caller's", got)
				}
				checkPreviewAdmission(t, gate, method, path, signedIn, visitors, anyone)
			})
		}
	}
}

// TestSignedInVisitorAdmissions holds a signed-in caller who holds nothing at public Acme and website, Nia, to exactly
// what a visitor reaches there: every operation of api/openapi.yaml at their paths that is marked for visitors serves
// her as a visitor, asking to join serves her as herself, and every other answers 404 before its handler runs, the
// access list, API keys, mirrors, spend and every Settings page's data among them. Elsewhere she is herself.
func TestSignedInVisitorAdmissions(t *testing.T) {
	t.Parallel()
	spec, err := contract.REST()
	if err != nil {
		t.Fatal(err)
	}
	f := newOrgFixture(t)
	publicAcme(f)
	f.store.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
	gate := api{orgs: f.service, repos: f.repos}.admit(t.Context(), api{}.preview)
	for path, item := range spec.Paths.Map() {
		for method, op := range item.Operations() {
			t.Run(op.OperationID, func(t *testing.T) {
				r, want := visitedRequest(t, f, method, path, op)
				if got := answered(gate, r, method+" "+BaseURL+path); got != want {
					t.Errorf("as a signed-in visitor: %q, want %q", got, want)
				}
			})
		}
	}
}

// visitedRequest is Nia's request of op, at method and path, at f's public Acme and website when the path names them,
// and what answered says of it: served as a visitor when op is marked for visitors, as herself when it takes no
// credential, is for whoever doesn't belong yet, or reads nothing of an organization's, and refused with 404 otherwise.
func visitedRequest(t *testing.T, f *orgFixture, method, path string, op *openapi3.Operation) (*http.Request, string) {
	r := httptest.NewRequest(method, BaseURL+path, nil).WithContext(auth.WithViewer(t.Context(), f.nia))
	want := ""
	if strings.HasPrefix(path, "/orgs/{org}") {
		r.SetPathValue("org", "acme")
		want = "404"
	}
	if strings.HasPrefix(path, "/orgs/{org}/repos/{repo}") {
		r.SetPathValue("repo", "website")
	}
	switch {
	case op.Extensions["x-visitor"] == true && want == "":
		return r, "" // the home names no organization: she reads it as herself
	case op.Extensions["x-visitor"] == true:
		return r, servedAsVisitor
	case op.Security != nil && len(*op.Security) == 0,
		slices.ContainsFunc(outsidersReach, func(id string) bool { return handlerName(id) == handlerName(op.OperationID) }):
		return r, ""
	}
	return r, want
}

// checkMarks fails the test of the operation operationID, at method and path, unless what marks it admit is one of
// the admissions: visitors on a GET of an organization's path or one named in visitorsReachEverywhere, anyone named in anyoneReaches, or whoever doesn't belong
// yet on an organization's path named in outsidersReach.
func checkMarks(t *testing.T, method, path, operationID string, visitors, anyone bool) {
	t.Helper()
	named := func(list []string) bool {
		return slices.ContainsFunc(list, func(id string) bool { return handlerName(id) == handlerName(operationID) })
	}
	organizations := strings.HasPrefix(path, "/orgs/{org}")
	switch {
	case visitors && anyone:
		t.Fatalf("%s %s is marked for visitors and takes no credential: one or the other", method, path)
	case visitors && (method != http.MethodGet || (!organizations && !named(visitorsReachEverywhere))):
		t.Fatalf("%s %s is marked for visitors: only a GET of an organization's path, or one named in visitorsReachEverywhere, may be", method, path)
	case anyone && !named(anyoneReaches):
		t.Fatalf("%s %s takes no credential: name it in anyoneReaches, or mark it for visitors", method, path)
	case named(outsidersReach) && (visitors || anyone || !organizations):
		t.Fatalf("%s %s is for whoever doesn't belong yet: an organization's, which takes a credential", method, path)
	}
}

// checkPreviewAdmission fails the test of the operation at method and path, marked for visitors or taking no
// credential from anyone, unless a request that asks for a preview reaches it as admit says: from signedIn, a preview
// of an operation for visitors, as their own of one for anyone, and 403 from any other; with no credential, as their
// own of one for anyone, and 401 from any other.
func checkPreviewAdmission(t *testing.T, gate MiddlewareFunc, method, path string, signedIn auth.Authentication, visitors, anyone bool) {
	t.Helper()
	want := map[bool]string{true: "403", false: "401"}
	switch {
	case visitors:
		want[true] = servedAsPreview
	case anyone:
		want[true], want[false] = "", ""
	}
	for _, credential := range []bool{true, false} {
		r := httptest.NewRequest(method, BaseURL+path, nil)
		r.Header.Set(server.PreviewHeader, "acme")
		if credential {
			r = r.WithContext(auth.WithViewer(r.Context(), signedIn))
		}
		if got := answered(gate, r, method+" "+BaseURL+path); got != want[credential] {
			t.Errorf("previewing, with a credential %t: %q, want %q", credential, got, want[credential])
		}
	}
}

// servedAsVisitor is what answered says of a request its handler served as a visitor's, and servedAsPreview as a
// preview's.
const (
	servedAsVisitor = "as a visitor"
	servedAsPreview = "as a preview"
)

// answered serves r, routed to pattern, through gate, and says how: "" when its handler served it as its caller's own,
// servedAsVisitor when as a visitor's, and otherwise the status it was refused with.
func answered(gate MiddlewareFunc, r *http.Request, pattern string) string {
	r.Pattern = pattern
	rec := httptest.NewRecorder()
	how := ""
	gate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		how = "served"
		if auth.Visiting(r.Context()) {
			how = servedAsVisitor
		}
		if _, ok := auth.PreviewOf(r.Context()); ok {
			how = servedAsPreview
		}
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(rec, r)
	switch how {
	case "":
		return strconv.Itoa(rec.Code)
	case "served":
		return ""
	}
	return how
}

// TestVisitors checks who reads as a visitor where an operation reads or acts, and what each operation answers them:
// whoever holds nothing of their own at the public organization the path names, nor on the public repository when it
// names one, reads what is marked for visitors as a visitor, asks to join as themselves, and finds every other
// operation there missing. A private organization or repository, or one that isn't there, has no visitors: its
// services answer whoever holds nothing there.
func TestVisitors(t *testing.T) {
	t.Parallel()
	keyID := uuid.New()
	tests := []struct {
		name      string
		viewer    func(f *orgFixture) *auth.Authentication
		private   bool
		org, repo string
		// want is what a read marked for visitors, asking to join, and an operation marked for neither answer, as
		// answered says.
		want [3]string
	}{
		{name: "no one signed in", org: "acme", repo: "website", want: [3]string{servedAsVisitor, "401", "401"}},
		{name: "an Owner", viewer: olivia, org: "acme", repo: "website"},
		{name: "a Member, at the organization", viewer: maxim, org: "acme"},
		{name: "someone who isn't a member", viewer: nia, org: "acme", repo: "website", want: [3]string{servedAsVisitor, "", "404"}},
		{name: "someone who isn't a member, at the organization", viewer: nia, org: "acme", want: [3]string{servedAsVisitor, "", "404"}},
		{name: "someone who isn't a member, of a private organization", viewer: nia, private: true, org: "acme", repo: "website"},
		{name: "a key with a role on the repository alone, on it", viewer: key(keyID), org: "acme", repo: "website"},
		{name: "a key with a role on the repository alone, at the organization", viewer: key(keyID), org: "acme"},
		{name: "an organization that isn't there", viewer: nia, org: "initech"},
		{name: "a repository that isn't there", viewer: nia, org: "acme", repo: "nothing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newOrgFixture(t)
			f.store.AddUser(keyID, "Deploy script", "")
			f.store.Grant(keyID, auth.RoleReader, auth.ScopeRepository, f.website.ID)
			if !tt.private {
				publicAcme(f)
				f.store.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
			}
			gate := api{orgs: f.service, repos: f.repos}.admit(t.Context(), api{}.preview)
			patterns := [3]string{"GET /v1/orgs/{org}", "POST /v1/orgs/{org}/join-requests", "GET /v1/orgs/{org}/members"}
			if tt.repo != "" {
				patterns[0], patterns[2] = "GET /v1/orgs/{org}/repos/{repo}", "GET /v1/orgs/{org}/repos/{repo}/access"
			}
			for i, pattern := range patterns {
				r := httptest.NewRequest(http.MethodGet, BaseURL+"/orgs/"+tt.org, nil)
				r.SetPathValue("org", tt.org)
				r.SetPathValue("repo", tt.repo)
				if tt.viewer != nil {
					r = r.WithContext(auth.WithViewer(r.Context(), *tt.viewer(f)))
				}
				if got := answered(gate, r, pattern); got != tt.want[i] {
					t.Errorf("%s: %q, want %q", pattern, got, tt.want[i])
				}
			}
		})
	}
}

// key is the API key keyID names, signed in.
func key(keyID uuid.UUID) func(*orgFixture) *auth.Authentication {
	return func(*orgFixture) *auth.Authentication {
		return &auth.Authentication{User: auth.User{Principal: auth.Principal{ID: keyID, Kind: auth.KindAPIKey, DisplayName: "Deploy script"}}}
	}
}

// TestVisitorRateLimits checks that a visitor's requests draw on their address's allowances, of two requests and one
// costly read a minute here: past them an operation answers 429 (rate.limited) with when to ask again, whether its
// caller has a credential or none; a member, and another address, draw nothing of theirs.
func TestVisitorRateLimits(t *testing.T) {
	t.Parallel()
	f := newOrgFixture(t)
	publicAcme(f)
	f.store.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
	gate := server.LimitVisitors(server.NewVisitorLimits(2, 1, 0), api{orgs: f.service, repos: f.repos}.admit(t.Context(), api{}.preview)(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })))
	const repository, blame, diff = "GET /v1/orgs/{org}/repos/{repo}", "GET /v1/orgs/{org}/repos/{repo}/blame",
		"GET /v1/orgs/{org}/repos/{repo}/branches/{branch}/diff"
	for _, ask := range []struct {
		name       string
		viewer     func(f *orgFixture) *auth.Authentication
		remoteAddr string
		pattern    string
		wantStatus int
	}{
		{name: "a costly read", pattern: blame, wantStatus: http.StatusNoContent},
		{name: "a second costly read", pattern: diff, wantStatus: http.StatusTooManyRequests},
		{name: "a third request", pattern: repository, wantStatus: http.StatusTooManyRequests},
		{name: "a signed-in visitor from the same address", viewer: nia, pattern: repository, wantStatus: http.StatusTooManyRequests},
		{name: "a member from the same address", viewer: olivia, pattern: diff, wantStatus: http.StatusNoContent},
		{name: "a visitor from another address", remoteAddr: "198.51.100.1:4711", pattern: diff, wantStatus: http.StatusNoContent},
	} {
		r := httptest.NewRequest(http.MethodGet, BaseURL+"/orgs/acme/repos/website", nil)
		if ask.remoteAddr != "" {
			r.RemoteAddr = ask.remoteAddr
		}
		r.SetPathValue("org", "acme")
		r.SetPathValue("repo", "website")
		r.Pattern = ask.pattern
		if ask.viewer != nil {
			r = r.WithContext(auth.WithViewer(r.Context(), *ask.viewer(f)))
		}
		rec := httptest.NewRecorder()
		gate.ServeHTTP(rec, r)
		limited := rec.Code == http.StatusTooManyRequests
		if rec.Code != ask.wantStatus || limited != (rec.Header().Get("Retry-After") != "") ||
			limited != strings.Contains(rec.Body.String(), `"code":"rate.limited"`) {
			t.Errorf("%s: %d, Retry-After %q: %s; want %d", ask.name, rec.Code, rec.Header().Get("Retry-After"), rec.Body, ask.wantStatus)
		}
	}
}

// TestCostlyReads checks that every operation costlyReads names is one of api/openapi.yaml's, marked for visitors.
func TestCostlyReads(t *testing.T) {
	t.Parallel()
	spec, err := contract.REST()
	if err != nil {
		t.Fatal(err)
	}
	marked := map[string]bool{}
	for _, item := range spec.Paths.Map() {
		for _, op := range item.Operations() {
			marked[handlerName(op.OperationID)] = op.Extensions["x-visitor"] == true
		}
	}
	for _, id := range costlyReads {
		if !marked[handlerName(id)] {
			t.Errorf("costlyReads names %s, which is no operation marked for visitors", id)
		}
	}
}
