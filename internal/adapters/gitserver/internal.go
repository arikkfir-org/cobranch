package gitserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os/exec"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/adapters/gitinternal"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// The modes Git writes a tree's entries with, beside a file's 100644 and 100755.
const (
	modeTree      = "040000"
	modeSymlink   = "120000"
	modeSubmodule = "160000"
)

// InternalHandler serves the internal call (package gitinternal): the REST and GraphQL servers' reads of a
// repository's trees, files, paths, blame, history and diffs, each from one snapshot, and their merges and branch
// deletions. Its
// callers send on their viewer's token, and it serves only what that viewer may read, merge or delete, as Git's own
// port does, so it holds up whoever calls it. A read may ask for a preview as a visitor (gitinternal.PreviewHeader),
// which it serves as a visitor's once the viewer may preview; a write refuses one.
func (s *Server) InternalHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+gitinternal.ReposPath+"{id}/tree", s.internal("tree", s.readTree))
	mux.HandleFunc("GET "+gitinternal.ReposPath+"{id}/blob", s.internal("blob", s.readBlob))
	mux.HandleFunc("GET "+gitinternal.ReposPath+"{id}/raw", s.internal("raw", s.readRaw))
	mux.HandleFunc("GET "+gitinternal.ReposPath+"{id}/log", s.internal("log", s.readLog))
	mux.HandleFunc("GET "+gitinternal.ReposPath+"{id}/last-commits", s.internal("last-commits", s.readLastCommits))
	mux.HandleFunc("GET "+gitinternal.ReposPath+"{id}/blame", s.internal("blame", s.readBlame))
	mux.HandleFunc("GET "+gitinternal.ReposPath+"{id}/paths", s.internal("paths", s.readPaths))
	mux.HandleFunc("GET "+gitinternal.ReposPath+"{id}/diff", s.internal("diff", s.readDiff))
	mux.HandleFunc("POST "+gitinternal.ReposPath+"{id}/merge", readsOnlyInPreview(s.mergeHandler()))
	mux.HandleFunc("POST "+gitinternal.ReposPath+"{id}/delete", readsOnlyInPreview(s.deleteHandler()))
	mux.HandleFunc("POST "+gitinternal.ReposPath+"{id}/restore", readsOnlyInPreview(s.restoreHandler()))
	return mux
}

// objects is one internal read: the throwaway repository of the snapshot it reads, the commit its ref resolved to,
// the path it asks for, and whether its viewer visits the repository, reading only what its refs reach (resolveFor).
type objects struct {
	dir      string
	commit   string
	path     string
	visiting bool
}

// internal checks the request's viewer, ref and path, and that the viewer reads the repository, builds its
// repository from a snapshot read now and resolves its ref, then serves read with them.
func (s *Server) internal(read string, next func(w http.ResponseWriter, r *http.Request, o objects) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		viewer, ok := s.internalViewer(w, r)
		if !ok {
			return
		}
		id, err := uuid.Parse(r.PathValue("id"))
		ref, path := r.URL.Query().Get("ref"), r.URL.Query().Get("path")
		if err != nil || code.ValidateRef(ref) != nil || code.ValidatePath(path) != nil {
			problem(w, http.StatusBadRequest, gitinternal.Problem{Message: "a repository's ID, and a ref and a path the API takes"})
			return
		}
		ctx, span := tracer.Start(auth.WithViewer(r.Context(), viewer), "gitserver.internal "+read, trace.WithAttributes(
			attribute.String("cobranch.repository.id", id.String()), attribute.String("cobranch.ref", ref), attribute.String("cobranch.path", path)))
		defer span.End()
		ctx, err = s.previewing(ctx, viewer, r.Header.Get(gitinternal.PreviewHeader))
		if err != nil {
			refusePreview(ctx, w, span, read, err)
			return
		}
		ctx, o, err := s.visit(ctx, viewer, id)
		if err != nil {
			answer(ctx, w, span, read, err)
			return
		}
		span.SetAttributes(attribute.Bool("cobranch.git.visiting", o.visiting))
		dir, remove, err := s.snapshotWorkspace(ctx, id, read, false)
		if err != nil {
			answer(ctx, w, span, read, err)
			return
		}
		defer remove()
		o.dir, o.path = dir, path
		if o.commit, err = s.resolveFor(ctx, o, ref); err == nil {
			span.SetAttributes(attribute.String("cobranch.commit", o.commit))
			err = next(w, r.WithContext(ctx), o)
		}
		if err != nil {
			answer(ctx, w, span, read, err)
		}
	}
}

