package repos_test

import (
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/repos"
)

var anonymous = repos.Viewer{Principal: auth.Anonymous}

// pushed records that repo was last pushed to hours after now.
func (f *fixture) pushed(repo repos.Repository, hours int) {
	f.store.RepoSummaries[repo.ID] = repos.Summary{LastPushAt: now.Add(time.Duration(hours) * time.Hour)}
}

// publish allows public access, makes Acme and website public, and has website pushed to.
func (f *fixture) publish() {
	f.orgs.AllowPublicAccess(true)
	f.orgs.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme.ID)
	f.orgs.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website.ID)
	f.pushed(f.website, 1)
}

// addPublic adds public organization slug, with Olivia its Owner, and count public repositories r00, r01 and so on,
// each pushed to an hour after the one before it, so that the last is the newest.
func (f *fixture) addPublic(t *testing.T, slug string, count int) {
	t.Helper()
	org := orgs.Organization{ID: uuid.New(), Slug: slug, Name: slug, MembershipRoleID: auth.RoleMember, CreatedAt: now}
	f.orgs.Orgs[org.ID], f.orgs.Slugs[org.Slug] = org, org.ID
	f.orgs.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, org.ID)
	f.orgs.AddMember(org.ID, f.olivia.ID, auth.RoleOwner)
	for i := range count {
		r := repos.Repository{ID: uuid.New(), OrgID: org.ID, Slug: fmt.Sprintf("r%02d", i), Name: "x", ObjectFormat: repos.ObjectFormatSHA1, CreatedBy: f.olivia.ID, CreatedAt: now}
		if err := f.store.Create(t.Context(), f.olivia.ID, r, 0); err != nil {
			t.Fatal(err)
		}
		f.orgs.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, r.ID)
		f.pushed(r, 10+i)
	}
}

// paths names a group's entries, organization/repository, in its order.
func paths(g repos.HomeGroup) []string {
	out := make([]string, 0, len(g.Entries))
	for _, e := range g.Entries {
		out = append(out, e.OrganizationSlug+"/"+e.Slug)
	}
	return out
}

// TestHome checks who the home lists what for: a visitor and a signed-in non-member only what is public and pushed to,
// a member what their own grants read, first, and nobody a private repository that isn't theirs.
func TestHome(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name               string
		setup              func(f *fixture)
		viewer             func(f *fixture) repos.Viewer
		wantYours, wantPub []string
		wantErr            error
	}{
		{name: "signed out", setup: (*fixture).publish, viewer: func(*fixture) repos.Viewer { return anonymous },
			wantPub: []string{"acme/website"}},
		{name: "signed out while the installation forbids public access", setup: func(f *fixture) { f.publish(); f.orgs.AllowPublicAccess(false) },
			viewer: func(*fixture) repos.Viewer { return anonymous }, wantErr: auth.ErrUnauthenticated},
		{name: "signed in, a member of nothing", setup: (*fixture).publish, viewer: func(f *fixture) repos.Viewer { return f.nia },
			wantPub: []string{"acme/website"}},
		{name: "an Owner reads both, the one never pushed to last, and public leaves out theirs", setup: (*fixture).publish,
			viewer: func(f *fixture) repos.Viewer { return f.olivia }, wantYours: []string{"acme/website", "acme/secret"}},
		{name: "a person granted on one repository only", setup: (*fixture).publish, viewer: func(f *fixture) repos.Viewer { return f.max },
			wantYours: []string{"acme/website"}},
		{name: "a member whose grants read no repository sees it as public", setup: (*fixture).publish,
			viewer: func(f *fixture) repos.Viewer { return f.gwen }, wantPub: []string{"acme/website"}},
		{name: "a member while the installation forbids public access", setup: func(f *fixture) { f.publish(); f.orgs.AllowPublicAccess(false) },
			viewer: func(f *fixture) repos.Viewer { return f.gwen }},
		{name: "an organization turned private", setup: func(f *fixture) {
			f.publish()
			f.orgs.Grants = slices.DeleteFunc(f.orgs.Grants, func(g orgstest.Grant) bool {
				return g.Principal == auth.AnonymousID && g.Scope == auth.ScopeOrganization
			})
		}, viewer: func(f *fixture) repos.Viewer { return f.nia }},
		{name: "a public repository never pushed to", setup: func(f *fixture) { f.publish(); delete(f.store.RepoSummaries, f.website.ID) },
			viewer: func(f *fixture) repos.Viewer { return f.nia }},
		{name: "a private repository pushed to", setup: func(f *fixture) { f.publish(); f.pushed(f.secret, 5) },
			viewer: func(f *fixture) repos.Viewer { return f.nia }, wantPub: []string{"acme/website"}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			tt.setup(f)
			home, err := f.service.Home(t.Context(), tt.viewer(f), "", "")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}
			if got := paths(home.Yours); !slices.Equal(got, tt.wantYours) {
				t.Errorf("yours = %v, want %v", got, tt.wantYours)
			}
			if got := paths(home.Public); !slices.Equal(got, tt.wantPub) {
				t.Errorf("public = %v, want %v", got, tt.wantPub)
			}
		})
	}
}

