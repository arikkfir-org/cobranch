package mirrors_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth/authtest"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/mirrors/mirrorstest"
)

// protectCase is a GitHub mirror's sync, and what it makes of its repository's protection.
type protectCase struct {
	name string
	// set changes the claimed mirror, the GitHub it reaches, the syncer's settings and the fixture before the sync.
	set func(*protectRun)
	// wantProtection and wantReason are the protection the sync found; wantSet what it set the repository to, nil when
	// it didn't inspect it.
	wantProtection mirrors.Protection
	wantReason     string
	wantSet        *mirrors.GitHubProtection
}

// protectRun is what a protectCase syncs, or a removeCase removes, with app the installation's GitHub App.
type protectRun struct {
	claimed  *mirrors.Claimed
	github   *mirrorstest.GitHub
	settings *mirrors.SyncSettings
	fixture  *syncFixture
	app      *mirrors.SealedGitHubApp
}

// protected is what a sync sets acme/site to, by default, with change made to it.
func protected(change func(*mirrors.GitHubProtection)) *mirrors.GitHubProtection {
	p := &mirrors.GitHubProtection{DefaultBranch: "main", Private: true, Description: "Mirror of https://cobranch.example/acme/site; changes go there.",
		Homepage: "https://cobranch.example/acme/site"}
	if change != nil {
		change(p)
	}
	return p
}

func protectCases() []protectCase {
	const loosened = "On GitHub, someone removed or loosened the ruleset on branches and the ruleset on tags. Cobranch set it back; the next check clears this once it finds the protection whole."
	return []protectCase{
		{name: "a first sync protects the repository", wantProtection: mirrors.ProtectionEnforced, wantSet: protected(nil)},
		{name: "a public mirror leaves its visibility to its publication", set: func(r *protectRun) { r.claimed.Visibility = mirrors.VisibilityPublic },
			wantProtection: mirrors.ProtectionEnforced, wantSet: protected(func(p *mirrors.GitHubProtection) { p.Private = false })},
		{name: "a repository without main keeps its default branch", set: func(r *protectRun) {
			r.fixture.snapshot = git.Snapshot{Refs: []git.Ref{{Name: "refs/heads/dev", SHA: sha("a")}}}
		}, wantProtection: mirrors.ProtectionEnforced, wantSet: protected(func(p *mirrors.GitHubProtection) { p.DefaultBranch = "" })},
		{name: "without the Console's URL the description names the repository's path", set: func(r *protectRun) { r.settings.ConsoleURL = "" },
			wantProtection: mirrors.ProtectionEnforced, wantSet: protected(func(p *mirrors.GitHubProtection) {
				p.Description, p.Homepage = "Mirror of acme/site on Cobranch; changes go there.", ""
			})},
		{name: "a push leaves an enforced protection to the reconciler", set: func(r *protectRun) {
			r.claimed.Trigger, r.claimed.Protection = mirrors.TriggerPush, mirrors.ProtectionEnforced
		}},
		{name: "a push inspects a broken protection", set: func(r *protectRun) {
			r.claimed.Trigger, r.claimed.Protection = mirrors.TriggerPush, mirrors.ProtectionBroken
		}, wantProtection: mirrors.ProtectionEnforced, wantSet: protected(nil)},
		{name: "a check finds rulesets loosened since it found them whole, and alerts", set: func(r *protectRun) {
			r.claimed.Protection, r.github.Loosened = mirrors.ProtectionEnforced, []string{"the ruleset on branches", "the ruleset on tags"}
		}, wantProtection: mirrors.ProtectionBroken, wantReason: loosened, wantSet: protected(nil)},
		{name: "a check finds them loosened again while Broken, and still alerts", set: func(r *protectRun) {
			r.claimed.Protection, r.github.Loosened = mirrors.ProtectionBroken, []string{"the ruleset on branches", "the ruleset on tags"}
		}, wantProtection: mirrors.ProtectionBroken, wantReason: loosened, wantSet: protected(nil)},
		{name: "the check after a repair finds them whole", set: func(r *protectRun) { r.claimed.Protection = mirrors.ProtectionBroken },
			wantProtection: mirrors.ProtectionEnforced, wantSet: protected(nil)},
		{name: "what a first protection sets is no breach", set: func(r *protectRun) { r.github.Loosened = []string{"the ruleset on branches"} },
			wantProtection: mirrors.ProtectionEnforced, wantSet: protected(nil)},
		{name: "says why GitHub can't protect the repository", set: func(r *protectRun) {
			r.github.ProtectErr = &mirrors.GitHubError{Message: "GitHub keeps rulesets on a private repository only on a paid plan."}
		}, wantProtection: mirrors.ProtectionBroken, wantReason: "GitHub keeps rulesets on a private repository only on a paid plan."},
		{name: "an installation gone since the push", set: func(r *protectRun) { r.github.ProtectErr = mirrors.ErrGitHubNotInstalled },
			wantProtection: mirrors.ProtectionBroken,
			wantReason:     "The installation's GitHub App is no longer installed on this repository, or was suspended: install it again on GitHub."},
		{name: "GitHub down keeps the protection as it was", set: func(r *protectRun) {
			r.claimed.Protection, r.github.ProtectErr = mirrors.ProtectionEnforced, errors.New("GitHub is down")
		}},
		{name: "a sync that fails inspects nothing", set: func(r *protectRun) { r.fixture.pushErr = &mirrors.RemoteError{Message: "refused"} }},
	}
}

