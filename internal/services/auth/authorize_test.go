package auth_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// grants is an auth.Grants that answers the same permissions, and the same repositories, for every principal and scope,
// and the same public ones at every organization and repository.
type grants struct {
	held            []string
	repos           []uuid.UUID
	issues          []uuid.UUID
	public          []string
	publicRepos     []uuid.UUID
	publicArtifacts []uuid.UUID
	// orgOf maps repositories, secrets and artifacts to their organizations.
	orgOf map[uuid.UUID]uuid.UUID
}

func (g grants) Permissions(context.Context, uuid.UUID, auth.Scope, uuid.UUID) ([]string, error) {
	return slices.Clone(g.held), nil
}

func (g grants) Repositories(_ context.Context, _, _ uuid.UUID, permission string) ([]uuid.UUID, error) {
	if !slices.Contains(g.held, permission) {
		return nil, nil
	}
	return g.repos, nil
}

func (g grants) Issues(_ context.Context, _ []uuid.UUID, _ uuid.UUID, permission string) ([]uuid.UUID, error) {
	if !slices.Contains(g.held, permission) {
		return nil, nil
	}
	return g.issues, nil
}

func (g grants) Public(context.Context, auth.Scope, uuid.UUID) ([]string, error) {
	return slices.Clone(g.public), nil
}

func (g grants) PublicRepositories(_ context.Context, _ uuid.UUID, permission string) ([]uuid.UUID, error) {
	if !slices.Contains(g.public, permission) {
		return nil, nil
	}
	return g.publicRepos, nil
}

func (g grants) PublicArtifacts(context.Context, uuid.UUID, uuid.UUID) ([]uuid.UUID, error) {
	return g.publicArtifacts, nil
}

func (g grants) OrganizationOf(_ context.Context, _ auth.Scope, scopeID uuid.UUID) (uuid.UUID, error) {
	if orgID, ok := g.orgOf[scopeID]; ok {
		return orgID, nil
	}
	return uuid.Nil, auth.ErrNotFound
}

func TestAuthorizerUnderAToken(t *testing.T) {
	user, other, repo := uuid.New(), uuid.New(), uuid.New()
	g := grants{held: []string{"repo.push", "repo.read", "repo.manage", "org.read"}, repos: []uuid.UUID{repo}}
	token := func(permissions ...string) *auth.Authentication {
		return &auth.Authentication{User: auth.User{Principal: auth.Principal{ID: user, Kind: auth.KindUser}},
			Credential: auth.Credential{ID: uuid.New(), Kind: auth.CredentialPersonalToken, Permissions: permissions}}
	}
	tests := []struct {
		name      string
		viewer    *auth.Authentication
		principal uuid.UUID
		wantHeld  []string
		wantRepos []uuid.UUID
		wantCan   map[string]bool
	}{
		{name: "a session holds every grant", viewer: &auth.Authentication{User: auth.User{Principal: auth.Principal{ID: user}}, Session: auth.Session{ID: uuid.New()}},
			principal: user, wantHeld: []string{"org.read", "repo.manage", "repo.push", "repo.read"}, wantRepos: []uuid.UUID{repo},
			wantCan: map[string]bool{"repo.manage": true, "repo.push": true}},
		{name: "no viewer holds every grant", principal: user, wantHeld: []string{"org.read", "repo.manage", "repo.push", "repo.read"}, wantRepos: []uuid.UUID{repo},
			wantCan: map[string]bool{"repo.manage": true}},
		{name: "a token holds what both give", viewer: token("repo.read", "repo.push", "secrets.manage"), principal: user,
			wantHeld: []string{"repo.push", "repo.read"}, wantRepos: []uuid.UUID{repo},
			wantCan: map[string]bool{"repo.push": true, "repo.manage": false, "secrets.manage": false}},
		{name: "a token without the permission lists no repositories", viewer: token("org.read"), principal: user,
			wantHeld: []string{"org.read"}, wantCan: map[string]bool{"repo.read": false, "org.read": true}},
		{name: "a token never narrows someone else", viewer: token("repo.read"), principal: other,
			wantHeld: []string{"org.read", "repo.manage", "repo.push", "repo.read"}, wantRepos: []uuid.UUID{repo},
			wantCan: map[string]bool{"repo.manage": true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			if tt.viewer != nil {
				ctx = auth.WithViewer(ctx, *tt.viewer)
			}
			a := auth.NewAuthorizer(g)
			held, err := a.Holds(ctx, tt.principal, auth.ScopeRepository, repo)
			if err != nil || !slices.Equal(held, tt.wantHeld) {
				t.Errorf("Holds() = %v, %v, want %v", held, err, tt.wantHeld)
			}
			repos, err := a.Repositories(ctx, tt.principal, uuid.New(), "repo.read")
			if err != nil || !slices.Equal(repos, tt.wantRepos) {
				t.Errorf("Repositories() = %v, %v, want %v", repos, err, tt.wantRepos)
			}
			checkCan(ctx, t, a, tt.principal, repo, tt.wantCan)
		})
	}
}

// checkCan checks that a allows principalID each permission of want on the repository, or refuses it, as want says.
func checkCan(ctx context.Context, t *testing.T, a *auth.Authorizer, principalID, repo uuid.UUID, want map[string]bool) {
	t.Helper()
	for permission, allowed := range want {
		err := a.Can(ctx, principalID, permission, auth.ScopeRepository, repo)
		if got := err == nil; got != allowed || (!allowed && !errors.Is(err, auth.ErrForbidden)) {
			t.Errorf("Can(%s) = %v, want allowed %t", permission, err, allowed)
		}
	}
}

