package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

func TestConnectedApps(t *testing.T) {
	s, _, set := tokens(t)
	app, err := s.Authenticate(context.Background(), set.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name      string
		userID    uuid.UUID
		wantNames []string
	}{
		{name: "the person who let the app in", userID: app.User.ID, wantNames: []string{"Claude"}},
		{name: "someone else", userID: uuid.New()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			grants, err := s.ConnectedApps(context.Background(), tt.userID)
			if err != nil {
				t.Fatalf("ConnectedApps() = %v", err)
			}
			var names []string
			for _, g := range grants {
				names = append(names, g.Client.Name)
			}
			if len(names) != len(tt.wantNames) || (len(names) == 1 && names[0] != tt.wantNames[0]) {
				t.Errorf("ConnectedApps() names %v, want %v", names, tt.wantNames)
			}
		})
	}
}

func TestEndConnectedApp(t *testing.T) {
	tests := []struct {
		name string
		// end ends a grant: from a viewer's context, as a user, the grant's ID, given the app's own authentication.
		end        func(app auth.Authentication) (context.Context, uuid.UUID, uuid.UUID)
		wantErr    error
		wantActing bool
	}{
		{name: "the person, from their session", end: func(app auth.Authentication) (context.Context, uuid.UUID, uuid.UUID) {
			session := auth.Authentication{User: app.User, Session: auth.Session{ID: uuid.New(), UserID: app.User.ID}}
			return auth.WithViewer(context.Background(), session), app.User.ID, app.Credential.OAuth.ID
		}},
		{name: "the app, with its own token", wantErr: auth.ErrForbidden, wantActing: true, end: func(app auth.Authentication) (context.Context, uuid.UUID, uuid.UUID) {
			return auth.WithViewer(context.Background(), app), app.User.ID, app.Credential.OAuth.ID
		}},
		{name: "someone else", wantErr: auth.ErrNotFound, wantActing: true, end: func(app auth.Authentication) (context.Context, uuid.UUID, uuid.UUID) {
			return context.Background(), uuid.New(), app.Credential.OAuth.ID
		}},
		{name: "a grant the person never gave", wantErr: auth.ErrNotFound, wantActing: true, end: func(app auth.Authentication) (context.Context, uuid.UUID, uuid.UUID) {
			return context.Background(), app.User.ID, uuid.New()
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _, set := tokens(t)
			app, err := s.Authenticate(context.Background(), set.AccessToken)
			if err != nil {
				t.Fatal(err)
			}
			ctx, userID, grantID := tt.end(app)
			if err := s.EndConnectedApp(ctx, userID, grantID); !errors.Is(err, tt.wantErr) {
				t.Errorf("EndConnectedApp() = %v, want %v", err, tt.wantErr)
			}
			_, err = s.Authenticate(context.Background(), set.AccessToken)
			if acting := err == nil; acting != tt.wantActing {
				t.Errorf("Authenticate() after = %v, want acting %t", err, tt.wantActing)
			}
		})
	}
}
