package graphql

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/99designs/gqlgen/graphql"
	"github.com/google/uuid"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"

	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/auth"
)

// TestFieldAdmissions holds every field of api/graphql/ to what it admits. One marked for visitors is read, never a
// mutation, and a caller with no credential reads it as a visitor; one that takes no credential is a query's, named in
// anyoneReaches; any other answers UNAUTHENTICATED to a caller with no credential before its resolver runs.
func TestFieldAdmissions(t *testing.T) {
	schema := NewExecutableSchema(Config{}).Schema()
	for _, name := range anyoneReaches {
		object, field, _ := strings.Cut(name, ".")
		if def := schema.Types[object]; def == nil || def.Fields.ForName(field) == nil {
			t.Errorf("anyoneReaches names %s, which the schema doesn't have", name)
		}
	}
	for _, def := range schema.Types {
		if def.Kind != ast.Object || strings.HasPrefix(def.Name, "__") {
			continue
		}
		for _, field := range def.Fields {
			if !strings.HasPrefix(field.Name, "__") {
				t.Run(def.Name+"."+field.Name, func(t *testing.T) { checkAdmission(t, def.Name, field) })
			}
		}
	}
}

// TestCostlyReads checks that every field costlyReads names is one of api/graphql/'s, marked for visitors.
func TestCostlyReads(t *testing.T) {
	schema := NewExecutableSchema(Config{}).Schema()
	for _, name := range costlyReads {
		object, field, _ := strings.Cut(name, ".")
		def := schema.Types[object]
		if def == nil || def.Fields.ForName(field) == nil || def.Fields.ForName(field).Directives.ForName(visitorDirective) == nil {
			t.Errorf("costlyReads names %s, which is no field marked for visitors", name)
		}
	}
}

// checkAdmission checks the field of object def defines admits whom its marks say, and a caller with no credential so.
func checkAdmission(t *testing.T, object string, def *ast.FieldDefinition) {
	t.Helper()
	marked := def.Directives.ForName(visitorDirective) != nil
	anyone := slices.Contains(anyoneReaches, object+"."+def.Name)
	checkMarks(t, object, def.Name, marked, anyone)
	want := unauthenticated
	switch {
	case marked:
		want = servedAsVisitor
	case anyone:
		want = ""
	}
	fc := fieldOf(object, def, nil, nil)
	if got := admittedAs(t.Context(), &Resolver{}, fc); got != want {
		t.Errorf("with no credential: %q, want %q", got, want)
	}
	signedIn := auth.Authentication{User: auth.User{Principal: auth.Principal{ID: uuid.New(), Kind: auth.KindUser}}}
	if got := admittedAs(auth.WithViewer(t.Context(), signedIn), &Resolver{}, fc); got != "" {
		t.Errorf("with a credential: %q, want it served as its caller's", got)
	}
	checkPreviewAdmission(t, signedIn, fc, marked, anyone)
}

// checkPreviewAdmission checks the field fc names, marked for visitors or taking no credential from anyone, admits a
// request that asks for a preview as admitted says: from signedIn, a field for visitors as a preview's,
// one for anyone as their own, and any other FORBIDDEN; with no credential, one for anyone as theirs, and any other
// UNAUTHENTICATED.
func checkPreviewAdmission(t *testing.T, signedIn auth.Authentication, fc *graphql.FieldContext, marked, anyone bool) {
	t.Helper()
	want := map[bool]string{true: forbidden, false: unauthenticated}
	switch {
	case marked:
		want[true] = servedAsPreview
	case anyone:
		want[true], want[false] = "", ""
	}
	resolve := func(context.Context, string) (auth.Preview, string, error) {
		return auth.Preview{OrgID: uuid.New()}, "organization", nil
	}
	for _, credential := range []bool{true, false} {
		ctx := asksPreview(t.Context(), "acme", resolve)
		if credential {
			ctx = auth.WithViewer(ctx, signedIn)
		}
		if got := admittedAs(ctx, &Resolver{}, fc); got != want[credential] {
			t.Errorf("previewing, with a credential %t: %q, want %q", credential, got, want[credential])
		}
	}
}

