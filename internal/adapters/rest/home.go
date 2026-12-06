package rest

import (
	"context"
	"errors"
	"time"

	"github.com/oapi-codegen/nullable"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/repos"
)

// GetHome answers the installation's home as the viewer sees it, or 304 while it is what If-None-Match names.
func (a api) GetHome(ctx context.Context, req GetHomeRequestObject) (GetHomeResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	var yoursAfter, publicAfter string
	if req.Params.YoursAfter != nil {
		yoursAfter = *req.Params.YoursAfter
	}
	if req.Params.PublicAfter != nil {
		publicAfter = *req.Params.PublicAfter
	}
	home, err := a.repos.Home(ctx, v, yoursAfter, publicAfter)
	if errors.Is(err, auth.ErrUnauthenticated) {
		return nil, errUnauthenticated
	}
	if err != nil {
		return nil, fail(err, "home")
	}
	out := GetHome200JSONResponse{Body: Home{Yours: homeGroup(home.Yours), Public: homeGroup(home.Public)}}
	answer, _, err := listAnswer("home", out.Body, req.Params.IfNoneMatch,
		func(etag string) GetHomeResponseObject { out.Headers.ETag = etag; return out },
		func(etag string) GetHomeResponseObject {
			return GetHome304Response{Headers: GetHome304ResponseHeaders{ETag: etag}}
		})
	return answer, err
}

// homeGroup is g as the API shows it: each entry's names, description, visibility and last push, and nothing else.
func homeGroup(g repos.HomeGroup) HomeGroup {
	out := HomeGroup{Repositories: make([]HomeRow, 0, len(g.Entries)), Next: nullable.NewNullNullable[string]()}
	if g.Next != "" {
		out.Next = nullable.NewNullableWithValue(g.Next)
	}
	for _, e := range g.Entries {
		row := HomeRow{PushedAt: nullable.NewNullNullable[time.Time]()}
		row.Organization.Slug, row.Organization.Name = e.OrganizationSlug, e.OrganizationName
		row.Repository.Slug, row.Repository.Name, row.Repository.Description = e.Slug, e.Name, e.Description
		row.Repository.Visibility = HomeRowRepositoryVisibility(e.Visibility)
		if !e.PushedAt.IsZero() {
			row.PushedAt = nullable.NewNullableWithValue(e.PushedAt.UTC())
		}
		out.Repositories = append(out.Repositories, row)
	}
	return out
}
