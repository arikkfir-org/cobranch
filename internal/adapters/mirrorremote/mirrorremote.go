// Package mirrorremote reaches mirrors' remotes with the git CLI, for the mirror worker: it lists a remote's refs and
// pushes a repository's objects and ref commands to it, from a throwaway repository built from the bucket's packs
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/remote-mirrors.mdx, "A sync" and "Network
// and safety"). Git is held to what a mirror needs: HTTPS and SSH only, no redirects, no credential helpers, no hooks
// and no configuration but what each call gives it, and every connection it makes goes through a proxy that checks
// the address it dials.
package mirrorremote

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/egress"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/mirrors"
)

// Workspaces builds the throwaway repository a push sends from: gitserver.Workspaces.
type Workspaces interface {
	Open(ctx context.Context, repoID uuid.UUID, snapshot git.Snapshot) (string, func(), error)
	Dir() string
}

// Config is how the remotes are reached.
type Config struct {
	// Git is the git CLI's path; empty finds git on the PATH.
	Git string
	// Tunnel is the command an SSH client runs to connect through the proxy, before the proxy's address and the
	// remote's host and port: the cobranch binary and tunnel.
	Tunnel []string
	// ProxyAddr is the address of the proxy every connection goes through (egress.Guard's Proxy).
	ProxyAddr string
	// ListTimeout and PushTimeout bound a listing and a push.
	ListTimeout, PushTimeout time.Duration
	// SystemCAs is the file of the certificate authorities HTTPS remotes are checked against when a mirror adds its
	// own; empty finds the system's.
	SystemCAs string
}

// Remotes reaches mirrors' remotes: mirrors.Remotes with the git CLI.
type Remotes struct {
	cfg        Config
	workspaces Workspaces
}

// New returns the remotes, pushing from the repositories workspaces builds.
func New(cfg Config, workspaces Workspaces) *Remotes {
	if cfg.Git == "" {
		cfg.Git = "git"
	}
	return &Remotes{cfg: cfg, workspaces: workspaces}
}

var _ mirrors.Remotes = (*Remotes)(nil)

// systemCAs are where the systems Cobranch's image may be built on keep their certificate authorities.
var systemCAs = []string{"/etc/ssl/certs/ca-certificates.crt", "/etc/ssl/cert.pem", "/etc/pki/tls/certs/ca-bundle.crt"}

// session is one call's files and what Git needs to reach a target with them: its arguments before the command and
// its environment.
type session struct {
	dir  string
	url  string
	args []string
	env  []string
}