// scoped is an auth.Grants that answers held at one repository and nothing anywhere else: a job's Secret reader.
type scoped struct {
	repo uuid.UUID
	held []string
}

func (g scoped) Permissions(_ context.Context, _ uuid.UUID, scope auth.Scope, scopeID uuid.UUID) ([]string, error) {
	if scope == auth.ScopeRepository && scopeID == g.repo {
		return slices.Clone(g.held), nil
	}
	return nil, nil
}

func (g scoped) Repositories(_ context.Context, _, _ uuid.UUID, permission string) ([]uuid.UUID, error) {
	if slices.Contains(g.held, permission) {
		return []uuid.UUID{g.repo}, nil
	}
	return nil, nil
}

func (scoped) Issues(context.Context, []uuid.UUID, uuid.UUID, string) ([]uuid.UUID, error) {
	return nil, nil
}

func (scoped) Public(context.Context, auth.Scope, uuid.UUID) ([]string, error) { return nil, nil }

func (scoped) PublicRepositories(context.Context, uuid.UUID, string) ([]uuid.UUID, error) {
	return nil, nil
}

func (scoped) PublicArtifacts(context.Context, uuid.UUID, uuid.UUID) ([]uuid.UUID, error) {
	return nil, nil
}

func (scoped) OrganizationOf(context.Context, auth.Scope, uuid.UUID) (uuid.UUID, error) {
	return uuid.Nil, auth.ErrNotFound
}

func TestAuthorizerUnderARunToken(t *testing.T) {
	job, other, org, repo, elsewhere := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	g := scoped{repo: repo, held: []string{"secrets.read"}}
	run := auth.Authentication{User: auth.User{Principal: auth.Principal{ID: job, Kind: auth.KindJob}},
		Credential: auth.Credential{ID: uuid.New(), Kind: auth.CredentialRunToken, PrincipalID: job, OrgID: org, RepoID: repo,
			Permissions: []string{"annotations.write", "repo.read"}}}
	tests := []struct {
		name      string
		viewer    *auth.Authentication
		principal uuid.UUID
		scope     auth.Scope
		scopeID   uuid.UUID
		want      []string
	}{
		{name: "its run's repository: its grants and what its job declared", viewer: &run, principal: job, scope: auth.ScopeRepository,
			scopeID: repo, want: []string{"annotations.write", "repo.read", "secrets.read"}},
		{name: "its run's organization: reading it", viewer: &run, principal: job, scope: auth.ScopeOrganization, scopeID: org,
			want: []string{"org.read", "org.view"}},
		{name: "another repository: nothing", viewer: &run, principal: job, scope: auth.ScopeRepository, scopeID: elsewhere},
		{name: "another organization: nothing", viewer: &run, principal: job, scope: auth.ScopeOrganization, scopeID: uuid.New()},
		{name: "the job without its run's token: its grants alone", principal: job, scope: auth.ScopeRepository, scopeID: repo,
			want: []string{"secrets.read"}},
		{name: "a run's token never widens someone else", viewer: &run, principal: other, scope: auth.ScopeRepository, scopeID: repo,
			want: []string{"secrets.read"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			if tt.viewer != nil {
				ctx = auth.WithViewer(ctx, *tt.viewer)
			}
			held, err := auth.NewAuthorizer(g).Holds(ctx, tt.principal, tt.scope, tt.scopeID)
			if err != nil || !slices.Equal(held, tt.want) {
				t.Errorf("Holds() = %v, %v, want %v", held, err, tt.want)
			}
		})
	}
}

func TestRepositoriesUnderARunToken(t *testing.T) {
	job, org, repo := uuid.New(), uuid.New(), uuid.New()
	ctx := auth.WithViewer(context.Background(), auth.Authentication{User: auth.User{Principal: auth.Principal{ID: job, Kind: auth.KindJob}},
		Credential: auth.Credential{Kind: auth.CredentialRunToken, OrgID: org, RepoID: repo, Permissions: []string{"repo.read"}}})
	a := auth.NewAuthorizer(scoped{repo: repo, held: []string{"secrets.read"}})
	tests := []struct {
		name       string
		org        uuid.UUID
		permission string
		want       []uuid.UUID
	}{
		{name: "what it declared, in its run's organization", org: org, permission: "repo.read", want: []uuid.UUID{repo}},
		{name: "what its grants give, once", org: org, permission: "secrets.read", want: []uuid.UUID{repo}},
		{name: "what it didn't declare", org: org, permission: "repo.push"},
		{name: "another organization", org: uuid.New(), permission: "repo.read"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := a.Repositories(ctx, job, tt.org, tt.permission)
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("Repositories() = %v, %v, want %v", got, err, tt.want)
			}
		})
	}
}

// byPrincipal is an auth.Grants that answers each principal's own permissions and repositories, the same at every
// scope.
type byPrincipal map[uuid.UUID]grants

func (g byPrincipal) Permissions(ctx context.Context, principalID uuid.UUID, scope auth.Scope, scopeID uuid.UUID) ([]string, error) {
	return g[principalID].Permissions(ctx, principalID, scope, scopeID)
}

func (g byPrincipal) Repositories(ctx context.Context, principalID, orgID uuid.UUID, permission string) ([]uuid.UUID, error) {
	return g[principalID].Repositories(ctx, principalID, orgID, permission)
}

func (g byPrincipal) Issues(ctx context.Context, principalIDs []uuid.UUID, orgID uuid.UUID, permission string) ([]uuid.UUID, error) {
	var out []uuid.UUID
	for _, id := range principalIDs {
		if !slices.Contains(g[id].held, permission) {
			return nil, nil
		}
		ids, err := g[id].Issues(ctx, principalIDs, orgID, permission)
		if err != nil {
			return nil, err
		}
		out = append(out, ids...)
	}
	return out, nil
}

