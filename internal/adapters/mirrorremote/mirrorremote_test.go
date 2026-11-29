package mirrorremote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"

	"cobranch.dev/internal/adapters/egress"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/mirrors"
)

// TestMain runs the tests, or, started as an SSH client's ProxyCommand (-tunnel <proxy> <host> <port>), the tunnel
// the cobranch binary runs for the mirror worker.
func TestMain(m *testing.M) {
	if len(os.Args) == 5 && os.Args[1] == "-tunnel" {
		if err := egress.Tunnel(context.Background(), os.Args[2], net.JoinHostPort(os.Args[3], os.Args[4]), os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

var errRefused = errors.New("refused")

// sourceRepo is the repository the tests mirror: a bare one the git CLI wrote, served as every snapshot's workspace.
type sourceRepo struct {
	t   *testing.T
	dir string
}

func (s sourceRepo) Open(context.Context, uuid.UUID, git.Snapshot) (string, func(), error) {
	return s.dir, func() {}, nil
}

func (s sourceRepo) Dir() string { return s.t.TempDir() }

// git runs the git CLI in the source repository and returns what it printed.
func (s sourceRepo) git(args ...string) string {
	s.t.Helper()
	return runGit(s.t, s.dir, args...)
}

// runGit runs the git CLI on the bare repository at dir, as a committer of its own, and returns what it printed.
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"--git-dir=" + dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=Olivia", "GIT_AUTHOR_EMAIL=olivia@example.com",
		"GIT_COMMITTER_NAME=Olivia", "GIT_COMMITTER_EMAIL=olivia@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newBare makes an empty bare repository that takes pushes over HTTP.
func newBare(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo.git")
	runGit(t, dir, "init", "-q", "--bare", "--initial-branch=main", dir)
	runGit(t, dir, "config", "http.receivepack", "true")
	return dir
}

// newSource makes the repository to mirror, with one commit on main and tag v1 on it.
func newSource(t *testing.T) sourceRepo {
	t.Helper()
	s := sourceRepo{t: t, dir: newBare(t)}
	s.commit("main", "first")
	s.git("update-ref", "refs/tags/v1", "refs/heads/main")
	return s
}

// commit adds an empty commit to branch, which it creates on main's head when the repository has none.
func (s sourceRepo) commit(branch, message string) {
	s.t.Helper()
	args := []string{"commit-tree", "-m", message, "4b825dc642cb6eb9a060e54bf8d69288fbee4904"}
	if parent, err := exec.CommandContext(s.t.Context(), "git", "--git-dir="+s.dir, "rev-parse", "-q", "--verify", "refs/heads/"+branch).Output(); err == nil {
		args = append(args, "-p", strings.TrimSpace(string(parent)))
	}
	s.git("hash-object", "-t", "tree", "-w", "/dev/null")
	s.git("update-ref", "refs/heads/"+branch, s.git(args...))
}

// refs lists the refs of the bare repository at dir, as a snapshot holds them.
func refs(t *testing.T, dir string) []git.Ref {
	t.Helper()
	var out []git.Ref
	for line := range strings.Lines(runGit(t, dir, "for-each-ref", "--format=%(objectname) %(refname)")) {
		sha, name, _ := strings.Cut(strings.TrimSpace(line), " ")
		out = append(out, git.Ref{Name: name, SHA: sha})
	}
	return out
}

// newProxy serves the proxy of a guard that refuses deny, and returns its address.
func newProxy(t *testing.T, deny ...string) string {
	t.Helper()
	guard := egress.Guard{Refused: errRefused}
	for _, cidr := range deny {
		guard.Deny = append(guard.Deny, netip.MustParsePrefix(cidr))
	}
	srv := httptest.NewServer(guard.Proxy(5 * time.Second))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().String()
}

// newRemotes returns the remotes that push from source through the proxy at proxyAddr.
func newRemotes(source sourceRepo, proxyAddr string) *Remotes {
	return New(Config{Tunnel: []string{os.Args[0], "-tunnel"}, ProxyAddr: proxyAddr, ListTimeout: 30 * time.Second, PushTimeout: 30 * time.Second}, source)
}

// httpsRemote serves the bare repository at dir over HTTPS with git's own backend, to user git with token, and
// returns the target that reaches it.
func httpsRemote(t *testing.T, dir string) mirrors.Target {
	t.Helper()
	backend, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, token, ok := r.BasicAuth(); !ok || user != "git" || token != "token" {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			http.Error(w, "sign in", http.StatusUnauthorized)
			return
		}
		(&cgi.Handler{Path: backend, Args: []string{"http-backend"}, Env: []string{"GIT_PROJECT_ROOT=" + filepath.Dir(dir), "GIT_HTTP_EXPORT_ALL=1",
			"REMOTE_USER=git"}}).ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	return mirrors.Target{URL: srv.URL + "/repo.git", Username: "git", Credential: []byte("token\n"), CACertificate: string(ca)}
}

// assertRefusal fails the test unless err is a remote's refusal that says want and moved as wantMoved.
func assertRefusal(t *testing.T, what string, err error, want string, wantMoved bool) {
	t.Helper()
	var refused *mirrors.RemoteError
	if !errors.As(err, &refused) || !strings.Contains(refused.Message, want) || refused.Moved != wantMoved {
		t.Errorf("%s = %v, want a refusal saying %q, moved %v", what, err, want, wantMoved)
	}
}

// sync lists target, pushes what leaves it equal to source and lists it again: a sync, as the Syncer runs one.
func sync(t *testing.T, r *Remotes, source sourceRepo, target mirrors.Target) ([]mirrors.Command, error) {
	t.Helper()
	listed, err := r.List(t.Context(), target)
	if err != nil {
		return nil, err
	}
	snapshot := git.Snapshot{Refs: refs(t, source.dir)}
	commands := mirrors.Plan(snapshot.Refs, listed, nil)
	if len(commands) == 0 {
		return nil, nil
	}
	remoteRefs := make(map[string]string, len(listed))
	for _, ref := range listed {
		remoteRefs[ref.Name] = ref.SHA
	}
	return commands, r.Push(t.Context(), target, uuid.New(), snapshot, commands, remoteRefs)
}

func TestHTTPS(t *testing.T) {
	t.Parallel()
	source, remoteDir := newSource(t), newBare(t)
	target := httpsRemote(t, remoteDir)
	r := newRemotes(source, newProxy(t))
	if listed, err := r.List(t.Context(), target); err != nil || len(listed) != 0 {
		t.Fatalf("List() of an empty remote = %v, %v", listed, err)
	}
	steps := []struct {
		name         string
		change       func()
		commandCount int
	}{
		{name: "the first sync creates every ref", change: func() {}, commandCount: 2},
		{name: "a sync of nothing new pushes nothing", change: func() {}},
		{name: "a commit, a new branch and a deleted tag", commandCount: 3, change: func() {
			source.commit("main", "second")
			source.commit("feature/login", "third")
			source.git("update-ref", "-d", "refs/tags/v1")
		}},
		{name: "a force-move back", commandCount: 1, change: func() { source.git("update-ref", "refs/heads/feature/login", "refs/heads/main~1") }},
		{name: "what someone wrote to the remote is written over", commandCount: 2, change: func() {
			runGit(t, remoteDir, "update-ref", "refs/heads/main", "refs/heads/feature/login")
			runGit(t, remoteDir, "update-ref", "refs/heads/stray", "refs/heads/feature/login")
		}},
	}
	for _, step := range steps {
		step.change()
		commands, err := sync(t, r, source, target)
		if err != nil || len(commands) != step.commandCount {
			t.Fatalf("%s: synced with %v, %v, want %d commands", step.name, commands, err, step.commandCount)
		}
		if got, want := fmt.Sprint(refs(t, remoteDir)), fmt.Sprint(refs(t, source.dir)); got != want {
			t.Fatalf("%s: the remote holds %s, want %s", step.name, got, want)
		}
	}
}

func TestHTTPSRefusals(t *testing.T) {
	t.Parallel()
	source, remoteDir := newSource(t), newBare(t)
	target := httpsRemote(t, remoteDir)
	r := newRemotes(source, newProxy(t))
	snapshot := git.Snapshot{Refs: refs(t, source.dir)}
	head := snapshot.Refs[0].SHA

	// A ref that isn't where its command found it fails its lease, and the push with it.
	source.commit("main", "second")
	runGit(t, remoteDir, "fetch", "-q", "--no-tags", source.dir, "refs/heads/main:refs/heads/main")
	stale := []mirrors.Command{{Ref: "refs/heads/main", Old: head, New: head}, {Ref: "refs/tags/v1", Old: git.ZeroSHA, New: head}}
	assertRefusal(t, "Push() under a stale lease", r.Push(t.Context(), target, uuid.New(), snapshot, stale, nil), "moved while the mirror synced", true)
	if left := refs(t, remoteDir); len(left) != 1 || left[0].SHA == head {
		t.Errorf("a push that failed a lease left %v", left)
	}

	wrongToken := target
	wrongToken.Credential = []byte("another")
	_, err := r.List(t.Context(), wrongToken)
	assertRefusal(t, "List() with another token", err, "refused the mirror's credential", false)

	untrusted := target
	untrusted.CACertificate = ""
	_, err = r.List(t.Context(), untrusted)
	assertRefusal(t, "List() of a remote whose certificate nothing vouches for", err, "certificate isn't one the mirror trusts", false)

	_, err = newRemotes(source, newProxy(t, "127.0.0.0/8", "::1/128")).List(t.Context(), target)
	assertRefusal(t, "List() of a remote in a refused range", err, "may not connect to the remote's address", false)

	slow := New(Config{ProxyAddr: newProxy(t), ListTimeout: time.Nanosecond}, source)
	_, err = slow.List(t.Context(), target)
	assertRefusal(t, "List() past its timeout", err, "took longer than", false)
}

// sshRemote serves the bare repository at dir over SSH, to whoever holds the key it returns in the target, and returns
// that target, which trusts the server's own host key.
func sshRemote(t *testing.T, dir string) mirrors.Target {
	t.Helper()
	hostSigner, _ := newKey(t)
	clientSigner, clientKey := newKey(t)
	config := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if string(key.Marshal()) != string(clientSigner.PublicKey().Marshal()) {
			return nil, errors.New("another key")
		}
		return &ssh.Permissions{}, nil
	}}
	config.AddHostKey(hostSigner)
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveSSH(conn, config, dir)
		}
	}()
	return mirrors.Target{URL: "ssh://" + ln.Addr().String() + "/repo.git", Username: "mirror", Credential: clientKey,
		SSHHostKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(hostSigner.PublicKey())))}
}

