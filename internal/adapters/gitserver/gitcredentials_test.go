package gitserver_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres"
	"cobranch.dev/internal/services/auth"
)

// gitCredential makes a Git credential of access for repoID through the personal token parent, as the REST API would
// for a request that came with it, and returns its secret.
func (s *stack) gitCredential(parent string, repoID uuid.UUID, access auth.GitAccess) string {
	s.t.Helper()
	service := auth.NewService(postgres.NewAuthStore(s.pool), nil, auth.Settings{})
	a, err := service.Authenticate(context.Background(), parent)
	if err != nil {
		s.t.Fatal(err)
	}
	orgID := query[uuid.UUID](s.t, s.pool, "SELECT org_id FROM repositories WHERE id = $1", repoID)
	_, secret, err := service.IssueGitCredential(auth.WithToken(context.Background(), parent), a, orgID, repoID, access)
	if err != nil {
		s.t.Fatal(err)
	}
	return secret
}

// TestGitCredentials clones and pushes with Git credentials, each held to its repository and its access, and to the
// credential that made it.
func TestGitCredentials(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	parent := s.token(olivia)
	writer, reader := s.gitCredential(parent, website, auth.GitWrite), s.gitCredential(parent, website, auth.GitRead)

	dir := clone(t, s.url(s.base, writer, "acme/website.git"))
	commit(t, dir, "README.md", "# Website\n")
	mustGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/main")
	if got := strings.TrimSpace(mustGit(t, clone(t, s.url(s.base, reader, "acme/website.git")), "log", "-1", "--format=%s")); got != "Add README.md" {
		t.Errorf("a clone with the read credential is at %q, want the pushed commit", got)
	}
	if out, err := gitCmd(t, dir, "push", "-q", s.url(s.base, reader, "acme/website.git"), "HEAD:refs/heads/other"); err == nil {
		t.Errorf("a push with the read credential went through: %s", out)
	}

	tests := []struct {
		name, secret, path string
		want               int
	}{
		{name: "its repository, to write", secret: writer, path: "acme/website.git/info/refs?service=git-receive-pack", want: http.StatusOK},
		{name: "its repository, to read", secret: reader, path: "acme/website.git/info/refs?service=git-receive-pack", want: http.StatusForbidden},
		{name: "another repository its maker reads", secret: writer, path: "acme/handbook.git/info/refs?service=git-upload-pack", want: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := status(t, s, tt.secret, tt.path); got != tt.want {
				t.Errorf("status = %d, want %d", got, tt.want)
			}
		})
	}
	if got := status(t, s, parent, "acme/handbook.git/info/refs?service=git-upload-pack"); got != http.StatusOK {
		t.Errorf("the personal token reads handbook with status %d, want 200", got)
	}
}

// TestGitCredentialsEnd stops a Git credential once it expires, and once the credential that made it is revoked.
func TestGitCredentialsEnd(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	tests := []struct {
		name string
		end  func(t *testing.T, parent string)
	}{
		{name: "an hour on", end: func(t *testing.T, _ string) {
			if _, err := s.pool.Exec(context.Background(), "UPDATE git_credentials SET created_at = created_at - interval '2 hours', "+
				"expires_at = now() - interval '1 second'"); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "once its personal token was revoked", end: func(t *testing.T, parent string) {
			if _, err := s.pool.Exec(context.Background(), "UPDATE credentials SET revoked_at = $1 WHERE token_hash = $2", time.Now(), auth.Hash(parent)); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent := s.token(olivia)
			secret := s.gitCredential(parent, website, auth.GitRead)
			if got := status(t, s, secret, "acme/website.git/info/refs?service=git-upload-pack"); got != http.StatusOK {
				t.Fatalf("status = %d before it ended, want 200", got)
			}
			tt.end(t, parent)
			if got := status(t, s, secret, "acme/website.git/info/refs?service=git-upload-pack"); got != http.StatusUnauthorized {
				t.Errorf("status = %d once it ended, want 401", got)
			}
		})
	}
}

// status is the status the stack's Git server answers a GET of path with, with secret as the Basic password.
func status(t *testing.T, s *stack, secret, path string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, s.base+"/"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("olivia", secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}