func (byPrincipal) Public(context.Context, auth.Scope, uuid.UUID) ([]string, error) { return nil, nil }

func (byPrincipal) PublicRepositories(context.Context, uuid.UUID, string) ([]uuid.UUID, error) {
	return nil, nil
}

func (byPrincipal) PublicArtifacts(context.Context, uuid.UUID, uuid.UUID) ([]uuid.UUID, error) {
	return nil, nil
}

func (byPrincipal) OrganizationOf(context.Context, auth.Scope, uuid.UUID) (uuid.UUID, error) {
	return uuid.Nil, auth.ErrNotFound
}

func TestAuthorizerUnderATaskToken(t *testing.T) {
	agent, alice, bob, repo, other := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	g := byPrincipal{
		agent: {held: []string{"org.read", "repo.push", "repo.read"}, repos: []uuid.UUID{repo, other}},
		alice: {held: []string{"org.read", "repo.manage", "repo.read"}, repos: []uuid.UUID{repo}},
		bob:   {held: []string{"org.read"}},
	}
	token := func(assigner uuid.UUID) *auth.Authentication {
		return &auth.Authentication{User: auth.User{Principal: auth.Principal{ID: agent, Kind: auth.KindAgent}},
			Credential: auth.Credential{Kind: auth.CredentialTaskToken, PrincipalID: agent, Task: auth.TaskGrant{ID: uuid.New(), AssignerID: assigner}}}
	}
	tests := []struct {
		name      string
		viewer    *auth.Authentication
		principal uuid.UUID
		wantHeld  []string
		wantRepos []uuid.UUID
		wantCan   map[string]bool
	}{
		{name: "the assigner caps the agent", viewer: token(alice), principal: agent,
			wantHeld: []string{"org.read", "repo.read"}, wantRepos: []uuid.UUID{repo},
			wantCan: map[string]bool{"repo.read": true, "repo.push": false, "repo.manage": false}},
		{name: "an assigner who holds little leaves little", viewer: token(bob), principal: agent,
			wantHeld: []string{"org.read"}, wantCan: map[string]bool{"repo.read": false, "org.read": true}},
		{name: "a task Cobranch started holds the agent's own", viewer: token(agent), principal: agent,
			wantHeld: []string{"org.read", "repo.push", "repo.read"}, wantRepos: []uuid.UUID{repo, other},
			wantCan: map[string]bool{"repo.push": true, "repo.manage": false}},
		{name: "a task whose assigner is gone holds nothing", viewer: token(uuid.Nil), principal: agent,
			wantCan: map[string]bool{"org.read": false, "repo.read": false}},
		{name: "a task token never caps someone else", viewer: token(bob), principal: alice,
			wantHeld: []string{"org.read", "repo.manage", "repo.read"}, wantRepos: []uuid.UUID{repo},
			wantCan: map[string]bool{"repo.manage": true}},
		{name: "the agent without a task token holds its own", principal: agent,
			wantHeld: []string{"org.read", "repo.push", "repo.read"}, wantRepos: []uuid.UUID{repo, other},
			wantCan: map[string]bool{"repo.push": true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			if tt.viewer != nil {
				ctx = auth.WithViewer(ctx, *tt.viewer)
			}
			a := auth.NewAuthorizer(g)
			held, err := a.Holds(ctx, tt.principal, auth.ScopeRepository, repo)
			if err != nil || !slices.Equal(held, tt.wantHeld) {
				t.Errorf("Holds() = %v, %v, want %v", held, err, tt.wantHeld)
			}
			repos, err := a.Repositories(ctx, tt.principal, uuid.New(), "repo.read")
			if err != nil || !slices.Equal(repos, tt.wantRepos) {
				t.Errorf("Repositories() = %v, %v, want %v", repos, err, tt.wantRepos)
			}
			checkCan(ctx, t, a, tt.principal, repo, tt.wantCan)
		})
	}
}

// TestAuthorizerUnderATaskAtACommit never lets a task that works at one commit, such as one asked in an archived
// branch's chat, push, merge or bypass, whoever assigned it and whatever they hold, while it reads what they read.
func TestAuthorizerUnderATaskAtACommit(t *testing.T) {
	agent, alice, repo := uuid.New(), uuid.New(), uuid.New()
	g := byPrincipal{
		agent: {held: []string{"messages.post", "org.read", "repo.bypass", "repo.merge", "repo.push", "repo.read"}, repos: []uuid.UUID{repo}},
		alice: {held: []string{"messages.post", "org.read", "repo.bypass", "repo.merge", "repo.push", "repo.read"}, repos: []uuid.UUID{repo}},
	}
	a := auth.NewAuthorizer(g)
	for name, assignerID := range map[string]uuid.UUID{"assigned by someone": alice, "Cobranch's own, such as a review": agent} {
		t.Run(name, func(t *testing.T) {
			ctx := auth.WithViewer(context.Background(), auth.Authentication{User: auth.User{Principal: auth.Principal{ID: agent, Kind: auth.KindAgent}},
				Credential: auth.Credential{Kind: auth.CredentialTaskToken, PrincipalID: agent, Task: auth.TaskGrant{ID: uuid.New(), AssignerID: assignerID, AtCommit: true}}})
			if held, err := a.Holds(ctx, agent, auth.ScopeRepository, repo); err != nil || !slices.Equal(held, []string{"messages.post", "org.read", "repo.read"}) {
				t.Errorf("Holds() = %v, %v, want what it holds but pushing, merging and bypassing", held, err)
			}
			tests := []struct {
				permission string
				wantRepos  []uuid.UUID
			}{
				{permission: "repo.read", wantRepos: []uuid.UUID{repo}},
				{permission: "messages.post", wantRepos: []uuid.UUID{repo}},
				{permission: "repo.push"},
				{permission: "repo.merge"},
				{permission: "repo.bypass"},
			}
			for _, tt := range tests {
				if repos, err := a.Repositories(ctx, agent, uuid.New(), tt.permission); err != nil || !slices.Equal(repos, tt.wantRepos) {
					t.Errorf("Repositories(%s) = %v, %v, want %v", tt.permission, repos, err, tt.wantRepos)
				}
			}
		})
	}
}

