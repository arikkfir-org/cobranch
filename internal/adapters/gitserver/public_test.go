package gitserver_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/gitinternal"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
)

// The seeds' Acme, and Nia, who belongs to no organization.
var (
	acme = uuid.MustParse("00000000-0000-7000-8000-00000000d101")
	nia  = uuid.MustParse("00000000-0000-7000-8000-00000000d004")
)

// publicSite is a stack where the installation allows public access, Acme is public and so is its website, whose
// handbook stays private. Website's main holds two commits, first and head, with readme, a file of first's, and a
// branch pushed and deleted since left gone, a commit no ref reaches, and its file draft.
type publicSite struct {
	*stack
	first, head, gone string
	readme, draft     string
}

// newPublicSite pushes website's history as Olivia, then makes Acme and website public.
func newPublicSite(t *testing.T) *publicSite {
	t.Helper()
	s := &publicSite{stack: newStack(t)}
	dir := clone(t, s.websiteURL(s.base, olivia))
	s.first = commit(t, dir, "README.md", "# Website\n")
	s.head = commit(t, dir, "index.html", "<h1>Acme</h1>\n")
	mustGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/main")
	s.readme = strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD:README.md"))
	s.gone = commit(t, dir, "draft.md", "# A draft nobody publishes\n")
	s.draft = strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD:draft.md"))
	mustGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/draft")
	mustGit(t, dir, "push", "-q", "origin", "--delete", "draft")
	for _, statement := range []string{
		"UPDATE installation_settings SET public_access = 'allowed'",
		fmt.Sprintf("INSERT INTO grants (principal_id, role_id, scope, scope_id, source) VALUES ('%s', '%s', 'organization', '%s', 'grant'), ('%s', '%s', 'repository', '%s', 'grant')",
			auth.AnonymousID, auth.RoleVisitor, acme, auth.AnonymousID, auth.RolePublicReader, website),
	} {
		if _, err := s.pool.Exec(context.Background(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	return s
}

// TestPublicRepositoryOverHTTPS clones and fetches Acme's public website over HTTPS with no credential and with Nia's,
// who belongs nowhere: both read what main reaches, by SHA too, and neither the commit only a deleted branch reached,
// in protocol v2 either: anyone is asked for a credential, Nia is refused. Olivia, its maintainer, still fetches it,
// with her credential in the URL or from a helper, which Git asks only once refused as nobody. Neither visitor pushes;
// Acme's private handbook asks for a credential with none, as a repository that isn't there does, and isn't there for
// Nia.
func TestPublicRepositoryOverHTTPS(t *testing.T) {
	t.Parallel()
	s := newPublicSite(t)
	anyone, outsider, maintainer := s.url(s.base, "", "acme/website.git"), s.url(s.base, s.token(nia), "acme/website.git"), s.websiteURL(s.base, olivia)
	helper := "credential.helper=!f() { echo username=git; echo password=" + s.token(olivia) + "; }; f"
	tests := []struct {
		name, url string
		args      []string
		wantErr   string
	}{
		{name: "anyone fetches main", url: anyone, args: []string{"fetch", "-q", anyone, "main"}},
		{name: "anyone fetches a commit main reaches by its SHA", url: anyone, args: []string{"fetch", "-q", anyone, s.first}},
		{name: "anyone fetches a commit no ref reaches", url: anyone, args: []string{"fetch", "-q", anyone, s.gone}, wantErr: "could not read Username"},
		{name: "anyone asks for it in protocol v2", url: anyone, args: []string{"-c", "protocol.version=2", "fetch", "-q", anyone, s.gone},
			wantErr: "could not read Username"},
		{name: "anyone pushes", url: anyone, args: []string{"push", "-q", anyone, "HEAD:refs/heads/main"}, wantErr: "could not read Username"},
		{name: "an outsider fetches main", url: outsider, args: []string{"fetch", "-q", outsider, "main"}},
		{name: "an outsider fetches a commit no ref reaches", url: outsider, args: []string{"fetch", "-q", outsider, s.gone}, wantErr: "not our ref"},
		{name: "an outsider pushes", url: outsider, args: []string{"push", "-q", outsider, "HEAD:refs/heads/main"}, wantErr: "403"},
		{name: "its maintainer fetches a commit no ref reaches", url: maintainer, args: []string{"fetch", "-q", maintainer, s.gone}},
		{name: "its maintainer's helper fetches it", url: anyone, args: []string{"-c", helper, "fetch", "-q", anyone, s.gone}},
		{name: "anyone clones a private repository", url: s.url(s.base, "", "acme/handbook.git"), wantErr: "could not read Username"},
		{name: "anyone clones a repository that isn't there", url: s.url(s.base, "", "acme/nothing.git"), wantErr: "could not read Username"},
		{name: "an outsider clones a private repository", url: s.url(s.base, s.token(nia), "acme/handbook.git"), wantErr: "not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent := t.TempDir()
			out, err := gitCmd(t, parent, "clone", "-q", tt.url, "repo")
			if err == nil && len(tt.args) > 0 {
				dir := filepath.Join(parent, "repo")
				commit(t, dir, "visit.md", "# A visit\n")
				out, err = gitCmd(t, dir, tt.args...)
			}
			checkGit(t, out, err, tt.wantErr)
		})
	}
}

// checkGit checks that git failed saying wantErr, or that it succeeded when wantErr is empty.
func checkGit(t *testing.T, out string, err error, wantErr string) {
	t.Helper()
	switch {
	case wantErr == "" && err != nil:
		t.Errorf("git: %v\n%s", err, out)
	case wantErr != "" && (err == nil || !strings.Contains(out, wantErr)):
		t.Errorf("git = %v\n%s\nwant it to fail with %q", err, out, wantErr)
	}
}

// answerCase is a request to a public site's Git server, and its answer.
type answerCase struct {
	name, method, path, secret, body, forbid string
	wantStatus                               int
	wantBody                                 string // a prefix of the body, or "!" and what it never holds
}

// TestPublicRepositoryAnswers holds the Git server's answers to requests with no credential: a public repository's
// fetch speaks protocol v0, whatever the client asks for, and a request for its pack in protocol v2 gets none; a
// push, the dumb protocol, a private repository and one that isn't there ask for a credential, and so does the public
// repository once the installation forbids public access.
func TestPublicRepositoryAnswers(t *testing.T) {
	t.Parallel()
	s := newPublicSite(t)
	v2Fetch := pktLine("command=fetch\n") + "0001" + pktLine("want "+s.gone+"\n") + pktLine("done\n") + "0000"
	s.checkAnswers(t, []answerCase{
		{name: "the advertisement", method: http.MethodGet, path: "acme/website.git/info/refs?service=git-upload-pack", wantStatus: http.StatusOK,
			wantBody: "001e# service=git-upload-pack\n"},
		{name: "a pack in protocol v2", method: http.MethodPost, path: "acme/website.git/git-upload-pack", body: v2Fetch, wantStatus: http.StatusOK,
			wantBody: "!packfile"},
		{name: "its maintainer's pack in protocol v2", method: http.MethodPost, path: "acme/website.git/git-upload-pack", secret: s.token(olivia), body: v2Fetch,
			wantStatus: http.StatusOK, wantBody: "000dpackfile\n"},
		{name: "a push", method: http.MethodGet, path: "acme/website.git/info/refs?service=git-receive-pack", wantStatus: http.StatusUnauthorized},
		{name: "a pushed pack", method: http.MethodPost, path: "acme/website.git/git-receive-pack", wantStatus: http.StatusUnauthorized},
		{name: "the dumb protocol", method: http.MethodGet, path: "acme/website.git/info/refs", wantStatus: http.StatusUnauthorized},
		{name: "a private repository", method: http.MethodGet, path: "acme/handbook.git/info/refs?service=git-upload-pack", wantStatus: http.StatusUnauthorized},
		{name: "another organization's", method: http.MethodGet, path: "globex/ledger.git/info/refs?service=git-upload-pack", wantStatus: http.StatusUnauthorized},
		{name: "a repository that isn't there", method: http.MethodGet, path: "acme/nothing.git/info/refs?service=git-upload-pack", wantStatus: http.StatusUnauthorized},
		{name: "public access forbidden", method: http.MethodGet, path: "acme/website.git/info/refs?service=git-upload-pack",
			forbid: "UPDATE installation_settings SET public_access = 'forbidden'", wantStatus: http.StatusUnauthorized},
	})
}

// TestPublicRepositoryWants holds the Git server's answers to a visitor's wants: a commit a ref names, with its pack;
// one no ref reaches, a blob no ref reaches and a blob that a ref reaches but no ref names ask anyone for a
// credential, and refuse Nia, who belongs nowhere, as Git does; packet lines that aren't are a bad request.
func TestPublicRepositoryWants(t *testing.T) {
	t.Parallel()
	s := newPublicSite(t)
	const fetch = "acme/website.git/git-upload-pack"
	wants := func(name string) string { return pktLine("want "+name+"\n") + "0000" + pktLine("done\n") }
	refused := func(name string) string { return pktLine("ERR upload-pack: not our ref " + name + "\n") }
	outsider := s.token(nia)
	s.checkAnswers(t, []answerCase{
		{name: "main's head", method: http.MethodPost, path: fetch, body: wants(s.head), wantStatus: http.StatusOK, wantBody: "0008NAK\nPACK"},
		{name: "a commit main reaches", method: http.MethodPost, path: fetch, body: wants(s.first), wantStatus: http.StatusOK, wantBody: "0008NAK\nPACK"},
		{name: "a commit no ref reaches", method: http.MethodPost, path: fetch, body: wants(s.gone), wantStatus: http.StatusUnauthorized},
		{name: "a blob no ref reaches", method: http.MethodPost, path: fetch, body: wants(s.draft), wantStatus: http.StatusUnauthorized},
		{name: "a blob no ref names", method: http.MethodPost, path: fetch, body: wants(s.readme), wantStatus: http.StatusUnauthorized},
		{name: "an outsider's commit no ref reaches", method: http.MethodPost, path: fetch, secret: outsider, body: wants(s.gone),
			wantStatus: http.StatusOK, wantBody: refused(s.gone)},
		{name: "an outsider's blob no ref reaches", method: http.MethodPost, path: fetch, secret: outsider, body: wants(s.draft),
			wantStatus: http.StatusOK, wantBody: refused(s.draft)},
		{name: "its maintainer's blob no ref reaches, in protocol v2", method: http.MethodPost, path: fetch, secret: s.token(olivia),
			body:       pktLine("command=fetch\n") + "0001" + pktLine("want "+s.draft+"\n") + pktLine("done\n") + "0000",
			wantStatus: http.StatusOK, wantBody: "000dpackfile\n"},
		{name: "a want that names no object", method: http.MethodPost, path: fetch, secret: outsider, body: wants("main"),
			wantStatus: http.StatusOK, wantBody: refused("main")},
		{name: "packet lines that aren't", method: http.MethodPost, path: fetch, body: "want " + s.head, wantStatus: http.StatusBadRequest},
	})
}

// checkAnswers sends each case's request to the site's Git server, after its forbid statement, and checks its answer.
func (s *publicSite) checkAnswers(t *testing.T, tests []answerCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.forbid != "" {
				if _, err := s.pool.Exec(context.Background(), tt.forbid); err != nil {
					t.Fatal(err)
				}
			}
			status, header, body := s.request(t, tt.method, tt.path, tt.secret, tt.body)
			if status != tt.wantStatus {
				t.Errorf("status = %d, want %d\n%s", status, tt.wantStatus, body)
			}
			if status == http.StatusUnauthorized && !strings.HasPrefix(header.Get("WWW-Authenticate"), "Basic ") {
				t.Errorf("WWW-Authenticate = %q, want a Basic challenge", header.Get("WWW-Authenticate"))
			}
			checkBody(t, body, tt.wantBody)
		})
	}
}

