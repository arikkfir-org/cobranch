package mirrors_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/live/livetest"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/mirrors/mirrorstest"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/publication/publicationtest"
)

// fixture is Acme, with Olivia its Owner, Max a Member who maintains website, Rita a Member whose custom role manages
// website's mirrors and nothing else of it, Gwen a Guest who reads website, and Nia, who belongs nowhere. Acme keeps a
// secret, token, website one, key, and Acme's other repository, docs, one too, docsKey. Website has one mirror, origin,
// on an HTTPS remote with token, which its principal may read. Its service starts publication checks in checks.
type fixture struct {
	orgs                         *orgstest.Store
	store                        *mirrorstest.Store
	checks                       *publicationtest.Store
	service                      *mirrors.Service
	acme, website, docs          uuid.UUID
	olivia, max, rita, gwen, nia mirrors.Viewer
	token, key, docsKey          uuid.UUID
	origin                       mirrors.Mirror
}

func user(name string) mirrors.Viewer {
	return mirrors.Viewer{Principal: auth.Principal{ID: uuid.New(), Kind: auth.KindUser, DisplayName: name}}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	o := orgstest.NewStore()
	s := mirrorstest.NewStore(o)
	checks := publicationtest.NewStore(o)
	f := &fixture{orgs: o, store: s, checks: checks, acme: uuid.New(), website: uuid.New(), docs: uuid.New(), token: uuid.New(), key: uuid.New(),
		docsKey: uuid.New()}
	f.service = mirrors.NewService(s, auth.NewAuthorizer(o)).WithChecks(publication.NewService(checks, auth.NewAuthorizer(o)))
	s.Cleared = f.cleared
	f.olivia, f.max, f.rita, f.gwen, f.nia = user("Olivia"), user("Max"), user("Rita"), user("Gwen"), user("Nia")
	for _, v := range []mirrors.Viewer{f.olivia, f.max, f.rita, f.gwen, f.nia} {
		o.AddUser(v.ID, v.DisplayName)
	}
	o.Orgs[f.acme] = orgs.Organization{ID: f.acme, Slug: "acme"}
	o.Repos[f.website], o.Repos[f.docs] = f.acme, f.acme
	mirrorer := orgs.Role{ID: uuid.New(), Name: "Mirrorer", OrgID: f.acme, Permissions: []string{"repo.read", mirrors.PermManage}}
	o.RoleList = append(o.RoleList, mirrorer)
	o.AddMember(f.acme, f.olivia.ID, auth.RoleOwner)
	o.AddMember(f.acme, f.max.ID, auth.RoleMember)
	o.AddMember(f.acme, f.rita.ID, auth.RoleMember)
	o.AddMember(f.acme, f.gwen.ID, auth.RoleGuest)
	o.Grant(f.max.ID, auth.RoleMaintainer, auth.ScopeRepository, f.website)
	o.Grant(f.rita.ID, mirrorer.ID, auth.ScopeRepository, f.website)
	o.Grant(f.gwen.ID, auth.RoleReader, auth.ScopeRepository, f.website)
	o.Secrets[f.token], o.Secrets[f.key], o.Secrets[f.docsKey] = [2]uuid.UUID{f.acme}, [2]uuid.UUID{f.acme, f.website}, [2]uuid.UUID{f.acme, f.docs}
	f.origin = mirrors.Mirror{ID: uuid.New(), OrgID: f.acme, RepoID: f.website, PrincipalID: uuid.New(), URL: "https://git.example.com/acme/website.git",
		Host: mirrors.HostGit, Username: "git", SecretID: f.token, Visibility: mirrors.VisibilityPrivate, OnDrift: mirrors.OnDriftRepair,
		State: mirrors.StateActive, Sync: mirrors.SyncInSync, Protection: mirrors.ProtectionUnverified, Version: 4}
	s.Add(f.origin)
	o.Grant(f.origin.PrincipalID, auth.RoleSecretReader, auth.ScopeSecret, f.token)
	return f
}

// cleared reports whether the newest of the repository's checks in the fixture's store is clean.
func (f *fixture) cleared(ctx context.Context, repoID uuid.UUID) bool {
	newest, _ := f.checks.List(ctx, f.acme, repoID, publication.Cursor{}, 1)
	return len(newest) == 1 && newest[0].Clean()
}

// reads reports which of the secrets the mirror's principal may read, by the fixture's names for them.
func (f *fixture) reads(t *testing.T, m mirrors.Mirror) []string {
	t.Helper()
	var out []string
	authz := auth.NewAuthorizer(f.orgs)
	for _, secret := range []struct {
		name string
		id   uuid.UUID
	}{{"token", f.token}, {"key", f.key}} {
		err := authz.Can(t.Context(), m.PrincipalID, "secrets.read", auth.ScopeSecret, secret.id)
		switch {
		case err == nil:
			out = append(out, secret.name)
		case !errors.Is(err, auth.ErrForbidden):
			t.Fatal(err)
		}
	}
	return out
}