// TestAuthorizerUnderAReview never lets a review moderate a chat, an issue's included, on top of what a task at a commit
// never may, while it reads and posts as its agent does. A review is at a commit even where its grant doesn't say so.
func TestAuthorizerUnderAReview(t *testing.T) {
	agent, repo := uuid.New(), uuid.New()
	a := auth.NewAuthorizer(byPrincipal{agent: {repos: []uuid.UUID{repo},
		held: []string{"issues.manage", "issues.read", "issues.write", "messages.moderate", "messages.post", "repo.push", "repo.read", "reviews.submit"}}})
	ctx := auth.WithViewer(context.Background(), auth.Authentication{User: auth.User{Principal: auth.Principal{ID: agent, Kind: auth.KindAgent}},
		Credential: auth.Credential{Kind: auth.CredentialTaskToken, PrincipalID: agent, Task: auth.TaskGrant{ID: uuid.New(), AssignerID: agent, IsReview: true}}})
	want := []string{"issues.read", "issues.write", "messages.post", "repo.read", "reviews.submit"}
	if held, err := a.Holds(ctx, agent, auth.ScopeRepository, repo); err != nil || !slices.Equal(held, want) {
		t.Errorf("Holds() = %v, %v, want %v", held, err, want)
	}
	for permission, wantRepos := range map[string][]uuid.UUID{"messages.post": {repo}, "messages.moderate": nil, "issues.manage": nil, "repo.push": nil} {
		if repos, err := a.Repositories(ctx, agent, uuid.New(), permission); err != nil || !slices.Equal(repos, wantRepos) {
			t.Errorf("Repositories(%s) = %v, %v, want %v", permission, repos, err, wantRepos)
		}
	}
}

// TestAuthorizerUnderAJobsTaskToken caps the task of a job's run by what the run may do, as the run's own token does,
// and never lets it push.
func TestAuthorizerUnderAJobsTaskToken(t *testing.T) {
	agent, job, org, repo, other := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	g := byPrincipal{
		agent: {held: []string{"annotations.write", "org.read", "repo.push", "repo.read", "secrets.read"}, repos: []uuid.UUID{repo, other}},
		job:   {held: []string{"secrets.read"}, repos: []uuid.UUID{repo}},
	}
	token := func(run auth.RunGrant) context.Context {
		return auth.WithViewer(context.Background(), auth.Authentication{User: auth.User{Principal: auth.Principal{ID: agent, Kind: auth.KindAgent}},
			Credential: auth.Credential{Kind: auth.CredentialTaskToken, PrincipalID: agent,
				Task: auth.TaskGrant{ID: uuid.New(), OrgID: org, AssignerID: job, IsJob: true, Run: run}}})
	}
	running := auth.RunGrant{RepoID: repo, Permissions: []string{"annotations.write", "repo.push", "repo.read"}}
	tests := []struct {
		name       string
		ctx        context.Context
		scope      auth.Scope
		scopeID    uuid.UUID
		wantHeld   []string
		permission string
		wantRepos  []uuid.UUID
	}{
		{name: "what the run declared, in its repository, pushing nothing", ctx: token(running), scope: auth.ScopeRepository, scopeID: repo,
			wantHeld: []string{"annotations.write", "repo.read", "secrets.read"}, permission: "repo.read", wantRepos: []uuid.UUID{repo}},
		{name: "its organization, which it reads", ctx: token(running), scope: auth.ScopeOrganization, scopeID: org,
			wantHeld: []string{"org.read", "secrets.read"}, permission: "annotations.write", wantRepos: []uuid.UUID{repo}},
		{name: "another repository, where the job holds its grants alone", ctx: token(running), scope: auth.ScopeRepository, scopeID: other,
			wantHeld: []string{"secrets.read"}, permission: "repo.push"},
		{name: "a run that ended leaves it nothing, not even the job's grants", ctx: token(auth.RunGrant{}), scope: auth.ScopeRepository,
			scopeID: repo, permission: "secrets.read"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := auth.NewAuthorizer(g)
			held, err := a.Holds(tt.ctx, agent, tt.scope, tt.scopeID)
			if err != nil || !slices.Equal(held, tt.wantHeld) {
				t.Errorf("Holds() = %v, %v, want %v", held, err, tt.wantHeld)
			}
			repos, err := a.Repositories(tt.ctx, agent, org, tt.permission)
			if err != nil || !slices.Equal(repos, tt.wantRepos) {
				t.Errorf("Repositories(%s) = %v, %v, want %v", tt.permission, repos, err, tt.wantRepos)
			}
		})
	}
}