// TestSignedInVisitorFieldAdmissions holds a signed-in caller who holds nothing at public Acme and website, Nia, to
// exactly what a visitor reads there: every field below Acme, and every query's and subscription's that names Acme or
// website, reads as a visitor's when it is marked for visitors and answers NOT_FOUND before its resolver runs when it
// isn't, who reaches the website, its keys and secrets, and spend and settings among them. A mutation's service answers
// her as herself, and refuses her, whose permissions only read.
func TestSignedInVisitorFieldAdmissions(t *testing.T) {
	f := visitedFixture(uuid.New(), true, true)
	r := &Resolver{Orgs: f.service, Repos: f.repos}
	ctx := auth.WithViewer(t.Context(), *nia(f))
	for _, def := range NewExecutableSchema(Config{}).Schema().Types {
		if def.Kind != ast.Object || strings.HasPrefix(def.Name, "__") {
			continue
		}
		for _, field := range def.Fields {
			if !strings.HasPrefix(field.Name, "__") {
				t.Run(def.Name+"."+field.Name, func(t *testing.T) {
					fc, want := visitedField(f, def.Name, field)
					if got := admittedAs(ctx, r, fc); got != want {
						t.Errorf("as a signed-in visitor: %q, want %q", got, want)
					}
				})
			}
		}
	}
}

// visitedField is the field of object def defines as a visitor reads it at f's public Acme and website, and what
// admittedAs says of it there: a field of a query, a mutation or a subscription names Acme's slug and Acme's or the
// website's ID where it takes one, and any other field reads below Acme. One that reads nothing of an organization's,
// a mutation, and one named in anyoneReaches serve their caller as themselves.
func visitedField(f *orgFixture, object string, def *ast.FieldDefinition) (*graphql.FieldContext, string) {
	root := object == "Query" || object == "Mutation" || object == "Subscription"
	named := object == "Query" && def.Name == "organization"
	fc := fieldOf(object, def, &graphql.FieldContext{Object: "Query",
		Result: &Organization{ID: f.acme.ID.String(), Slug: "acme", Visibility: OrganizationVisibilityPublic}}, nil)
	if root {
		ids := map[string]any{"organizationID": f.acme.ID.String(), "repositoryID": f.website.ID.String()}
		args := map[string]any{"slug": "acme"}
		for _, arg := range def.Arguments {
			if id, ok := ids[arg.Name]; ok {
				args[arg.Name], named = id, true
			}
		}
		fc = fieldOf(object, def, nil, args)
	}
	switch {
	case slices.Contains(anyoneReaches, object+"."+def.Name), object == "Mutation", root && !named:
		return fc, ""
	case def.Directives.ForName(visitorDirective) != nil:
		return fc, servedAsVisitor
	}
	return fc, notFound
}

// checkMarks fails the test of the field name of object unless what marks it admit is one of the admissions: visitors
// on a field that reads, or anyone on a query's named in anyoneReaches.
func checkMarks(t *testing.T, object, name string, visitors, anyone bool) {
	t.Helper()
	switch {
	case visitors && anyone:
		t.Fatalf("%s.%s is marked for visitors and named in anyoneReaches: one or the other", object, name)
	case visitors && object == "Mutation":
		t.Fatalf("%s.%s is marked for visitors, who change nothing", object, name)
	case anyone && object != "Query":
		t.Fatalf("%s.%s is named in anyoneReaches: only a query's may be", object, name)
	}
}

// servedAsVisitor is what admittedAs says of a field the gate let through as a visitor's, and servedAsPreview as a
// preview's.
const (
	servedAsVisitor = "as a visitor"
	servedAsPreview = "as a preview"
)

// admittedAs runs the field fc names through r's gate and says how it was let through: "" as its caller's own,
// servedAsVisitor as a visitor's, servedAsPreview as a preview's, or else the code of the error that refused it.
func admittedAs(ctx context.Context, r *Resolver, fc *graphql.FieldContext) string {
	ctx, err := r.admitted(within(ctx, fc), fc)
	var refusal *gqlerror.Error
	switch {
	case errors.As(err, &refusal):
		code, _ := refusal.Extensions["code"].(string)
		return code
	case err != nil:
		return err.Error()
	}
	if _, ok := auth.PreviewOf(ctx); ok {
		return servedAsPreview
	}
	if auth.Visiting(ctx) {
		return servedAsVisitor
	}
	return ""
}

