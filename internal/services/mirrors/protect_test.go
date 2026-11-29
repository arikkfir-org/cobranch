package mirrors_test

import (
	"errors"
	"reflect"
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

// protectRun is what a protectCase syncs.
type protectRun struct {
	claimed  *mirrors.Claimed
	github   *mirrorstest.GitHub
	settings *mirrors.SyncSettings
	fixture  *syncFixture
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