// assertErr fails t unless err is want: nil, a sentinel error, or a validation error of want's code.
func assertErr(t *testing.T, err, want error) {
	t.Helper()
	var verr, wantVerr *orgs.ValidationError
	switch {
	case want == nil:
		if err != nil {
			t.Fatalf("err = %v", err)
		}
	case errors.As(want, &wantVerr):
		if !errors.As(err, &verr) || verr.Code != wantVerr.Code {
			t.Fatalf("err = %v, want validation error %s", err, wantVerr.Code)
		}
	case !errors.Is(err, want):
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func refused(code string) error { return &orgs.ValidationError{Code: code} }

func TestReadMirrors(t *testing.T) {
	tests := []struct {
		name    string
		viewer  func(*fixture) mirrors.Viewer
		repo    func(*fixture) uuid.UUID
		want    int
		wantErr error
	}{
		{name: "a Reader lists the repository's", viewer: func(f *fixture) mirrors.Viewer { return f.gwen }, repo: func(f *fixture) uuid.UUID { return f.website }, want: 1},
		{name: "an Owner lists a repository without any", viewer: func(f *fixture) mirrors.Viewer { return f.olivia }, repo: func(f *fixture) uuid.UUID { return f.docs }},
		{name: "a Reader of another repository finds none", viewer: func(f *fixture) mirrors.Viewer { return f.gwen }, repo: func(f *fixture) uuid.UUID { return f.docs }, wantErr: mirrors.ErrNotFound},
		{name: "a stranger finds no repository", viewer: func(f *fixture) mirrors.Viewer { return f.nia }, repo: func(f *fixture) uuid.UUID { return f.website }, wantErr: mirrors.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			list, err := f.service.List(t.Context(), tt.viewer(f), f.acme, tt.repo(f))
			assertErr(t, err, tt.wantErr)
			if len(list) != tt.want || (tt.want == 1 && (list[0].ID != f.origin.ID || !list[0].CredentialGranted)) {
				t.Errorf("List() = %+v, want %d mirrors, the first granted its secret", list, tt.want)
			}
			_, err = f.service.Get(t.Context(), tt.viewer(f), f.acme, tt.repo(f), f.origin.ID)
			if wantErr := tt.wantErr; tt.want == 0 && wantErr == nil {
				assertErr(t, err, mirrors.ErrNotFound) // origin is another repository's
			} else {
				assertErr(t, err, wantErr)
			}
		})
	}
}

// createCase is a mirror someone adds, and what comes of it.
type createCase struct {
	name        string
	viewer      func(*fixture) mirrors.Viewer
	in          func(*fixture) mirrors.Input
	before      func(*fixture)
	wantErr     error
	wantURL     string
	wantUser    string
	wantGranted bool
}

// withToken answers the input of a mirror to url that signs in with the fixture's token.
func withToken(url string) func(*fixture) mirrors.Input {
	return func(f *fixture) mirrors.Input { return mirrors.Input{URL: url, SecretID: f.token} }
}

// createCases lists the mirrors TestCreateMirror adds, those on SSH trusting key.
func createCases(key string) []createCase {
	return []createCase{
		{name: "an Owner adds one, whose principal receives its secret", viewer: func(f *fixture) mirrors.Viewer { return f.olivia },
			in:      withToken("https://Code.example.com/acme/website.git"),
			wantURL: "https://code.example.com/acme/website.git", wantUser: "git", wantGranted: true},
		{name: "a Maintainer adds one on SSH, which waits for its secret", viewer: func(f *fixture) mirrors.Viewer { return f.max },
			in: func(f *fixture) mirrors.Input {
				return mirrors.Input{URL: "mirror@code.example.com:acme/website.git", SecretID: f.key, SSHHostKey: key, OnDrift: mirrors.OnDriftPause}
			}, wantURL: "ssh://code.example.com/acme/website.git", wantUser: "mirror"},
		{name: "a Maintainer publishes through one", viewer: func(f *fixture) mirrors.Viewer { return f.max },
			in: func(f *fixture) mirrors.Input {
				return mirrors.Input{URL: "https://code.example.com/w.git", SecretID: f.token, Visibility: mirrors.VisibilityPublic}
			}, wantURL: "https://code.example.com/w.git", wantUser: "git"},
		{name: "one who only manages mirrors may not publish", viewer: func(f *fixture) mirrors.Viewer { return f.rita },
			in: func(f *fixture) mirrors.Input {
				return mirrors.Input{URL: "https://code.example.com/w.git", SecretID: f.token, Visibility: mirrors.VisibilityPublic}
			}, wantErr: auth.ErrForbidden},
		{name: "one who only manages mirrors adds a private one", viewer: func(f *fixture) mirrors.Viewer { return f.rita },
			in: func(f *fixture) mirrors.Input {
				return mirrors.Input{URL: "https://code.example.com/w.git", Username: "bot", SecretID: f.token}
			},
			wantURL: "https://code.example.com/w.git", wantUser: "bot"},
		{name: "a Reader may not", viewer: func(f *fixture) mirrors.Viewer { return f.gwen },
			in: withToken("https://code.example.com/w.git"), wantErr: auth.ErrForbidden},
		{name: "a stranger finds no repository", viewer: func(f *fixture) mirrors.Viewer { return f.nia },
			in: withToken("https://code.example.com/w.git"), wantErr: mirrors.ErrNotFound},
		{name: "without a secret", viewer: func(f *fixture) mirrors.Viewer { return f.olivia },
			in: func(*fixture) mirrors.Input { return mirrors.Input{URL: "https://code.example.com/w.git"} }, wantErr: refused("mirror.secret_required")},
		{name: "with another repository's secret", viewer: func(f *fixture) mirrors.Viewer { return f.olivia },
			in: func(f *fixture) mirrors.Input {
				return mirrors.Input{URL: "https://code.example.com/w.git", SecretID: f.docsKey}
			}, wantErr: refused("mirror.secret_invalid")},
		{name: "with a secret that isn't there", viewer: func(f *fixture) mirrors.Viewer { return f.olivia },
			in: func(*fixture) mirrors.Input {
				return mirrors.Input{URL: "https://code.example.com/w.git", SecretID: uuid.New()}
			}, wantErr: refused("mirror.secret_invalid")},
		{name: "on SSH without its host key", viewer: func(f *fixture) mirrors.Viewer { return f.olivia },
			in: func(f *fixture) mirrors.Input {
				return mirrors.Input{URL: "ssh://code.example.com/w.git", SecretID: f.key}
			}, wantErr: refused("mirror.ssh_host_key_required")},
		{name: "with credentials in its remote", viewer: func(f *fixture) mirrors.Viewer { return f.olivia },
			in: withToken("https://bot:hunter2@code.example.com/w.git"), wantErr: refused("mirror.url_credentials")},
		{name: "on a remote the repository mirrors to", viewer: func(f *fixture) mirrors.Viewer { return f.olivia },
			in: withToken("https://GIT.example.com/acme/website.git"), wantErr: mirrors.ErrURLTaken},
		{name: "one more than a repository keeps", viewer: func(f *fixture) mirrors.Viewer { return f.olivia },
			before: func(f *fixture) {
				for i := 1; i < mirrors.MaxPerRepository; i++ {
					f.store.Add(mirrors.Mirror{ID: uuid.New(), OrgID: f.acme, RepoID: f.website, URL: fmt.Sprintf("https://git.example.com/copy-%d.git", i)})
				}
			},
			in: withToken("https://code.example.com/w.git"), wantErr: mirrors.ErrTooMany},
	}
}

func TestCreateMirror(t *testing.T) {
	for _, tt := range createCases(hostKey(t)) {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			if tt.before != nil {
				tt.before(f)
			}
			in := tt.in(f)
			got, err := f.service.Create(t.Context(), tt.viewer(f), f.acme, f.website, in)
			assertErr(t, err, tt.wantErr)
			if tt.wantErr != nil {
				if list, _ := f.store.List(t.Context(), f.acme, f.docs); len(f.store.Events) != 0 || len(list) != 0 {
					t.Errorf("a refused mirror left events %v", f.store.Events)
				}
				return
			}
			if got.URL != tt.wantURL || got.Username != tt.wantUser || got.CredentialGranted != tt.wantGranted || !created(got, in, tt.viewer(f)) {
				t.Errorf("Create() = %+v, want %s as %s, granted %v", got, tt.wantURL, tt.wantUser, tt.wantGranted)
			}
			read, err := f.service.Get(t.Context(), f.gwen, f.acme, f.website, got.ID)
			if err != nil || read.CredentialGranted != tt.wantGranted || (len(f.reads(t, got)) == 1) != tt.wantGranted {
				t.Errorf("Get() = %+v, %v; its principal reads %v, want granted %v", read, err, f.reads(t, got), tt.wantGranted)
			}
		})
	}
}

