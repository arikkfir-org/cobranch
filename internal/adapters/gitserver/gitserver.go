// Package gitserver is the Git server: Git's smart HTTP protocol at /<org>/<repo>.git for clone, fetch and push, and
// SSH beside it, over the git CLI. Each request serves a throwaway repository built from one snapshot of the
// repository's refs and packs,
// its packs hard-linked from the pod's cache of the bucket. A push's pre-receive hook calls back into the server that
// started it, which uploads the push's pack, builds its manifest and records the push, in one transaction, before Git
// returns; the push worker does the rest later
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/git-hosting.mdx, "Git over HTTPS").
package gitserver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric"
	"gocloud.dev/blob"

	"cobranch.dev/internal/adapters/githistory"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/repos"
)

// Authenticator resolves a Git credential, a personal token or an API key's secret, or an SSH key, to who it acts as:
// auth.Service. The internal port, which takes the REST and GraphQL servers' callers' tokens, never a Git
// credential, resolves them with Authenticate.
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (auth.Authentication, error)
	AuthenticateGit(ctx context.Context, token string) (auth.Authentication, error)
	AuthenticateSSHKey(ctx context.Context, wire []byte) (auth.Authentication, error)
}

// Organizations decides whether the internal call's viewer may preview an organization as a visitor: orgs.Service.
type Organizations interface {
	Preview(ctx context.Context, v auth.User, orgID uuid.UUID) (auth.Preview, error)
}

// Repositories finds the repository a Git URL names, or the internal call's ID, for a viewer who reads it, tells
// whether the viewer reads it only as anyone may, and decides whether they may preview it as a visitor: repos.Service.
type Repositories interface {
	Locate(ctx context.Context, v auth.User, orgSlug, slug string) (repos.Repository, []string, error)
	ByID(ctx context.Context, v auth.User, repoID uuid.UUID) (repos.Repository, []string, error)
	Visiting(ctx context.Context, v auth.User, repo repos.Repository) (visiting, outsider bool, err error)
	Preview(ctx context.Context, v auth.User, repoID uuid.UUID) (auth.Preview, error)
}

// Snapshots reads what a fetch serves: git.Service.
type Snapshots interface {
	Snapshot(ctx context.Context, repoID uuid.UUID) (git.Snapshot, error)
}

// Recorder records a push before its client returns, and weighs its pack before the server stores it: git.Service.
type Recorder interface {
	Record(ctx context.Context, push git.Push) (git.Answer, error)
	Weigh(ctx context.Context, orgID, repoID uuid.UUID, pack string, size int64) (string, error)
}

// Config is how the Git server runs.
type Config struct {
	// DataDir holds the pack cache, the throwaway repositories and the hook, on one filesystem, so a repository
	// hard-links packs from the cache. The server empties it when it starts, and keeps the directory itself, which may
	// be a volume's mount point.
	DataDir string
	// CacheSize is how many bytes of packs the cache keeps before it evicts the least recently used repositories'.
	CacheSize int64
	// MaxPushSize is the largest pack a push may send, in bytes.
	MaxPushSize int64
	// Hook is the command a push's pre-receive hook runs, such as the cobranch binary and git-hook; it reads the
	// push's refs on its standard input and the variables HookURLEnv and HookTokenEnv name.
	Hook []string
	// MaxArtifactRetention is the longest a job of a pushed /cobranch.yaml may keep an artifact; 0 bounds none.
	MaxArtifactRetention time.Duration
	// Git is the git CLI's path; "git" finds it on the PATH.
	Git string
	// Meter makes the server's metrics; nil takes the process's meter provider.
	Meter metric.MeterProvider
}

// The variables a push's hook reads to call back into its Git server.
const (
	HookURLEnv   = "COBRANCH_HOOK_URL"
	HookTokenEnv = "COBRANCH_HOOK_TOKEN"
)

// The directories under DataDir.
const (
	cacheDir    = "cache"
	incomingDir = ".incoming"
	workDir     = "work"
	hooksDir    = "hooks"
)

// Server serves Git's smart HTTP protocol over Cobranch's repositories.
type Server struct {
	cfg      Config
	auth     Authenticator
	orgs     Organizations
	repos    Repositories
	snaps    Snapshots
	recorder Recorder
	guard    Guard
	history  *githistory.History
	bucket   *blob.Bucket
	cache    *cache
	metrics  *metrics

	hookURL string
	hooks   *http.Server
	mu      sync.Mutex
	pushes  map[string]*pendingPush
}

