package rest

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/auth"
)

// Sessions is what the API needs of sign-in's service: the viewer's sessions, personal tokens, connected apps and SSH
// keys, changing a token and revoking or ending one, their preferences, and their username.
type Sessions interface {
	Sessions(ctx context.Context, userID uuid.UUID) ([]auth.Session, error)
	Revoke(ctx context.Context, userID, id uuid.UUID) error
	CreateToken(ctx context.Context, a auth.Authentication, in auth.TokenInput) (auth.Credential, string, error)
	Tokens(ctx context.Context, userID uuid.UUID) ([]auth.Credential, error)
	SetTokenPermissions(ctx context.Context, a auth.Authentication, id uuid.UUID, version int64, permissions []string) (auth.Credential, error)
	RevokeToken(ctx context.Context, userID, id uuid.UUID) error
	ConnectedApps(ctx context.Context, userID uuid.UUID) ([]auth.OAuthGrant, error)
	EndConnectedApp(ctx context.Context, userID, id uuid.UUID) error
	AddSSHKey(ctx context.Context, a auth.Authentication, in auth.SSHKeyInput) (auth.Credential, error)
	SSHKeys(ctx context.Context, userID uuid.UUID) ([]auth.Credential, error)
	DeleteSSHKey(ctx context.Context, a auth.Authentication, id uuid.UUID) error
	Preferences(ctx context.Context, a auth.Authentication) (auth.Preferences, error)
	UpdatePreferences(ctx context.Context, a auth.Authentication, p auth.PreferencesPatch) (auth.Preferences, error)
	ChangeUsername(ctx context.Context, a auth.Authentication, version int64, username string) (auth.User, error)
	UsernameTaken(ctx context.Context, a auth.Authentication, username string) (string, bool, error)
}

// problem is a Problem for the request ctx belongs to.
func problem(ctx context.Context, status int, code, detail string) Problem {
	p := Problem{Type: "about:blank", Title: http.StatusText(status), Status: status, Code: code, RequestID: server.RequestID(ctx)}
	if detail != "" {
		p.Detail = &detail
	}
	return p
}

// unauthenticated is the problem of an operation that needs a signed-in viewer and has Anonymous.
func unauthenticated(ctx context.Context) ProblemApplicationProblemPlusJSONResponse {
	return ProblemApplicationProblemPlusJSONResponse(problem(ctx, http.StatusUnauthorized, "auth.unauthenticated", "Sign in first."))
}

// user is u as the API shows them, holding permissions at the installation.
func user(u auth.User, permissions []string) User {
	emails := make([]Email, 0, len(u.Emails))
	for _, e := range u.Emails {
		emails = append(emails, Email{Email: e.Email, Verified: e.Verified})
	}
	return User{Id: u.ID, DisplayName: u.DisplayName, Username: optional(u.Username), Version: u.Version, Emails: emails, Permissions: nonNil(permissions)}
}

// taggedUser is u as the API shows them, holding permissions at the installation, with their ETag.
func taggedUser(u auth.User, permissions []string) (User, string, error) {
	body := user(u, permissions)
	tag, err := versionTag(u.Version, body)
	return body, tag, err
}

// GetMe answers who the request's credential signs in, with what they hold at the installation.
func (a api) GetMe(ctx context.Context, req GetMeRequestObject) (GetMeResponseObject, error) {
	v, ok := auth.Viewer(ctx)
	if !ok {
		return GetMe401ApplicationProblemPlusJSONResponse{unauthenticated(ctx)}, nil
	}
	permissions, err := a.orgs.Permissions(ctx, v.User)
	if err != nil {
		return nil, fmt.Errorf("reading the permissions: %w", err)
	}
	body, tag, err := taggedUser(v.User, permissions)
	if err != nil {
		return nil, err
	}
	if matches(req.Params.IfNoneMatch, tag) {
		return GetMe304Response{Headers: GetMe304ResponseHeaders{ETag: tag}}, nil
	}
	return GetMe200JSONResponse{Body: body, Headers: GetMe200ResponseHeaders{ETag: tag}}, nil
}