// created reports whether m is a mirror as Create leaves one that viewer adds from in: a plain Git remote's, active,
// awaiting its first sync, with a principal of its own.
func created(m mirrors.Mirror, in mirrors.Input, viewer mirrors.Viewer) bool {
	return m.Host == mirrors.HostGit && m.SecretID == in.SecretID && m.CreatedBy == viewer.ID && m.State == mirrors.StateActive &&
		m.Sync == mirrors.SyncPending && m.ID != uuid.Nil && m.PrincipalID != uuid.Nil && m.ID != m.PrincipalID
}

func ptr[T any](v T) *T { return &v }

// assertUnchanged fails the test unless the fixture's mirror still reads its token alone and nothing was recorded, as a
// refused change leaves it.
func (f *fixture) assertUnchanged(t *testing.T) {
	t.Helper()
	if reads := f.reads(t, f.origin); !slices.Equal(reads, []string{"token"}) || len(f.store.Events) != 0 {
		t.Errorf("a refused change left the mirror reading %v, and events %v", reads, f.store.Events)
	}
}

// changeCase is a change someone makes to the fixture's mirror, and what comes of it.
type changeCase struct {
	name        string
	viewer      func(*fixture) mirrors.Viewer
	version     int64
	patch       func(*fixture) mirrors.Patch
	wantErr     error
	check       func(*testing.T, mirrors.Mirror)
	wantReads   []string
	wantGranted bool
}

