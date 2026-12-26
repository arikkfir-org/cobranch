package graphql

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/vektah/gqlparser/v2/ast"

	"cobranch.dev/internal/adapters/postgres/postgrestest"
	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/adapters/stacktest"
	"cobranch.dev/internal/services/auth"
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
	// tokens are the bearer tokens of the callers, by name: Nia, who belongs to no organization, Max, a Member of
	// Acme and Globex's Owner, and Olivia, Acme's Owner. A caller not named here has no credential.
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
	s.handler = server.Authenticate("cobranch-session", s.Sessions, "", NewHandler("v1", "", s.Sessions, s.Orgs, s.Repos, s.Code, s.Issues, s.Chats,
		s.Agents, s.Secrets, s.Mirrors, s.Publication, s.Artifacts, s.Overview))
	return s
}

// answer is a response: the data, and the code of each error.
type answer struct {
	Data   map[string]any
	Errors []struct {
		Message    string
		Extensions struct{ Code string }
	}
}

// codes are the codes of a's errors.
func (a answer) codes() []string {
	var out []string
	for _, e := range a.Errors {
		out = append(out, e.Extensions.Code)
	}
	return out
}

// query answers document for caller, named in tokens or anyone without a credential.
func (s *leakStack) query(t *testing.T, caller, document string) answer {
	t.Helper()
	body, err := json.Marshal(map[string]string{"query": document})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
	r.Header.Set("Content-Type", "application/json")
	if token, ok := s.tokens[caller]; ok {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.handler.ServeHTTP(rec, r)
	var out answer
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: %v", rec.Body, err)
	}
	return out
}

// The documents of the seeded organization and repositories: each reads selection below them.
func acme(selection string) string { return `{ organization(slug: "acme") { ` + selection + ` } }` }
func website(selection string) string {
	return acme(`repository(slug: "website") { ` + selection + ` }`)
}

// TestVisitorsReadOrganizationsAndCode checks what a visitor reads of organizations and code through the API: Acme and
// its public repository website, but no commit of it that no live ref reaches, and nothing of handbook, of Globex, or
// of what no visitor reads anywhere.
func TestVisitorsReadOrganizationsAndCode(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	for _, caller := range []string{"anyone", "nia"} {
		t.Run(caller, func(t *testing.T) {
			s.checkReads(t, caller, organizationAndCodeReads(s.archived))
			s.checkClosed(t, caller)
			s.checkChanges(t, caller, organizationAndCodeChanges())
		})
	}
	t.Run("a visitor holds what everyone does", func(t *testing.T) {
		got := s.query(t, "anyone", acme(`viewerPermissions viewerIssuePermissions membershipRoleID repositories { slug viewerPermissions }`))
		want := map[string]any{"viewerPermissions": []any{"org.view"}, "viewerIssuePermissions": []any{"issues.read"}, "membershipRoleID": nil,
			"repositories": []any{map[string]any{"slug": "website", "viewerPermissions": []any{"issues.read", "repo.read"}}}}
		if len(got.Errors) > 0 || !reflect.DeepEqual(got.Data["organization"], want) {
			t.Errorf("%+v, want %v alone", got, want)
		}
	})
	t.Run("a member reads their private repository, and what no live ref reaches", func(t *testing.T) {
		got := s.query(t, "max", acme(`handbook: repository(slug: "handbook") { branches { name } }
			website: repository(slug: "website") { commit(sha: "`+stacktest.SHA("e")+`") { sha }
				archivedBranch(id: "`+s.archived.Gone.String()+`") { commit { sha } } }`))
		org, _ := got.Data["organization"].(map[string]any)
		website, _ := org["website"].(map[string]any)
		gone, _ := website["archivedBranch"].(map[string]any)
		if len(got.Errors) > 0 || org["handbook"] == nil || website["commit"] == nil || gone["commit"] == nil {
			t.Errorf("%+v, want handbook's branches, the commit and gone's", got)
		}
	})
}

// read is a document and the path of what it reads, by field names and list indexes, which a visitor reads, or else
// finds null.
type read struct {
	document string
	path     []string
	hidden   bool
}