// TestAuthorizerUnderADeliveryToken holds a delivery's token, which acts as its target while it renders, to reading
// its organization and repository, and to uploading its own delivery's render.
func TestAuthorizerUnderADeliveryToken(t *testing.T) {
	target, org, repo, delivery := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	g := scoped{repo: repo, held: []string{"secrets.read"}}
	token := auth.Authentication{User: auth.User{Principal: auth.Principal{ID: target, Kind: auth.KindTarget}},
		Credential: auth.Credential{ID: delivery, Kind: auth.CredentialDeliveryToken, PrincipalID: target, OrgID: org, RepoID: repo,
			Permissions: []string{"repo.read"}}}
	run := token
	run.Credential.Kind = auth.CredentialRunToken
	tests := []struct {
		name       string
		viewer     *auth.Authentication
		scope      auth.Scope
		scopeID    uuid.UUID
		want       []string
		uploads    uuid.UUID
		wantUpload bool
	}{
		{name: "its repository: reading it", viewer: &token, scope: auth.ScopeRepository, scopeID: repo,
			want: []string{"repo.read", "secrets.read"}, uploads: delivery, wantUpload: true},
		{name: "its organization: reading it", viewer: &token, scope: auth.ScopeOrganization, scopeID: org, want: []string{"org.read", "org.view"},
			uploads: delivery, wantUpload: true},
		{name: "another repository: nothing, and not another delivery's render", viewer: &token, scope: auth.ScopeRepository,
			scopeID: uuid.New(), uploads: uuid.New()},
		{name: "a run's token by the same ID uploads nothing", viewer: &run, scope: auth.ScopeRepository, scopeID: repo,
			want: []string{"repo.read", "secrets.read"}, uploads: delivery},
		{name: "no token: its grants alone", scope: auth.ScopeRepository, scopeID: repo, want: []string{"secrets.read"}, uploads: delivery},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			if tt.viewer != nil {
				ctx = auth.WithViewer(ctx, *tt.viewer)
			}
			a := auth.NewAuthorizer(g)
			held, err := a.Holds(ctx, target, tt.scope, tt.scopeID)
			if err != nil || !slices.Equal(held, tt.want) {
				t.Errorf("Holds() = %v, %v, want %v", held, err, tt.want)
			}
			err = a.Renders(ctx, tt.uploads)
			if tt.wantUpload != (err == nil) || err != nil && !errors.Is(err, auth.ErrForbidden) {
				t.Errorf("Renders() = %v, want allowed %t", err, tt.wantUpload)
			}
		})
	}
}

// TestAmong keeps the objects a list answers to those the request's credential lets its principal reach: a personal
// token's permissions narrow them, and a task token's assigner caps them.
func TestAmong(t *testing.T) {
	agent, alice, user, a, b, c := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	listed := map[uuid.UUID][]uuid.UUID{agent: {a, b}, alice: {b, c}, user: {a, c}}
	list := func(_ context.Context, principalID uuid.UUID) ([]uuid.UUID, error) {
		return slices.Clone(listed[principalID]), nil
	}
	task := func(assigner uuid.UUID) *auth.Authentication {
		return &auth.Authentication{User: auth.User{Principal: auth.Principal{ID: agent, Kind: auth.KindAgent}},
			Credential: auth.Credential{Kind: auth.CredentialTaskToken, PrincipalID: agent, Task: auth.TaskGrant{ID: uuid.New(), AssignerID: assigner}}}
	}
	personal := func(permissions ...string) *auth.Authentication {
		return &auth.Authentication{User: auth.User{Principal: auth.Principal{ID: user, Kind: auth.KindUser}},
			Credential: auth.Credential{ID: uuid.New(), Kind: auth.CredentialPersonalToken, Permissions: permissions}}
	}
	tests := []struct {
		name      string
		viewer    *auth.Authentication
		principal uuid.UUID
		want      []uuid.UUID
	}{
		{name: "no token: what the list answers", principal: user, want: []uuid.UUID{a, c}},
		{name: "a personal token that lists the permission", viewer: personal("artifacts.read"), principal: user, want: []uuid.UUID{a, c}},
		{name: "a personal token that doesn't", viewer: personal("repo.read"), principal: user},
		{name: "a task token: those its assigner reaches too", viewer: task(alice), principal: agent, want: []uuid.UUID{b}},
		{name: "a task Cobranch started: the agent's own", viewer: task(agent), principal: agent, want: []uuid.UUID{a, b}},
		{name: "a task whose assigner is gone: none", viewer: task(uuid.Nil), principal: agent},
		{name: "a task token never caps someone else", viewer: task(alice), principal: user, want: []uuid.UUID{a, c}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			if tt.viewer != nil {
				ctx = auth.WithViewer(ctx, *tt.viewer)
			}
			got, err := auth.NewAuthorizer(grants{}).Among(ctx, tt.principal, uuid.New(), "artifacts.read", list)
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("Among() = %v, %v, want %v", got, err, tt.want)
			}
		})
	}
}

