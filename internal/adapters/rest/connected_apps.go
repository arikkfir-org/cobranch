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

// ListOrganizationConnectedApps lists the apps that act in the organization as its members, each with its member.
func (a api) ListOrganizationConnectedApps(ctx context.Context, req ListOrganizationConnectedAppsRequestObject) (ListOrganizationConnectedAppsResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	apps, err := a.orgs.ConnectedApps(ctx, v, org.ID)
	if err != nil {
		return nil, fail(err, "organization")
	}
	return ListOrganizationConnectedApps200JSONResponse{ConnectedApps: nonNil(mapAll(apps, func(c orgs.ConnectedApp) ConnectedApp {
		out := connectedApp(c.Grant)
		out.Person = &Principal{Id: c.Person.ID, DisplayName: c.Person.DisplayName}
		return out
	}))}, nil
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