// TestSyncerProtectsGitHub syncs GitHub mirrors, which have GitHub keep their repositories read-only to all but the
// App, and finds their protection Broken when someone loosened it.
func TestSyncerProtectsGitHub(t *testing.T) {
	for _, tt := range protectCases() {
		t.Run(tt.name, func(t *testing.T) {
			apps := mirrorstest.NewStore(nil)
			apps.App = mirrorstest.SealedApp("Iv23liTest", "client-secret")
			r := protectRun{github: mirrorstest.NewGitHub(gitHubCode, "octocat", "acme", "site", gitHubInstallation, gitHubRepository),
				settings: &mirrors.SyncSettings{Lease: time.Minute, RetryMin: time.Minute, RetryMax: time.Hour, ReconcileInterval: 10 * time.Minute,
					ConsoleURL: "https://cobranch.example"},
				claimed: &mirrors.Claimed{Generation: 4, Trigger: mirrors.TriggerReconcile, OrgSlug: "acme", RepoSlug: "site", Mirror: mirrors.Mirror{
					ID: uuid.New(), RepoID: uuid.New(), PrincipalID: uuid.New(), URL: "https://github.com/acme/site.git", Host: mirrors.HostGitHub,
					Username: mirrors.GitHubUsername, Visibility: mirrors.VisibilityPrivate, Protection: mirrors.ProtectionUnverified,
					GitHubInstallationID: gitHubInstallation, GitHubRepositoryID: gitHubRepository}}}
			r.fixture = &syncFixture{held: true, snapshot: git.Snapshot{Refs: []git.Ref{{Name: "refs/heads/main", SHA: sha("a")}}}}
			if tt.set != nil {
				tt.set(&r)
			}
			r.fixture.claimed = r.claimed
			f := r.fixture
			syncer := mirrors.NewSyncer(f, f, f, f, *r.settings).WithGitHub(apps, authtest.Sealer{}, r.github)
			if processed, err := syncer.Process(t.Context()); err != nil || !processed || len(f.finished) != 1 {
				t.Fatalf("Process() = %v, %v, recording %v", processed, err, f.finished)
			}
			if got := f.finished[0]; got.Protection != tt.wantProtection || got.ProtectionReason != tt.wantReason {
				t.Errorf("the sync found the protection %q (%q), want %q (%q)", got.Protection, got.ProtectionReason, tt.wantProtection, tt.wantReason)
			}
			got, inspected := r.github.Protected[gitHubRepository]
			switch {
			case tt.wantSet == nil && inspected:
				t.Errorf("the sync set the repository to %+v, want it left alone", got)
			case tt.wantSet != nil && !reflect.DeepEqual(got, *tt.wantSet):
				t.Errorf("the sync set the repository to %+v, want %+v", got, *tt.wantSet)
			}
		})
	}
}

// removeCase is a GitHub mirror being deleted, and how its worker lets its repository go.
type removeCase struct {
	name string
	// set changes the claimed mirror, the GitHub it reaches and the syncer's settings before the removal.
	set func(*protectRun)
	// wantRemoved and wantReason are how the removal ended; wantRetry whether it tries again a minute on.
	wantRemoved bool
	wantReason  string
	wantRetry   bool
	// wantRelease is what it asked of the repository, nil when it reached none.
	wantRelease *mirrors.GitHubRelease
}