// within is ctx inside the field fc names and those above it, as the executor nests them.
func within(ctx context.Context, fc *graphql.FieldContext) context.Context {
	if fc.Parent != nil {
		ctx = within(ctx, fc.Parent)
	}
	return graphql.WithFieldContext(ctx, fc)
}

// fieldOf is the context of a field of object that runs a resolver, defined by def, below parent, with args.
func fieldOf(object string, def *ast.FieldDefinition, parent *graphql.FieldContext, args map[string]any) *graphql.FieldContext {
	return &graphql.FieldContext{Object: object, Field: graphql.CollectedField{Field: &ast.Field{Name: def.Name, Definition: def}},
		IsResolver: true, Parent: parent, Args: args}
}

// TestVisitors checks who reads as a visitor where a field reads, and what each field answers them: whoever holds
// nothing of their own at the public organization the field reads, nor on the public repository when it reads one,
// reads what is marked for visitors as a visitor and finds every other field there missing. A private organization or
// repository, or one that isn't there, has no visitors, nor does a field that reads nothing of an organization's: their
// services answer whoever holds nothing there.
func TestVisitors(t *testing.T) {
	keyID := uuid.New()
	tests := []struct {
		name   string
		viewer func(f *orgFixture) *auth.Authentication
		// private keeps Acme private, and websitePrivate the website.
		private, websitePrivate bool
		// at is where the fields read: below Acme, below the website, below the website as a list shows it, or
		// Query.organization of slug beside Query.installation.
		at, slug string
		// visiting has the fields run below one read as a visitor.
		visiting bool
		// want is what a field marked for visitors and one marked for neither answer, as admittedAs says.
		want [2]string
	}{
		{name: "no one signed in", at: "repository", want: [2]string{servedAsVisitor, unauthenticated}},
		{name: "no one signed in, by slug", at: "query", slug: "acme", want: [2]string{servedAsVisitor, unauthenticated}},
		{name: "an Owner", viewer: olivia, at: "repository"},
		{name: "a Member, at the organization", viewer: maxim, at: "organization"},
		{name: "a Member, by slug", viewer: maxim, at: "query", slug: "acme"},
		{name: "someone who isn't a member", viewer: nia, at: "repository", want: [2]string{servedAsVisitor, notFound}},
		{name: "someone who isn't a member, in a list", viewer: nia, at: "listed repository", want: [2]string{servedAsVisitor, notFound}},
		{name: "someone who isn't a member, at the organization", viewer: nia, at: "organization", want: [2]string{servedAsVisitor, notFound}},
		{name: "someone who isn't a member, by slug", viewer: nia, at: "query", slug: "acme", want: [2]string{servedAsVisitor, ""}},
		{name: "someone who isn't a member, below a visitor's read", viewer: nia, private: true, at: "repository", visiting: true,
			want: [2]string{servedAsVisitor, notFound}},
		{name: "someone who isn't a member, of a private organization", viewer: nia, private: true, at: "repository"},
		{name: "someone who isn't a member, of a private organization, by slug", viewer: nia, private: true, at: "query", slug: "acme"},
		{name: "someone who isn't a member, of a private repository", viewer: nia, websitePrivate: true, at: "repository"},
		{name: "a key with a role on the repository alone, on it", viewer: key(keyID), at: "repository"},
		{name: "a key with a role on the repository alone, at the organization", viewer: key(keyID), at: "organization"},
		{name: "an organization that isn't there", viewer: nia, at: "query", slug: "initech"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := visitedFixture(keyID, !tt.private, !tt.private && !tt.websitePrivate)
			ctx := t.Context()
			if tt.viewer != nil {
				ctx = auth.WithViewer(ctx, *tt.viewer(f))
			}
			if tt.visiting {
				ctx = auth.AsVisitor(ctx)
			}
			r := &Resolver{Orgs: f.service, Repos: f.repos}
			for i, field := range fieldsAt(f, tt.at, tt.slug, !tt.private, !tt.private && !tt.websitePrivate) {
				if got := admittedAs(ctx, r, field); got != tt.want[i] {
					t.Errorf("%s.%s: %q, want %q", field.Object, field.Field.Name, got, tt.want[i])
				}
			}
		})
	}
}