// changeCases lists the changes TestChangeMirror makes.
func changeCases() []changeCase {
	return []changeCase{
		{name: "a Maintainer pauses it, and it keeps its secret", viewer: func(f *fixture) mirrors.Viewer { return f.max }, version: 4,
			patch: func(*fixture) mirrors.Patch {
				return mirrors.Patch{State: ptr(mirrors.StatePaused), OnDrift: ptr(mirrors.OnDriftPause)}
			},
			check: func(t *testing.T, m mirrors.Mirror) {
				if m.State != mirrors.StatePaused || m.OnDrift != mirrors.OnDriftPause || m.Sync != mirrors.SyncInSync || m.Version != 5 {
					t.Errorf("changed = %+v", m)
				}
			}, wantReads: []string{"token"}, wantGranted: true},
		{name: "a Maintainer aims it elsewhere, and it loses its secret", viewer: func(f *fixture) mirrors.Viewer { return f.max }, version: mirrors.AnyVersion,
			patch: func(*fixture) mirrors.Patch { return mirrors.Patch{URL: ptr("https://elsewhere.example.com/w.git")} },
			check: func(t *testing.T, m mirrors.Mirror) {
				if m.URL != "https://elsewhere.example.com/w.git" || m.Username != "git" || m.Sync != mirrors.SyncPending {
					t.Errorf("changed = %+v", m)
				}
			}},
		{name: "a Maintainer signs it in as another user, and it loses its secret", viewer: func(f *fixture) mirrors.Viewer { return f.max }, version: 4,
			patch: func(*fixture) mirrors.Patch { return mirrors.Patch{Username: ptr("bot")} }},
		{name: "an Owner aims it elsewhere, and it keeps its secret", viewer: func(f *fixture) mirrors.Viewer { return f.olivia }, version: 4,
			patch: func(*fixture) mirrors.Patch { return mirrors.Patch{URL: ptr("https://elsewhere.example.com/w.git")} }, wantReads: []string{"token"}, wantGranted: true},
		{name: "an Owner gives it another secret, and it reads that one alone", viewer: func(f *fixture) mirrors.Viewer { return f.olivia }, version: 4,
			patch: func(f *fixture) mirrors.Patch { return mirrors.Patch{SecretID: &f.key} }, wantReads: []string{"key"}, wantGranted: true},
		{name: "a Maintainer gives it the repository's secret, and it waits", viewer: func(f *fixture) mirrors.Viewer { return f.max }, version: 4,
			patch: func(f *fixture) mirrors.Patch { return mirrors.Patch{SecretID: &f.key} }},
		{name: "another repository's secret", viewer: func(f *fixture) mirrors.Viewer { return f.olivia }, version: 4,
			patch: func(f *fixture) mirrors.Patch { return mirrors.Patch{SecretID: &f.docsKey} }, wantErr: refused("mirror.secret_invalid")},
		{name: "no secret", viewer: func(f *fixture) mirrors.Viewer { return f.olivia }, version: 4,
			patch: func(*fixture) mirrors.Patch { return mirrors.Patch{SecretID: ptr(uuid.Nil)} }, wantErr: refused("mirror.secret_required")},
		{name: "an SSH remote without its host key", viewer: func(f *fixture) mirrors.Viewer { return f.olivia }, version: 4,
			patch: func(*fixture) mirrors.Patch { return mirrors.Patch{URL: ptr("git@elsewhere.example.com:w.git")} }, wantErr: refused("mirror.ssh_host_key_required")},
		{name: "a Maintainer turns it public", viewer: func(f *fixture) mirrors.Viewer { return f.max }, version: 4,
			patch: func(*fixture) mirrors.Patch { return mirrors.Patch{Visibility: ptr(mirrors.VisibilityPublic)} }, wantReads: []string{"token"}, wantGranted: true},
		{name: "one who only manages mirrors may not turn it public", viewer: func(f *fixture) mirrors.Viewer { return f.rita }, version: 4,
			patch: func(*fixture) mirrors.Patch { return mirrors.Patch{Visibility: ptr(mirrors.VisibilityPublic)} }, wantErr: auth.ErrForbidden},
		{name: "from a version it no longer is", viewer: func(f *fixture) mirrors.Viewer { return f.max }, version: 3,
			patch: func(*fixture) mirrors.Patch { return mirrors.Patch{State: ptr(mirrors.StatePaused)} }, wantErr: mirrors.ErrChanged},
		{name: "a Reader may not", viewer: func(f *fixture) mirrors.Viewer { return f.gwen }, version: 4,
			patch: func(*fixture) mirrors.Patch { return mirrors.Patch{State: ptr(mirrors.StatePaused)} }, wantErr: auth.ErrForbidden},
		{name: "a stranger finds no repository", viewer: func(f *fixture) mirrors.Viewer { return f.nia }, version: 4,
			patch: func(*fixture) mirrors.Patch { return mirrors.Patch{State: ptr(mirrors.StatePaused)} }, wantErr: mirrors.ErrNotFound},
	}
}