// UpdateMe changes what the body names about the viewer, their username, and keeps the rest.
func (a api) UpdateMe(ctx context.Context, req UpdateMeRequestObject) (UpdateMeResponseObject, error) {
	v, ok := auth.Viewer(ctx)
	if !ok {
		return UpdateMe401ApplicationProblemPlusJSONResponse(unauthenticated(ctx)), nil
	}
	match, err := versionMatch(req.Params.IfMatch, auth.AnyVersion)
	if err != nil {
		return nil, err
	}
	u := v.User
	switch {
	case req.Body.Username != nil:
		if u, err = a.sessions.ChangeUsername(ctx, v, match, *req.Body.Username); err != nil {
			return nil, fail(err, "user")
		}
	case match != auth.AnyVersion && match != u.Version:
		return nil, fail(auth.ErrChanged, "user")
	}
	permissions, err := a.orgs.Permissions(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("reading the permissions: %w", err)
	}
	body, tag, err := taggedUser(u, permissions)
	if err != nil {
		return nil, err
	}
	return UpdateMe200JSONResponse{Body: body, Headers: UpdateMe200ResponseHeaders{ETag: tag}}, nil
}

// CheckUsername answers whether a person or an agent holds a username, without saying who.
func (a api) CheckUsername(ctx context.Context, req CheckUsernameRequestObject) (CheckUsernameResponseObject, error) {
	v, ok := auth.Viewer(ctx)
	if !ok {
		return CheckUsername401ApplicationProblemPlusJSONResponse(unauthenticated(ctx)), nil
	}
	username, taken, err := a.sessions.UsernameTaken(ctx, v, req.Username)
	if err != nil {
		return nil, fail(err, "username")
	}
	return CheckUsername200JSONResponse{Username: username, Taken: taken}, nil
}

// ListMySessions lists the viewer's live sessions, newest first, marking the request's own.
func (a api) ListMySessions(ctx context.Context, _ ListMySessionsRequestObject) (ListMySessionsResponseObject, error) {
	v, ok := auth.Viewer(ctx)
	if !ok {
		return ListMySessions401ApplicationProblemPlusJSONResponse{unauthenticated(ctx)}, nil
	}
	all, err := a.sessions.Sessions(ctx, v.User.ID)
	if err != nil {
		return nil, fmt.Errorf("listing the sessions: %w", err)
	}
	sessions := make([]Session, 0, len(all))
	for _, s := range all {
		expires := s.ExpiresAt
		if s.IdleExpiresAt.Before(expires) {
			expires = s.IdleExpiresAt
		}
		sessions = append(sessions, Session{Id: s.ID, CreatedAt: s.CreatedAt, LastSeenAt: s.LastSeenAt, ExpiresAt: expires,
			UserAgent: s.UserAgent, Ip: s.IP, Current: s.ID == v.Session.ID})
	}
	return ListMySessions200JSONResponse{Sessions: sessions}, nil
}

// RevokeMySession revokes one of the viewer's sessions.
func (a api) RevokeMySession(ctx context.Context, req RevokeMySessionRequestObject) (RevokeMySessionResponseObject, error) {
	v, ok := auth.Viewer(ctx)
	if !ok {
		return RevokeMySession401ApplicationProblemPlusJSONResponse{unauthenticated(ctx)}, nil
	}
	err := a.sessions.Revoke(ctx, v.User.ID, req.Id)
	if errors.Is(err, auth.ErrForbidden) {
		return nil, refuse(http.StatusForbidden, "app.forbidden", "An app never manages its person's sessions or tokens.")
	}
	if errors.Is(err, auth.ErrNotFound) {
		return RevokeMySession404ApplicationProblemPlusJSONResponse(problem(ctx, http.StatusNotFound, "session.not_found", "You have no such session.")), nil
	}
	if err != nil {
		return nil, fmt.Errorf("revoking the session: %w", err)
	}
	return RevokeMySession204Response{}, nil
}