// TestVisitorsByID checks who follows a chat as a visitor, where a subscription names its repository or its
// organization by ID: whoever holds nothing at the public repository or organization it names, and no one where it is
// private, an ID names nothing, or the caller belongs.
func TestVisitorsByID(t *testing.T) {
	tests := []struct {
		name                    string
		viewer                  func(f *orgFixture) *auth.Authentication
		private, websitePrivate bool
		// id is the ID the subscriptions name, of the website and of Acme unless set.
		id string
		// want is what following a branch's chat, by the website's ID, and an issue's, by Acme's, answer, as
		// admittedAs says.
		want [2]string
	}{
		{name: "someone who isn't a member", viewer: nia, want: [2]string{servedAsVisitor, servedAsVisitor}},
		{name: "a Member", viewer: maxim},
		{name: "someone who isn't a member, of a private organization", viewer: nia, private: true},
		{name: "someone who isn't a member, of a private repository", viewer: nia, websitePrivate: true, want: [2]string{"", servedAsVisitor}},
		{name: "an ID of nothing", viewer: nia, id: uuid.NewString()},
		{name: "an ID that is no UUID", viewer: nia, id: "nope"},
	}
	schema := NewExecutableSchema(Config{}).Schema()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := visitedFixture(uuid.New(), !tt.private, !tt.private && !tt.websitePrivate)
			r := &Resolver{Orgs: f.service, Repos: f.repos}
			ctx := auth.WithViewer(t.Context(), *tt.viewer(f))
			for i, follows := range []struct{ field, arg, id string }{
				{"chatUpdates", "repositoryID", f.website.ID.String()}, {"issueChatUpdates", "organizationID", f.acme.ID.String()},
			} {
				id := follows.id
				if tt.id != "" {
					id = tt.id
				}
				fc := fieldOf("Subscription", schema.Types["Subscription"].Fields.ForName(follows.field), nil, map[string]any{follows.arg: id})
				if got := admittedAs(ctx, r, fc); got != tt.want[i] {
					t.Errorf("%s: %q, want %q", follows.field, got, tt.want[i])
				}
			}
		})
	}
}

// visitedFixture is the organizations' fixture with keyID an API key with Reader on the website alone, Acme public
// where acmePublic says, and the website where websitePublic does.
func visitedFixture(keyID uuid.UUID, acmePublic, websitePublic bool) *orgFixture {
	f := newOrgFixture()
	f.store.AddUser(keyID, "Deploy script")
	f.store.Grant(keyID, auth.RoleReader, auth.ScopeRepository, f.website.ID)
	if acmePublic {
		f.store.AllowPublicAccess(true)
		f.store.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
	}
	if websitePublic {
		f.store.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
	}
	return f
}

// fieldsAt are a field marked for visitors and one marked for neither that read at: Organization.repositories and
// members below Acme, Repository.branches and access below the website, or Query.organization of slug and
// Query.installation; Acme and the website show as public as acmePublic and websitePublic say.
func fieldsAt(f *orgFixture, at, slug string, acmePublic, websitePublic bool) [2]*graphql.FieldContext {
	schema := NewExecutableSchema(Config{}).Schema()
	defined := func(object, name string) *ast.FieldDefinition { return schema.Types[object].Fields.ForName(name) }
	acme := &Organization{ID: f.acme.ID.String(), Slug: "acme", Visibility: OrganizationVisibilityPrivate}
	if acmePublic {
		acme.Visibility = OrganizationVisibilityPublic
	}
	website := &Repository{ID: f.website.ID.String(), OrganizationID: f.acme.ID.String(), Slug: "website", Visibility: RepositoryVisibilityPrivate}
	if websitePublic {
		website.Visibility = RepositoryVisibilityPublic
	}
	switch at {
	case "organization":
		parent := &graphql.FieldContext{Object: "Query", Result: acme}
		return [2]*graphql.FieldContext{fieldOf("Organization", defined("Organization", "repositories"), parent, nil),
			fieldOf("Organization", defined("Organization", "members"), parent, nil)}
	case "repository", "listed repository":
		parent := &graphql.FieldContext{Object: "Organization", Result: website}
		if at == "listed repository" {
			parent = &graphql.FieldContext{Parent: &graphql.FieldContext{Object: "Organization", Result: []*Repository{website}}, Result: &website}
		}
		return [2]*graphql.FieldContext{fieldOf("Repository", defined("Repository", "branches"), parent, nil),
			fieldOf("Repository", defined("Repository", "access"), parent, nil)}
	}
	return [2]*graphql.FieldContext{fieldOf("Query", defined("Query", "organization"), nil, map[string]any{"slug": slug}),
		fieldOf("Query", defined("Query", "installation"), nil, nil)}
}