// TestAuthorizerAddsWhatIsPublic holds the authorizer to the public access design: everyone holds what Anonymous's
// grants give, clamped to reading, whatever their credential, and Anonymous holds nothing else. Own answers what each
// holds without what is public, which is nothing for a request that reads as a visitor, a preview's included.
func TestAuthorizerAddsWhatIsPublic(t *testing.T) {
	user, repo, private := uuid.New(), uuid.New(), uuid.New()
	g := grants{held: []string{"org.read", "repo.push", "repo.read"}, repos: []uuid.UUID{private},
		public: []string{"issues.read", "repo.manage", "repo.push", "repo.read", "secrets.read"}, publicRepos: []uuid.UUID{repo}}
	session := &auth.Authentication{User: auth.User{Principal: auth.Principal{ID: user, Kind: auth.KindUser}}, Session: auth.Session{ID: uuid.New()}}
	token := &auth.Authentication{User: auth.User{Principal: auth.Principal{ID: user, Kind: auth.KindUser}},
		Credential: auth.Credential{ID: uuid.New(), Kind: auth.CredentialPersonalToken, Permissions: []string{"annotations.write"}}}
	task := &auth.Authentication{User: auth.User{Principal: auth.Principal{ID: user, Kind: auth.KindAgent}},
		Credential: auth.Credential{Kind: auth.CredentialTaskToken, PrincipalID: user, Task: auth.TaskGrant{ID: uuid.New(), AssignerID: uuid.Nil}}}
	tests := []struct {
		name          string
		viewer        *auth.Authentication
		as            func(context.Context) context.Context
		principal     uuid.UUID
		scope         auth.Scope
		wantHeld      []string
		wantOwn       []string
		wantRepos     []uuid.UUID
		wantPushRepos []uuid.UUID
	}{
		{name: "a member holds their own and what is public", viewer: session, principal: user, scope: auth.ScopeRepository,
			wantHeld: []string{"issues.read", "org.read", "repo.push", "repo.read"}, wantOwn: []string{"org.read", "repo.push", "repo.read"},
			wantRepos: []uuid.UUID{private, repo}, wantPushRepos: []uuid.UUID{private}},
		{name: "anonymous holds what is public, read-only, and none of its own", principal: auth.AnonymousID, scope: auth.ScopeRepository,
			wantHeld: []string{"issues.read", "repo.read"}, wantRepos: []uuid.UUID{repo}},
		{name: "a token that lists no read permission still reads what is public", viewer: token, principal: user, scope: auth.ScopeRepository,
			wantHeld: []string{"issues.read", "repo.read"}, wantRepos: []uuid.UUID{repo}},
		{name: "a task whose assigner is gone still reads what is public", viewer: task, principal: user, scope: auth.ScopeRepository,
			wantHeld: []string{"issues.read", "repo.read"}, wantRepos: []uuid.UUID{repo}},
		{name: "a member whose request reads as a visitor holds what is public alone", viewer: session, as: auth.AsVisitor,
			principal: user, scope: auth.ScopeRepository, wantHeld: []string{"issues.read", "repo.read"}, wantRepos: []uuid.UUID{repo}},
		{name: "a member who previews as a visitor holds what is public alone", viewer: session,
			as: func(ctx context.Context) context.Context {
				return auth.Previewing(ctx, auth.Preview{OrgID: uuid.New(), RepoID: repo})
			},
			principal: user, scope: auth.ScopeRepository, wantHeld: []string{"issues.read", "repo.read"}, wantRepos: []uuid.UUID{repo}},
		{name: "nothing is public at a secret", viewer: session, principal: auth.AnonymousID, scope: auth.ScopeSecret, wantRepos: []uuid.UUID{repo}},
		{name: "nothing is public at the installation", viewer: session, principal: user, scope: auth.ScopeInstallation,
			wantHeld: []string{"org.read", "repo.push", "repo.read"}, wantOwn: []string{"org.read", "repo.push", "repo.read"},
			wantRepos: []uuid.UUID{private, repo}, wantPushRepos: []uuid.UUID{private}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := request(tt.viewer, tt.as)
			a := auth.NewAuthorizer(g)
			held, err := a.Holds(ctx, tt.principal, tt.scope, repo)
			if err != nil || !slices.Equal(held, tt.wantHeld) {
				t.Errorf("Holds() = %v, %v, want %v", held, err, tt.wantHeld)
			}
			if own, err := a.Own(ctx, tt.principal, tt.scope, repo); err != nil || !slices.Equal(own, tt.wantOwn) {
				t.Errorf("Own() = %v, %v, want %v", own, err, tt.wantOwn)
			}
			if got, err := a.Repositories(ctx, tt.principal, uuid.New(), "repo.read"); err != nil || !slices.Equal(got, tt.wantRepos) {
				t.Errorf("Repositories(repo.read) = %v, %v, want %v", got, err, tt.wantRepos)
			}
			if got, err := a.Repositories(ctx, tt.principal, uuid.New(), "repo.push"); err != nil || !slices.Equal(got, tt.wantPushRepos) {
				t.Errorf("Repositories(repo.push) = %v, %v, want %v", got, err, tt.wantPushRepos)
			}
		})
	}
}

// request is the context of a request that viewer makes, none for Anonymous, and that as marks, if it isn't nil.
func request(viewer *auth.Authentication, as func(context.Context) context.Context) context.Context {
	ctx := context.Background()
	if viewer != nil {
		ctx = auth.WithViewer(ctx, *viewer)
	}
	if as != nil {
		ctx = as(ctx)
	}
	return ctx
}

// TestAuthorizerListsNothingAmongForAnonymous holds Among to Anonymous's grants giving no artifact to everyone yet, even
// where list would answer some for it.
func TestAuthorizerAddsWhatIsPublicAtAnArtifact(t *testing.T) {
	user, artifact := uuid.New(), uuid.New()
	g := grants{held: []string{"artifacts.write"}, public: []string{"artifacts.list", "artifacts.read"}, publicArtifacts: []uuid.UUID{artifact}}
	a := auth.NewAuthorizer(g)
	ctx := auth.WithViewer(context.Background(), auth.Authentication{User: auth.User{Principal: auth.Principal{ID: user, Kind: auth.KindUser}},
		Session: auth.Session{ID: uuid.New()}})
	if held, err := a.Holds(ctx, user, auth.ScopeArtifact, artifact); err != nil ||
		!slices.Equal(held, []string{"artifacts.list", "artifacts.read", "artifacts.write"}) {
		t.Errorf("Holds() = %v, %v, want its own and what its public audience gives", held, err)
	}
	tests := []struct {
		permission string
		want       []uuid.UUID
	}{
		{permission: "artifacts.list", want: []uuid.UUID{artifact}},
		{permission: "artifacts.read", want: []uuid.UUID{artifact}},
		{permission: "artifacts.write"},
		{permission: "repo.read"},
	}
	for _, tt := range tests {
		if got, err := a.PublicArtifacts(ctx, uuid.New(), uuid.Nil, tt.permission); err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("PublicArtifacts(%s) = %v, %v, want %v", tt.permission, got, err, tt.want)
		}
	}
}