// visit checks that viewer reads the repository, and tells whether it visits it. It returns ctx for the read's work,
// a visitor's for an outsider (request.readsAs).
func (s *Server) visit(ctx context.Context, viewer auth.Authentication, repoID uuid.UUID) (context.Context, objects, error) {
	repo, _, err := s.repos.ByID(ctx, viewer.User, repoID)
	if err != nil {
		return ctx, objects{}, fmt.Errorf("finding the repository: %w", err)
	}
	visiting, outsider, err := s.repos.Visiting(ctx, viewer.User, repo)
	if err != nil {
		return ctx, objects{}, fmt.Errorf("telling whether the viewer visits the repository: %w", err)
	}
	return request{outsider: outsider}.readsAs(ctx), objects{visiting: visiting}, nil
}

// errPreviewUnauthenticated refuses a preview that sends no viewer's token: only who may make a scope public previews
// it.
var errPreviewUnauthenticated = errors.New("a preview takes the token of a viewer who may make its scope public")

// previewing returns ctx for an internal read that asks for a preview as a visitor of the scope value names
// (gitinternal.PreviewHeader), once viewer may preview it, as the organizations' or repositories' Preview decides for
// the API: a visitor's read with the scope read as public (auth.Previewing), which visit then holds to what the
// repository's refs reach, as for any visitor. A read that asks for none comes back as it is.
func (s *Server) previewing(ctx context.Context, viewer auth.Authentication, value string) (context.Context, error) {
	if value == "" {
		return ctx, nil
	}
	asked, err := gitinternal.ParsePreview(value)
	if err != nil {
		return ctx, fmt.Errorf("reading the preview asked for: %w", err)
	}
	if viewer.User.ID == auth.AnonymousID {
		return ctx, errPreviewUnauthenticated
	}
	var p auth.Preview
	if asked.RepoID != uuid.Nil {
		p, err = s.repos.Preview(ctx, viewer.User, asked.RepoID)
	} else {
		p, err = s.orgs.Preview(ctx, viewer.User, asked.OrgID)
	}
	if errors.Is(err, orgs.ErrNotFound) {
		return ctx, fmt.Errorf("previewing %s, which hides its repositories: %w: %w", asked, repos.ErrNotFound, err)
	}
	if err != nil {
		return ctx, fmt.Errorf("previewing %s: %w", asked, err)
	}
	if p != asked {
		return ctx, fmt.Errorf("previewing %s, which is %s: %w", asked, p, auth.ErrForbidden)
	}
	return auth.Previewing(ctx, p), nil
}

// refusePreview answers a read whose preview was refused: 400 for a header that names no scope, 401 without a
// viewer, 403 for a viewer who may not preview it, and as answer does for anything else, such as a scope they can't
// see.
func refusePreview(ctx context.Context, w http.ResponseWriter, span trace.Span, read string, err error) {
	switch {
	case errors.Is(err, gitinternal.ErrPreviewInvalid):
		problem(w, http.StatusBadRequest, gitinternal.Problem{Message: err.Error()})
	case errors.Is(err, errPreviewUnauthenticated):
		problem(w, http.StatusUnauthorized, gitinternal.Problem{Message: err.Error()})
	case errors.Is(err, auth.ErrForbidden):
		problem(w, http.StatusForbidden, gitinternal.Problem{Message: "the viewer may not preview this scope as a visitor"})
	default:
		answer(ctx, w, span, read, err)
	}
}

// readsOnlyInPreview refuses a write that asks for a preview (gitinternal.PreviewHeader) with 403, since a preview
// reads what a visitor may and does nothing else, and lets any other through to next.
func readsOnlyInPreview(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(gitinternal.PreviewHeader) != "" {
			problem(w, http.StatusForbidden, gitinternal.Problem{Message: "a preview reads what a visitor may, and does nothing else"})
			return
		}
		next(w, r)
	}
}

