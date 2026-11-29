package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/admin"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// onGitHub is a mirror of the repository on the GitHub repository fullName, numbered repositoryID, through installation 7.
func onGitHub(orgID, repoID uuid.UUID, fullName string, repositoryID int64) mirrors.Mirror {
	return mirrors.Mirror{ID: uuid.New(), OrgID: orgID, RepoID: repoID, PrincipalID: uuid.New(), URL: mirrors.GitHubURL(fullName), Host: mirrors.HostGitHub,
		Username: mirrors.GitHubUsername, Visibility: mirrors.VisibilityPrivate, OnDrift: mirrors.OnDriftRepair, State: mirrors.StateActive,
		GitHubInstallationID: 7, GitHubRepositoryID: repositoryID}
}

// linkedInstallation is the organization that linked installation 7 and who did, or none while nobody did.
type linkedInstallation struct {
	orgID, linkedBy uuid.UUID
	login, kind     string
}

func (f *mirrorFixture) linked(ctx context.Context, t *testing.T) []linkedInstallation {
	t.Helper()
	rows, err := f.pool.Query(ctx, "SELECT org_id, linked_by, account_login, account_type FROM github_installations WHERE id = 7")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []linkedInstallation
	for rows.Next() {
		var l linkedInstallation
		if err := rows.Scan(&l.orgID, &l.linkedBy, &l.login, &l.kind); err != nil {
			t.Fatal(err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// assertLinked checks that installation 7 is linked as want, after what when names.
func (f *mirrorFixture) assertLinked(ctx context.Context, t *testing.T, when string, want linkedInstallation) {
	t.Helper()
	if got := f.linked(ctx, t); len(got) != 1 || got[0] != want {
		t.Errorf("%s left installation 7 linked as %+v, want %+v", when, got, want)
	}
}

// globex creates Nia's organization Globex and its repository shop.
func (f *mirrorFixture) globex(ctx context.Context, t *testing.T) (orgs.Organization, repos.Repository) {
	t.Helper()
	globex := orgs.Organization{ID: uuid.New(), Slug: "globex", Name: "Globex", MembershipRoleID: auth.RoleMember, CreatedAt: now}
	if err := f.s.Create(ctx, f.nia, globex, 0); err != nil {
		t.Fatal(err)
	}
	shop := repos.Repository{ID: uuid.New(), OrgID: globex.ID, Name: "shop", Slug: "shop", ObjectFormat: "sha1", CreatedBy: f.nia, CreatedAt: now}
	if err := f.r.Create(ctx, f.nia, shop, 0); err != nil {
		t.Fatal(err)
	}
	return globex, shop
}

// createOnGitHub adds m through installation 7, by actor, and fails the test if the store refuses it.
func (f *mirrorFixture) createOnGitHub(ctx context.Context, t *testing.T, actor uuid.UUID, m mirrors.Mirror) mirrors.Mirror {
	t.Helper()
	installation := mirrors.GitHubInstallation{ID: 7, Account: mirrors.GitHubAccount{ID: 70, Login: "acme", Type: "Organization"}}
	created, err := f.store.CreateOnGitHub(ctx, actor, m, installation, mirrors.MaxPerRepository)
	if err != nil {
		t.Fatalf("CreateOnGitHub() = %v", err)
	}
	return created
}

// TestMirrorStoreCreateOnGitHub adds GitHub mirrors through an installation of the App, which the organization of the
// first links; refuses another organization's mirror through it, and a second mirror on a GitHub repository, however
// it is named; and lets the installation go with the last mirror through it, for another organization to link.
func TestMirrorStoreCreateOnGitHub(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	globex, shop := f.globex(ctx, t)
	site := f.createOnGitHub(ctx, t, f.olivia, onGitHub(f.acme.ID, f.website.ID, "acme/site", 1001))
	if site.Host != mirrors.HostGitHub || site.GitHubInstallationID != 7 || site.GitHubRepositoryID != 1001 || site.SecretID != uuid.Nil ||
		site.URL != "https://github.com/acme/site.git" || site.Username != mirrors.GitHubUsername || site.Sync != mirrors.SyncPending {
		t.Errorf("created %+v", site)
	}
	if got, err := f.store.Get(ctx, site.ID); err != nil || got.GitHubInstallationID != 7 || got.GitHubRepositoryID != 1001 {
		t.Errorf("Get() = %+v, %v, want it through installation 7 on repository 1001", got, err)
	}
	if kind, name := f.principal(t, site.PrincipalID); kind != string(auth.KindMirror) || name != "github.com/acme/site.git" {
		t.Errorf("the mirror's principal is a %s named %q", kind, name)
	}
	olivias := linkedInstallation{orgID: f.acme.ID, linkedBy: f.olivia, login: "acme", kind: "Organization"}
	f.assertLinked(ctx, t, "the first mirror", olivias)
	docs := f.createOnGitHub(ctx, t, f.olivia, onGitHub(f.acme.ID, f.secret.ID, "acme/docs", 1002))
	installation := mirrors.GitHubInstallation{ID: 7, Account: mirrors.GitHubAccount{ID: 70, Login: "acme", Type: "Organization"}}
	for _, tt := range []struct {
		name   string
		actor  uuid.UUID
		mirror mirrors.Mirror
		want   error
	}{
		{name: "a GitHub repository another mirror is on, renamed since", actor: f.olivia,
			mirror: onGitHub(f.acme.ID, f.secret.ID, "acme/site-renamed", 1001), want: mirrors.ErrGitHubRepositoryTaken},
		{name: "another organization's mirror through the installation", actor: f.nia, mirror: onGitHub(globex.ID, shop.ID, "acme/shop", 1003),
			want: mirrors.ErrGitHubInstallationTaken},
		{name: "another organization's repository", actor: f.olivia, mirror: onGitHub(globex.ID, shop.ID, "acme/shop", 1003),
			want: mirrors.ErrGitHubInstallationTaken},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := f.store.CreateOnGitHub(ctx, tt.actor, tt.mirror, installation, mirrors.MaxPerRepository); !errors.Is(err, tt.want) {
				t.Errorf("CreateOnGitHub() = %v, want %v", err, tt.want)
			}
			f.assertLinked(ctx, t, "a refused mirror", olivias)
		})
	}
	if list, err := f.store.List(ctx, globex.ID, shop.ID); err != nil || len(list) != 0 {
		t.Errorf("Globex's List() = %+v, %v, want none", list, err)
	}

	if err := f.store.Delete(ctx, f.olivia, site.ID, mirrors.AnyVersion); err != nil {
		t.Fatal(err)
	}
	f.assertLinked(ctx, t, "deleting one of its two mirrors", olivias)
	if err := f.store.Delete(ctx, f.olivia, docs.ID, mirrors.AnyVersion); err != nil {
		t.Fatal(err)
	}
	if got := f.linked(ctx, t); len(got) != 0 {
		t.Errorf("installation 7 is linked as %+v after its last mirror went, want it let go", got)
	}
	f.createOnGitHub(ctx, t, f.nia, onGitHub(globex.ID, shop.ID, "acme/shop", 1003))
	f.assertLinked(ctx, t, "a mirror through the installation let go", linkedInstallation{orgID: globex.ID, linkedBy: f.nia, login: "acme", kind: "Organization"})
	if log := auditLog(t, f.pool, "github_installations"); len(log) != 3 || log[0].Action != "insert" || log[1].Action != "delete" ||
		log[0].Principal == nil || *log[0].Principal != f.olivia {
		t.Errorf("the installations' audit log = %+v, want Olivia's link, its release and Nia's link", log)
	}
}

// TestMirrorStoreGitHubApp reads the installation's GitHub App as the mirror service and its worker need it: its
// secrets sealed, and none while the settings set no App.
func TestMirrorStoreGitHubApp(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	if _, err := f.store.GitHubApp(ctx); !errors.Is(err, mirrors.ErrNoGitHubApp) {
		t.Fatalf("GitHubApp() before one is set = %v, want %v", err, mirrors.ErrNoGitHubApp)
	}
	for _, tt := range []struct {
		name string
		app  admin.StoredGitHubApp
		want mirrors.SealedGitHubApp
	}{
		{name: "without its OAuth client", app: admin.StoredGitHubApp{GitHubApp: admin.GitHubApp{ID: 42, Slug: "cobranch-mirrors"}, SealedKey: []byte("sealed key")},
			want: mirrors.SealedGitHubApp{ID: 42, Slug: "cobranch-mirrors", SealedPrivateKey: []byte("sealed key")}},
		{name: "with its OAuth client", app: admin.StoredGitHubApp{GitHubApp: admin.GitHubApp{ID: 42, Slug: "cobranch-mirrors", ClientID: "Iv23liTest"},
			SealedKey: []byte("sealed key"), SealedClientSecret: []byte("sealed secret")},
			want: mirrors.SealedGitHubApp{ID: 42, Slug: "cobranch-mirrors", ClientID: "Iv23liTest", SealedClientSecret: []byte("sealed secret"),
				SealedPrivateKey: []byte("sealed key")}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stored, err := f.s.InstallationSettings(ctx)
			if err != nil {
				t.Fatal(err)
			}
			stored.GitHubApp = &tt.app
			if _, err := f.s.ChangeInstallationSettings(ctx, f.olivia, stored, now); err != nil {
				t.Fatal(err)
			}
			got, err := f.store.GitHubApp(ctx)
			if err != nil || got.ID != tt.want.ID || got.Slug != tt.want.Slug || got.ClientID != tt.want.ClientID ||
				string(got.SealedClientSecret) != string(tt.want.SealedClientSecret) || string(got.SealedPrivateKey) != string(tt.want.SealedPrivateKey) {
				t.Errorf("GitHubApp() = %+v, %v, want %+v", got, err, tt.want)
			}
		})
	}
}
