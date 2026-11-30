package graphql

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/99designs/gqlgen/graphql"

	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/auth"
)

// previewKey keys a request's previewRequest in its context.
type previewKey struct{}

// errPreviewInvalid refuses a server.PreviewHeader that names neither an organization nor a repository.
var errPreviewInvalid = errors.New(server.PreviewHeader + " names an organization, or an organization and a repository: {org} or {org}/{repo}")

// previewRequest is a request's ask to preview a scope as a visitor (server.PreviewHeader): the scope, and once a field
// visitors read asked for it, the preview, or what refused it, and the kind of what it found or not.
type previewRequest struct {
	scope   string
	resolve func(ctx context.Context, scope string) (auth.Preview, string, error)
	once    sync.Once
	preview auth.Preview
	kind    string
	err     error
}

// asksPreview returns r with the preview it asks for (server.PreviewHeader) in its context, which resolve finds, or
// r when it asks for none.
func asksPreview(r *http.Request, resolve func(ctx context.Context, scope string) (auth.Preview, string, error)) *http.Request {
	scope := r.Header.Get(server.PreviewHeader)
	if scope == "" {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), previewKey{}, &previewRequest{scope: scope, resolve: resolve}))
}

// previewOf returns the function that finds the scope of a preview for the signed-in viewer of its context, once they
// may, with the kind of what it found or not: they find it as themselves, and organizations' or repositories' Preview
// decides.
func previewOf(organizations Organizations, repositories Repositories) func(ctx context.Context, scope string) (auth.Preview, string, error) {
	return func(ctx context.Context, scope string) (auth.Preview, string, error) {
		v, _ := auth.Viewer(ctx)
		orgSlug, repoSlug, inRepository := strings.Cut(scope, "/")
		if orgSlug == "" || (inRepository && (repoSlug == "" || strings.Contains(repoSlug, "/"))) {
			return auth.Preview{}, "", errPreviewInvalid
		}
		org, err := organizations.Get(ctx, v.User, orgSlug)
		if err != nil {
			return auth.Preview{}, "organization", err
		}
		if !inRepository {
			p, err := organizations.Preview(ctx, v.User, org.ID)
			return p, "organization", err
		}
		repo, _, err := repositories.Get(ctx, v.User, org.ID, repoSlug)
		if err != nil {
			return auth.Preview{}, "repository", err
		}
		p, err := repositories.Preview(ctx, v.User, repo.ID)
		return p, "repository", err
	}
}

// admitted returns the context the field fc names runs in for a request that asks for p, or the error that refuses
// it. A preview is someone signed in reading the fields visitors read, as a visitor, with the scope read as public
// (auth.Previewing), and nothing else: any other field answers FORBIDDEN (preview.read_only), whatever the caller may
// do as themselves. A field in anyoneReaches runs as it would.
func (p *previewRequest) admitted(ctx context.Context, fc *graphql.FieldContext) (context.Context, error) {
	_, signedIn := auth.Viewer(ctx)
	switch {
	case slices.Contains(anyoneReaches, fc.Object+"."+fc.Field.Name):
		return ctx, nil
	case !signedIn:
		return nil, signInFirst(ctx)
	case fc.Field.Definition == nil || fc.Field.Definition.Directives.ForName(visitorDirective) == nil:
		return nil, refuse(ctx, forbidden, "preview.read_only", "a preview reads what a visitor may, and does nothing else")
	}
	p.once.Do(func() { p.preview, p.kind, p.err = p.resolve(ctx, p.scope) })
	switch {
	case errors.Is(p.err, errPreviewInvalid):
		return nil, refuse(ctx, badUserInput, "preview.invalid", p.err.Error())
	case errors.Is(p.err, auth.ErrForbidden):
		return nil, refuse(ctx, forbidden, "preview.forbidden", "only who may make it public previews it as a visitor, where it can turn public")
	case p.err != nil:
		return nil, fail(ctx, p.err, p.kind, "previewing")
	}
	return auth.Previewing(ctx, p.preview), nil
}