func TestChangeMirror(t *testing.T) {
	for _, tt := range changeCases() {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			got, err := f.service.Change(t.Context(), tt.viewer(f), f.acme, f.website, f.origin.ID, tt.version, tt.patch(f))
			assertErr(t, err, tt.wantErr)
			if tt.wantErr != nil {
				f.assertUnchanged(t)
				return
			}
			if tt.check != nil {
				tt.check(t, got)
			}
			if reads := f.reads(t, got); !slices.Equal(reads, tt.wantReads) || got.CredentialGranted != tt.wantGranted || got.UpdatedBy != tt.viewer(f).ID {
				t.Errorf("Change() = %+v, its principal reading %v, want granted %v, reading %v", got, reads, tt.wantGranted, tt.wantReads)
			}
		})
	}
	t.Run("a mirror of another repository", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.service.Change(t.Context(), f.olivia, f.acme, f.docs, f.origin.ID, mirrors.AnyVersion, mirrors.Patch{State: ptr(mirrors.StatePaused)})
		assertErr(t, err, mirrors.ErrNotFound)
	})
}

// TestPublicMirrorChecks has a mirror on a public remote start a publication check of its repository, and wait while
// the repository's newest check isn't clean.
func TestPublicMirrorChecks(t *testing.T) {
	public, private, pause := mirrors.VisibilityPublic, mirrors.VisibilityPrivate, mirrors.OnDriftPause
	addPublicOn := func(remoteURL string) func(f *fixture) (mirrors.Mirror, error) {
		return func(f *fixture) (mirrors.Mirror, error) {
			return f.service.Create(t.Context(), f.max, f.acme, f.website, mirrors.Input{URL: remoteURL, SecretID: f.token, Visibility: public})
		}
	}
	addPublic := addPublicOn("https://code.example.com/w.git")
	change := func(p mirrors.Patch) func(f *fixture) (mirrors.Mirror, error) {
		return func(f *fixture) (mirrors.Mirror, error) {
			return f.service.Change(t.Context(), f.max, f.acme, f.website, f.origin.ID, mirrors.AnyVersion, p)
		}
	}
	tests := []publicMirrorCase{
		{name: "adding one starts a check, which it waits for", act: addPublic, wantChecks: 1, wantStarted: true},
		{name: "adding one while a check is unfinished waits for that one", act: addPublic, wantChecks: 1,
			before: func(f *fixture) { f.check(publication.StateScanning) }},
		{name: "adding one after a clean check waits for a new one", act: addPublic, wantChecks: 2, wantStarted: true,
			before: func(f *fixture) { f.check(publication.StateDone) }},
		{name: "turning one public starts a check", act: change(mirrors.Patch{Visibility: &public}), wantChecks: 1, wantStarted: true},
		{name: "a public one whose check is clean syncs, and a change that keeps it public starts none",
			before: func(f *fixture) { f.publicOrigin(); f.check(publication.StateDone) }, act: change(mirrors.Patch{OnDrift: &pause}),
			wantChecks: 1, wantCleared: true},
		{name: "a public one waits while its repository's newest check failed",
			before: func(f *fixture) { f.publicOrigin(); f.check(publication.StateFailed) }, act: change(mirrors.Patch{OnDrift: &pause}),
			wantChecks: 1},
		{name: "turning one private needs no check", before: func(f *fixture) { f.publicOrigin() }, act: change(mirrors.Patch{Visibility: &private}),
			wantCleared: true},
		{name: "a check that can't start refuses the mirror", before: func(f *fixture) { f.checks.Fail = errors.New("the database is gone") },
			act: addPublic, wantErr: true},
		{name: "a mirror the store refuses starts no check", act: addPublicOn("https://git.example.com/acme/website.git"), wantErr: true},
		{name: "a change the store refuses starts no check", act: func(f *fixture) (mirrors.Mirror, error) {
			return f.service.Change(t.Context(), f.max, f.acme, f.website, f.origin.ID, f.origin.Version-1, mirrors.Patch{Visibility: &public})
		}, wantErr: true},
		{name: "a server that starts no checks refuses it", before: func(f *fixture) { f.service = mirrors.NewService(f.store, auth.NewAuthorizer(f.orgs)) },
			act: change(mirrors.Patch{Visibility: &public}), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, tt.run)
	}
}

// publicMirrorCase is a case of TestPublicMirrorChecks: what the fixture holds before, what is done, and what follows.
type publicMirrorCase struct {
	name        string
	before      func(*fixture)
	act         func(*fixture) (mirrors.Mirror, error)
	wantErr     bool
	wantChecks  int
	wantStarted bool
	wantCleared bool
}

// run runs the case on a fixture of its own: a refused one changes no mirror and starts no check.
func (tt publicMirrorCase) run(t *testing.T) {
	f := newFixture(t)
	if tt.before != nil {
		tt.before(f)
	}
	mirrorCount := len(f.store.Mirrors)
	got, err := tt.act(f)
	if tt.wantErr {
		f.assertRefused(t, err, mirrorCount)
		if len(f.checks.Checks) != 0 {
			t.Errorf("checks %+v, want none started", f.checks.Checks)
		}
		return
	}
	if err != nil || len(f.checks.Checks) != tt.wantChecks || got.PublicationCleared != tt.wantCleared {
		t.Fatalf("= %+v, %v, with %d checks, want %d and cleared %v", got, err, len(f.checks.Checks), tt.wantChecks, tt.wantCleared)
	}
	if started := len(f.checks.Events) == 1; started != tt.wantStarted || (started && f.checks.Checks[tt.wantChecks-1].CreatedBy != f.max.ID) {
		t.Errorf("checks %+v, events %v, want one started by Max %v", f.checks.Checks, f.checks.Events, tt.wantStarted)
	}
}