func TestAuthorizerListsNothingAmongForAnonymous(t *testing.T) {
	list := func(context.Context, uuid.UUID) ([]uuid.UUID, error) { return []uuid.UUID{uuid.New()}, nil }
	user := uuid.New()
	tests := []struct {
		name      string
		ctx       context.Context
		principal uuid.UUID
	}{
		{"Anonymous", context.Background(), auth.AnonymousID},
		{"a member whose request reads as a visitor", auth.AsVisitor(context.Background()), user},
		{"a member who previews as a visitor", auth.Previewing(context.Background(), auth.Preview{OrgID: uuid.New()}), user},
	}
	for _, tt := range tests {
		got, err := auth.NewAuthorizer(grants{}).Among(tt.ctx, tt.principal, uuid.New(), "artifacts.read", list)
		if err != nil || len(got) != 0 {
			t.Errorf("%s: Among() = %v, %v, want none", tt.name, got, err)
		}
	}
}

// TestAuthorizerUnderAnAppsToken holds the authorizer to an app's grant: it reads alone, does what its person may but
// manage the installation, or, let run the installation, all its person may; in every organization of its person's, or
// only in those they picked, where it holds nothing elsewhere, at the installation included. The fake answers the same
// permissions at every scope.
func TestAuthorizerUnderAnAppsToken(t *testing.T) {
	user, picked, other := uuid.New(), uuid.New(), uuid.New()
	inPicked, inOther := uuid.New(), uuid.New()
	g := grants{held: []string{"installation.manage", "orgs.create", "org.read", "repo.read", "repo.push"}, repos: []uuid.UUID{inPicked},
		orgOf: map[uuid.UUID]uuid.UUID{inPicked: picked, inOther: other}}
	app := func(access auth.OAuthAccess, orgIDs ...uuid.UUID) *auth.Authentication {
		return &auth.Authentication{User: auth.User{Principal: auth.Principal{ID: user, Kind: auth.KindUser}},
			Credential: auth.Credential{ID: uuid.New(), Kind: auth.CredentialOAuth, OAuth: auth.OAuthGrant{Access: access, OrgIDs: orgIDs}}}
	}
	read, write := []string{"org.read", "repo.read"}, []string{"org.read", "orgs.create", "repo.push", "repo.read"}
	administer := []string{"installation.manage", "org.read", "orgs.create", "repo.push", "repo.read"}
	tests := []struct {
		name                                   string
		viewer                                 *auth.Authentication
		wantInstallation, wantPicked, wantElse []string
	}{
		{name: "read, everywhere", viewer: app(auth.OAuthRead), wantInstallation: read, wantPicked: read, wantElse: read},
		{name: "write, everywhere", viewer: app(auth.OAuthWrite), wantInstallation: write, wantPicked: write, wantElse: write},
		{name: "write, in one organization", viewer: app(auth.OAuthWrite, picked), wantPicked: write},
		{name: "run the installation", viewer: app(auth.OAuthAdminister), wantInstallation: administer, wantPicked: administer, wantElse: administer},
		{name: "read, in one organization", viewer: app(auth.OAuthRead, picked), wantPicked: read},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := auth.WithViewer(context.Background(), *tt.viewer)
			a := auth.NewAuthorizer(g)
			for _, at := range []struct {
				scope   auth.Scope
				scopeID uuid.UUID
				want    []string
			}{{auth.ScopeInstallation, uuid.Nil, tt.wantInstallation}, {auth.ScopeRepository, inPicked, tt.wantPicked}, {auth.ScopeRepository, inOther, tt.wantElse}} {
				if held, err := a.Holds(ctx, user, at.scope, at.scopeID); err != nil || !slices.Equal(held, at.want) {
					t.Errorf("Holds(%s %s) = %v, %v, want %v", at.scope, at.scopeID, held, err, at.want)
				}
			}
			reachesOther := tt.wantElse != nil
			if repos, err := a.Repositories(ctx, user, other, "repo.read"); err != nil || (len(repos) > 0) != reachesOther {
				t.Errorf("Repositories(other) = %v, %v, want some %t", repos, err, reachesOther)
			}
			list := func(context.Context, uuid.UUID) ([]uuid.UUID, error) { return []uuid.UUID{uuid.New()}, nil }
			if ids, err := a.Among(ctx, user, other, "artifacts.read", list); err != nil || (len(ids) > 0) != reachesOther {
				t.Errorf("Among(other) = %v, %v, want some %t", ids, err, reachesOther)
			}
		})
	}
}