// newKey makes an Ed25519 key, and returns its signer and its private half in OpenSSH's PEM.
func newKey(t *testing.T) (ssh.Signer, []byte) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(private, "")
	if err != nil {
		t.Fatal(err)
	}
	return signer, pem.EncodeToMemory(block)
}

// serveSSH serves one connection: each session's exec of git-upload-pack or git-receive-pack runs on dir.
func serveSSH(conn net.Conn, config *ssh.ServerConfig, dir string) {
	defer func() { _ = conn.Close() }()
	_, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(requests)
	for newChannel := range channels {
		channel, sessionRequests, err := newChannel.Accept()
		if err != nil {
			return
		}
		go func() {
			defer func() { _ = channel.Close() }()
			for req := range sessionRequests {
				if req.Type != "exec" {
					_ = req.Reply(req.Type == "env", nil)
					continue
				}
				_ = req.Reply(true, nil)
				service, _, _ := strings.Cut(string(req.Payload[4:]), " ")
				cmd := exec.Command("git", strings.TrimPrefix(service, "git-"), dir) //nolint:gosec,noctx // the test's own server
				cmd.Stdin, cmd.Stdout, cmd.Stderr = channel, channel, channel.Stderr()
				status := uint32(0)
				if err := cmd.Run(); err != nil {
					status = 1
				}
				_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
				return
			}
		}()
	}
}