// internalViewer resolves who the internal call reads for: the viewer whose token the caller sends on as a bearer
// token, or Anonymous when it sends none. A session's token works here, unlike on Git's port, since only Cobranch's
// own workloads reach this one, and the API servers guard their cookies. It answers 401 for a credential that acts as
// nobody or isn't a bearer token, and 500 when the credential can't be checked.
func (s *Server) internalViewer(w http.ResponseWriter, r *http.Request) (auth.Authentication, bool) {
	header := r.Header.Get("Authorization")
	if header == "" {
		return auth.Authentication{User: auth.User{Principal: auth.Anonymous}}, true
	}
	scheme, token, _ := strings.Cut(header, " ")
	token = strings.TrimSpace(token)
	if !strings.EqualFold(scheme, "Bearer") || token == "" {
		problem(w, http.StatusUnauthorized, gitinternal.Problem{Message: "the internal call takes the viewer's token as a bearer token"})
		return auth.Authentication{}, false
	}
	viewer, err := s.auth.Authenticate(r.Context(), token)
	if errors.Is(err, auth.ErrUnauthenticated) {
		problem(w, http.StatusUnauthorized, gitinternal.Problem{Message: "the credential acts as nobody: it is unknown, expired or revoked"})
		return auth.Authentication{}, false
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "Checking the internal call's credential failed", "error", err)
		problem(w, http.StatusInternalServerError, gitinternal.Problem{Message: "the credential could not be checked"})
		return auth.Authentication{}, false
	}
	return viewer, true
}

// answer answers a read that failed: 404 with the code of what it didn't find, or 500, logged, for anything else.
func answer(ctx context.Context, w http.ResponseWriter, span trace.Span, read string, err error) {
	if c, ok := gitinternal.CodeOf(err); ok {
		problem(w, http.StatusNotFound, gitinternal.Problem{Code: c, Message: err.Error()})
		return
	}
	span.SetStatus(codes.Error, err.Error())
	slog.ErrorContext(ctx, "Reading a repository's objects failed", "read", read, "error", err)
	problem(w, http.StatusInternalServerError, gitinternal.Problem{Message: "the repository could not be read"})
}

// problem writes p as an answer with status.
func problem(w http.ResponseWriter, status int, p gitinternal.Problem) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(p) // a caller gone away gets nothing more
}

// readTree answers the tree at the request's path, with its entries in the order Git keeps them.
func (s *Server) readTree(w http.ResponseWriter, r *http.Request, o objects) error {
	treeSHA, entries, err := s.tree(r.Context(), o)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(gitinternal.TreeOf(code.Tree{Commit: o.commit, Path: o.path, SHA: treeSHA, Entries: entries})) // a caller gone away gets nothing more
	return nil
}

// tree reads the directory at the read's path: its tree's object and its entries, in the order Git keeps them;
// code.ErrNotTree for a file or a symlink, and code.ErrSubmodule for a submodule.
func (s *Server) tree(ctx context.Context, o objects) (string, []code.Entry, error) {
	treeSHA := ""
	if o.path == "" {
		out, err := s.read(ctx, o.dir, nil, "rev-parse", "--verify", o.commit+"^{tree}")
		if err != nil {
			return "", nil, err
		}
		treeSHA = strings.TrimSpace(string(out))
	} else {
		e, err := s.entry(ctx, o)
		if err != nil {
			return "", nil, err
		}
		switch e.Kind {
		case code.KindSubmodule:
			return "", nil, code.ErrSubmodule
		case code.KindBlob, code.KindSymlink:
			return "", nil, code.ErrNotTree
		}
		treeSHA = e.SHA
	}
	out, err := s.read(ctx, o.dir, nil, "ls-tree", "-l", "-z", treeSHA)
	if err != nil {
		return "", nil, err
	}
	entries, err := parseTree(out, o.path)
	return treeSHA, entries, err
}

// readBlob answers the file or symlink at the request's path, with its content up to the limit the request asks for.
func (s *Server) readBlob(w http.ResponseWriter, r *http.Request, o objects) error {
	limit, err := strconv.ParseInt(r.URL.Query().Get("limit"), 10, 64)
	if err != nil || limit < 0 {
		problem(w, http.StatusBadRequest, gitinternal.Problem{Message: "limit must be a number of bytes"})
		return nil
	}
	e, err := s.blobEntry(r.Context(), o)
	if err != nil {
		return err
	}
	content, err := s.content(r.Context(), o.dir, e, limit)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(gitinternal.BlobOf(code.Blob{Commit: o.commit, Path: o.path, Kind: e.Kind, Mode: e.Mode, SHA: e.SHA, Size: e.Size,
		Content: content, Truncated: e.Size > limit})) // a caller gone away gets nothing more
	return nil
}