// TestStartPublicationChecks starts the checks that public mirrors wait for and nothing started, for maintenance.
func TestStartPublicationChecks(t *testing.T) {
	tests := []struct {
		name      string
		unchecked int64
		fail      error
		wantCount int64
		wantErr   bool
	}{
		{name: "it starts one for each repository whose public mirror waits for one", unchecked: 2, wantCount: 2},
		{name: "it starts none when every public mirror has its check"},
		{name: "a store that fails fails it", unchecked: 1, fail: errors.New("the database is gone"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.store.Unchecked, f.store.Fail = tt.unchecked, tt.fail
			got, err := f.service.StartPublicationChecks(t.Context())
			if (err != nil) != tt.wantErr || got != tt.wantCount {
				t.Errorf("StartPublicationChecks() = %d, %v, want %d and an error %v", got, err, tt.wantCount, tt.wantErr)
			}
		})
	}
}

// assertRefused fails t unless err refused a mirror, leaving mirrorCount mirrors and the fixture's mirror as it was.
func (f *fixture) assertRefused(t *testing.T, err error, mirrorCount int) {
	t.Helper()
	if kept, _ := f.store.Get(t.Context(), f.origin.ID); err == nil || len(f.store.Mirrors) != mirrorCount || kept.Visibility != f.origin.Visibility {
		t.Errorf("err = %v, with %d mirrors and the first %s, want it refused and nothing changed", err, len(f.store.Mirrors), kept.Visibility)
	}
}

// publicOrigin turns the fixture's mirror public, as someone who may publish the repository did.
func (f *fixture) publicOrigin() {
	f.store.Mirrors[0].Visibility = mirrors.VisibilityPublic
	f.origin = f.store.Mirrors[0]
}

// check adds a check of website, in state and an hour old, with no findings.
func (f *fixture) check(state publication.State) {
	f.checks.Add(publication.Check{ID: uuid.New(), OrgID: f.acme, RepoID: f.website, State: state, CreatedAt: f.checks.Now.Add(-time.Hour)})
}

// TestChangeMirrorPushedTo changes a mirror that pushes to its repository change between its read and its write.
func TestChangeMirrorPushedTo(t *testing.T) {
	tests := []struct {
		name      string
		pushCount int
		version   int64
		wantErr   error
	}{
		{name: "whichever version it is, once pushed to", pushCount: 1, version: mirrors.AnyVersion},
		{name: "whichever version it is, pushed to at each attempt but the last", pushCount: 2, version: mirrors.AnyVersion},
		{name: "whichever version it is, pushed to at every attempt", pushCount: 3, version: mirrors.AnyVersion, wantErr: mirrors.ErrChanged},
		{name: "from the version it was, once pushed to", pushCount: 1, version: 4, wantErr: mirrors.ErrChanged},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			pushesLeft := tt.pushCount
			f.store.BeforeChange = func() {
				if pushesLeft > 0 {
					pushesLeft--
					f.store.Mirrors[0].Version++
				}
			}
			got, err := f.service.Change(t.Context(), f.max, f.acme, f.website, f.origin.ID, tt.version, mirrors.Patch{State: ptr(mirrors.StatePaused)})
			assertErr(t, err, tt.wantErr)
			if tt.wantErr == nil && (got.State != mirrors.StatePaused || got.Version != f.origin.Version+int64(tt.pushCount)+1) {
				t.Errorf("Change() = %+v, want it paused, %d versions on", got, tt.pushCount+1)
			}
		})
	}
}

func TestDeleteMirror(t *testing.T) {
	tests := []struct {
		name    string
		viewer  func(*fixture) mirrors.Viewer
		repo    func(*fixture) uuid.UUID
		version int64
		wantErr error
	}{
		{name: "a Maintainer deletes it", viewer: func(f *fixture) mirrors.Viewer { return f.max }, repo: func(f *fixture) uuid.UUID { return f.website }, version: 4},
		{name: "whichever version it is", viewer: func(f *fixture) mirrors.Viewer { return f.olivia }, repo: func(f *fixture) uuid.UUID { return f.website }, version: mirrors.AnyVersion},
		{name: "from a version it no longer is", viewer: func(f *fixture) mirrors.Viewer { return f.max }, repo: func(f *fixture) uuid.UUID { return f.website }, version: 3, wantErr: mirrors.ErrChanged},
		{name: "under another repository", viewer: func(f *fixture) mirrors.Viewer { return f.olivia }, repo: func(f *fixture) uuid.UUID { return f.docs }, version: 4, wantErr: mirrors.ErrNotFound},
		{name: "a Reader may not", viewer: func(f *fixture) mirrors.Viewer { return f.gwen }, repo: func(f *fixture) uuid.UUID { return f.website }, version: 4, wantErr: auth.ErrForbidden},
		{name: "a stranger finds no repository", viewer: func(f *fixture) mirrors.Viewer { return f.nia }, repo: func(f *fixture) uuid.UUID { return f.website }, version: 4, wantErr: mirrors.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			assertErr(t, f.service.Delete(t.Context(), tt.viewer(f), f.acme, tt.repo(f), f.origin.ID, tt.version), tt.wantErr)
			_, err := f.store.Get(t.Context(), f.origin.ID)
			if deleted := errors.Is(err, mirrors.ErrNotFound); deleted != (tt.wantErr == nil) || (deleted && len(f.reads(t, f.origin)) != 0) {
				t.Errorf("after Delete(), the mirror is deleted: %v, and its principal reads %v", deleted, f.reads(t, f.origin))
			}
		})
	}
}