// organizationAndCodeReads are the reads of organizations and code: Acme's, and every field of website's marked for
// visitors, which a visitor reads, but for what no live ref of website reaches; and handbook's and Globex's, which they
// don't. archived are website's archived branches: gone's code is hidden, for no live ref reaches its head.
func organizationAndCodeReads(archived stacktest.Archived) []read {
	a, e, old, gone := stacktest.SHA("a"), stacktest.SHA("e"), archived.Old.String(), archived.Gone.String()
	cases := []read{
		{document: acme(`slug viewerPermissions repositories { slug }`), path: []string{"organization"}},
		{document: acme(`repository(slug: "handbook") { slug }`), path: []string{"organization", "repository"}, hidden: true},
		{document: `{ organization(slug: "globex") { slug } }`, path: []string{"organization"}, hidden: true},
		{document: website(`review(id: "` + uuid.NewString() + `") { id }`), path: []string{"organization", "repository", "review"}, hidden: true},
		{document: website(`commit(sha: "` + e + `") { sha }`), path: []string{"organization", "repository", "commit"}, hidden: true},
		{document: website(`archivedBranch(id: "` + gone + `") { head commit { sha reviews { id } annotations { name } } }`),
			path: []string{"organization", "repository", "archivedBranch", "commit"}, hidden: true},
		{document: website(`archivedBranches(name: "gone") { branches { head commit { sha } } }`),
			path: []string{"organization", "repository", "archivedBranches", "branches", "0", "commit"}, hidden: true},
		{document: website(`archivedBranches(name: "gone") { branches { head } }`),
			path: []string{"organization", "repository", "archivedBranches", "branches", "0", "head"}},
		{document: website(`archivedBranch(id: "` + gone + `") { head }`), path: []string{"organization", "repository", "archivedBranch", "head"}},
	}
	for _, field := range []string{`viewerPermissions`, `branches { name aiReview { state } }`, `branch(name: "feature") { name }`,
		`archivedBranches { archivedCount }`, `archivedBranch(id: "` + old + `") { name }`, `history { nextCursor }`,
		`commit(sha: "` + a + `") { sha annotations { name } reviews { id } }`, `tags { name }`, `tree { __typename }`,
		`treeCommits { __typename }`, `paths { __typename }`, `blob(path: "README.md") { __typename }`, `blame(path: "README.md") { __typename }`,
		`numberedBranch(number: 1) { name }`, `branchDiff(name: "feature") { __typename }`, `branchDiffCounts(name: "feature") { __typename }`,
		`archivedBranchDiff(id: "` + old + `") { __typename }`, `archivedBranchDiffCounts(id: "` + old + `") { __typename }`,
		`commitDiff(sha: "` + a + `") { __typename }`} {
		name, _, _ := strings.Cut(field, "(")
		name, _, _ = strings.Cut(name, " ")
		cases = append(cases, read{document: website(field), path: []string{"organization", "repository", name}})
	}
	return cases
}

// checkReads runs a subtest of each of reads as caller, which checks it reads what is there to read and null for
// what is hidden, and nothing fails.
func (s *leakStack) checkReads(t *testing.T, caller string, reads []read) {
	t.Helper()
	for _, tt := range reads {
		name := strings.Join(tt.path, ".")
		if tt.hidden {
			name = "hidden " + name
		}
		t.Run(name, func(t *testing.T) {
			got := s.query(t, caller, tt.document)
			if len(got.Errors) > 0 || (lookup(got.Data, tt.path...) == nil) != tt.hidden {
				t.Errorf("%s: %+v, want it read (hidden: %t)", tt.document, got, tt.hidden)
			}
		})
	}
}

// lookup is what data holds at path, by field names and list indexes; nil for what isn't there.
func lookup(data any, path ...string) any {
	for _, key := range path {
		switch at := data.(type) {
		case map[string]any:
			data = at[key]
		case []any:
			i, _ := strconv.Atoi(key)
			data = nil
			if i < len(at) {
				data = at[i]
			}
		default:
			return nil
		}
	}
	return data
}

// checkClosed runs a subtest of each field of Acme, website, its branches, runs and environments, and an issue, that
// runs a resolver and isn't marked for visitors, which checks caller is refused it: asked to sign in first, or, signed
// in, as if it weren't there.
func (s *leakStack) checkClosed(t *testing.T, caller string) {
	t.Helper()
	want := notFound
	if caller == "anyone" {
		want = unauthenticated
	}
	schema := NewExecutableSchema(Config{}).Schema()
	for _, at := range []struct {
		object   string
		resolver any
		document func(string) string
	}{
		{"Organization", (*OrganizationResolver)(nil), acme},
		{"Repository", (*RepositoryResolver)(nil), website},
		{"Branch", (*BranchResolver)(nil), func(selection string) string { return website(`branch(name: "feature") { ` + selection + ` }`) }},
		{"ArchivedBranch", (*ArchivedBranchResolver)(nil), func(selection string) string {
			return website(`archivedBranch(id: "` + s.archived.Old.String() + `") { ` + selection + ` }`)
		}},
		{"Run", (*RunResolver)(nil), func(selection string) string {
			return website(fmt.Sprintf(`run(number: %d) { %s }`, s.Run(t, stacktest.Website, "a"), selection))
		}},
		{"Environment", (*EnvironmentResolver)(nil), func(selection string) string {
			return website(`environment(id: "` + s.Environment(t, stacktest.Website, "main").String() + `") { ` + selection + ` }`)
		}},
		{"Issue", (*IssueResolver)(nil), func(selection string) string { return acme(`issue(number: 1) { ` + selection + ` }`) }},
	} {
		for _, field := range closedFields(schema, at.object, reflect.TypeOf(at.resolver).Elem()) {
			t.Run(at.object+"."+field.Name, func(t *testing.T) {
				got := s.query(t, caller, at.document(selection(schema, field)))
				if codes := got.codes(); len(codes) == 0 || slices.ContainsFunc(codes, func(code string) bool { return code != want }) {
					t.Errorf("%+v, want %s alone", got, want)
				}
			})
		}
	}
}

