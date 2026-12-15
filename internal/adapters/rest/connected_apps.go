package rest

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// ListMyConnectedApps lists the apps the viewer let act as them, newest first.
func (a api) ListMyConnectedApps(ctx context.Context, _ ListMyConnectedAppsRequestObject) (ListMyConnectedAppsResponseObject, error) {
	v, ok := auth.Viewer(ctx)
	if !ok {
		return nil, errUnauthenticated
	}
	grants, err := a.sessions.ConnectedApps(ctx, v.User.ID)
	if err != nil {
		return nil, fmt.Errorf("listing the connected apps: %w", err)
	}
	return ListMyConnectedApps200JSONResponse{ConnectedApps: nonNil(mapAll(grants, connectedApp))}, nil
}

// EndMyConnectedApp ends the access the viewer gave an app; an app's own token ends none.
func (a api) EndMyConnectedApp(ctx context.Context, req EndMyConnectedAppRequestObject) (EndMyConnectedAppResponseObject, error) {
	v, ok := auth.Viewer(ctx)
	if !ok {
		return nil, errUnauthenticated
	}
	err := a.sessions.EndConnectedApp(ctx, v.User.ID, req.Id)
	if errors.Is(err, auth.ErrForbidden) {
		return nil, refuse(http.StatusForbidden, "app.forbidden", "An app never manages its person's access; it ends its own by revoking its token.")
	}
	if errors.Is(err, auth.ErrNotFound) {
		return nil, refuse(http.StatusNotFound, "connected_app.not_found", "You gave no such app access.")
	}
	if err != nil {
		return nil, fmt.Errorf("ending the app's access: %w", err)
	}
	return EndMyConnectedApp204Response{}, nil
}

// ListOrganizationConnectedApps lists the apps that act in the organization as its members, each with its member; a
// client follows the list with If-None-Match and waitSeconds, as Settings · Connected apps does.
func (a api) ListOrganizationConnectedApps(ctx context.Context, req ListOrganizationConnectedAppsRequestObject) (ListOrganizationConnectedAppsResponseObject, error) {
	v, org, waits, err := a.orgList(ctx, req.Org, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]orgs.ConnectedApp, error) {
		list, err := a.orgs.ConnectedApps(ctx, v, org.ID)
		return list, fail(err, "organization")
	}, func(ctx context.Context) (<-chan []orgs.ConnectedApp, error) {
		lists, err := a.orgs.FollowConnectedApps(ctx, v, org.ID)
		return lists, fail(err, "organization")
	}, func(list []orgs.ConnectedApp) (ListOrganizationConnectedAppsResponseObject, bool, error) {
		out := ListOrganizationConnectedApps200JSONResponse{}
		out.Body.ConnectedApps = nonNil(mapAll(list, organizationConnectedApp))
		return listAnswer("connected_apps", out.Body, req.Params.IfNoneMatch,
			func(etag string) ListOrganizationConnectedAppsResponseObject { out.Headers.ETag = etag; return out },
			func(etag string) ListOrganizationConnectedAppsResponseObject {
				return ListOrganizationConnectedApps304Response{Headers: ListOrganizationConnectedApps304ResponseHeaders{ETag: etag}}
			})
	})
}

// organizationConnectedApp is an app that acts in the organization as the API shows it, with the member who let it.
func organizationConnectedApp(c orgs.ConnectedApp) ConnectedApp {
	out := connectedApp(c.Grant)
	out.Person = &Principal{Id: c.Person.ID, DisplayName: c.Person.DisplayName, Username: optional(c.Person.Username)}
	return out
}

// connectedApp is a person's grant to an app as the API shows it.
func connectedApp(g auth.OAuthGrant) ConnectedApp {
	out := ConnectedApp{Id: g.ID, App: App{Id: g.Client.ID, Name: g.Client.Name}, RedirectURI: g.RedirectURI,
		Access: ConnectedAppAccess(g.Access), CreatedAt: g.CreatedAt.UTC()}
	if g.OrgIDs != nil {
		orgIDs := g.OrgIDs
		out.OrganizationIDs = &orgIDs
	}
	if !g.LastUsedAt.IsZero() {
		usedAt := g.LastUsedAt.UTC()
		out.LastUsedAt = &usedAt
	}
	return out
}

// appOf is the app an actor acted through, as the API shows it beside them; nil for none.
func appOf(c auth.OAuthClient) *App {
	if c.ID == "" {
		return nil
	}
	return &App{Id: c.ID, Name: c.Name}
}