// New prepares a Git server: it empties cfg.DataDir, writes the hook there, and listens for hooks on a loopback
// port, until Close. guard scans every push to a public repository before recorder records it. ctx carries what its
// log lines name.
func New(ctx context.Context, cfg Config, a Authenticator, o Organizations, r Repositories, s Snapshots, recorder Recorder, guard Guard,
	bucket *blob.Bucket,
) (*Server, error) {
	if cfg.Git == "" {
		cfg.Git = "git"
	}
	if len(cfg.Hook) == 0 {
		return nil, errors.New("the Git server needs a hook command")
	}
	if guard == nil {
		return nil, errors.New("the Git server needs a guard to scan pushes to public repositories")
	}
	srv := &Server{cfg: cfg, auth: a, orgs: o, repos: r, snaps: s, recorder: recorder, guard: guard, history: githistory.New(cfg.Git, nil), bucket: bucket,
		pushes: map[string]*pendingPush{}, cache: newCache(filepath.Join(cfg.DataDir, cacheDir), cfg.CacheSize, bucket)}
	m, err := newMetrics(cfg.Meter, srv.cache)
	if err != nil {
		return nil, err
	}
	srv.metrics, srv.cache.metrics = m, m
	if err := srv.prepare(); err != nil {
		return nil, err
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listening for hooks: %w", err)
	}
	srv.hookURL = "http://" + ln.Addr().String() + hookPath
	srv.hooks = &http.Server{Handler: srv.hookHandler(), ReadHeaderTimeout: 10 * time.Second}
	logCtx := context.WithoutCancel(ctx)
	go func() {
		if err := srv.hooks.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			slog.ErrorContext(logCtx, "Serving hooks failed", "error", err)
		}
	}()
	return srv, nil
}

// prepare empties the data directory, left from a container that restarted, and writes the hook.
func (s *Server) prepare() error {
	if err := emptyDataDir(s.cfg.DataDir, filepath.Join(cacheDir, incomingDir), workDir, hooksDir); err != nil {
		return err
	}
	quoted := make([]string, 0, len(s.cfg.Hook))
	for _, arg := range s.cfg.Hook {
		quoted = append(quoted, "'"+strings.ReplaceAll(arg, "'", `'\''`)+"'")
	}
	script := "#!/bin/sh\nexec " + strings.Join(quoted, " ") + "\n"
	if err := os.WriteFile(filepath.Join(s.cfg.DataDir, hooksDir, "pre-receive"), []byte(script), 0o700); err != nil {
		return fmt.Errorf("writing the hook: %w", err)
	}
	return nil
}

// emptyDataDir empties dataDir, left from a container that restarted, keeping the directory itself, and makes dirs
// under it.
func emptyDataDir(dataDir string, dirs ...string) error {
	dirEntries, err := os.ReadDir(dataDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("reading %s: %w", dataDir, err)
	}
	for _, entry := range dirEntries {
		if err := os.RemoveAll(filepath.Join(dataDir, entry.Name())); err != nil {
			return fmt.Errorf("emptying %s: %w", dataDir, err)
		}
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(filepath.Join(dataDir, dir), 0o700); err != nil {
			return fmt.Errorf("making %s: %w", dir, err)
		}
	}
	return nil
}

// Close stops listening for hooks.
func (s *Server) Close() error {
	if err := s.hooks.Close(); err != nil {
		return fmt.Errorf("closing the hooks' listener: %w", err)
	}
	return nil
}

// The routes of Git's smart HTTP protocol.
const (
	routeInfoRefs    = "GET /{org}/{repo}/info/refs"
	routeUploadPack  = "POST /{org}/{repo}/git-upload-pack"
	routeReceivePack = "POST /{org}/{repo}/git-receive-pack"
)

// errNoCredential is a request that comes with no credential at all, which a public repository's fetch needs none of.
var errNoCredential = fmt.Errorf("%w: no credential", auth.ErrUnauthenticated)

// Handler serves Git's smart HTTP protocol at /<org>/<repo>.git (or without .git): the ref advertisement, a fetch and
// a push.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(routeInfoRefs, s.serve(s.infoRefs))
	mux.HandleFunc(routeUploadPack, s.serve(s.uploadPack))
	mux.HandleFunc(routeReceivePack, s.serve(s.receivePack))
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "Cobranch serves Git's smart HTTP protocol at /<org>/<repo>.git", http.StatusNotFound)
	})
	return mux
}

// request is one request for a repository, by someone who reads it. A visitor reads it only as anyone may, through
// what is public, and fetches only what its refs reach; an outsider, who holds nothing of its own in the
// organization, is a visitor whose work reads as one's down to the database (auth.AsVisitor).
type request struct {
	viewer      auth.Authentication
	repo        repos.Repository
	permissions []string
	visiting    bool
	outsider    bool
}

