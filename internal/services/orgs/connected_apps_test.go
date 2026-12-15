package orgs_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// TestConnectedApps lists the apps that act in Acme as its members: an Owner sees them, a member who doesn't manage
// principals is refused, and someone outside sees no organization.
func TestConnectedApps(t *testing.T) {
	f := newFixture(t)
	claude := orgs.ConnectedApp{Grant: auth.OAuthGrant{ID: uuid.New(), PrincipalID: f.max.ID, Client: auth.OAuthClient{ID: "https://claude.ai/oauth/mcp-oauth-client-metadata", Name: "Claude"},
		Access: auth.OAuthRead, CreatedAt: now}, Person: f.max.Principal}
	f.store.Apps = map[uuid.UUID][]orgs.ConnectedApp{f.acme.ID: {claude}}
	tests := []struct {
		name      string
		viewer    orgs.Viewer
		wantCount int
		wantErr   error
	}{
		{name: "an Owner", viewer: f.olivia, wantCount: 1},
		{name: "a Guest", viewer: f.gwen, wantErr: auth.ErrForbidden},
		{name: "the member who let the app in, without org.principals.manage", viewer: f.max, wantErr: auth.ErrForbidden},
		{name: "someone outside", viewer: f.nia, wantErr: orgs.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apps, err := f.service.ConnectedApps(t.Context(), tt.viewer, f.acme.ID)
			if !errors.Is(err, tt.wantErr) || len(apps) != tt.wantCount {
				t.Errorf("ConnectedApps() = %d apps, %v; want %d, %v", len(apps), err, tt.wantCount, tt.wantErr)
			}
		})
	}
}
