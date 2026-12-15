package graphql

import (
	"context"
	"errors"
	"time"

	"github.com/99designs/gqlgen/graphql"
	"github.com/vektah/gqlparser/v2/gqlerror"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// unauthenticated is the error code of a field that needs a signed-in viewer and has Anonymous.
const unauthenticated = "UNAUTHENTICATED"

// viewer returns who the request reads or acts for: who its credential signs in, or Anonymous when it has none and
// admit let the field through as a visitor's, to a field marked for visitors; an UNAUTHENTICATED error for any other
// field with no credential.
func viewer(ctx context.Context) (auth.Authentication, error) {
	v, ok := auth.Viewer(ctx)
	switch {
	case ok:
		return v, nil
	case auth.Visiting(ctx):
		return auth.Authentication{User: auth.User{Principal: auth.Anonymous}}, nil
	}
	return auth.Authentication{}, signInFirst(ctx)
}

// signInFirst is the UNAUTHENTICATED error of a field that needs a signed-in viewer and has none.
func signInFirst(ctx context.Context) error {
	return &gqlerror.Error{Path: graphql.GetPath(ctx), Message: "sign in first", Extensions: map[string]any{"code": unauthenticated}}
}

// user is u as the API shows them; sessions, organizations and the rest resolve on their own.
func user(u auth.User) *User {
	emails := make([]*Email, 0, len(u.Emails))
	for _, e := range u.Emails {
		emails = append(emails, &Email{Email: e.Email, Verified: e.Verified})
	}
	return &User{ID: u.ID.String(), DisplayName: u.DisplayName, Username: optional(u.Username), Version: int(u.Version), Emails: emails}
}

// changeUsername gives the viewer the username they chose, from expectedVersion or from any version without one.
func (r *Resolver) changeUsername(ctx context.Context, username string, expectedVersion *int) (*User, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	version := auth.AnyVersion
	if expectedVersion != nil {
		if *expectedVersion < 1 {
			return nil, fail(ctx, &orgs.ValidationError{Field: "expectedVersion", Code: "version.invalid", Message: "a version, from 1"}, "", "")
		}
		version = int64(*expectedVersion)
	}
	u, err := r.Sessions.ChangeUsername(ctx, v, version, username)
	if err != nil {
		return nil, fail(ctx, err, "user", "Changing the viewer's username")
	}
	return user(u), nil
}

// usernameCheck answers whether a person or an agent holds username, without saying who.
func (r *Resolver) usernameCheck(ctx context.Context, username string) (*UsernameCheck, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	name, taken, err := r.Sessions.UsernameTaken(ctx, v, username)
	if errors.Is(err, auth.ErrUnauthenticated) {
		return nil, signInFirst(ctx)
	}
	if err != nil {
		return nil, fail(ctx, err, "username", "Checking the username")
	}
	return &UsernameCheck{Username: name, Taken: taken}, nil
}

// principal answers who holds username, as its address shows them.
func (r *Resolver) principal(ctx context.Context, username string) (*Profile, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	found, err := r.Orgs.Principal(ctx, v.User, username)
	if err != nil {
		return nil, fail(ctx, err, "principal", "Finding who holds the username")
	}
	out := &Profile{ID: found.ID.String(), Kind: ProfileKind(upper(found.Kind)), Username: found.Username, DisplayName: found.DisplayName,
		Organizations: make([]*ProfileOrganization, 0, len(found.Organizations))}
	for _, org := range found.Organizations {
		out.Organizations = append(out.Organizations, &ProfileOrganization{ID: org.ID.String(), Slug: org.Slug, Name: org.Name})
	}
	return out, nil
}

// sessions lists the viewer's live sessions, marking the request's own.
func (r *Resolver) sessions(ctx context.Context, v auth.Authentication) ([]*Session, error) {
	all, err := r.Sessions.Sessions(ctx, v.User.ID)
	if err != nil {
		return nil, errors.New("the sessions could not be listed")
	}
	out := make([]*Session, 0, len(all))
	for _, s := range all {
		out = append(out, &Session{
			ID: s.ID.String(), CreatedAt: s.CreatedAt, LastSeenAt: s.LastSeenAt, ExpiresAt: minTime(s.IdleExpiresAt, s.ExpiresAt),
			UserAgent: s.UserAgent, IP: s.IP, Current: s.ID == v.Session.ID,
		})
	}
	return out, nil
}

// minTime is the earlier of a and b.
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