// key is the API key keyID names, signed in.
func key(keyID uuid.UUID) func(*orgFixture) *auth.Authentication {
	return func(*orgFixture) *auth.Authentication {
		return &auth.Authentication{User: auth.User{Principal: auth.Principal{ID: keyID, Kind: auth.KindAPIKey, DisplayName: "Deploy script"}}}
	}
}

// TestDecisions checks that an operation decides where its viewer visits once, and that a failed decision is decided
// again.
func TestDecisions(t *testing.T) {
	tests := []struct {
		name string
		// decided are the decisions the fields share, or none.
		decided *decisions
		// failFirst has the first decision fail.
		failFirst bool
		wantCount int
	}{
		{name: "once an operation", decided: &decisions{byAt: map[string]bool{}}, wantCount: 1},
		{name: "again after a failure", decided: &decisions{byAt: map[string]bool{}}, failFirst: true, wantCount: 2},
		{name: "every time without decisions", wantCount: 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			count := 0
			decide := func() (bool, error) {
				count++
				if tt.failFirst && count == 1 {
					return false, errors.New("the store is gone")
				}
				return true, nil
			}
			for range 3 {
				_, _ = tt.decided.of("repository website", decide) // a failure is counted, not answered
			}
			if count != tt.wantCount {
				t.Errorf("decided %d times, want %d", count, tt.wantCount)
			}
		})
	}
}

// TestVisitorRateLimits checks that a visitor's operations draw on their address's allowances, of two requests and one
// costly read a minute here: an operation draws one request however many fields it reads, and each costly field one
// costly read; past them a field answers RATE_LIMITED. A member draws nothing.
func TestVisitorRateLimits(t *testing.T) {
	f := visitedFixture(uuid.New(), true, true)
	r := &Resolver{Orgs: f.service, Repos: f.repos}
	var limited context.Context
	server.LimitVisitors(server.NewVisitorLimits(2, 1, 0), http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		limited = req.Context()
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	schema := NewExecutableSchema(Config{}).Schema()
	website := &graphql.FieldContext{Object: "Organization", Result: &Repository{ID: f.website.ID.String(), OrganizationID: f.acme.ID.String(),
		Slug: "website", Visibility: RepositoryVisibilityPublic}}
	for _, operation := range []struct {
		name   string
		viewer func(f *orgFixture) *auth.Authentication
		fields []string
		want   []string
	}{
		{name: "a visitor's costly reads", fields: []string{"branches", "blame", "commitDiff"}, want: []string{"", "", rateLimited}},
		{name: "a visitor's second operation", fields: []string{"branches", "tags"}, want: []string{"", ""}},
		{name: "a visitor's third operation", fields: []string{"branches"}, want: []string{rateLimited}},
		{name: "a member's", viewer: olivia, fields: []string{"blame", "commitDiff"}, want: []string{"", ""}},
	} {
		ctx := context.WithValue(limited, visitsKey{}, &decisions{byAt: map[string]bool{}})
		if operation.viewer != nil {
			ctx = auth.WithViewer(ctx, *operation.viewer(f))
		}
		for i, name := range operation.fields {
			fc := fieldOf("Repository", schema.Types["Repository"].Fields.ForName(name), website, nil)
			_, err := r.admit(within(ctx, fc), func(context.Context) (any, error) { return true, nil })
			var refusal *gqlerror.Error
			code := ""
			if errors.As(err, &refusal) {
				code, _ = refusal.Extensions["code"].(string)
			}
			if code != operation.want[i] {
				t.Errorf("%s: %s: %v, want %q", operation.name, name, err, operation.want[i])
			}
		}
	}
}