func TestAuthorizerUnderAGitCredential(t *testing.T) {
	user, other, orgID, repo, elsewhere := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	g := grants{held: []string{"org.read", "repo.bypass", "repo.manage", "repo.merge", "repo.push", "repo.read"}, repos: []uuid.UUID{repo, elsewhere}}
	gitCredential := func(access auth.GitAccess) auth.Authentication {
		return auth.Authentication{User: auth.User{Principal: auth.Principal{ID: user, Kind: auth.KindUser}}, Session: auth.Session{ID: uuid.New()},
			Git: auth.GitGrant{ID: uuid.New(), OrgID: orgID, RepoID: repo, Access: access, ExpiresAt: now.Add(auth.GitCredentialLifetime)}}
	}
	tests := []struct {
		name          string
		viewer        auth.Authentication
		principal     uuid.UUID
		scope         auth.Scope
		scopeID       uuid.UUID
		wantOwn       []string
		wantActs      bool
		wantRepoCount int
	}{
		{name: "to write, on its repository", viewer: gitCredential(auth.GitWrite), principal: user, scope: auth.ScopeRepository, scopeID: repo,
			wantOwn: []string{"repo.bypass", "repo.merge", "repo.push", "repo.read"}},
		{name: "to read, on its repository", viewer: gitCredential(auth.GitRead), principal: user, scope: auth.ScopeRepository, scopeID: repo,
			wantOwn: []string{"repo.read"}},
		{name: "on another repository", viewer: gitCredential(auth.GitWrite), principal: user, scope: auth.ScopeRepository, scopeID: elsewhere},
		{name: "at its organization", viewer: gitCredential(auth.GitWrite), principal: user, scope: auth.ScopeOrganization, scopeID: orgID},
		{name: "never someone else", viewer: gitCredential(auth.GitRead), principal: other, scope: auth.ScopeRepository, scopeID: repo,
			wantOwn: []string{"org.read", "repo.bypass", "repo.manage", "repo.merge", "repo.push", "repo.read"}, wantActs: true, wantRepoCount: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := auth.WithViewer(context.Background(), tt.viewer)
			a := auth.NewAuthorizer(g)
			own, err := a.Own(ctx, tt.principal, tt.scope, tt.scopeID)
			if err != nil || !slices.Equal(own, tt.wantOwn) {
				t.Errorf("Own() = %v, %v; want %v", own, err, tt.wantOwn)
			}
			if got := auth.ActsIn(ctx, tt.principal, orgID); got != tt.wantActs {
				t.Errorf("ActsIn() = %t, want %t", got, tt.wantActs)
			}
			repos, err := a.Repositories(ctx, tt.principal, orgID, "repo.read")
			if err != nil || len(repos) != tt.wantRepoCount {
				t.Errorf("Repositories() = %v, %v; want %d", repos, err, tt.wantRepoCount)
			}
		})
	}
}

// TestIssues lists the single issues Dana holds issues.read on, whatever her request comes with. Scout is an agent, given
// one issue, whose tasks Dana or Lee, who reads none, assigned.
func TestIssues(t *testing.T) {
	t.Parallel()
	dana, lee, scout, org, repo := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	danaIssue, scoutIssue := uuid.New(), uuid.New()
	a := auth.NewAuthorizer(byPrincipal{
		dana:             {held: []string{"issues.read"}, issues: []uuid.UUID{danaIssue}, repos: []uuid.UUID{repo}},
		scout:            {held: []string{"issues.read"}, issues: []uuid.UUID{scoutIssue}, repos: []uuid.UUID{repo}},
		auth.AnonymousID: {held: []string{"issues.read"}, issues: []uuid.UUID{danaIssue}},
	})
	with := func(id uuid.UUID, c auth.Credential) context.Context {
		return auth.WithViewer(context.Background(), auth.Authentication{User: auth.User{Principal: auth.Principal{ID: id}}, Credential: c})
	}
	task := func(assignerID uuid.UUID) context.Context {
		return with(scout, auth.Credential{Kind: auth.CredentialTaskToken, Task: auth.TaskGrant{ID: uuid.New(), OrgID: org, AssignerID: assignerID}})
	}
	for _, tc := range []struct {
		name      string
		ctx       context.Context
		principal uuid.UUID
		want      []uuid.UUID
	}{
		{"by her session", context.Background(), dana, []uuid.UUID{danaIssue}},
		{"previewing as a visitor", auth.AsVisitor(context.Background()), dana, nil},
		{"Anonymous", context.Background(), auth.AnonymousID, nil},
		{"by a token that reads issues", with(dana, auth.Credential{Kind: auth.CredentialPersonalToken, Permissions: []string{"issues.read"}}), dana, []uuid.UUID{danaIssue}},
		{"by a token that doesn't", with(dana, auth.Credential{Kind: auth.CredentialPersonalToken, Permissions: []string{"repo.read"}}), dana, nil},
		{"by an app in this organization", with(dana, auth.Credential{Kind: auth.CredentialOAuth, OAuth: auth.OAuthGrant{Access: auth.OAuthRead, OrgIDs: []uuid.UUID{org}}}), dana,
			[]uuid.UUID{danaIssue}},
		{"by an app in another", with(dana, auth.Credential{Kind: auth.CredentialOAuth, OAuth: auth.OAuthGrant{Access: auth.OAuthRead, OrgIDs: []uuid.UUID{uuid.New()}}}), dana, nil},
		{"an agent on a task of hers", task(dana), scout, []uuid.UUID{scoutIssue, danaIssue}},
		{"an agent on a task of Lee's", task(lee), scout, nil},
		{"an agent on a task whose assigner is gone", task(uuid.Nil), scout, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := a.Issues(tc.ctx, tc.principal, org, "issues.read")
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("Issues() = %v, %v, want %v", got, err, tc.want)
			}
		})
	}
	if got, err := a.IssueScopes(context.Background(), dana, org, "issues.read"); err != nil || !slices.Equal(got, []uuid.UUID{repo, danaIssue}) {
		t.Errorf("IssueScopes() = %v, %v, want her repository and her issue", got, err)
	}
}