func TestSSH(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh client here")
	}
	source, remoteDir := newSource(t), newBare(t)
	target := sshRemote(t, remoteDir)
	r := newRemotes(source, newProxy(t))
	if commands, err := sync(t, r, source, target); err != nil || len(commands) != 2 {
		t.Fatalf("the first sync ran %v, %v, want 2 commands", commands, err)
	}
	if got, want := fmt.Sprint(refs(t, remoteDir)), fmt.Sprint(refs(t, source.dir)); got != want {
		t.Fatalf("the remote holds %s, want %s", got, want)
	}

	_, anotherKey := newKey(t)
	wrongKey := target
	wrongKey.Credential = anotherKey
	_, err := r.List(t.Context(), wrongKey)
	assertRefusal(t, "List() with another key", err, "refused the mirror's credential", false)

	anotherHost, _ := newKey(t)
	wrongHost := target
	wrongHost.SSHHostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(anotherHost.PublicKey())))
	_, err = r.List(t.Context(), wrongHost)
	assertRefusal(t, "List() of a remote with another host key", err, "host key isn't the one the mirror trusts", false)

	_, err = newRemotes(source, newProxy(t, "127.0.0.0/8")).List(t.Context(), target)
	assertRefusal(t, "List() of a remote in a refused range", err, "may not connect to the remote's address", false)
}

// TestTunnel checks the tunnel carries bytes both ways and names what the proxy refuses.
func TestTunnel(t *testing.T) {
	t.Parallel()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.Copy(conn, io.LimitReader(conn, 5))
	}()
	in, out := strings.NewReader("hello"), &strings.Builder{}
	if err := egress.Tunnel(t.Context(), newProxy(t), ln.Addr().String(), in, out); err != nil || out.String() != "hello" {
		t.Errorf("Tunnel() = %v, echoing %q", err, out.String())
	}
	err = egress.Tunnel(t.Context(), newProxy(t, "127.0.0.0/8"), ln.Addr().String(), strings.NewReader(""), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "the proxy refused") {
		t.Errorf("Tunnel() to a refused range = %v, want the proxy's refusal", err)
	}
}