// readsAs returns ctx for the request's work: a visitor's, for an outsider.
func (req request) readsAs(ctx context.Context) context.Context {
	if req.outsider {
		return auth.AsVisitor(ctx)
	}
	return ctx
}

// serve authenticates the request and finds its repository: 401 with a Basic challenge with a credential that acts as
// nobody, or with none for anything but a public repository's fetch, so Git asks for one and nobody learns what
// exists; 404 for a repository the credential can't read, as for one that isn't there.
func (s *Server) serve(next func(w http.ResponseWriter, r *http.Request, req request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		viewer, err := s.authenticate(r)
		if errors.Is(err, errNoCredential) && fetches(r) {
			viewer, err = auth.Authentication{User: auth.User{Principal: auth.Anonymous}}, nil
		}
		if errors.Is(err, auth.ErrUnauthenticated) {
			challenge(w)
			return
		}
		if err != nil {
			slog.ErrorContext(r.Context(), "Checking a Git client's credential failed", "error", err)
			http.Error(w, "the credential could not be checked", http.StatusInternalServerError)
			return
		}
		ctx := auth.WithViewer(r.Context(), viewer)
		req, err := s.locate(ctx, viewer, r.PathValue("org"), strings.TrimSuffix(r.PathValue("repo"), ".git"))
		switch {
		case errors.Is(err, repos.ErrNotFound) && viewer.User.ID == auth.AnonymousID:
			challenge(w) // a private repository asks for a credential, as one that isn't there does
		case errors.Is(err, repos.ErrNotFound):
			http.Error(w, "Repository not found", http.StatusNotFound)
		case err != nil:
			slog.ErrorContext(ctx, "Finding a repository for Git failed", "error", err)
			http.Error(w, "the repository could not be found", http.StatusInternalServerError)
		default:
			next(w, r.WithContext(req.readsAs(ctx)), req)
		}
	}
}

// fetches reports whether r asks only to fetch, which a public repository serves without a credential: the ref
// advertisement for git-upload-pack, or the negotiation and pack that follow it.
func fetches(r *http.Request) bool {
	switch r.Pattern {
	case routeInfoRefs:
		return r.URL.Query().Get("service") == uploadPack
	case routeUploadPack:
		return true
	}
	return false
}

// challenge answers 401 with a Basic challenge, so Git asks for a credential.
func challenge(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="Cobranch", charset="UTF-8"`)
	http.Error(w, "Cobranch needs a Git credential, a personal token or an API key's secret as the password", http.StatusUnauthorized)
}

// locate finds the repository at orgSlug/slug for viewer, with what viewer holds there and whether it visits it as an
// outsider or not, or repos.ErrNotFound for one viewer doesn't read, and, with a Git credential, for any repository
// but its own, public ones included.
func (s *Server) locate(ctx context.Context, viewer auth.Authentication, orgSlug, slug string) (request, error) {
	repo, permissions, err := s.repos.Locate(ctx, viewer.User, orgSlug, slug)
	if err != nil {
		return request{}, fmt.Errorf("finding the repository: %w", err)
	}
	if viewer.Git.ID != uuid.Nil && repo.ID != viewer.Git.RepoID {
		return request{}, fmt.Errorf("finding the repository: %w: a Git credential of another repository's", repos.ErrNotFound)
	}
	visiting, outsider, err := s.repos.Visiting(ctx, viewer.User, repo)
	if err != nil {
		return request{}, fmt.Errorf("telling whether the viewer visits the repository: %w", err)
	}
	return request{viewer: viewer, repo: repo, permissions: permissions, visiting: visiting, outsider: outsider}, nil
}

// authenticate resolves the request's credential: a token as the Basic password, with any user name, or as a bearer
// token, a Git credential's included; errNoCredential without one. A session's token never works here, so no page can
// push for its visitor.
func (s *Server) authenticate(r *http.Request) (auth.Authentication, error) {
	token := ""
	if _, password, ok := r.BasicAuth(); ok {
		token = password
	} else if scheme, bearer, ok := strings.Cut(r.Header.Get("Authorization"), " "); ok && strings.EqualFold(scheme, "Bearer") {
		token = strings.TrimSpace(bearer)
	}
	if token == "" && r.Header.Get("Authorization") == "" {
		return auth.Authentication{}, errNoCredential
	}
	if token == "" || strings.HasPrefix(token, auth.PrefixSession) {
		return auth.Authentication{}, auth.ErrUnauthenticated
	}
	a, err := s.auth.AuthenticateGit(r.Context(), token)
	if err != nil {
		return auth.Authentication{}, fmt.Errorf("authenticating: %w", err)
	}
	return a, nil
}
