package reviewers_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/reviewers"
	"cobranch.dev/internal/services/reviewers/reviewerstest"
)

// fixture is Acme, public, with Olivia its Owner, Max a Member and Gwen a Guest who reads website alone; Nia belongs
// nowhere. Acme's repositories are website and web-legacy; its agents security and style, and website's own style.
// Acme keeps one reviewer, security's, of every repository but web-legacy.
type fixture struct {
	orgs                   *orgstest.Store
	store                  *reviewerstest.Store
	service                *reviewers.Service
	acme, website, legacy  uuid.UUID
	olivia, max, gwen, nia reviewers.Viewer
	security, style        agents.Principal
	websiteStyle           agents.Principal
	guard                  reviewers.Reviewer
}

func user(name string) reviewers.Viewer {
	return reviewers.Viewer{Principal: auth.Principal{ID: uuid.New(), Kind: auth.KindUser, DisplayName: name}}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	o := orgstest.NewStore()
	s := reviewerstest.NewStore(o)
	f := &fixture{orgs: o, store: s, service: reviewers.NewService(s, auth.NewAuthorizer(o)), acme: uuid.New(), website: uuid.New(), legacy: uuid.New(),
		security: agents.Principal{ID: uuid.New(), DisplayName: "security", Username: "security"}, style: agents.Principal{ID: uuid.New(), DisplayName: "style", Username: "style"},
		websiteStyle: agents.Principal{ID: uuid.New(), DisplayName: "style", Username: "style"}}
	f.olivia, f.max, f.gwen, f.nia = user("Olivia"), user("Max"), user("Gwen"), user("Nia")
	for _, v := range []reviewers.Viewer{f.olivia, f.max, f.gwen, f.nia} {
		o.AddUser(v.ID, v.DisplayName)
	}
	o.Orgs[f.acme] = orgs.Organization{ID: f.acme, Slug: "acme"}
	o.Repos[f.website], o.Repos[f.legacy] = f.acme, f.acme
	s.Slugs[f.website], s.Slugs[f.legacy] = "website", "web-legacy"
	o.AddMember(f.acme, f.olivia.ID, auth.RoleOwner)
	o.AddMember(f.acme, f.max.ID, auth.RoleMember)
	o.AddMember(f.acme, f.gwen.ID, auth.RoleGuest)
	o.Grant(f.gwen.ID, auth.RoleReader, auth.ScopeRepository, f.website)
	o.AllowPublicAccess(true)
	o.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme)
	o.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website)
	s.OrgAgents[f.acme] = []agents.Principal{f.security, f.style}
	s.RepoAgents[f.website] = []agents.Principal{f.websiteStyle}
	f.guard = reviewers.Reviewer{ID: uuid.New(), OrgID: f.acme, Agent: f.security, Required: true, Rules: reviewers.Rules{
		Repositories: []string{"!web-legacy"}, Branches: []string{"**"}, Paths: []string{"**"}, Include: []string{}, MaxDiffLines: 5000}}
	s.Add(f.guard)
	return f
}

func TestReadingReviewers(t *testing.T) {
	visiting := auth.AsVisitor(context.Background())
	tests := []struct {
		name      string
		ctx       context.Context
		viewer    func(*fixture) reviewers.Viewer
		wantTakes []string
		wantErr   error
	}{
		{name: "the Owner", viewer: func(f *fixture) reviewers.Viewer { return f.olivia }, wantTakes: []string{"website"}},
		{name: "a Member who reads no repository", viewer: func(f *fixture) reviewers.Viewer { return f.max }, wantTakes: []string{}},
		{name: "a Guest takes in what they read", viewer: func(f *fixture) reviewers.Viewer { return f.gwen }, wantTakes: []string{"website"}},
		{name: "a visitor", ctx: visiting, viewer: func(f *fixture) reviewers.Viewer { return f.nia }, wantErr: reviewers.ErrNotFound},
		{name: "a stranger", viewer: func(f *fixture) reviewers.Viewer { return f.nia }, wantErr: reviewers.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			ctx := cmpCtx(tt.ctx)
			list, err := f.service.List(ctx, tt.viewer(f), f.acme)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("List() = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				return
			}
			if len(list) != 1 || list[0].ID != f.guard.ID || !reflect.DeepEqual(list[0].Takes, tt.wantTakes) {
				t.Errorf("List() = %+v, want the guard taking %v", list, tt.wantTakes)
			}
			got, err := f.service.Get(ctx, tt.viewer(f), f.acme, f.guard.ID)
			if err != nil || !reflect.DeepEqual(got.Takes, tt.wantTakes) {
				t.Errorf("Get() = %+v, %v", got, err)
			}
		})
	}
}

