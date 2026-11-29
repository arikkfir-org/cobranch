package github

import (
	"slices"
	"testing"

	"cobranch.dev/internal/adapters/github/githubtest"
	"cobranch.dev/internal/services/mirrors"
)

// releaseCase is acme/website as setup leaves it, after a first protection when protectedBefore, let go as release
// says, and what it holds then.
type releaseCase struct {
	name string
	// setup changes the repository before it is let go.
	setup           func(*githubtest.Server, *githubtest.Repository)
	protectedBefore bool
	archived        bool
	// wantRulesets are the IDs of the rulesets it keeps; wantDescription and wantHomepage what it says.
	wantRulesets                  []int64
	wantDescription, wantHomepage string
	wantArchived                  bool
	wantErr                       error
}

// archivedDescription is what a release that archives acme/website has it say.
const archivedDescription = "Archived mirror of https://cobranch.example/acme/website, which was deleted."

func releaseCases() []releaseCase {
	return []releaseCase{
		{name: "a protected repository, let go", protectedBefore: true},
		{name: "a description its owner changed stays", protectedBefore: true, setup: func(_ *githubtest.Server, repo *githubtest.Repository) {
			repo.Description = "The website's sources."
		}, wantDescription: "The website's sources."},
		{name: "a ruleset of its owner's stays", protectedBefore: true, setup: func(_ *githubtest.Server, repo *githubtest.Repository) {
			repo.Rulesets[300] = &githubtest.Ruleset{ID: 300, Name: "Releases", Target: "tag", SourceType: "Repository", Enforcement: "active"}
		}, wantRulesets: []int64{300}},
		{name: "a ruleset deleted meanwhile", protectedBefore: true, setup: func(_ *githubtest.Server, repo *githubtest.Repository) {
			delete(repo.Rulesets, 200)
		}},
		{name: "archived when the repository it mirrored was deleted", protectedBefore: true, archived: true,
			wantDescription: archivedDescription, wantArchived: true},
		{name: "a repository archived already stays as it is", protectedBefore: true, archived: true,
			setup:        func(_ *githubtest.Server, repo *githubtest.Repository) { repo.Archived = true },
			wantRulesets: []int64{100, 200}, wantDescription: protection.Description, wantHomepage: protection.Homepage, wantArchived: true},
		{name: "a private repository on a plan without rulesets", setup: func(_ *githubtest.Server, repo *githubtest.Repository) {
			repo.NoRulesets = true
		}},
		{name: "an App that may not administer it", protectedBefore: true, setup: func(srv *githubtest.Server, _ *githubtest.Repository) {
			srv.Installations[installationID].Permissions = map[string]string{"contents": "write", "workflows": "write", "metadata": "read"}
		}, wantErr: errRefusedByGitHub},
		{name: "an installation that no longer covers it", protectedBefore: true, setup: func(srv *githubtest.Server, _ *githubtest.Repository) {
			srv.Installations[installationID].Repositories = nil
		}, wantErr: mirrors.ErrGitHubNotInstalled},
	}
}

// TestRelease lets a deleted mirror's repository go: its rulesets dropped, and archived when the repository it
// mirrored was deleted.
func TestRelease(t *testing.T) {
	for _, tc := range releaseCases() {
		t.Run(tc.name, tc.run)
	}
}

// run lets acme/website go as the case says, and checks what it holds then.
func (tc releaseCase) run(t *testing.T) {
	srv, c, app, _ := newClient(t)
	repo := srv.Repositories["acme/website"]
	if tc.protectedBefore {
		if _, err := c.Protect(t.Context(), app, installationID, repositoryID, protection); err != nil {
			t.Fatalf("Protect() = %v", err)
		}
	}
	if tc.setup != nil {
		srv.Lock()
		tc.setup(srv, repo)
		srv.Unlock()
	}
	release := mirrors.GitHubRelease{Description: protection.Description, Homepage: protection.Homepage}
	if tc.archived {
		release.Archived, release.ArchivedDescription = true, archivedDescription
	}
	err := c.Release(t.Context(), app, installationID, repositoryID, release)
	if wantRefusal(t, err, tc.wantErr); tc.wantErr != nil {
		return
	}
	srv.Lock()
	defer srv.Unlock()
	for id := range repo.Rulesets {
		if !slices.Contains(tc.wantRulesets, id) {
			t.Errorf("the repository keeps ruleset %d, want only %v", id, tc.wantRulesets)
		}
	}
	for _, id := range tc.wantRulesets {
		if repo.Rulesets[id] == nil {
			t.Errorf("the repository lost ruleset %d", id)
		}
	}
	if repo.Description != tc.wantDescription || repo.Homepage != tc.wantHomepage || repo.Archived != tc.wantArchived {
		t.Errorf("the repository says %q at %q, archived %t; want %q at %q, archived %t", repo.Description, repo.Homepage, repo.Archived,
			tc.wantDescription, tc.wantHomepage, tc.wantArchived)
	}
}