// readRaw streams the bytes of the file or symlink at the request's path, with its commit and object in headers.
func (s *Server) readRaw(w http.ResponseWriter, r *http.Request, o objects) error {
	ctx := r.Context()
	e, err := s.blobEntry(ctx, o)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(e.Size, 10))
	w.Header().Set(gitinternal.HeaderCommit, o.commit)
	w.Header().Set(gitinternal.HeaderObject, e.SHA)
	var stderr bytes.Buffer
	cmd := s.objectsGit(ctx, o.dir, "cat-file", "blob", e.SHA)
	cmd.Stdout, cmd.Stderr = w, &limited{buf: &stderr, n: 4096}
	// Once the bytes started, a failure can only cut the answer short, which its Content-Length shows the caller.
	if err := cmd.Run(); err != nil && ctx.Err() == nil {
		slog.ErrorContext(ctx, "Streaming a file's bytes failed", "error", err, "stderr", strings.TrimSpace(stderr.String()))
	}
	return nil
}

// maxLog is the most commits one page of a walk of history may ask for.
const maxLog = 1000

// readLog answers the commits reachable from the commit the request's ref resolved to, every parent followed, in
// git rev-list --date-order: no commit before its children, and among those the graph leaves free, the newest first,
// so a commit whose clock ran ahead stays beneath the ones that build on it; after skipping as many as the request
// asks, each with its parents. With a path, it answers only the commits that changed what is there, as git log --
// path simplifies history, each with the parents that simplification leaves it; with grep, only those whose message
// holds it, ignoring case, as git log -i -F --grep keeps them. With count, it also counts the whole walk.
func (s *Server) readLog(w http.ResponseWriter, r *http.Request, o objects) error {
	query := r.URL.Query()
	skip, skipErr := strconv.Atoi(query.Get("skip"))
	limit, limitErr := strconv.Atoi(query.Get("limit"))
	if skipErr != nil || limitErr != nil || skip < 0 || limit < 0 || limit > maxLog {
		problem(w, http.StatusBadRequest, gitinternal.Problem{Message: "skip must be a number of commits, and limit one up to 1000"})
		return nil
	}
	walk := logWalk(o, query.Get("grep"))
	log := code.Log{Commit: o.commit, Entries: []code.LogEntry{}}
	if limit > 0 {
		args := append([]string{"rev-list", "--date-order", "--parents", "--skip=" + strconv.Itoa(skip), "--max-count=" + strconv.Itoa(limit)}, walk...)
		out, err := s.read(r.Context(), o.dir, nil, args...)
		if err != nil {
			return err
		}
		if log.Entries, err = parseLog(out, o.commit); err != nil {
			return err
		}
	}
	if query.Get("count") == "true" {
		out, err := s.read(r.Context(), o.dir, nil, append([]string{"rev-list", "--count"}, walk...)...)
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil {
			return fmt.Errorf("counting the history of %s: git rev-list printed %q: %w", o.commit, out, err)
		}
		log.Total = &n
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(gitinternal.LogOf(log)) // a caller gone away gets nothing more
	return nil
}

// logWalk is what git rev-list walks for a read of history: the read's commit, the commits whose message holds grep
// when it is set, and the read's path when it names one.
func logWalk(o objects, grep string) []string {
	var args []string
	if grep != "" {
		args = append(args, "--regexp-ignore-case", "--fixed-strings", "--grep="+grep)
	}
	args = append(args, o.commit, "--")
	if o.path != "" {
		args = append(args, o.path)
	}
	return args
}

// parseLog reads the commits git rev-list --parents printed, each its name and its parents'.
func parseLog(out []byte, commit string) ([]code.LogEntry, error) {
	entries := []code.LogEntry{}
	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			return nil, fmt.Errorf("walking the history of %s: git rev-list printed %q", commit, line)
		}
		entries = append(entries, code.LogEntry{SHA: fields[0], Parents: fields[1:]})
	}
	return entries, nil
}

// resolve finds the commit ref names in the repository at dir: a full commit name, a branch or a tag, in that order,
// a tag peeled to the commit it names; or code.ErrRefNotFound. code.ValidateRef let only names through, so no ref
// reaches Git's revision syntax.
func (s *Server) resolve(ctx context.Context, dir, ref string) (string, error) {
	var request strings.Builder
	if code.ValidateSHA("ref", ref) == nil {
		request.WriteString(ref + "^{commit}\n")
	}
	request.WriteString("refs/heads/" + ref + "^{commit}\nrefs/tags/" + ref + "^{commit}\n")
	out, err := s.read(ctx, dir, strings.NewReader(request.String()), "cat-file", "--batch-check")
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		switch {
		case len(fields) == 3 && fields[1] == "commit":
			return fields[0], nil
		case len(fields) >= 2 && (fields[len(fields)-1] == "missing" || fields[len(fields)-1] == "ambiguous"):
		default:
			return "", fmt.Errorf("resolving ref %s: git cat-file answered %q", ref, line)
		}
	}
	return "", code.ErrRefNotFound
}