func TestFollowMirrors(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newFixture(t)
	notifier := &livetest.Notifier{}
	f.service.WithNotifier(notifier)
	if _, err := f.service.FollowList(ctx, f.nia, f.acme, f.website); !errors.Is(err, mirrors.ErrNotFound) {
		t.Errorf("an outsider follows them: %v, want %v", err, mirrors.ErrNotFound)
	}
	lists, err := f.service.FollowList(ctx, f.gwen, f.acme, f.website)
	if err != nil {
		t.Fatal(err)
	}
	next := func() []mirrors.Mirror {
		t.Helper()
		select {
		case list, ok := <-lists:
			if !ok {
				t.Fatal("the follower stopped")
			}
			return list
		case <-time.After(5 * time.Second):
			t.Fatal("the follower sent nothing")
			return nil
		}
	}
	if first := next(); len(first) != 1 || first[0].State != mirrors.StateActive {
		t.Errorf("first = %+v, want the one active mirror", first)
	}
	if _, err := f.service.Change(ctx, f.max, f.acme, f.website, f.origin.ID, mirrors.AnyVersion, mirrors.Patch{State: ptr(mirrors.StatePaused)}); err != nil {
		t.Fatal(err)
	}
	notifier.Wake(f.acme)
	if after := next(); len(after) != 1 || after[0].State != mirrors.StatePaused {
		t.Errorf("after it was paused elsewhere = %+v, want it paused", after)
	}
}

// waiting leaves the fixture's mirror waiting on a plan that moves main, and returns the plan.
func (f *fixture) waiting() mirrors.AwaitedPlan {
	commands := []mirrors.Command{{Ref: "refs/heads/main", Old: strings.Repeat("b", 40), New: strings.Repeat("a", 40)}}
	plan := mirrors.AwaitedPlan{ID: mirrors.PlanID(commands), Commands: commands, CheckedAt: f.store.Now}
	f.store.Mirrors[0].State, f.store.Mirrors[0].Sync = mirrors.StateWaiting, mirrors.SyncPending
	f.store.Plans = map[uuid.UUID]mirrors.AwaitedPlan{f.origin.ID: plan}
	return plan
}

// TestSyncMirror makes mirrors due, confirming the plans waiting ones wait on.
func TestSyncMirror(t *testing.T) {
	tests := []struct {
		name    string
		viewer  func(*fixture) mirrors.Viewer
		state   mirrors.State
		planID  func(mirrors.AwaitedPlan) string
		wantErr error
	}{
		{name: "a Maintainer syncs an active mirror now", viewer: func(f *fixture) mirrors.Viewer { return f.max }, state: mirrors.StateActive},
		{name: "a Maintainer confirms a waiting mirror's plan", viewer: func(f *fixture) mirrors.Viewer { return f.max }, state: mirrors.StateWaiting,
			planID: func(p mirrors.AwaitedPlan) string { return p.ID }},
		{name: "a waiting mirror syncs with no plan confirmed", viewer: func(f *fixture) mirrors.Viewer { return f.max }, state: mirrors.StateWaiting,
			wantErr: mirrors.ErrUnconfirmed},
		{name: "a waiting mirror's plan changed since it was read", viewer: func(f *fixture) mirrors.Viewer { return f.max }, state: mirrors.StateWaiting,
			planID: func(mirrors.AwaitedPlan) string { return "another" }, wantErr: mirrors.ErrPlanChanged},
		{name: "a paused mirror stays paused", viewer: func(f *fixture) mirrors.Viewer { return f.olivia }, state: mirrors.StatePaused, wantErr: mirrors.ErrPaused},
		{name: "a Reader may not", viewer: func(f *fixture) mirrors.Viewer { return f.gwen }, state: mirrors.StateActive, wantErr: auth.ErrForbidden},
		{name: "a stranger finds no repository", viewer: func(f *fixture) mirrors.Viewer { return f.nia }, state: mirrors.StateActive, wantErr: mirrors.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			plan := f.waiting()
			f.store.Mirrors[0].State = tt.state
			planID := ""
			if tt.planID != nil {
				planID = tt.planID(plan)
			}
			got, err := f.service.Sync(t.Context(), tt.viewer(f), f.acme, f.website, f.origin.ID, planID)
			assertErr(t, err, tt.wantErr)
			if tt.wantErr == nil && (got.State != mirrors.StateActive || got.Sync != mirrors.SyncPending || !got.CredentialGranted) {
				t.Errorf("Sync() = %+v, want it active and pending", got)
			}
			if kept, _ := f.store.Get(t.Context(), f.origin.ID); tt.wantErr != nil && kept.State != tt.state {
				t.Errorf("after a refused Sync(), the mirror is %s, want %s", kept.State, tt.state)
			}
		})
	}
}