// The IDs of Acme and website, as GraphQL values.
var (
	acmeID    = `"` + stacktest.Acme.String() + `"`
	websiteID = `"` + stacktest.Website.String() + `"`
)

// organizationAndCodeChanges are a few mutations of Acme and website and of website's code.
func organizationAndCodeChanges() []string {
	annotation := valueOf(NewExecutableSchema(Config{}).Schema(), &ast.Type{NamedType: "AnnotationInput"})
	return []string{
		`setOrganizationVisibility(id: ` + acmeID + `, visibility: PRIVATE) { visibility }`,
		`inviteMember(organizationID: ` + acmeID + `, email: "nia@example.com", roleID: "` + auth.RoleMember.String() + `") { id }`,
		`setRepositoryVisibility(id: ` + websiteID + `, visibility: PRIVATE) { visibility }`,
		`mergeBranch(repositoryID: ` + websiteID + `, branch: "feature") { __typename }`,
		`enableAutoMerge(repositoryID: ` + websiteID + `, branch: "feature") { version }`,
		`disableAutoMerge(repositoryID: ` + websiteID + `, branch: "feature")`,
		`archiveBranch(repositoryID: ` + websiteID + `, branch: "feature")`,
		`setAnnotation(repositoryID: ` + websiteID + `, sha: "` + stacktest.SHA("a") + `", name: "ci", input: ` + annotation + `) { id }`,
	}
}

// checkChanges runs a subtest of each of changes, mutations, which checks caller is refused it: asked to sign in
// first, or, signed in, refused by its service, which what Anonymous's grants give everyone never passes.
func (s *leakStack) checkChanges(t *testing.T, caller string, changes []string) {
	t.Helper()
	for _, change := range changes {
		name, _, _ := strings.Cut(change, "(")
		t.Run(name, func(t *testing.T) {
			got := s.query(t, caller, `mutation { `+change+` }`)
			refused := func(code string) bool { return code == forbidden || code == notFound }
			if caller == "anyone" {
				refused = func(code string) bool { return code == unauthenticated }
			}
			if codes := got.codes(); len(codes) == 0 || got.Data != nil || slices.ContainsFunc(codes, func(code string) bool { return !refused(code) }) {
				t.Errorf("%+v, want it refused", got)
			}
		})
	}
}

// closedFields are the fields of object that run a resolver, a method of resolver, and aren't marked for visitors.
func closedFields(schema *ast.Schema, object string, resolver reflect.Type) []*ast.FieldDefinition {
	var out []*ast.FieldDefinition
	for _, field := range schema.Types[object].Fields {
		resolved := false
		for i := range resolver.NumMethod() {
			resolved = resolved || strings.EqualFold(resolver.Method(i).Name, field.Name)
		}
		if resolved && field.Directives.ForName(visitorDirective) == nil {
			out = append(out, field)
		}
	}
	return out
}

// selection asks for field with a value of each argument it requires, and its __typename where it is an object's.
func selection(schema *ast.Schema, field *ast.FieldDefinition) string {
	var args []string
	for _, arg := range field.Arguments {
		if arg.Type.NonNull && arg.DefaultValue == nil {
			args = append(args, arg.Name+": "+valueOf(schema, arg.Type))
		}
	}
	out := field.Name
	if len(args) > 0 {
		out += "(" + strings.Join(args, ", ") + ")"
	}
	if def := schema.Types[field.Type.Name()]; def != nil && def.Kind != ast.Scalar && def.Kind != ast.Enum {
		out += " { __typename }"
	}
	return out
}

// valueOf is a value of typ, with a value of each field it requires where it is an input.
func valueOf(schema *ast.Schema, typ *ast.Type) string {
	if typ.Elem != nil {
		return "[" + valueOf(schema, typ.Elem) + "]"
	}
	def := schema.Types[typ.NamedType]
	switch def.Kind {
	case ast.Enum:
		return def.EnumValues[0].Name
	case ast.InputObject:
		var fields []string
		for _, field := range def.Fields {
			if field.Type.NonNull && field.DefaultValue == nil {
				fields = append(fields, field.Name+": "+valueOf(schema, field.Type))
			}
		}
		return "{" + strings.Join(fields, ", ") + "}"
	}
	switch typ.NamedType {
	case "Int", "Int64", "Float":
		return "1"
	case "Boolean":
		return "true"
	case "ID":
		return `"` + uuid.NewString() + `"`
	case "Time":
		return `"2026-01-01T00:00:00Z"`
	case "Map":
		return "{}"
	}
	return `"x"`
}