// cmpCtx is ctx, or the background without one.
func cmpCtx(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func TestChangingReviewers(t *testing.T) {
	tests := []struct {
		name      string
		viewer    func(*fixture) reviewers.Viewer
		change    func(*fixture, reviewers.Viewer) (reviewers.Reviewer, error)
		wantErr   error
		wantField string
		check     func(*testing.T, *fixture, reviewers.Reviewer)
	}{
		{name: "add one", viewer: owner, change: func(f *fixture, v reviewers.Viewer) (reviewers.Reviewer, error) {
			return f.service.Create(context.Background(), v, f.acme, reviewers.Input{Agent: "STYLE", Rules: reviewers.Rules{Repositories: []string{"web-*"}}})
		}, check: func(t *testing.T, f *fixture, r reviewers.Reviewer) {
			if r.Agent != f.style || !reflect.DeepEqual(r.Takes, []string{"web-legacy"}) || r.MaxDiffLines != reviewers.DefaultMaxDiffLines {
				t.Errorf("created %+v", r)
			}
		}},
		{name: "add one of a repository's agent", viewer: owner, wantField: "agent", change: func(f *fixture, v reviewers.Viewer) (reviewers.Reviewer, error) {
			f.store.OrgAgents[f.acme] = f.store.OrgAgents[f.acme][:1]
			return f.service.Create(context.Background(), v, f.acme, reviewers.Input{Agent: "style"})
		}},
		{name: "add one as a Member", viewer: member, wantErr: auth.ErrForbidden, change: func(f *fixture, v reviewers.Viewer) (reviewers.Reviewer, error) {
			return f.service.Create(context.Background(), v, f.acme, reviewers.Input{Agent: "style"})
		}},
		{name: "change one", viewer: owner, change: func(f *fixture, v reviewers.Viewer) (reviewers.Reviewer, error) {
			return f.service.Update(context.Background(), v, f.acme, f.guard.ID, 1, reviewers.Patch{Required: new(false), Repositories: new([]string)})
		}, check: func(t *testing.T, _ *fixture, r reviewers.Reviewer) {
			if r.Required || !reflect.DeepEqual(r.Repositories, []string{"**"}) || len(r.Takes) != 2 || r.Version != 2 {
				t.Errorf("changed %+v", r)
			}
		}},
		{name: "change one read before a change", viewer: owner, wantErr: reviewers.ErrChanged, change: func(f *fixture, v reviewers.Viewer) (reviewers.Reviewer, error) {
			return f.service.Update(context.Background(), v, f.acme, f.guard.ID, 7, reviewers.Patch{Required: new(false)})
		}},
		{name: "change one of another organization", viewer: owner, wantErr: reviewers.ErrNotFound, change: func(f *fixture, v reviewers.Viewer) (reviewers.Reviewer, error) {
			return f.service.Update(context.Background(), v, f.acme, uuid.New(), reviewers.AnyVersion, reviewers.Patch{})
		}},
		{name: "delete one", viewer: owner, change: func(f *fixture, v reviewers.Viewer) (reviewers.Reviewer, error) {
			return reviewers.Reviewer{}, f.service.Delete(context.Background(), v, f.acme, f.guard.ID, reviewers.AnyVersion)
		}, check: func(t *testing.T, f *fixture, _ reviewers.Reviewer) {
			if len(f.store.Reviewers) != 0 || f.store.Events[0] != "reviewer.deleted" {
				t.Errorf("left %+v, recorded %v", f.store.Reviewers, f.store.Events)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			got, err := tt.change(f, tt.viewer(f))
			var verr *auth.ValidationError
			switch {
			case tt.wantField != "":
				if !errors.As(err, &verr) || verr.Field != tt.wantField {
					t.Fatalf("got %v, want a validation error of %s", err, tt.wantField)
				}
			case !errors.Is(err, tt.wantErr):
				t.Fatalf("got %v, want %v", err, tt.wantErr)
			case tt.check != nil:
				tt.check(t, f, got)
			}
		})
	}
}

func owner(f *fixture) reviewers.Viewer  { return f.olivia }
func member(f *fixture) reviewers.Viewer { return f.max }

func TestRepositoryReviewers(t *testing.T) {
	f := newFixture(t)
	f.store.Declared[f.website] = []reviewers.Declared{
		{Agent: "Style", Line: 3, Rules: reviewers.Rules{Branches: []string{"staging-*"}}},
		{Agent: "security", Line: 7, Rules: reviewers.Rules{Paths: []string{"terraform/**"}}},
		{Agent: "gone", Line: 11},
	}
	got, err := f.service.OfRepository(context.Background(), f.gwen, f.acme, f.website)
	if err != nil {
		t.Fatal(err)
	}
	want := []reviewers.RepositoryReviewer{
		{Level: reviewers.LevelOrganization, AgentName: "security", Agent: &f.security, Required: true, ReviewerID: f.guard.ID, Rules: f.guard.Rules},
		{Level: reviewers.LevelRepository, AgentName: "Style", Agent: &f.websiteStyle, Line: 3, Rules: reviewers.Rules{Branches: []string{"staging-*"}}},
		{Level: reviewers.LevelRepository, AgentName: "security", Agent: &f.security, Line: 7, Rules: reviewers.Rules{Paths: []string{"terraform/**"}}},
		{Level: reviewers.LevelRepository, AgentName: "gone", Line: 11},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("OfRepository() = %+v, want %+v", got, want)
	}
	if legacy, err := f.service.OfRepository(context.Background(), f.olivia, f.acme, f.legacy); err != nil || len(legacy) != 0 {
		t.Errorf("web-legacy's reviewers = %+v, %v; want none", legacy, err)
	}
	for name, tc := range map[string]struct {
		ctx     context.Context
		v       reviewers.Viewer
		repoID  uuid.UUID
		wantErr error
	}{
		"a visitor":                      {auth.AsVisitor(context.Background()), f.nia, f.website, auth.ErrForbidden},
		"a Guest of a repository unread": {context.Background(), f.gwen, f.legacy, repos.ErrNotFound},
	} {
		if _, err := f.service.OfRepository(tc.ctx, tc.v, f.acme, tc.repoID); !errors.Is(err, tc.wantErr) {
			t.Errorf("%s: OfRepository() = %v, want %v", name, err, tc.wantErr)
		}
	}
}

// failingPublic is Acme's grants, whose public permissions can't be read.
type failingPublic struct{ *orgstest.Store }

// errGrantsDown is failingPublic's failure.
var errGrantsDown = errors.New("grants are down")

func (failingPublic) Public(context.Context, auth.Scope, uuid.UUID) ([]string, error) {
	return nil, errGrantsDown
}

func TestRepositoryReviewersWhenGrantsFail(t *testing.T) {
	f := newFixture(t)
	service := reviewers.NewService(f.store, auth.NewAuthorizer(failingPublic{f.orgs}))
	_, err := service.OfRepository(context.Background(), f.gwen, f.acme, f.legacy)
	if !errors.Is(err, errGrantsDown) || errors.Is(err, repos.ErrNotFound) {
		t.Errorf("OfRepository() = %v, want the grants' failure, not a missing repository", err)
	}
}
