package gitserver_test

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/gitinternal"
	"cobranch.dev/internal/adapters/postgres"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/secrets"
)

// githubToken is a token the publication check's rules match, built here so that no scanner of this file finds one.
var githubToken = "ghp_" + strings.Repeat("aB3", 12)

// deployKey is the value of Acme's stored secret deploy-key, which storeSecret stores.
const deployKey = "correct-horse-" + "battery"

// storeSecret stores Acme's secret deploy-key, sealed as the stack's guard opens it.
func storeSecret(t *testing.T, s *stack) {
	t.Helper()
	id := uuid.New()
	sealed, err := authtest.Sealer{}.Seal([]byte(deployKey), secrets.About(id))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := postgres.NewSecretStore(s.pool).Create(t.Context(), olivia, secrets.Secret{ID: id, OrgID: acme, Name: "deploy-key"}, sealed); err != nil {
		t.Fatal(err)
	}
}

// scanCase is a push to Acme's website, made in a clone of it, of the ref it names, and the refusal it expects, if
// any: lines the client shows, each after "remote: ".
type scanCase struct {
	name     string
	prepare  func(t *testing.T, dir string)
	ref      string
	public   bool
	wantRefs []string
}

func scanCases() []scanCase {
	refused := "Cobranch refused this push: the repository is public, and the push would publish what looks like "
	return []scanCase{
		{name: "a clean file", public: true, ref: "clean", prepare: func(t *testing.T, dir string) { commit(t, dir, "notes.md", "nothing here\n") }},
		{name: "a token in a file", public: true, ref: "leak", prepare: func(t *testing.T, dir string) { commit(t, dir, "deploy.env", "TOKEN="+githubToken+"\n") },
			wantRefs: []string{refused + "a secret:", "  github-token in deploy.env, line 1, of commit "}},
		{name: "a token a later commit deletes", public: true, ref: "deleted", prepare: func(t *testing.T, dir string) {
			commit(t, dir, "deploy.env", "\n\nTOKEN="+githubToken+"\n")
			mustGit(t, dir, "rm", "-q", "deploy.env")
			mustGit(t, dir, "commit", "-q", "-m", "Remove the token")
		}, wantRefs: []string{refused + "a secret:", "  github-token in deploy.env, line 3, of commit ",
			"Rewrite the commits that hold them, since a later commit that deletes one still publishes it, or rename the branch or tag whose name holds one, then push again."}},
		{name: "a stored secret's value in a commit's message", public: true, ref: "message", prepare: func(t *testing.T, dir string) {
			mustGit(t, dir, "commit", "-q", "--allow-empty", "-m", "Rotate the key\n\nThe old one was "+deployKey)
		}, wantRefs: []string{refused + "a secret:", "  the value of secret deploy-key in the message of commit "}},
		{name: "a token in an annotated tag's message", public: true, ref: "refs/tags/v1", prepare: func(t *testing.T, dir string) {
			mustGit(t, dir, "tag", "-a", "v1", "-m", "Release with "+githubToken)
		}, wantRefs: []string{refused + "a secret:", "  github-token in the message of tag "}},
		{name: "a token in a new branch's name", public: true, ref: "fix-" + githubToken, prepare: func(*testing.T, string) {},
			wantRefs: []string{refused + "a secret:", "  github-token in the name of a branch at commit "}},
		{name: "a token pushed to a private repository", ref: "leak", prepare: func(t *testing.T, dir string) { commit(t, dir, "deploy.env", githubToken+"\n") }},
	}
}

// TestScansPushesToPublicRepositories pushes to Acme's website, public or private, as Olivia: a push to the public one
// that would publish what looks like a secret is refused, naming where it is and never what, and leaves nothing
// recorded; a clean push, and any push to a private repository, lands.
func TestScansPushesToPublicRepositories(t *testing.T) {
	t.Parallel()
	for _, tt := range scanCases() {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var s *stack
			if tt.public {
				s = newPublicSite(t).stack
			} else {
				s = newStack(t)
				dir := clone(t, s.websiteURL(s.base, olivia))
				commit(t, dir, "README.md", "# Website\n")
				mustGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/main")
			}
			storeSecret(t, s)
			dir := clone(t, s.websiteURL(s.base, olivia))
			tt.prepare(t, dir)
			commits := query[int](t, s.pool, "SELECT count(*) FROM commits WHERE repo_id = $1", website)
			ref := tt.ref
			if !strings.HasPrefix(ref, "refs/") {
				ref = "refs/heads/" + ref
			}
			source := "HEAD"
			if strings.HasPrefix(ref, "refs/tags/") {
				source = ref
			}
			out, err := gitCmd(t, dir, "push", "origin", source+":"+ref)
			checkScanned(t, s, tt, ref, out, err, commits)
		})
	}
}

