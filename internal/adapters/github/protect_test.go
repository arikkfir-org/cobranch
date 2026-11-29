package github

import (
	"reflect"
	"slices"
	"testing"

	"cobranch.dev/internal/adapters/github/githubtest"
	"cobranch.dev/internal/services/mirrors"
)

// protection is what every protection test asks acme/website to be set to.
var protection = mirrors.GitHubProtection{DefaultBranch: "main", Private: true, Description: "Mirror of https://cobranch.example/acme/website; changes go there.",
	Homepage: "https://cobranch.example/acme/website"}

// protectCase is acme/website as setup leaves it, protected as want says, and what the protection finds loosened.
type protectCase struct {
	name string
	// setup changes the repository after a first protection, when protectedBefore, or before any.
	setup           func(*githubtest.Server, *githubtest.Repository)
	protectedBefore bool
	want            *mirrors.GitHubProtection
	wantLoosened    []string
	wantErr         error
}

func protectCases() []protectCase {
	return []protectCase{
		{name: "a repository it never protected", wantLoosened: []string{loosenedBranches, loosenedTags}},
		{name: "a repository protected already", protectedBefore: true},
		{name: "a ruleset deleted", protectedBefore: true, setup: func(_ *githubtest.Server, repo *githubtest.Repository) { delete(repo.Rulesets, 200) },
			wantLoosened: []string{loosenedTags}},
		{name: "a ruleset disabled", protectedBefore: true, setup: func(_ *githubtest.Server, repo *githubtest.Repository) {
			repo.Rulesets[100].Enforcement = "disabled"
		}, wantLoosened: []string{loosenedBranches}},
		{name: "another actor let through", protectedBefore: true, setup: func(_ *githubtest.Server, repo *githubtest.Repository) {
			repo.Rulesets[100].BypassActors = append(repo.Rulesets[100].BypassActors, githubtest.BypassActor{ActorID: 5, ActorType: "RepositoryRole", BypassMode: "always"})
		}, wantLoosened: []string{loosenedBranches}},
		{name: "a rule removed", protectedBefore: true, setup: func(_ *githubtest.Server, repo *githubtest.Repository) {
			repo.Rulesets[200].Rules = repo.Rulesets[200].Rules[:2]
		}, wantLoosened: []string{loosenedTags}},
		{name: "updates let through from forks", protectedBefore: true, setup: func(_ *githubtest.Server, repo *githubtest.Repository) {
			repo.Rulesets[100].Rules[1].Parameters = []byte(`{"update_allows_fetch_and_merge":true}`)
		}, wantLoosened: []string{loosenedBranches}},
		{name: "refs left out", protectedBefore: true, setup: func(_ *githubtest.Server, repo *githubtest.Repository) {
			repo.Rulesets[100].Conditions.RefName.Exclude = []string{"refs/heads/open"}
		}, wantLoosened: []string{loosenedBranches}},
		{name: "a private mirror's repository made public", protectedBefore: true, setup: func(_ *githubtest.Server, repo *githubtest.Repository) {
			repo.Private, repo.HasIssues, repo.ActionsEnabled = false, true, true
		}, wantLoosened: []string{loosenedVisibility}},
		{name: "a public mirror's repository stays public", setup: func(_ *githubtest.Server, repo *githubtest.Repository) { repo.Private = false },
			want:         &mirrors.GitHubProtection{DefaultBranch: "main", Description: protection.Description, Homepage: protection.Homepage},
			wantLoosened: []string{loosenedBranches, loosenedTags}},
		{name: "renamed on GitHub", setup: func(srv *githubtest.Server, repo *githubtest.Repository) {
			delete(srv.Repositories, "acme/website")
			srv.Repositories["acme/site"], srv.Installations[installationID].Repositories = repo, []string{"acme/site"}
		}, wantLoosened: []string{loosenedBranches, loosenedTags}},
		{name: "a private repository on a plan without rulesets", setup: func(_ *githubtest.Server, repo *githubtest.Repository) { repo.NoRulesets = true },
			wantErr: errNoRulesets},
		{name: "an App that may not administer it", setup: func(srv *githubtest.Server, _ *githubtest.Repository) {
			srv.Installations[installationID].Permissions = map[string]string{"contents": "write", "workflows": "write", "metadata": "read"}
		}, wantErr: errRefusedByGitHub},
		{name: "an installation that no longer covers it", setup: func(srv *githubtest.Server, _ *githubtest.Repository) {
			srv.Installations[installationID].Repositories = nil
		}, wantErr: mirrors.ErrGitHubNotInstalled},
	}
}

