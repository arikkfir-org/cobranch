package repos_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/repos"
)

// gitCredentials is a repos.GitCredentials that records what it was asked for, and refuses with err when set.
type gitCredentials struct {
	asked []gitCredentialAsk
	err   error
}

// gitCredentialAsk is one IssueGitCredential call.
type gitCredentialAsk struct {
	a             auth.Authentication
	orgID, repoID uuid.UUID
	access        auth.GitAccess
}

func (g *gitCredentials) IssueGitCredential(_ context.Context, a auth.Authentication, orgID, repoID uuid.UUID, access auth.GitAccess) (auth.GitCredential,
	string, error) {
	if g.err != nil {
		return auth.GitCredential{}, "", g.err
	}
	g.asked = append(g.asked, gitCredentialAsk{a: a, orgID: orgID, repoID: repoID, access: access})
	return auth.GitCredential{GitGrant: auth.GitGrant{ID: uuid.New(), OrgID: orgID, RepoID: repoID, Access: access, ExpiresAt: now.Add(auth.GitCredentialLifetime)},
		PrincipalID: a.User.ID}, auth.NewSecret(auth.PrefixGitCredential), nil
}

// asViewer is ctx of a request v made with a session of theirs.
func asViewer(ctx context.Context, v repos.Viewer) context.Context {
	return auth.WithViewer(ctx, auth.Authentication{User: v, Session: auth.Session{ID: uuid.New(), UserID: v.ID}})
}

func TestCreateGitCredential(t *testing.T) {
	create := func(viewer func(f *fixture) repos.Viewer, repo func(f *fixture) repos.Repository, access auth.GitAccess, g *gitCredentials) func(context.Context,
		*fixture) error {
		return func(ctx context.Context, f *fixture) error {
			if g == nil {
				g = &gitCredentials{}
			}
			f.service.WithGitCredentials(g)
			v, r := viewer(f), repo(f)
			c, secret, err := f.service.CreateGitCredential(asViewer(ctx, v), v, r.ID, access)
			if err != nil {
				return got(err)
			}
			if len(g.asked) != 1 || g.asked[0].a.User.ID != v.ID || g.asked[0].a.Session.ID == uuid.Nil || g.asked[0].orgID != r.OrgID ||
				g.asked[0].repoID != r.ID || g.asked[0].access != access || c.RepoID != r.ID || secret == "" {
				return fmt.Errorf("asked %+v and got %+v, want one %s credential of %s's for %s, through the request's session", g.asked, c, access, v.DisplayName, r.Slug)
			}
			return nil
		}
	}
	maxViewer, niaViewer, ritaViewer := func(f *fixture) repos.Viewer { return f.max }, func(f *fixture) repos.Viewer { return f.nia },
		func(f *fixture) repos.Viewer { return f.rita }
	website, secret := func(f *fixture) repos.Repository { return f.website }, func(f *fixture) repos.Repository { return f.secret }
	runCases(t, []testCase{
		{name: "a Developer gets one to write", run: create(maxViewer, website, auth.GitWrite, nil)},
		{name: "a reader without repo.push gets one to read", run: create(ritaViewer, website, auth.GitRead, nil)},
		{name: "a reader without repo.push gets none to write", run: create(ritaViewer, website, auth.GitWrite, nil), wantErr: auth.ErrForbidden},
		{name: "a repository the caller doesn't read", run: create(maxViewer, secret, auth.GitRead, nil), wantErr: repos.ErrNotFound},
		{name: "a visitor of a public repository gets none", run: func(ctx context.Context, f *fixture) error {
			f.publish()
			if _, _, err := f.service.Get(ctx, f.nia, f.acme.ID, "website"); err != nil {
				return fmt.Errorf("a visitor reads the public repository: %w", err)
			}
			return create(niaViewer, website, auth.GitRead, nil)(ctx, f)
		}, wantErr: auth.ErrForbidden},
		{name: "a caller past the limit", run: create(maxViewer, website, auth.GitRead, &gitCredentials{err: auth.ErrGitCredentialLimit}),
			wantErr: auth.ErrGitCredentialLimit},
		{name: "a request that carries no credential of the caller's", run: func(ctx context.Context, f *fixture) error {
			_, _, err := f.service.WithGitCredentials(&gitCredentials{}).CreateGitCredential(ctx, f.max, f.website.ID, auth.GitRead)
			return got(err)
		}, wantErr: auth.ErrForbidden},
		{name: "a server that makes none", run: func(ctx context.Context, f *fixture) error {
			_, _, err := f.service.CreateGitCredential(asViewer(ctx, f.max), f.max, f.website.ID, auth.GitRead)
			return got(err)
		}, wantErr: auth.ErrForbidden},
	})
}