func removeCases() []removeCase {
	released := &mirrors.GitHubRelease{Description: "Mirror of https://cobranch.example/acme/site; changes go there.",
		Homepage: "https://cobranch.example/acme/site"}
	const refused = "GitHub refused deleting the repository's rulesets: an organization's policy keeps them."
	return []removeCase{
		{name: "a deleted mirror lets its repository go", wantRemoved: true, wantRelease: released},
		{name: "a deleted organization's mirror archives its repository", set: func(r *protectRun) { r.claimed.RepoDeleting = true },
			wantRemoved: true, wantRelease: &mirrors.GitHubRelease{Description: released.Description, Homepage: released.Homepage, Archived: true,
				ArchivedDescription: "Archived mirror of https://cobranch.example/acme/site, which was deleted."}},
		{name: "without the Console's URL the archive names the repository's path", set: func(r *protectRun) {
			r.claimed.RepoDeleting, r.settings.ConsoleURL = true, ""
		}, wantRemoved: true, wantRelease: &mirrors.GitHubRelease{Description: "Mirror of acme/site on Cobranch; changes go there.", Archived: true,
			ArchivedDescription: "Archived mirror of acme/site on Cobranch, which was deleted."}},
		{name: "without a GitHub App the repository keeps its rulesets", set: func(r *protectRun) { r.app = nil }, wantRemoved: true,
			wantReason: "The installation has no GitHub App to reach the repository with, so it keeps the mirror's rulesets: its owner deletes them on GitHub."},
		{name: "an App no longer installed there", set: func(r *protectRun) { r.github.ReleaseErr = mirrors.ErrGitHubNotInstalled }, wantRemoved: true,
			wantReason: "The GitHub App is no longer installed on the repository, so it keeps the mirror's rulesets: its owner deletes them on GitHub."},
		{name: "GitHub refuses, and it tries again", set: func(r *protectRun) { r.github.ReleaseErr = &mirrors.GitHubError{Message: refused} },
			wantReason: refused, wantRetry: true},
		{name: "GitHub down, and it tries again", set: func(r *protectRun) { r.github.ReleaseErr = errors.New("GitHub is down") },
			wantReason: "The sync failed inside Cobranch; its operator's logs say why.", wantRetry: true},
		{name: "it gives up after its attempts", set: func(r *protectRun) {
			r.claimed.Attempts, r.github.ReleaseErr = mirrors.RemoveAttempts-1, &mirrors.GitHubError{Message: refused}
		}, wantRemoved: true, wantReason: "Cobranch gave up on the GitHub repository after 10 attempts, so it keeps the mirror's rulesets: " +
			"its owner deletes them on GitHub. The last attempt: " + refused},
	}
}

// TestSyncerRemovesGitHub has the worker let the repositories of GitHub mirrors being deleted go, without syncing them.
func TestSyncerRemovesGitHub(t *testing.T) {
	for _, tt := range removeCases() {
		t.Run(tt.name, func(t *testing.T) {
			apps := mirrorstest.NewStore(nil)
			r := protectRun{github: mirrorstest.NewGitHub(gitHubCode, "octocat", "acme", "site", gitHubInstallation, gitHubRepository),
				settings: &mirrors.SyncSettings{Lease: time.Minute, RetryMin: time.Minute, RetryMax: time.Hour, ReconcileInterval: 10 * time.Minute,
					ConsoleURL: "https://cobranch.example"},
				app: mirrorstest.SealedApp("Iv23liTest", "client-secret"),
				claimed: &mirrors.Claimed{Generation: 4, Trigger: mirrors.TriggerChange, OrgSlug: "acme", RepoSlug: "site", Mirror: mirrors.Mirror{
					ID: uuid.New(), RepoID: uuid.New(), PrincipalID: uuid.New(), URL: "https://github.com/acme/site.git", Host: mirrors.HostGitHub,
					Username: mirrors.GitHubUsername, Visibility: mirrors.VisibilityPrivate, State: mirrors.StateDeleting,
					Protection: mirrors.ProtectionEnforced, GitHubInstallationID: gitHubInstallation, GitHubRepositoryID: gitHubRepository}}}
			r.fixture = &syncFixture{held: true, snapshot: git.Snapshot{Refs: []git.Ref{{Name: "refs/heads/main", SHA: sha("a")}}}}
			if tt.set != nil {
				tt.set(&r)
			}
			apps.App = r.app
			r.fixture.claimed = r.claimed
			f := r.fixture
			syncer := mirrors.NewSyncer(f, f, f, f, *r.settings).WithGitHub(apps, authtest.Sealer{}, r.github)
			before := time.Now()
			if processed, err := syncer.Process(t.Context()); err != nil || !processed || len(f.finished) != 1 {
				t.Fatalf("Process() = %v, %v, recording %v", processed, err, f.finished)
			}
			tt.check(t, &r, before)
		})
	}
}

