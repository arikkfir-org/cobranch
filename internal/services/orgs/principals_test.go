package orgs_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// principalCases are TestPrincipal's: who looks up which username, and what they find.
var principalCases = []struct {
	name     string
	viewer   func(f *fixture, scout uuid.UUID) orgs.Viewer
	username string
	wantKind auth.Kind
	wantOrgs []string
	wantErr  error
}{
	{name: "a member of the same organization", viewer: func(f *fixture, _ uuid.UUID) orgs.Viewer { return f.max }, username: "olivia",
		wantKind: auth.KindUser, wantOrgs: []string{"acme"}},
	{name: "only the organizations the viewer reads", viewer: func(f *fixture, _ uuid.UUID) orgs.Viewer { return f.olivia }, username: "max",
		wantKind: auth.KindUser, wantOrgs: []string{"acme"}},
	{name: "in any case", viewer: func(f *fixture, _ uuid.UUID) orgs.Viewer { return f.olivia }, username: " Max ", wantKind: auth.KindUser, wantOrgs: []string{"acme"}},
	{name: "a guest reads its members", viewer: func(f *fixture, _ uuid.UUID) orgs.Viewer { return f.gwen }, username: "olivia", wantKind: auth.KindUser, wantOrgs: []string{"acme"}},
	{name: "oneself, with every organization", viewer: func(f *fixture, _ uuid.UUID) orgs.Viewer { return f.max }, username: "max",
		wantKind: auth.KindUser, wantOrgs: []string{"acme", "globex"}},
	{name: "oneself, in none", viewer: func(f *fixture, _ uuid.UUID) orgs.Viewer { return f.nia }, username: "nia", wantKind: auth.KindUser, wantOrgs: []string{}},
	{name: "an agent of the viewer's organization", viewer: func(f *fixture, _ uuid.UUID) orgs.Viewer { return f.max }, username: "scout",
		wantKind: auth.KindAgent, wantOrgs: []string{"globex"}},
	{name: "an agent finds a member of its organization", viewer: func(_ *fixture, scout uuid.UUID) orgs.Viewer {
		return orgs.Viewer{Principal: auth.Principal{ID: scout, Kind: auth.KindAgent, DisplayName: "Scout", Username: "scout"}}
	}, username: "max", wantKind: auth.KindUser, wantOrgs: []string{"globex"}},
	{name: "an API key finds a member of its organization", viewer: func(f *fixture, _ uuid.UUID) orgs.Viewer {
		key := f.store.AddKey(orgs.APIKey{ID: uuid.New(), OrgID: f.acme.ID, Name: "deploy", CreatedAt: time.Now()}, auth.RoleMember)
		return orgs.Viewer{Principal: auth.Principal{ID: key.ID, Kind: auth.KindAPIKey, DisplayName: key.Name}}
	}, username: "olivia", wantKind: auth.KindUser, wantOrgs: []string{"acme"}},
	{name: "an agent of an organization the viewer doesn't read", viewer: func(f *fixture, _ uuid.UUID) orgs.Viewer { return f.olivia }, username: "scout",
		wantErr: orgs.ErrNotFound},
	{name: "a person who shares nothing with the viewer", viewer: func(f *fixture, _ uuid.UUID) orgs.Viewer { return f.nia }, username: "olivia",
		wantErr: orgs.ErrNotFound},
	{name: "a member who may no longer read", viewer: func(f *fixture, _ uuid.UUID) orgs.Viewer {
		revoke(f.store, f.gwen.ID, f.acme.ID)
		return f.gwen
	}, username: "olivia", wantErr: orgs.ErrNotFound},
	{name: "nobody", viewer: func(f *fixture, _ uuid.UUID) orgs.Viewer { return f.max }, username: "nobody", wantErr: orgs.ErrNotFound},
	{name: "not a username", viewer: func(f *fixture, _ uuid.UUID) orgs.Viewer { return f.max }, username: "-max", wantErr: orgs.ErrNotFound},
	{name: "a reserved word", viewer: func(f *fixture, _ uuid.UUID) orgs.Viewer { return f.max }, username: "admin", wantErr: orgs.ErrNotFound},
	{name: "a visitor", viewer: func(*fixture, uuid.UUID) orgs.Viewer { return orgs.Viewer{Principal: auth.Anonymous} }, username: "olivia",
		wantErr: orgs.ErrNotFound},
}

// TestPrincipal looks usernames up as their addresses do: each viewer finds themselves, and the people and agents of
// the organizations they read, with those organizations alone; anyone else is ErrNotFound, as nobody is.
func TestPrincipal(t *testing.T) {
	t.Parallel()
	for _, tt := range principalCases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			scout := uuid.New()
			f.store.AddAgent(scout, f.globex.ID, "Scout", "scout")
			f.store.Grant(scout, auth.RoleMember, auth.ScopeOrganization, f.globex.ID)
			got, err := f.service.Principal(t.Context(), tt.viewer(f, scout), tt.username)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Principal() = %+v, %v, want %v", got, err, tt.wantErr)
			}
			if tt.wantErr != nil {
				return
			}
			slugs := []string{}
			for _, org := range got.Organizations {
				slugs = append(slugs, org.Slug)
			}
			if got.Kind != tt.wantKind || got.Username == "" || got.DisplayName == "" || !slices.Equal(slugs, tt.wantOrgs) {
				t.Errorf("Principal() = %+v in %v, want a %s in %v", got.Principal, slugs, tt.wantKind, tt.wantOrgs)
			}
		})
	}
}
