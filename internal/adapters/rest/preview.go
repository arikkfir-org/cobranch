package rest

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/auth"
)

// The refusals of a preview.
var (
	errPreviewForbidden = refuse(http.StatusForbidden, "preview.forbidden",
		"Only who may make it public previews it as a visitor, where it can turn public.")
	errPreviewReadOnly = refuse(http.StatusForbidden, "preview.read_only", "A preview reads what a visitor may, and does nothing else.")
	errPreviewInvalid  = refuse(http.StatusBadRequest, "preview.invalid",
		server.PreviewHeader+" names an organization, or an organization and a repository: {org} or {org}/{repo}.")
)

// previewer returns the scope a request's viewer asks to preview, by the value of server.PreviewHeader, once they may,
// or the error that refuses them.
type previewer func(ctx context.Context, scope string) (auth.Preview, error)

// preview returns the scope that the signed-in viewer of ctx asks to preview, by the value of server.PreviewHeader,
// once they may: they find it as themselves, and the organizations' or the repositories' service decides, so that an
// organization they can't see answers 404 and one they may not make public 403 (preview.forbidden).
func (a api) preview(ctx context.Context, scope string) (auth.Preview, error) {
	v, ok := auth.Viewer(ctx)
	if !ok {
		return auth.Preview{}, errUnauthenticated
	}
	orgSlug, repoSlug, inRepository := strings.Cut(scope, "/")
	if orgSlug == "" || (inRepository && (repoSlug == "" || strings.Contains(repoSlug, "/"))) {
		return auth.Preview{}, errPreviewInvalid
	}
	org, err := a.orgs.Get(ctx, v.User, orgSlug)
	if err != nil {
		return auth.Preview{}, fail(err, "organization")
	}
	if !inRepository {
		p, err := a.orgs.Preview(ctx, v.User, org.ID)
		return p, previewFailed(err, "organization")
	}
	repo, _, err := a.repos.Get(ctx, v.User, org.ID, repoSlug)
	if err != nil {
		return auth.Preview{}, fail(err, "repository")
	}
	p, err := a.repos.Preview(ctx, v.User, repo.ID)
	return p, previewFailed(err, "repository")
}

// previewFailed maps what refused a preview to its problem: forbidden is preview.forbidden, whatever forbade it.
func previewFailed(err error, kind string) error {
	if errors.Is(err, auth.ErrForbidden) {
		return errPreviewForbidden
	}
	if err != nil {
		return fail(err, kind)
	}
	return nil
}

// previewed returns the context an operation that admits admission runs in for a request that asks to preview scope,
// or the error that refuses it. A preview is someone signed in reading what a visitor may, as a visitor, with the scope
// read as public (auth.Previewing), and nothing else: an operation visitors don't reach answers 403
// (preview.read_only), whatever the caller may do as themselves. One that reads nothing of an organization's runs as
// it would.
func previewed(ctx context.Context, admission admission, scope string, preview previewer) (context.Context, error) {
	_, signedIn := auth.Viewer(ctx)
	switch {
	case admission == admitsAnyone:
		return ctx, nil
	case !signedIn:
		return nil, errUnauthenticated
	case admission == admitsSignedIn, admission == admitsOutsiders:
		return nil, errPreviewReadOnly
	}
	p, err := preview(ctx, scope)
	if err != nil {
		return nil, err
	}
	return auth.Previewing(ctx, p), nil
}