// blobEntry finds the file or symlink at the read's path: code.ErrNotBlob for the root or a directory, and
// code.ErrSubmodule for a submodule.
func (s *Server) blobEntry(ctx context.Context, o objects) (code.Entry, error) {
	if o.path == "" {
		return code.Entry{}, code.ErrNotBlob
	}
	e, err := s.entry(ctx, o)
	if err != nil {
		return code.Entry{}, err
	}
	switch e.Kind {
	case code.KindTree:
		return code.Entry{}, code.ErrNotBlob
	case code.KindSubmodule:
		return code.Entry{}, code.ErrSubmodule
	}
	return e, nil
}

// entry finds what the commit's tree holds at the read's path, which isn't the root, or code.ErrPathNotFound.
func (s *Server) entry(ctx context.Context, o objects) (code.Entry, error) {
	out, err := s.read(ctx, o.dir, nil, "ls-tree", "-l", "-z", "--full-tree", o.commit, "--", o.path)
	if err != nil {
		return code.Entry{}, err
	}
	entries, err := parseTree(out, "")
	if err != nil {
		return code.Entry{}, err
	}
	for _, e := range entries {
		if e.Path == o.path {
			e.Name = e.Path[strings.LastIndex(e.Path, "/")+1:]
			return e, nil
		}
	}
	return code.Entry{}, code.ErrPathNotFound
}

// parseTree reads git ls-tree -l -z's entries, each "<mode> <type> <object> <size>\t<name>\0", as those of the tree at
// dir.
func parseTree(out []byte, dir string) ([]code.Entry, error) {
	var entries []code.Entry
	for record := range bytes.SplitSeq(bytes.TrimSuffix(out, []byte{0}), []byte{0}) {
		if len(record) == 0 {
			continue
		}
		meta, name, ok := bytes.Cut(record, []byte("\t"))
		fields := strings.Fields(string(meta))
		if !ok || len(fields) != 4 {
			return nil, fmt.Errorf("reading a tree: git ls-tree printed %q", record)
		}
		e := code.Entry{Name: string(name), Path: string(name), Mode: fields[0], SHA: fields[2], Kind: kindOf(fields[0])}
		if dir != "" {
			e.Path = dir + "/" + e.Name
		}
		if fields[3] != "-" {
			size, err := strconv.ParseInt(fields[3], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("reading a tree: git ls-tree printed size %q", fields[3])
			}
			e.Size = size
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// kindOf is the kind of a tree's entry that Git writes with mode.
func kindOf(mode string) code.EntryKind {
	switch mode {
	case modeTree:
		return code.KindTree
	case modeSymlink:
		return code.KindSymlink
	case modeSubmodule:
		return code.KindSubmodule
	}
	return code.KindBlob
}

// content reads up to limit bytes of e's blob. A larger blob's reading stops there, so a file of gigabytes costs no
// more than its first limit bytes.
func (s *Server) content(ctx context.Context, dir string, e code.Entry, limit int64) ([]byte, error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var stderr bytes.Buffer
	cmd := s.objectsGit(ctx, dir, "cat-file", "blob", e.SHA)
	cmd.Stderr = &limited{buf: &stderr, n: 4096}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("reading blob %s: %w", e.SHA, err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("reading blob %s: %w", e.SHA, err)
	}
	content, readErr := io.ReadAll(io.LimitReader(out, limit))
	if e.Size > limit {
		stop() // the blob has more to give, which nobody wants; one that fits ends on its own
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, fmt.Errorf("reading blob %s: %w", e.SHA, readErr)
	}
	if waitErr != nil && e.Size <= limit {
		return nil, fmt.Errorf("reading blob %s: %w: %s", e.SHA, waitErr, strings.TrimSpace(stderr.String()))
	}
	return content, nil
}

// read runs the git CLI's args over the repository at dir with stdin, and returns what it printed.
func (s *Server) read(ctx context.Context, dir string, stdin io.Reader, args ...string) ([]byte, error) {
	var stderr bytes.Buffer
	cmd := s.objectsGit(ctx, dir, args...)
	cmd.Stdin, cmd.Stderr = stdin, &limited{buf: &stderr, n: 4096}
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("running git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// objectsGit returns the git CLI's command for args over the repository at dir, which takes paths literally.
func (s *Server) objectsGit(ctx context.Context, dir string, args ...string) *exec.Cmd {
	return s.git(ctx, []string{"GIT_DIR=" + dir, "GIT_LITERAL_PATHSPECS=1"}, args...)
}