// TestHomeEntry checks that an entry holds what a visitor reads of a repository and nothing else.
func TestHomeEntry(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.publish()
	website := f.website
	website.Name, website.Description = "Website", "The site."
	if err := f.store.Update(t.Context(), f.olivia.ID, website); err != nil {
		t.Fatal(err)
	}
	home, err := f.service.Home(t.Context(), anonymous, "", "")
	if err != nil {
		t.Fatal(err)
	}
	want := repos.HomeEntry{RepoID: f.website.ID, OrganizationSlug: "acme", OrganizationName: "Acme", Slug: "website", Name: "Website",
		Description: "The site.", Visibility: repos.VisibilityPublic, PushedAt: now.Add(time.Hour)}
	if len(home.Public.Entries) != 1 || home.Public.Entries[0] != want {
		t.Errorf("public = %+v, want %+v alone", home.Public.Entries, want)
	}
}

// pages reads every page of the group that group picks from v's home, each after the cursor of the one before, which
// after places among Home's two, and names their entries in order; each of the first two pages must be full.
func (f *fixture) pages(t *testing.T, v repos.Viewer, group func(repos.Home) repos.HomeGroup, after func(cursor string) (yours, public string)) []string {
	t.Helper()
	var all []string
	cursor := ""
	for page := 0; ; page++ {
		yoursAfter, publicAfter := after(cursor)
		home, err := f.service.Home(t.Context(), v, yoursAfter, publicAfter)
		if err != nil {
			t.Fatal(err)
		}
		g := group(home)
		if page < 2 && len(g.Entries) != repos.HomePageSize {
			t.Fatalf("page %d holds %d, want %d", page, len(g.Entries), repos.HomePageSize)
		}
		all = append(all, paths(g)...)
		if cursor = g.Next; cursor == "" {
			return all
		}
	}
}

// TestHomePages checks each group's order and its pages of 12: newest push first, then by organization and repository
// slug, each page after the one before it.
func TestHomePages(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.orgs.AllowPublicAccess(true)
	f.addPublic(t, "beta", 13)
	f.addPublic(t, "alpha", 13) // each pushed to when beta's of the same number was: alpha's comes first
	ctx := t.Context()
	var want []string
	for i := 12; i >= 0; i-- {
		want = append(want, fmt.Sprintf("alpha/r%02d", i), fmt.Sprintf("beta/r%02d", i))
	}
	public := f.pages(t, f.nia, func(h repos.Home) repos.HomeGroup { return h.Public }, func(c string) (string, string) { return "", c })
	if !slices.Equal(public, want) {
		t.Errorf("public = %v, want %v", public, want)
	}
	if home, err := f.service.Home(ctx, f.olivia, "", ""); err != nil || len(home.Public.Entries) != 0 {
		t.Errorf("an Owner of all of them: public = %v, %v, want none", paths(home.Public), err)
	}
	// Olivia owns all three organizations: every repository is hers, Acme's two that nobody pushed to last.
	yours := f.pages(t, f.olivia, func(h repos.Home) repos.HomeGroup { return h.Yours }, func(c string) (string, string) { return c, "" })
	if want = append(want, "acme/secret", "acme/website"); !slices.Equal(yours, want) {
		t.Errorf("yours = %v, want %v", yours, want)
	}
}

// TestHomeCursors checks that either group refuses a cursor none of its pages answered: one that doesn't read as a
// cursor, the other group's, and for public one that names a repository never pushed to.
func TestHomeCursors(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.orgs.AllowPublicAccess(true)
	f.addPublic(t, "beta", 13)
	ctx := t.Context()
	nia, err := f.service.Home(ctx, f.nia, "", "")
	if err != nil {
		t.Fatal(err)
	}
	olivia, err := f.service.Home(ctx, f.olivia, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if nia.Public.Next == "" || olivia.Yours.Next == "" {
		t.Fatalf("next = %q and %q, want a cursor of each group", nia.Public.Next, olivia.Yours.Next)
	}
	neverPushed := base64.RawURLEncoding.EncodeToString([]byte(`{"g":"public","p":null,"o":"acme","r":"secret"}`))
	cases := []struct {
		name                    string
		yoursAfter, publicAfter string
		wantField               string
	}{
		{name: "yours, not a cursor", yoursAfter: "nobody answered this", wantField: "yoursAfter"},
		{name: "public, not a cursor", publicAfter: "nobody answered this", wantField: "publicAfter"},
		{name: "yours, with public's", yoursAfter: nia.Public.Next, wantField: "yoursAfter"},
		{name: "public, with yours'", publicAfter: olivia.Yours.Next, wantField: "publicAfter"},
		{name: "public, after a repository never pushed to", publicAfter: neverPushed, wantField: "publicAfter"},
		{name: "each group's own", yoursAfter: olivia.Yours.Next, publicAfter: nia.Public.Next},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := f.service.Home(ctx, f.olivia, tt.yoursAfter, tt.publicAfter)
			var verr *orgs.ValidationError
			switch {
			case tt.wantField == "" && err != nil:
				t.Errorf("error = %v, want none", err)
			case tt.wantField != "" && (!errors.As(err, &verr) || verr.Code != "cursor.invalid" || verr.Field != tt.wantField):
				t.Errorf("error = %v, want cursor.invalid of %s", err, tt.wantField)
			}
		})
	}
}
