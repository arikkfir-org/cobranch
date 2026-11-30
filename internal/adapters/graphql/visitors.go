package graphql

import (
	"context"
	"slices"

	"github.com/99designs/gqlgen/graphql"

	"cobranch.dev/internal/services/auth"
)

// anyoneReaches are the fields that take no credential and read nothing of an organization's, by their object and name:
// one more must be named here, so that taking none is a choice someone made.
var anyoneReaches = []string{"Query.version", "Query.viewer"}

// visitorDirective is the directive that marks a field visitors read (api/graphql/schema.graphqls).
const visitorDirective = "visitor"

// admit is the field middleware that holds every field that runs a resolver to whom it admits, before the resolver
// runs: a caller with no credential reaches only the fields marked for visitors (@visitor), as a visitor
// (auth.AsVisitor), and those named in anyoneReaches; a caller with a credential reaches every field as themselves, and
// its services answer them. A field's children run in the context its middleware passes on, so that a visitor's read
// stays a visitor's below it. A field that runs no resolver shows what its parent read.
func admit(ctx context.Context, next graphql.Resolver) (any, error) {
	fc := graphql.GetFieldContext(ctx)
	if fc == nil || !fc.IsResolver {
		return next(ctx)
	}
	ctx, err := admitted(ctx, fc)
	if err != nil {
		return nil, err
	}
	return next(ctx)
}

// admitted returns the context the field fc names runs in, which admits whom admit says, or the error that refuses it;
// a request that asks for a preview (asksPreview) is admitted as the preview's.
func admitted(ctx context.Context, fc *graphql.FieldContext) (context.Context, error) {
	if p, ok := ctx.Value(previewKey{}).(*previewRequest); ok {
		return p.admitted(ctx, fc)
	}
	_, signedIn := auth.Viewer(ctx)
	switch {
	case signedIn, slices.Contains(anyoneReaches, fc.Object+"."+fc.Field.Name):
		return ctx, nil
	case fc.Field.Definition != nil && fc.Field.Definition.Directives.ForName(visitorDirective) != nil:
		return auth.AsVisitor(ctx), nil
	}
	return nil, signInFirst(ctx)
}