// checkBody checks that body starts with want, or, when want is "!" and what it never holds, that it doesn't hold it.
func checkBody(t *testing.T, body, want string) {
	t.Helper()
	if never, ok := strings.CutPrefix(want, "!"); ok && strings.Contains(body, never) || !ok && !strings.HasPrefix(body, want) {
		t.Errorf("the body is %q, want %q", body, want)
	}
}

// request sends a request for path to the stack's Git server, as Git sends a fetch's, with secret as the password
// unless it is empty, and returns the answer's status, header and body.
func (s *publicSite) request(t *testing.T, method, path, secret, body string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequest(method, s.base+"/"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Git-Protocol", "version=2")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-"+path[strings.LastIndex(path, "/")+1:]+"-request")
	}
	if secret != "" {
		req.SetBasicAuth("anyone", secret)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, string(got)
}

// pktLine frames s as one of Git's packet lines.
func pktLine(s string) string {
	return fmt.Sprintf("%04x%s", len(s)+4, s)
}

// TestPublicRepositoryOverSSH clones Acme's public website over SSH with the key of Nia, who belongs nowhere: she reads
// what main reaches and not the commit only a deleted branch reached, whatever protocol her client asks for, pushes
// nothing, and finds no private handbook.
func TestPublicRepositoryOverSSH(t *testing.T) {
	t.Parallel()
	s := newPublicSite(t)
	base, hostKey := s.serveSSH(t.TempDir())
	outsider := s.sshClient(nia, hostKey)
	tests := []struct {
		name, path string
		args       []string
		wantErr    string
	}{
		{name: "an outsider clones", path: "/acme/website.git"},
		{name: "an outsider fetches a commit main reaches by its SHA", path: "/acme/website.git", args: []string{"fetch", "-q", "origin", s.first}},
		{name: "an outsider fetches a commit no ref reaches", path: "/acme/website.git", args: []string{"fetch", "-q", "origin", s.gone}, wantErr: "not our ref"},
		{name: "an outsider pushes", path: "/acme/website.git", args: []string{"push", "-q", "origin", "HEAD:refs/heads/main"},
			wantErr: "You may read this repository, but not push to it"},
		{name: "an outsider clones a private repository", path: "/acme/handbook.git", wantErr: "Repository not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, out, err := sshClone(t, outsider, base+tt.path)
			if err == nil && tt.args == nil {
				if got := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD")); got != s.head {
					t.Errorf("the clone is at %s, want %s", got, s.head)
				}
			}
			if err == nil && tt.args != nil {
				commit(t, dir, "visit.md", "# A visit\n")
				out, err = sshGit(t, outsider, dir, tt.args...)
			}
			checkGit(t, out, err, tt.wantErr)
		})
	}
}