// open writes what reaching t takes into a directory of its own, which close removes.
func (r *Remotes) open(t mirrors.Target) (*session, error) {
	dir, err := os.MkdirTemp(r.workspaces.Dir(), "remote-")
	if err != nil {
		return nil, fmt.Errorf("making the call's directory: %w", err)
	}
	s := &session{dir: dir, url: t.URL, args: []string{
		"-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "protocol.ssh.allow=always",
		"-c", "http.followRedirects=false", "-c", "credential.helper=", "-c", "core.hooksPath=/dev/null",
		"-c", "http.proxy=http://" + r.cfg.ProxyAddr,
	}, env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0", "LC_ALL=C"}}
	if mirrors.OverSSH(t.URL) {
		err = r.overSSH(s, t)
	} else {
		err = r.overHTTPS(s, t)
	}
	if err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

// close removes the session's files.
func (s *session) close() {
	_ = os.RemoveAll(s.dir) // the pod's end empties the directory anyway
}

// write writes one of the session's files, for its owner alone, and returns its path.
func (s *session) write(name string, content []byte) (string, error) {
	path := filepath.Join(s.dir, name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		return "", fmt.Errorf("writing the call's %s: %w", name, err)
	}
	return path, nil
}

// overHTTPS signs the session in with t's user and token, in a header Git sends the remote alone, and checks the
// remote's certificate against t's own authorities besides the system's.
func (r *Remotes) overHTTPS(s *session, t mirrors.Target) error {
	basic := base64.StdEncoding.EncodeToString([]byte(t.Username + ":" + strings.TrimSpace(string(t.Credential))))
	s.env = append(s.env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.extraHeader", "GIT_CONFIG_VALUE_0=Authorization: Basic "+basic)
	if t.CACertificate == "" {
		return nil
	}
	bundle := []byte(t.CACertificate + "\n")
	for _, file := range append([]string{r.cfg.SystemCAs}, systemCAs...) {
		if system, err := os.ReadFile(file); file != "" && err == nil { //nolint:gosec // the operator's own path, or a system's
			bundle = append(bundle, system...)
			break
		}
	}
	path, err := s.write("ca.pem", bundle)
	if err != nil {
		return err
	}
	s.env = append(s.env, "GIT_SSL_CAINFO="+path)
	return nil
}

// overSSH signs the session in as t's user with its private key, trusting the remote by t's host key alone, through
// the proxy.
func (r *Remotes) overSSH(s *session, t mirrors.Target) error {
	remote, err := url.Parse(t.URL)
	if err != nil {
		return fmt.Errorf("reading the remote: %w", err)
	}
	remote.User = url.User(t.Username)
	s.url = remote.String()
	key, err := s.write("key", append(bytes.TrimSpace(t.Credential), '\n'))
	if err != nil {
		return err
	}
	known := remote.Hostname()
	if port := remote.Port(); port != "" && port != "22" {
		known = "[" + known + "]:" + port
	}
	knownHosts, err := s.write("known_hosts", []byte(known+" "+t.SSHHostKey+"\n"))
	if err != nil {
		return err
	}
	tunnel := make([]string, 0, len(r.cfg.Tunnel)+1)
	for _, arg := range r.cfg.Tunnel {
		tunnel = append(tunnel, shellQuote(arg))
	}
	tunnel = append(tunnel, shellQuote(r.cfg.ProxyAddr))
	ssh := []string{"ssh", "-F", "/dev/null", "-i", shellQuote(key), "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=yes", "-o", "UserKnownHostsFile=" + shellQuote(knownHosts), "-o", "GlobalKnownHostsFile=/dev/null",
		"-o", shellQuote("ProxyCommand=" + strings.Join(tunnel, " ") + " %h %p")}
	s.env = append(s.env, "GIT_SSH_COMMAND="+strings.Join(ssh, " "), "GIT_SSH_VARIANT=ssh")
	return nil
}

// shellQuote quotes s for the shell Git and SSH run their commands with.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// run runs git with the session's configuration and args within timeout, and returns its output, or a
// *mirrors.RemoteError for what the remote, or the way to it, refused.
func (r *Remotes) run(ctx context.Context, s *session, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.cfg.Git, append(s.args, args...)...) //nolint:gosec // the arguments are refs and a validated remote
	cmd.Env = s.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	switch {
	case err == nil:
		return stdout.String(), nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "", &mirrors.RemoteError{Message: fmt.Sprintf("The remote took longer than %s to answer.", timeout)}
	case ctx.Err() != nil:
		return "", fmt.Errorf("running git: %w", ctx.Err())
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return "", fmt.Errorf("running git: %w", err)
	}
	return stdout.String(), refusal(stdout.String(), stderr.String())
}

// notAtomic is the refusal of a remote that can't move refs together.
const notAtomic = "The remote can't move its branches and tags together."

// refusals maps what Git and SSH say when a remote, or the way to it, refuses, to what the mirror's manager reads.
var refusals = []struct{ said, message string }{
	{"does not support --atomic", notAtomic},
	{"from proxy after CONNECT", "Cobranch may not connect to the remote's address: its operator allows private ranges."},
	{"CONNECT tunnel failed, response 403", "Cobranch may not connect to the remote's address: its operator allows private ranges."},
	{"the proxy refused", "Cobranch may not connect to the remote's address: its operator allows private ranges."},
	{"Host key verification failed", "The remote's SSH host key isn't the one the mirror trusts."},
	{"Authentication failed", "The remote refused the mirror's credential."},
	{"Permission denied", "The remote refused the mirror's credential."},
	{"could not read Username", "The remote refused the mirror's credential."},
	{"SSL certificate problem", "The remote's certificate isn't one the mirror trusts."},
	{"certificate verification failed", "The remote's certificate isn't one the mirror trusts."},
	{"server verification failed", "The remote's certificate isn't one the mirror trusts."},
	{"Could not resolve host", "The remote's host has no address."},
	{"not found", "The remote has no such repository, or the mirror's credential may not see it."},
}

// refusal is the *mirrors.RemoteError of a git command that failed, from what it printed.
func refusal(stdout, stderr string) error {
	if strings.Contains(stdout, "(stale info)") || strings.Contains(stderr, "(stale info)") {
		return &mirrors.RemoteError{Message: "The remote's refs moved while the mirror synced.", Moved: true}
	}
	for _, known := range refusals {
		if strings.Contains(stderr, known.said) {
			return &mirrors.RemoteError{Message: known.message}
		}
	}
	said := strings.TrimSpace(stderr)
	if i := strings.LastIndexByte(said, '\n'); i >= 0 {
		said = said[i+1:]
	}
	if len(said) > 300 {
		said = said[:300]
	}
	return &mirrors.RemoteError{Message: "The remote refused the sync: " + said}
}

// List lists every ref the remote holds (mirrors.Remotes).
func (r *Remotes) List(ctx context.Context, t mirrors.Target) ([]git.Ref, error) {
	s, err := r.open(t)
	if err != nil {
		return nil, err
	}
	defer s.close()
	out, err := r.run(ctx, s, r.cfg.ListTimeout, "ls-remote", "--refs", "--", s.url)
	if err != nil {
		return nil, err
	}
	var refs []git.Ref
	for line := range strings.Lines(out) {
		sha, name, found := strings.Cut(strings.TrimSpace(line), "\t")
		if found && strings.HasPrefix(name, "refs/") {
			refs = append(refs, git.Ref{Name: name, SHA: sha})
		}
	}
	return refs, nil
}

// Push runs commands on the remote from the repository's snapshot, each under a lease at the value it found, all or
// none where the remote can, within the limits of the remote's host: refused, naming it, when it would send a file
// larger than the host takes, and sending the history in steps first when it is more than the host takes in one push.
// Both measure what the push sends beyond what the remote holds: remoteRefs, as the commands were planned from it
// (mirrors.Remotes).
func (r *Remotes) Push(ctx context.Context, t mirrors.Target, repoID uuid.UUID, snapshot git.Snapshot, commands []mirrors.Command, remoteRefs map[string]string) error {
	dir, remove, err := r.workspaces.Open(ctx, repoID, snapshot)
	if err != nil {
		return fmt.Errorf("building the repository to push from: %w", err)
	}
	defer remove()
	s, err := r.open(t)
	if err != nil {
		return err
	}
	defer s.close()
	remoteHeld := held(commands, remoteRefs)
	if err := r.largeFile(ctx, s, dir, t.Limits.MaxFileBytes, commands, remoteHeld); err != nil {
		return err
	}
	if commands, err = r.inSteps(ctx, s, dir, t.Limits.MaxPushBytes, commands, remoteHeld); err != nil {
		return err
	}
	args := []string{"--git-dir=" + dir, "push", "--porcelain", "--atomic"}
	refspecs := make([]string, 0, len(commands))
	for _, c := range commands {
		expected := c.Old
		if expected == git.ZeroSHA {
			expected = ""
		}
		args = append(args, "--force-with-lease="+c.Ref+":"+expected)
		if c.New == git.ZeroSHA {
			refspecs = append(refspecs, ":"+c.Ref)
		} else {
			// No + on the refspec: forced, a ref moves whatever its lease says.
			refspecs = append(refspecs, c.New+":"+c.Ref)
		}
	}
	args = append(append(args, "--", s.url), refspecs...)
	_, err = r.run(ctx, s, r.cfg.PushTimeout, args...)
	var refused *mirrors.RemoteError
	if errors.As(err, &refused) && refused.Message == notAtomic {
		// A remote that can't move its refs together moves them one by one; the listing after the push says what it
		// holds.
		_, err = r.run(ctx, s, r.cfg.PushTimeout, append(args[:3:3], args[4:]...)...)
	}
	return err
}

// ErrRefused is a remote at an address the mirror worker may not connect to.
var ErrRefused = errors.New("the remote's address is one Cobranch may not connect to")

// ServeProxy serves, on a loopback port until ctx ends, the proxy every connection to a remote goes through: it
// refuses the ranges of except that aren't in allowed too, checking each address it dials. It returns its address.
func ServeProxy(ctx context.Context, except, allowed []string, dialTimeout time.Duration) (string, error) {
	deny, err := egress.Prefixes(except)
	if err != nil {
		return "", fmt.Errorf("the ranges remotes may not be in: %w", err)
	}
	allow, err := egress.Prefixes(allowed)
	if err != nil {
		return "", fmt.Errorf("the ranges remotes may be in all the same: %w", err)
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("listening for Git's connections: %w", err)
	}
	srv := &http.Server{Handler: egress.Guard{Deny: deny, Allow: allow, Refused: ErrRefused}.Proxy(dialTimeout), ReadHeaderTimeout: 10 * time.Second}
	logCtx := context.WithoutCancel(ctx)
	go func() {
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			slog.ErrorContext(logCtx, "Serving the remotes' proxy failed", "error", err)
		}
	}()
	context.AfterFunc(ctx, func() { _ = srv.Close() }) // the worker stopped; its tunnels end with it
	return ln.Addr().String(), nil
}
