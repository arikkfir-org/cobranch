package graphql

import (
	"context"
	"errors"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/repos"
)

// home reads the installation's home as the viewer sees it, a page of each group after the cursors given.
func (r *Resolver) home(ctx context.Context, yoursAfter, publicAfter *string) (*Home, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	var yoursCursor, publicCursor string
	if yoursAfter != nil {
		yoursCursor = *yoursAfter
	}
	if publicAfter != nil {
		publicCursor = *publicAfter
	}
	home, err := r.Repos.Home(ctx, v.User, yoursCursor, publicCursor)
	if errors.Is(err, auth.ErrUnauthenticated) {
		return nil, signInFirst(ctx)
	}
	if err != nil {
		return nil, fail(ctx, err, "home", "reading the home")
	}
	return &Home{Yours: homeGroup(home.Yours), Public: homeGroup(home.Public)}, nil
}

// homeGroup is g as the API shows it: each entry's names, description, visibility and last push, and nothing else.
func homeGroup(g repos.HomeGroup) *HomeGroup {
	out := &HomeGroup{Repositories: make([]*HomeRow, 0, len(g.Entries))}
	if g.Next != "" {
		out.Next = &g.Next
	}
	for _, e := range g.Entries {
		row := &HomeRow{
			Organization: &HomeOrganization{Slug: e.OrganizationSlug, Name: e.OrganizationName},
			Repository: &HomeRepository{Slug: e.Slug, Name: e.Name, Description: e.Description,
				Visibility: RepositoryVisibility(upper(e.Visibility))},
		}
		if !e.PushedAt.IsZero() {
			pushedAt := e.PushedAt.UTC()
			row.PushedAt = &pushedAt
		}
		out.Repositories = append(out.Repositories, row)
	}
	return out
}