// TestPublicRepositoryReads holds the internal call's reads of Acme's public website for visitors: anyone and Nia, who
// belongs nowhere, read main and a commit it reaches, and not the commit only a deleted branch reached, at a diff's
// head or its base either, which they find no ref of; Olivia, its maintainer, still reads it.
func TestPublicRepositoryReads(t *testing.T) {
	t.Parallel()
	s := newPublicSite(t)
	internal := httptest.NewServer(s.server(t.TempDir()).InternalHandler())
	t.Cleanup(internal.Close)
	outsider, maintainer := s.token(nia), s.token(olivia)
	tests := []struct {
		name, secret, read string
		want               int
	}{
		{name: "anyone reads main", read: "/tree?ref=main", want: http.StatusOK},
		{name: "anyone reads a commit main reaches", read: "/tree?ref=" + s.first, want: http.StatusOK},
		{name: "anyone reads a commit no ref reaches", read: "/tree?ref=" + s.gone, want: http.StatusNotFound},
		{name: "anyone reads its file", read: "/blob?ref=" + s.gone + "&path=draft.md", want: http.StatusNotFound},
		{name: "anyone reads a diff from a commit main reaches", read: "/diff?ref=main&base=" + s.first, want: http.StatusOK},
		{name: "anyone reads a diff from a commit no ref reaches", read: "/diff?ref=main&base=" + s.gone, want: http.StatusNotFound},
		{name: "an outsider reads a commit no ref reaches", secret: outsider, read: "/log?ref=" + s.gone, want: http.StatusNotFound},
		{name: "its maintainer reads it", secret: maintainer, read: "/tree?ref=" + s.gone, want: http.StatusOK},
		{name: "its maintainer reads a diff from it", secret: maintainer, read: "/diff?ref=main&base=" + s.gone, want: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, internal.URL+gitinternal.ReposPath+website.String()+tt.read, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tt.secret != "" {
				req.Header.Set("Authorization", "Bearer "+tt.secret)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tt.want || tt.want == http.StatusNotFound && !strings.Contains(string(body), `"ref.not_found"`) {
				t.Errorf("the answer is %d %s, want %d, and a ref that isn't there for a 404", resp.StatusCode, body, tt.want)
			}
		})
	}
}