// TestProtect has GitHub keep a mirror's repository read-only to all but the App, and names what it found loosened.
func TestProtect(t *testing.T) {
	for _, tc := range protectCases() {
		t.Run(tc.name, tc.run)
	}
}

// run protects acme/website as the case says, and checks what the protection found and left.
func (tc protectCase) run(t *testing.T) {
	srv, c, app, _ := newClient(t)
	repo := srv.Repositories["acme/website"]
	want := protection
	if tc.want != nil {
		want = *tc.want
	}
	if tc.protectedBefore {
		if _, err := c.Protect(t.Context(), app, installationID, repositoryID, want); err != nil {
			t.Fatalf("the first Protect() = %v", err)
		}
	}
	const putRuleset = "PUT /repos/{owner}/{name}/rulesets/{id}"
	patches, puts := repo.Patches, srv.Calls[putRuleset]
	if tc.setup != nil {
		srv.Lock()
		tc.setup(srv, repo)
		srv.Unlock()
	}
	loosened, err := c.Protect(t.Context(), app, installationID, repositoryID, want)
	if wantRefusal(t, err, tc.wantErr); tc.wantErr != nil {
		return
	}
	if !slices.Equal(loosened, tc.wantLoosened) {
		t.Errorf("Protect() found %q loosened, want %q", loosened, tc.wantLoosened)
	}
	assertProtected(t, srv, repo, app.ID, want)
	if tc.protectedBefore && tc.setup == nil && (repo.Patches != patches || srv.Calls[putRuleset] != puts) {
		t.Errorf("Protect() changed a repository it had protected already")
	}
}

// assertProtected fails t unless repo is set as want says, Actions off, with one ruleset on its branches and one on
// its tags that only the App appID bypasses.
func assertProtected(t *testing.T, srv *githubtest.Server, repo *githubtest.Repository, appID int64, want mirrors.GitHubProtection) {
	t.Helper()
	srv.Lock()
	defer srv.Unlock()
	if repo.DefaultBranch != want.DefaultBranch || repo.Private != want.Private || repo.Description != want.Description || repo.Homepage != want.Homepage ||
		repo.HasIssues || repo.HasWiki || repo.HasProjects || repo.ActionsEnabled {
		t.Errorf("the repository is set to %+v, want %+v without issues, wiki, projects or Actions", *repo, want)
	}
	for id, target := range map[int64]string{100: "branch", 200: "tag"} {
		wantRuleset := githubtest.Ruleset{ID: id, Name: map[string]string{"branch": BranchRuleset, "tag": TagRuleset}[target], Target: target,
			SourceType: "Repository", Enforcement: "active", BypassActors: []githubtest.BypassActor{{ActorID: appID, ActorType: "Integration", BypassMode: "always"}},
			Rules: []githubtest.Rule{{Type: "creation"}, {Type: "update"}, {Type: "deletion"}}}
		wantRuleset.Conditions.RefName.Include, wantRuleset.Conditions.RefName.Exclude = []string{"~ALL"}, []string{}
		if got := repo.Rulesets[id]; got == nil || !reflect.DeepEqual(*got, wantRuleset) {
			t.Errorf("ruleset %d is %+v, want %+v", id, got, wantRuleset)
		}
	}
}