// check has the removal r ran, started at before, end as tt wants, without a sync.
func (tt removeCase) check(t *testing.T, r *protectRun, before time.Time) {
	t.Helper()
	f := r.fixture
	got := f.finished[0]
	if got.Removed != tt.wantRemoved || got.Reason != tt.wantReason || got.Synced || len(f.pushed) > 0 || f.target.URL != "" {
		t.Errorf("the removal ended %+v after pushes %v to %q, want removed %t (%q) without a sync", got, f.pushed, f.target.URL,
			tt.wantRemoved, tt.wantReason)
	}
	if retries := !got.DueAt.IsZero(); retries != tt.wantRetry || (retries && got.DueAt.Before(before.Add(time.Minute))) {
		t.Errorf("the removal is due again at %v, want a retry %t a minute on", got.DueAt, tt.wantRetry)
	}
	release, reached := r.github.Released[gitHubRepository]
	switch {
	case tt.wantRelease == nil && reached:
		t.Errorf("the removal asked %+v of the repository, want nothing", release)
	case tt.wantRelease != nil && release != *tt.wantRelease:
		t.Errorf("the removal asked %+v of the repository, want %+v", release, *tt.wantRelease)
	}
}

// newProtectRun is a reconcile of a private mirror of acme/site on GitHub, which the App covers, that has main to push.
func newProtectRun() protectRun {
	return protectRun{github: mirrorstest.NewGitHub(gitHubCode, "octocat", "acme", "site", gitHubInstallation, gitHubRepository),
		settings: &mirrors.SyncSettings{Lease: time.Minute, RetryMin: time.Minute, RetryMax: time.Hour, ReconcileInterval: 10 * time.Minute,
			ConsoleURL: "https://cobranch.example"},
		app: mirrorstest.SealedApp("Iv23liTest", "client-secret"),
		claimed: &mirrors.Claimed{Generation: 4, Trigger: mirrors.TriggerReconcile, OrgSlug: "acme", RepoSlug: "site", Mirror: mirrors.Mirror{
			ID: uuid.New(), RepoID: uuid.New(), PrincipalID: uuid.New(), URL: "https://github.com/acme/site.git", Host: mirrors.HostGitHub,
			Username: mirrors.GitHubUsername, Visibility: mirrors.VisibilityPrivate, Protection: mirrors.ProtectionUnverified,
			GitHubInstallationID: gitHubInstallation, GitHubRepositoryID: gitHubRepository}},
		fixture: &syncFixture{held: true, snapshot: git.Snapshot{Refs: []git.Ref{{Name: "refs/heads/main", SHA: sha("a")}}}}}
}

// sync processes r's mirror and answers how its sync ended.
func (r *protectRun) sync(t *testing.T) mirrors.Outcome {
	t.Helper()
	apps := mirrorstest.NewStore(nil)
	apps.App = r.app
	r.fixture.claimed = r.claimed
	f := r.fixture
	syncer := mirrors.NewSyncer(f, f, f, f, *r.settings).WithGitHub(apps, authtest.Sealer{}, r.github)
	if processed, err := syncer.Process(t.Context()); err != nil || !processed || len(f.finished) != 1 {
		t.Fatalf("Process() = %v, %v, recording %v", processed, err, f.finished)
	}
	return f.finished[0]
}