// TestMirrorPlan reads the plan a mirror waits on, and holds a waiting mirror to its confirmation.
func TestMirrorPlan(t *testing.T) {
	f := newFixture(t)
	if plan, err := f.service.Plan(t.Context(), f.gwen, f.acme, f.website, f.origin.ID); err != nil || plan.ID != "" || len(plan.Commands) != 0 {
		t.Errorf("Plan() of a mirror that waits for none = %+v, %v", plan, err)
	}
	want := f.waiting()
	if plan, err := f.service.Plan(t.Context(), f.gwen, f.acme, f.website, f.origin.ID); err != nil || plan.ID != want.ID || len(plan.Commands) != 1 {
		t.Errorf("Plan() as a Reader = %+v, %v, want %+v", plan, err, want)
	}
	_, err := f.service.Plan(t.Context(), f.nia, f.acme, f.website, f.origin.ID)
	assertErr(t, err, mirrors.ErrNotFound)
	_, err = f.service.Plan(t.Context(), f.olivia, f.acme, f.docs, f.origin.ID)
	assertErr(t, err, mirrors.ErrNotFound)
	active, waiting, paused := mirrors.StateActive, mirrors.StateWaiting, mirrors.StatePaused
	_, err = f.service.Change(t.Context(), f.max, f.acme, f.website, f.origin.ID, mirrors.AnyVersion, mirrors.Patch{State: &active})
	assertErr(t, err, mirrors.ErrUnconfirmed)
	var invalid *orgs.ValidationError
	if _, err = f.service.Change(t.Context(), f.max, f.acme, f.website, f.origin.ID, mirrors.AnyVersion, mirrors.Patch{State: &waiting}); !errors.As(err, &invalid) {
		t.Errorf("Change() to waiting = %v, want it refused as invalid", err)
	}
	onDrift := mirrors.OnDriftPause
	if got, err := f.service.Change(t.Context(), f.max, f.acme, f.website, f.origin.ID, mirrors.AnyVersion, mirrors.Patch{OnDrift: &onDrift}); err != nil ||
		got.State != mirrors.StateWaiting {
		t.Errorf("Change() of a waiting mirror's drift = %+v, %v, want it still waiting", got, err)
	}
	if got, err := f.service.Change(t.Context(), f.max, f.acme, f.website, f.origin.ID, mirrors.AnyVersion, mirrors.Patch{State: &paused}); err != nil ||
		got.State != mirrors.StatePaused {
		t.Errorf("Change() of a waiting mirror to paused = %+v, %v", got, err)
	}
}

func TestMirrorSyncs(t *testing.T) {
	f := newFixture(t)
	var history []mirrors.PastSync
	for i := range 3 {
		history = append(history, mirrors.PastSync{ID: uuid.New(), Result: mirrors.ResultSynced, FinishedAt: f.store.Now.Add(-time.Duration(i) * time.Hour)})
	}
	f.store.History = map[uuid.UUID][]mirrors.PastSync{f.origin.ID: history}
	first, err := f.service.Syncs(t.Context(), f.gwen, f.acme, f.website, f.origin.ID, mirrors.SyncCursor{}, 2)
	if err != nil || len(first.Syncs) != 2 || first.Next != (mirrors.SyncCursor{FinishedAt: history[1].FinishedAt, ID: history[1].ID}) {
		t.Fatalf("Syncs() as a Reader = %+v, %v, want the two newest and the cursor of the second", first, err)
	}
	if rest, err := f.service.Syncs(t.Context(), f.gwen, f.acme, f.website, f.origin.ID, first.Next, 2); err != nil || len(rest.Syncs) != 1 ||
		rest.Syncs[0].ID != history[2].ID || rest.Next != (mirrors.SyncCursor{}) {
		t.Errorf("Syncs() from the cursor = %+v, %v, want the oldest and no next page", rest, err)
	}
	if all, err := f.service.Syncs(t.Context(), f.gwen, f.acme, f.website, f.origin.ID, mirrors.SyncCursor{}, 0); err != nil || len(all.Syncs) != 3 {
		t.Errorf("Syncs() with no limit = %+v, %v, want a default page", all, err)
	}
	var invalid *orgs.ValidationError
	if _, err := f.service.Syncs(t.Context(), f.gwen, f.acme, f.website, f.origin.ID, mirrors.SyncCursor{}, mirrors.MaxSyncPage+1); !errors.As(err, &invalid) {
		t.Errorf("Syncs() of too large a page = %v, want it refused as invalid", err)
	}
	_, err = f.service.Syncs(t.Context(), f.nia, f.acme, f.website, f.origin.ID, mirrors.SyncCursor{}, 0)
	assertErr(t, err, mirrors.ErrNotFound)
	_, err = f.service.Syncs(t.Context(), f.olivia, f.acme, f.docs, f.origin.ID, mirrors.SyncCursor{}, 0)
	assertErr(t, err, mirrors.ErrNotFound)
}