// TestPreviewReads holds the internal call's reads of Acme's website, private in public Acme, to what a preview asks:
// Olivia, who may make it public, previewing it reads what a visitor will once it is, main and the commits it reaches
// but not the commit no ref reaches, which she reads as herself; nobody previews without a token, nor someone who may
// not make it public or can't see it, nor under a scope that isn't the repository's; an organization's preview reads
// none of its private repositories; and a write refuses a preview.
func TestPreviewReads(t *testing.T) {
	t.Parallel()
	s := newPublicSite(t)
	statement := fmt.Sprintf("DELETE FROM grants WHERE principal_id = '%s' AND scope_id = '%s'", auth.AnonymousID, website)
	if _, err := s.pool.Exec(context.Background(), statement); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
	internal := httptest.NewServer(s.server(t.TempDir()).InternalHandler())
	t.Cleanup(internal.Close)
	globex := uuid.MustParse("00000000-0000-7000-8000-00000000d102")
	manager, reader := s.token(olivia, "org.read", "org.manage", "repo.read", "repo.manage"), s.token(olivia, "repo.read")
	ofWebsite := gitinternal.PreviewValue(auth.Preview{OrgID: acme, RepoID: website})
	tests := []struct {
		name, method, secret, preview, read string
		want                                int
		wantCode                            string
	}{
		{name: "a preview reads main", secret: manager, preview: ofWebsite, read: "/tree?ref=main", want: http.StatusOK},
		{name: "a preview reads a commit main reaches", secret: manager, preview: ofWebsite, read: "/tree?ref=" + s.first, want: http.StatusOK},
		{name: "a preview reads no commit no ref reaches", secret: manager, preview: ofWebsite, read: "/tree?ref=" + s.gone,
			want: http.StatusNotFound, wantCode: "ref.not_found"},
		{name: "nor its file", secret: manager, preview: ofWebsite, read: "/blob?ref=" + s.gone + "&path=draft.md", want: http.StatusNotFound,
			wantCode: "ref.not_found"},
		{name: "nor a diff from it", secret: manager, preview: ofWebsite, read: "/diff?ref=main&base=" + s.gone, want: http.StatusNotFound,
			wantCode: "ref.not_found"},
		{name: "she reads it as herself", secret: manager, read: "/tree?ref=" + s.gone, want: http.StatusOK},
		{name: "a preview without a token", preview: ofWebsite, read: "/tree?ref=main", want: http.StatusUnauthorized},
		{name: "a preview by someone who may not make it public", secret: reader, preview: ofWebsite, read: "/tree?ref=main",
			want: http.StatusForbidden},
		{name: "a preview by someone who can't see it", secret: s.token(nia, "repo.read", "repo.manage"), preview: ofWebsite, read: "/tree?ref=main",
			want: http.StatusNotFound, wantCode: "repo.not_found"},
		{name: "a preview under another organization", secret: manager, preview: gitinternal.PreviewValue(auth.Preview{OrgID: globex, RepoID: website}),
			read: "/tree?ref=main", want: http.StatusForbidden},
		{name: "a preview that names no scope", secret: manager, preview: "acme/website", read: "/tree?ref=main", want: http.StatusBadRequest},
		{name: "an organization's preview by someone who can't see it", secret: s.token(nia, "org.read", "org.manage"),
			preview: gitinternal.PreviewValue(auth.Preview{OrgID: acme}), read: "/tree?ref=main", want: http.StatusNotFound, wantCode: "repo.not_found"},
		{name: "an organization's preview reads none of its private repositories", secret: manager,
			preview: gitinternal.PreviewValue(auth.Preview{OrgID: acme}), read: "/tree?ref=main", want: http.StatusNotFound, wantCode: "repo.not_found"},
		{name: "a write refuses a preview", method: http.MethodPost, secret: manager, preview: ofWebsite, read: "/delete", want: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body := internalRead(t, tt.method, internal.URL+gitinternal.ReposPath+website.String()+tt.read, tt.secret, tt.preview)
			if status != tt.want || !strings.Contains(body, `"`+tt.wantCode+`"`) && tt.wantCode != "" {
				t.Errorf("the answer is %d %s, want %d %s", status, body, tt.want, tt.wantCode)
			}
		})
	}
	t.Run("the client asks for its request's preview", func(t *testing.T) {
		checkPreviewClient(t, internal.URL, manager, s.gone)
	})
}

