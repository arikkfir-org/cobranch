package graphql

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/99designs/gqlgen/graphql"
	"github.com/google/uuid"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"

	"cobranch.dev/internal/services/auth"
)

// TestFieldAdmissions holds every field of api/graphql/ to what it admits. One marked for visitors is read, never a
// mutation, and a caller with no credential reads it as a visitor; one that takes no credential is a query's, named in
// anyoneReaches; any other answers UNAUTHENTICATED to a caller with no credential before its resolver runs. A caller
// with a credential reaches every field as themselves.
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

// checkAdmission checks the field of object def defines admits whom its marks say: a caller with no credential so, and
// a caller with one as themselves.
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
	fc := fieldOf(object, def)
	if got := admittedAs(t.Context(), fc); got != want {
		t.Errorf("with no credential: %q, want %q", got, want)
	}
	signedIn := auth.WithViewer(t.Context(), auth.Authentication{User: auth.User{Principal: auth.Principal{ID: uuid.New(), Kind: auth.KindUser}}})
	if got := admittedAs(signedIn, fc); got != "" {
		t.Errorf("with a credential: %q, want it served as its caller's", got)
	}
	checkPreviewAdmission(t, signedIn, fc, marked, anyone)
}

// checkPreviewAdmission checks the field fc names, marked for visitors or taking no credential from anyone, admits a
// request that asks for a preview as admitted says: from the caller of signedIn, a field for visitors as a preview's,
// one for anyone as their own, and any other FORBIDDEN; with no credential, one for anyone as theirs, and any other
// UNAUTHENTICATED.
func checkPreviewAdmission(t *testing.T, signedIn context.Context, fc *graphql.FieldContext, marked, anyone bool) {
	t.Helper()
	want := map[bool]string{true: forbidden, false: unauthenticated}
	switch {
	case marked:
		want[true] = servedAsPreview
	case anyone:
		want[true], want[false] = "", ""
	}
	resolve := func(context.Context, string) (auth.Preview, string, error) { return auth.Preview{OrgID: uuid.New()}, "organization", nil }
	for credential, ctx := range map[bool]context.Context{true: signedIn, false: t.Context()} {
		ctx = context.WithValue(ctx, previewKey{}, &previewRequest{scope: "acme", resolve: resolve})
		if got := admittedAs(ctx, fc); got != want[credential] {
			t.Errorf("previewing, with a credential %t: %q, want %q", credential, got, want[credential])
		}
	}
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

// admittedAs runs the field fc names through the gate and says how it was let through: "" as its caller's own,
// servedAsVisitor as a visitor's, servedAsPreview as a preview's, or else the code of the error that refused it.
func admittedAs(ctx context.Context, fc *graphql.FieldContext) string {
	ctx, err := admitted(graphql.WithFieldContext(ctx, fc), fc)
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

// fieldOf is the context of a field of object that runs a resolver, defined by def.
func fieldOf(object string, def *ast.FieldDefinition) *graphql.FieldContext {
	return &graphql.FieldContext{Object: object, Field: graphql.CollectedField{Field: &ast.Field{Name: def.Name, Definition: def}}, IsResolver: true}
}
