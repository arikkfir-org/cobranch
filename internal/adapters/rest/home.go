package rest

import (
	"context"
	"errors"
	"net/url"
	"strings"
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
	if link := homeLinks(req.Params, home); link != "" {
		out.Headers.Link = &link
	}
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

// homeLinks is the Link header of a page of the home: each group's next page, titled with the group, on the other
// group's page as params asked for it; empty when both groups are on their last.
func homeLinks(params GetHomeParams, home repos.Home) string {
	var links []string
	for _, group := range []struct {
		title, parameter, next string
		other                  string
		otherAfter             *string
	}{
		{title: "yours", parameter: "yoursAfter", next: home.Yours.Next, other: "publicAfter", otherAfter: params.PublicAfter},
		{title: "public", parameter: "publicAfter", next: home.Public.Next, other: "yoursAfter", otherAfter: params.YoursAfter},
	} {
		if group.next == "" {
			continue
		}
		query := url.Values{group.parameter: {group.next}}
		if group.otherAfter != nil {
			query.Set(group.other, *group.otherAfter)
		}
		links = append(links, `<?`+query.Encode()+`>; rel="next"; title="`+group.title+`"`)
	}
	return strings.Join(links, ", ")
}
