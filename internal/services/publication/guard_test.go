package publication_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/secrets"
)

// added is what a push adds, which a walk visits in order, then fails with err, and counts the walks.
type added struct {
	objects []publication.Object
	err     error
	walks   *int
}

func (a added) Walk(_ context.Context, _ int64, visit func(publication.Object) error) error {
	if a.walks != nil {
		*a.walks++
	}
	for _, o := range a.objects {
		if err := visit(o); err != nil {
			return err
		}
	}
	return a.err
}

// guardCase is a push a guard scans, and what it answers.
type guardCase struct {
	name    string
	updates []git.RefUpdate
	added   added
	vals    values
	// wantMessage is the refusal's Message, none for a push the guard accepts.
	wantMessage string
	wantErr     error
}

// githubToken is a token Rules' github-token matches, built where it is used so that no scanner reads one here.
var githubToken = "ghp_" + strings.Repeat("aB3", 12)

const (
	c1 = "1111111111111111111111111111111111111111"
	c2 = "2222222222222222222222222222222222222222"
	t1 = "3333333333333333333333333333333333333333"
)

const advice = "Rewrite the commits that hold them, since a later commit that deletes one still publishes it, or rename the branch or tag whose name holds one, then push again."

// foundCases are pushes the guard reads, searching for token among the organization's secrets.
func foundCases(token secrets.Received) []guardCase {
	refused := "Cobranch refused this push: the repository is public, and the push would publish what looks like "
	return []guardCase{
		{name: "a push that adds nothing that looks like a secret", added: added{objects: []publication.Object{file(c1, "README.md", "hello")}},
			updates: []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: c1}}},
		{name: "a token in a file", added: added{objects: []publication.Object{file(c1, "config/.env", "x=1\nTOKEN="+githubToken)}},
			wantMessage: refused + "a secret:\n  github-token in config/.env, line 2, of commit " + c1[:12] + "\n" + advice},
		{name: "a stored secret's value in a commit message and a blob no commit holds", added: added{objects: []publication.Object{
			{Kind: publication.ObjectCommit, SHA: c2, Commit: c2, Content: []byte("rotate\n\n" + string(token.Value))},
			{Kind: publication.ObjectFile, SHA: "b1", Path: "leak.txt", Content: token.Value}}},
			wantMessage: refused + "2 secrets:\n  the value of secret token in the message of commit " + c2[:12] + ", line 3\n" +
				"  the value of secret token in leak.txt, line 1\n" + advice},
		{name: "a token in a tag's message", added: added{objects: []publication.Object{
			{Kind: publication.ObjectTag, SHA: t1, Path: "refs/tags/v1", Content: []byte("release " + githubToken)}}},
			wantMessage: refused + "a secret:\n  github-token in the message of tag " + t1[:12] + ", line 1\n" + advice},
		{name: "a token in the name of the branch and the tag a push creates, never named", updates: []git.RefUpdate{
			{Name: "refs/heads/" + githubToken, Old: git.ZeroSHA, New: c1}, {Name: "refs/tags/" + githubToken, Old: git.ZeroSHA, New: t1}},
			wantMessage: refused + "2 secrets:\n  github-token in the name of a branch at commit " + c1[:12] + "\n" +
				"  github-token in the name of a tag at " + t1[:12] + "\n" + advice},
		{name: "the names of refs a push moves or deletes were published before it", updates: []git.RefUpdate{
			{Name: "refs/heads/" + githubToken, Old: c1, New: c2}, {Name: "refs/tags/" + githubToken, Old: t1, New: git.ZeroSHA}}},
		{name: "a file the walk didn't read, or binary", added: added{objects: []publication.Object{
			{Kind: publication.ObjectFile, SHA: "b2", Path: "big.bin", Size: publication.MaxFileSize + 1},
			file(c1, "logo.png", "\x00PNG"+githubToken)}}},
	}
}

// refusedCases are pushes the guard refuses without reading them all, or fails on.
func refusedCases(token secrets.Received) []guardCase {
	errRead := errors.New("git failed")
	tooLarge := &publication.TooLargeError{Object: "commit " + c1[:12], Size: publication.MaxMessageSize + 1}
	return []guardCase{
		{name: "a commit too large to read", added: added{err: fmt.Errorf("reading commits: %w", tooLarge)},
			wantMessage: "Cobranch refused this push to a public repository. Cobranch can't scan commit " + c1[:12] +
				", which is larger than the 16 MiB it reads whole. Take it out of the push, then push again."},
		{name: "too many secrets to search for", vals: values{stored: manySecrets(token, publication.MaxSecretCount+1)},
			wantMessage: "Cobranch refused this push to a public repository. The organization's 10001 secrets hold 0.2 MiB, more than the " +
				"10000 secrets or 4 MiB Cobranch searches a public repository for. Once those it no longer uses are deleted, push again."},
		{name: "no secrets key", vals: values{err: fmt.Errorf("opening: %w", secrets.ErrNoSecretsKey)},
			wantMessage: "Cobranch refused this push to a public repository. The organization has secrets, but the Git server has no secrets " +
				"key to search for them with. Once the installation's operator gives it one, push again."},
		{name: "reading fails", added: added{err: errRead}, wantErr: errRead},
		{name: "opening the secrets fails", vals: values{err: errRead}, wantErr: errRead},
	}
}

// manySecrets is count secrets, each a copy of token under a name of its own.
func manySecrets(token secrets.Received, count int) []secrets.Received {
	out := make([]secrets.Received, count)
	for i := range out {
		out[i] = secrets.Received{Label: secrets.Label{ID: uuid.New(), Name: fmt.Sprintf("token-%d", i)}, Value: token.Value}
	}
	return out
}