// internalRead sends an internal call to address with method (GET when empty), with secret as the bearer token and
// preview as gitinternal.PreviewHeader where they aren't empty, and returns its status and body.
func internalRead(t *testing.T, method, address, secret, preview string) (int, string) {
	t.Helper()
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(t.Context(), method, address, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	if preview != "" {
		req.Header.Set(gitinternal.PreviewHeader, preview)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

// checkPreviewClient checks that gitinternal's client, at address with secret as its viewer's token, sends the
// preview its request reads as: previewing Acme's website, it reads main but not gone, a commit no ref reaches, which
// it reads as herself.
func checkPreviewClient(t *testing.T, address, secret, gone string) {
	t.Helper()
	base, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	client, asHerself := gitinternal.NewClient(base), auth.WithToken(t.Context(), secret)
	previewing := auth.Previewing(asHerself, auth.Preview{OrgID: acme, RepoID: website})
	if _, err := client.Tree(previewing, website, "main", ""); err != nil {
		t.Errorf("a preview's main: %v", err)
	}
	if _, err := client.Tree(previewing, website, gone, ""); !errors.Is(err, code.ErrRefNotFound) {
		t.Errorf("a preview's commit no ref reaches: %v, want %v", err, code.ErrRefNotFound)
	}
	if _, err := client.Tree(asHerself, website, gone, ""); err != nil {
		t.Errorf("her own read of the commit no ref reaches: %v", err)
	}
}