// TestSyncerPausesMirrorMadePublic reads, before a private GitHub mirror's sync pushes, whether GitHub still has its
// repository private, and pauses the mirror without pushing when someone made it public, setting it back to private.
func TestSyncerPausesMirrorMadePublic(t *testing.T) {
	const (
		madePublic  = "Someone made the repository public on GitHub, where this private mirror would publish what it pushes: Cobranch paused the mirror before its next push and made the repository private again."
		stillPublic = "Someone made the repository public on GitHub, where this private mirror would publish what it pushes: Cobranch paused the mirror before its next push, and couldn't make the repository private again."
		maybePublic = "Someone made the repository public on GitHub, where this private mirror would publish what it pushes: Cobranch paused the mirror before its next push and asked GitHub to make the repository private again, but GitHub couldn't say whether it is."
	)
	public := func(r *protectRun) {
		repo := r.github.Repositories["acme/site"]
		repo.Private = false
		r.github.Repositories["acme/site"] = repo
	}
	for _, tt := range []pauseCase{
		{name: "a repository still private takes the push", wantReads: 1, wantPushed: true, wantPrivate: true},
		{name: "a repository made public pauses the mirror before the push and is made private again", set: public,
			wantReads: 2, wantPaused: true, wantReason: madePublic, wantPrivate: true},
		{name: "a push syncs no differently", set: func(r *protectRun) {
			public(r)
			r.claimed.Trigger, r.claimed.Protection = mirrors.TriggerPush, mirrors.ProtectionEnforced
		}, wantReads: 2, wantPaused: true, wantReason: madePublic, wantPrivate: true},
		{name: "a repository GitHub won't make private again still pauses the mirror", set: func(r *protectRun) {
			public(r)
			r.github.ProtectErr = &mirrors.GitHubError{Message: "GitHub refused the repository's settings."}
		}, wantReads: 2, wantPaused: true, wantReason: stillPublic},
		{name: "a repository GitHub can't say is private again still pauses the mirror, saying so", set: func(r *protectRun) {
			public(r)
			r.github.PrivateErr, r.github.PrivateErrFrom = errors.New("GitHub is down"), 2
		}, wantReads: 2, wantPaused: true, wantReason: maybePublic, wantPrivate: true},
		{name: "a repository with nothing to push still pauses the mirror", set: func(r *protectRun) {
			public(r)
			r.fixture.remote = []git.Ref{{Name: "refs/heads/main", SHA: sha("a")}}
		}, wantReads: 2, wantPaused: true, wantReason: madePublic, wantPrivate: true},
		{name: "a public mirror reads nothing", set: func(r *protectRun) {
			public(r)
			r.claimed.Visibility = mirrors.VisibilityPublic
		}, wantPushed: true},
		{name: "GitHub failing to say fails the sync without pushing", set: func(r *protectRun) { r.github.PrivateErr = errors.New("GitHub is down") },
			wantReads: 1, wantReason: "The sync failed inside Cobranch; its operator's logs say why.", wantPrivate: true},
		{name: "GitHub refusing to say fails the sync with its refusal", set: func(r *protectRun) {
			r.github.PrivateErr = &mirrors.GitHubError{Message: "GitHub refused the installation's GitHub App."}
		}, wantReads: 1, wantReason: "GitHub refused the installation's GitHub App.", wantPrivate: true},
		{name: "an installation that no longer covers the repository says so", set: func(r *protectRun) { r.github.PrivateErr = mirrors.ErrGitHubNotInstalled },
			wantReads: 1, wantReason: "The installation's GitHub App is no longer installed on this repository", wantPrivate: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newProtectRun()
			if tt.set != nil {
				tt.set(&r)
			}
			tt.check(t, &r, r.sync(t))
		})
	}
}

// pauseCase is a private GitHub mirror's sync, and what it makes of a repository someone may have made public.
type pauseCase struct {
	name string
	set  func(*protectRun)
	// wantReads is how often the sync read the repository's privacy; wantPushed whether it pushed and wantPaused
	// whether it paused the mirror, saying wantReason (a prefix of it).
	wantReads  int
	wantPushed bool
	wantPaused bool
	wantReason string
	// wantPrivate is whether GitHub has the repository private after the sync.
	wantPrivate bool
}

// check fails t unless the sync of r that ended as got did what tt wants.
func (tt pauseCase) check(t *testing.T, r *protectRun, got mirrors.Outcome) {
	t.Helper()
	if r.github.PrivacyReads != tt.wantReads {
		t.Errorf("the sync read the repository's privacy %d times, want %d", r.github.PrivacyReads, tt.wantReads)
	}
	if pushed := len(r.fixture.pushed) > 0; pushed != tt.wantPushed || got.Synced != tt.wantPushed {
		t.Errorf("the sync pushed %v and synced %v, want %v", r.fixture.pushed, got.Synced, tt.wantPushed)
	}
	if got.Paused != tt.wantPaused || !strings.HasPrefix(got.Reason, tt.wantReason) || (tt.wantReason == "" && got.Reason != "") {
		t.Errorf("the sync paused the mirror %v, saying %q; want %v, saying %q", got.Paused, got.Reason, tt.wantPaused, tt.wantReason)
	}
	if got.Paused && (!got.Checked || !got.DueAt.IsZero()) {
		t.Errorf("a pause checked the remote %v and is due at %v, want checked and due nothing", got.Checked, got.DueAt)
	}
	if private := r.github.Repositories["acme/site"].Private; private != tt.wantPrivate {
		t.Errorf("GitHub has the repository private %v after the sync, want %v", private, tt.wantPrivate)
	}
	if protection, set := r.github.Protected[gitHubRepository]; tt.wantPaused && tt.wantPrivate && (!set || !protection.Private) {
		t.Errorf("the pause set the repository to %+v, want it private", protection)
	}
}