// checkScanned checks how tt's push of ref ended, with out and err, against the commits recorded before it.
func checkScanned(t *testing.T, s *stack, tt scanCase, ref, out string, err error, commits int) {
	t.Helper()
	landed := query[int](t, s.pool, "SELECT count(*) FROM refs WHERE repo_id = $1 AND name = $2", website, ref)
	if tt.wantRefs == nil {
		if err != nil || landed != 1 {
			t.Fatalf("git push = %v, %d refs:\n%s\nwant it accepted", err, landed, out)
		}
		return
	}
	if err == nil || landed != 0 {
		t.Fatalf("git push = %v, %d refs:\n%s\nwant it refused", err, landed, out)
	}
	for _, want := range tt.wantRefs {
		if !strings.Contains(out, "remote: "+want) {
			t.Errorf("git push said:\n%s\nwant a line %q", out, "remote: "+want)
		}
	}
	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(line, "remote:") && (strings.Contains(line, githubToken) || strings.Contains(line, deployKey)) {
			t.Errorf("the Git server said %q, which holds what the scan found", line)
		}
	}
	if got := query[int](t, s.pool, "SELECT count(*) FROM commits WHERE repo_id = $1", website); got != commits {
		t.Errorf("%d commits recorded, want the %d before the push", got, commits)
	}
}

// TestScansWhatOnlyAnArchivedBranchHeld archives a branch of Acme's website that holds a file with content, before the
// website turns public: restoring it then is refused when the file holds a token, and so is a push that brings its
// commit back under another name, while a clean archived branch is restored.
func TestScansWhatOnlyAnArchivedBranchHeld(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, content string
		push          bool
		wantRefused   bool
	}{
		{name: "restoring a clean branch", content: "nothing here\n"},
		{name: "restoring a branch that holds a token", content: "TOKEN=" + githubToken + "\n", wantRefused: true},
		{name: "pushing its commit under another name", content: "TOKEN=" + githubToken + "\n", push: true, wantRefused: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, client, dir, feature := archivedBranch(t, tt.content)
			if tt.push {
				out, err := gitCmd(t, dir, "push", s.websiteURL(s.base, olivia), feature+":refs/heads/again")
				if err == nil || !strings.Contains(out, "remote:   github-token in deploy.env, line 1, of commit "+feature[:12]) {
					t.Fatalf("git push = %v:\n%s\nwant it refused naming the token's place", err, out)
				}
				return
			}
			id := query[uuid.UUID](t, s.pool, "SELECT id FROM branches WHERE repo_id = $1 AND name = 'feature' AND archived_at IS NOT NULL", website)
			restorer := auth.WithToken(t.Context(), s.token(olivia, "repo.read", "repo.push"))
			err := client.RestoreBranch(restorer, website, code.RestoreRequest{ID: id, Branch: "feature", Head: feature, By: olivia})
			var refused *code.RestoreError
			switch {
			case !tt.wantRefused && err != nil:
				t.Fatalf("RestoreBranch = %v, want it restored", err)
			case tt.wantRefused && (!errors.As(err, &refused) || refused.Code != code.RestoreRefused ||
				!strings.Contains(refused.Message, "github-token in deploy.env, line 1, of commit "+feature[:12]) || strings.Contains(refused.Message, githubToken)):
				t.Fatalf("RestoreBranch = %v, want it refused naming the token's place", err)
			}
		})
	}
}

// archivedBranch pushes main and branch feature, whose head adds deploy.env with content, to Acme's private website,
// archives feature, then makes Acme and the website public. It returns the stack, a client of a Git server's internal
// call over it, the clone that pushed and feature's head.
func archivedBranch(t *testing.T, content string) (*stack, *gitinternal.Client, string, string) {
	t.Helper()
	s, dir, _ := branchToMerge(t, mergeCase{})
	mustGit(t, dir, "reset", "-q", "--hard", "HEAD~1")
	feature := commit(t, dir, "deploy.env", content)
	mustGit(t, dir, "push", "-q", "--force", "origin", "feature")
	s.process()
	internal := httptest.NewServer(s.server(t.TempDir()).InternalHandler())
	t.Cleanup(internal.Close)
	base, err := url.Parse(internal.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := gitinternal.NewClient(base)
	archiver := auth.WithToken(t.Context(), s.token(olivia, "repo.read", "repo.push"))
	if err := client.ArchiveBranch(archiver, website, code.ArchiveRequest{Branch: "feature", Head: feature, By: olivia}); err != nil {
		t.Fatalf("archiving feature: %v", err)
	}
	s.process()
	for _, statement := range []string{
		"UPDATE installation_settings SET public_access = 'allowed'",
		fmt.Sprintf("INSERT INTO grants (principal_id, role_id, scope, scope_id, source) VALUES ('%s', '%s', 'organization', '%s', 'grant'), ('%s', '%s', 'repository', '%s', 'grant')",
			auth.AnonymousID, auth.RoleVisitor, acme, auth.AnonymousID, auth.RolePublicReader, website),
	} {
		if _, err := s.pool.Exec(t.Context(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	return s, client, dir, feature
}