func TestGuardScans(t *testing.T) {
	t.Parallel()
	token := secrets.Received{Label: secrets.Label{ID: uuid.New(), Name: "token"}, Value: []byte("correct-horse-" + "battery")}
	for _, tc := range append(foundCases(token), refusedCases(token)...) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.vals.stored == nil && tc.vals.err == nil {
				tc.vals.stored = []secrets.Received{token}
			}
			repo := repos.Repository{ID: uuid.New(), OrgID: uuid.New(), Visibility: repos.VisibilityPublic}
			refusal, err := publication.NewGuard(tc.vals).Scan(t.Context(), publication.Push{Repository: repo, Updates: tc.updates, Added: tc.added})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Scan() error = %v, want %v", err, tc.wantErr)
			}
			if refusal.Refused() != (tc.wantMessage != "") {
				t.Fatalf("Refused() = %t with %+v, want %t", refusal.Refused(), refusal, tc.wantMessage != "")
			}
			if tc.wantMessage != "" && refusal.Message() != tc.wantMessage {
				t.Errorf("Message() =\n%s\nwant\n%s", refusal.Message(), tc.wantMessage)
			}
			if strings.Contains(refusal.Message(), githubToken) || strings.Contains(refusal.Message(), string(token.Value)) {
				t.Errorf("Message() = %q, which holds what it found", refusal.Message())
			}
		})
	}
}

func TestGuardReadsOnlyPublicRepositories(t *testing.T) {
	t.Parallel()
	for _, visibility := range []repos.Visibility{repos.VisibilityPrivate, repos.VisibilityInternal} {
		t.Run(string(visibility), func(t *testing.T) {
			t.Parallel()
			walks := 0
			repo := repos.Repository{ID: uuid.New(), OrgID: uuid.New(), Visibility: visibility}
			push := publication.Push{Repository: repo, Updates: []git.RefUpdate{{Name: "refs/heads/" + githubToken, Old: git.ZeroSHA, New: c1}},
				Added: added{objects: []publication.Object{file(c1, ".env", githubToken)}, walks: &walks}}
			refusal, err := publication.NewGuard(values{err: errors.New("opened")}).Scan(t.Context(), push)
			if err != nil || refusal.Refused() || walks != 0 {
				t.Errorf("Scan() = %+v, %v after %d walks, want an acceptance unread", refusal, err, walks)
			}
		})
	}
}

func TestGuardCountsWhatItDoesNotName(t *testing.T) {
	t.Parallel()
	objects := make([]publication.Object, 0, publication.MaxFindings+1)
	for i := range publication.MaxFindings + 1 {
		objects = append(objects, file(c1, fmt.Sprintf("f%04d", i), githubToken))
	}
	for _, tc := range []struct {
		name          string
		count         int
		wantCount     string
		wantMore      string
		wantTruncated bool
	}{
		{name: "more than it names", count: 25, wantCount: "25 secrets", wantMore: "and 5 more"},
		{name: "more than it keeps", count: publication.MaxFindings + 1, wantCount: "more than 1000 secrets", wantMore: "and more than 980 more",
			wantTruncated: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := repos.Repository{ID: uuid.New(), OrgID: uuid.New(), Visibility: repos.VisibilityPublic}
			refusal, err := publication.NewGuard(values{}).Scan(t.Context(), publication.Push{Repository: repo, Added: added{objects: objects[:tc.count]}})
			if err != nil || refusal.Truncated != tc.wantTruncated {
				t.Fatalf("Scan() = truncated %t, %v, want truncated %t", refusal.Truncated, err, tc.wantTruncated)
			}
			lines := strings.Split(refusal.Message(), "\n")
			if len(lines) != 23 || !strings.HasSuffix(lines[0], tc.wantCount+":") || lines[21] != "  "+tc.wantMore {
				t.Errorf("Message() =\n%s\nwant 20 findings named, then %q, counting %q", refusal.Message(), tc.wantMore, tc.wantCount)
			}
			restoring := refusal.Restoring()
			if !strings.Contains(restoring, " "+tc.wantCount+" in a public repository: ") || !strings.HasSuffix(restoring, "; "+tc.wantMore+". It stays archived.") ||
				strings.Count(restoring, "github-token in") != 20 {
				t.Errorf("Restoring() = %q, want 20 findings named, then %q, counting %q", restoring, tc.wantMore, tc.wantCount)
			}
		})
	}
}

func TestGuardRestoring(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		refusal publication.Refusal
		want    string
	}{
		{name: "a finding", refusal: publication.Refusal{Findings: []publication.Finding{{Kind: publication.KindPattern, Rule: "github-token",
			Object: publication.ObjectFile, Path: ".env", Line: 2, CommitSHA: c1}}},
			want: "Restoring the branch would publish what looks like a secret in a public repository: github-token in .env, line 2, of commit " +
				c1[:12] + ". It stays archived."},
		{name: "a reason", refusal: publication.Refusal{Reason: "Cobranch can't scan commit 111111111111, which is larger than the 16 MiB it reads whole.",
			Remedy: "Take it out of the push, then push again."},
			want: "Restoring the branch would publish what Cobranch can't scan in a public repository. Cobranch can't scan commit 111111111111, " +
				"which is larger than the 16 MiB it reads whole. It stays archived."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.refusal.Restoring(); got != tc.want {
				t.Errorf("Restoring() = %q, want %q", got, tc.want)
			}
		})
	}
}
