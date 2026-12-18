package gitserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/adapters/gitinternal"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/repos"
)

// mergeConflicts is how many of a conflicted merge's paths its refusal names.
const mergeConflicts = 5

// mergeHandler serves the internal call's merges: each builds the merge it asks for in a throwaway repository of one
// snapshot and records it as a push of its base for its requester, transport api, through the same transaction and
// checks as a client's push (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-status.md,
// "By asking Cobranch"). Its requester is the viewer whose token the caller sends on, who must hold repo.merge, and
// repo.bypass for a merge past main's requirements or of a branch that isn't Ready. It answers 200 once the push is
// committed, 403 for a merge the viewer may not ask for, 404 for a repository they can't see, and 409 for a merge
// Cobranch won't make.
func (s *Server) mergeHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		viewer, ok := s.internalViewer(w, r)
		if !ok {
			return
		}
		id, err := uuid.Parse(r.PathValue("id"))
		var body gitinternal.MergeRequest
		if err == nil {
			err = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body)
		}
		req := body.Domain()
		if err != nil || validMerge(req) != nil {
			problem(w, http.StatusBadRequest, gitinternal.Problem{Message: "a repository's ID, and a merge of a branch into main"})
			return
		}
		ctx, span := tracer.Start(auth.WithViewer(r.Context(), viewer), "gitserver.internal merge", trace.WithAttributes(
			attribute.String("cobranch.repository.id", id.String()), attribute.String("cobranch.branch", req.Branch),
			attribute.String("cobranch.merge.method", string(req.Method))))
		defer span.End()
		mergeResult, err := s.mergeFor(ctx, viewer.User, id, req)
		if err != nil {
			answerChange(ctx, w, span, "merge", id, req.Branch, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(gitinternal.MergedOf(mergeResult)) // a caller gone away gets nothing more
	}
}

// mergeFor makes req's merge in repository repoID once viewer may ask for it: they see the repository, hold repo.merge,
// and repo.bypass for a merge past main's requirements, and merge as themselves.
func (s *Server) mergeFor(ctx context.Context, viewer auth.User, repoID uuid.UUID, req code.MergeRequest) (code.MergeResult, error) {
	repo, permissions, err := s.repos.ByID(ctx, viewer, repoID)
	switch {
	case err != nil:
		return code.MergeResult{}, fmt.Errorf("finding repository %s for its merge: %w", repoID, err)
	case req.By.ID != viewer.ID:
		return code.MergeResult{}, fmt.Errorf("%w: a merge only for the viewer who asks for it", auth.ErrForbidden)
	case !slices.Contains(permissions, repos.PermMerge):
		return code.MergeResult{}, fmt.Errorf("%w: %s on the repository", auth.ErrForbidden, repos.PermMerge)
	case req.Bypass && !slices.Contains(permissions, repos.PermBypass):
		return code.MergeResult{}, fmt.Errorf("%w: %s on the repository", auth.ErrForbidden, repos.PermBypass)
	}
	return s.merge(ctx, repo, req)
}

// MergeFor makes req's merge in repository repoID for holder, the holder of its branch's auto-merge, with the checks
// the merge API makes for whoever asks for a merge: they see the repository and hold repo.merge
// (code.HolderMerges). An auto-merge never bypasses, so req never asks to.
func (s *Server) MergeFor(ctx context.Context, holder auth.User, repoID uuid.UUID, req code.MergeRequest) (code.MergeResult, error) {
	ctx, span := tracer.Start(ctx, "gitserver.Server.MergeFor", trace.WithAttributes(
		attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch", req.Branch),
		attribute.String("cobranch.merge.method", string(req.Method))))
	defer span.End()
	if req.Bypass {
		return code.MergeResult{}, fmt.Errorf("%w: an auto-merge never bypasses", auth.ErrForbidden)
	}
	if err := validMerge(req); err != nil {
		return code.MergeResult{}, fmt.Errorf("merging %s for its auto-merge: %w", req.Branch, err)
	}
	mergeResult, err := s.mergeFor(ctx, holder, repoID, req)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		return code.MergeResult{}, err
	}
	return mergeResult, nil
}

// answerChange answers a merge, a deletion or a restoring of a branch, what, that failed: 403 for one the viewer may
// not ask for,
// 404 with the code of what it didn't find, 409 for one Cobranch won't make, or 500, logged, for anything else.
func answerChange(ctx context.Context, w http.ResponseWriter, span trace.Span, what string, repoID uuid.UUID, branch string, err error) {
	var refused *code.MergeError
	var refusedDelete *code.ArchiveError
	var refusedRestore *code.RestoreError
	c, missing := gitinternal.CodeOf(err)
	switch {
	case errors.Is(err, auth.ErrForbidden):
		problem(w, http.StatusForbidden, gitinternal.Problem{Message: err.Error()})
	case missing:
		problem(w, http.StatusNotFound, gitinternal.Problem{Code: c, Message: err.Error()})
	case errors.Is(err, code.ErrBranchMoved):
		problem(w, http.StatusConflict, gitinternal.Problem{Code: gitinternal.CodeMoved, Message: code.ErrBranchMoved.Error()})
	case errors.As(err, &refused):
		problem(w, http.StatusConflict, gitinternal.Problem{Code: refused.Code, Message: refused.Message})
	case errors.As(err, &refusedDelete):
		problem(w, http.StatusConflict, gitinternal.Problem{Code: refusedDelete.Code, Message: refusedDelete.Message})
	case errors.As(err, &refusedRestore):
		problem(w, http.StatusConflict, gitinternal.Problem{Code: refusedRestore.Code, Message: refusedRestore.Message})
	default:
		span.SetStatus(codes.Error, err.Error())
		slog.ErrorContext(ctx, "A branch's "+what+" failed", "repository", repoID, "branch", branch, "error", err)
		problem(w, http.StatusInternalServerError, gitinternal.Problem{Message: "the " + what + " could not be made"})
	}
}

// validMerge checks a merge the internal call asks for: of a branch at a commit into main, by a method there is, for
// a principal with a name.
func validMerge(req code.MergeRequest) error {
	switch {
	case code.ValidateRef(req.Branch) != nil, req.Branch == git.DefaultBranch, code.ValidateSHA("head", req.Head) != nil:
		return errors.New("a branch, besides main, at a commit")
	case req.Base != git.DefaultBranch:
		return errors.New("a merge into main")
	case req.Method != code.MethodMerge && req.Method != code.MethodFastForward:
		return errors.New("a merge's method")
	case req.By.ID == uuid.Nil || req.By.Name == "":
		return errors.New("a principal with a name")
	}
	return nil
}

// merge builds the merge req asks for over a snapshot of the repository read now, and records it as a push of its
// base.
func (s *Server) merge(ctx context.Context, repo repos.Repository, req code.MergeRequest) (code.MergeResult, error) {
	dir, remove, err := s.snapshotWorkspace(ctx, repo.ID, opMerge, false)
	if err != nil {
		return code.MergeResult{}, err
	}
	defer remove()
	base, err := s.mergeTips(ctx, dir, req)
	if err != nil {
		return code.MergeResult{}, err
	}
	commit, err := s.mergeCommit(ctx, dir, req, base)
	if err != nil {
		return code.MergeResult{}, err
	}
	push, err := s.mergePush(ctx, dir, repo, req, base, commit, git.RefUpdate{Name: "refs/heads/" + req.Base, Old: base, New: commit})
	if err != nil {
		return code.MergeResult{}, err
	}
	if err := s.recordMerge(ctx, push); err != nil {
		return code.MergeResult{}, err
	}
	return code.MergeResult{Base: req.Base, Head: req.Head, Commit: commit}, nil
}

// recordMerge records push, a merge's: code.ErrBranchMoved when a ref it moves moved meanwhile, and a *code.MergeError
// when Cobranch refuses it.
func (s *Server) recordMerge(ctx context.Context, push git.Push) error {
	answer, err := s.recorder.Record(ctx, push)
	switch {
	case err != nil:
		return fmt.Errorf("recording the merge: %w", err)
	case answer.Stale:
		return code.ErrBranchMoved
	case !answer.Accepted:
		return &code.MergeError{Code: code.MergeRefused, Message: answer.Message}
	}
	return nil
}

// mergeTips returns the commit req's base is at in the repository at dir, once its branch proves to be at req's head:
// code.ErrBranchMoved when it isn't, or the branch is gone. A repository with no main yet, whose branches were pushed
// before any main, returns git.ZeroSHA: the merge creates main. Cobranch never deletes main, so a missing main is
// always one that never was.
func (s *Server) mergeTips(ctx context.Context, dir string, req code.MergeRequest) (string, error) {
	listing, err := s.read(ctx, dir, nil, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/")
	if err != nil {
		return "", err
	}
	tips := map[string]string{}
	for line := range strings.SplitSeq(strings.TrimSpace(string(listing)), "\n") {
		if sha, ref, ok := strings.Cut(line, " "); ok {
			tips[ref] = sha
		}
	}
	base, head := tips["refs/heads/"+req.Base], tips["refs/heads/"+req.Branch]
	switch {
	case head != req.Head:
		return "", code.ErrBranchMoved
	case base == "":
		return git.ZeroSHA, nil
	}
	return base, nil
}

// mergeCommit returns the commit req's merge moves its base to, from base: for a fast-forward, the head, once base
// proves to be in it; otherwise a new merge commit of the two, authored and committed by req's principal now. A base
// that doesn't exist yet (git.ZeroSHA) starts at the head, whatever the method: there is nothing to merge the head
// with, and the branch's commits keep their SHAs.
func (s *Server) mergeCommit(ctx context.Context, dir string, req code.MergeRequest, base string) (string, error) {
	if base == git.ZeroSHA {
		return req.Head, nil
	}
	merged, err := s.isAncestor(ctx, dir, req.Head, base)
	switch {
	case err != nil:
		return "", err
	case merged:
		return "", &code.MergeError{Code: code.MergeNothing, Message: req.Branch + " has no commits " + req.Base + " lacks"}
	}
	if req.Method == code.MethodFastForward {
		forward, err := s.isAncestor(ctx, dir, base, req.Head)
		switch {
		case err != nil:
			return "", err
		case !forward:
			return "", fmt.Errorf("fast-forwarding %s: %w", req.Base, code.NotFastForward(req.Branch, req.Base, 0))
		}
		return req.Head, nil
	}
	tree, err := s.mergeTree(ctx, dir, req, base)
	if err != nil {
		return "", err
	}
	at := "@" + strconv.FormatInt(time.Now().Unix(), 10) + " +0000"
	cmd := s.git(ctx, []string{"GIT_DIR=" + dir, "GIT_AUTHOR_NAME=" + req.By.Name, "GIT_AUTHOR_EMAIL=" + req.By.Email, "GIT_AUTHOR_DATE=" + at,
		"GIT_COMMITTER_NAME=" + req.By.Name, "GIT_COMMITTER_EMAIL=" + req.By.Email, "GIT_COMMITTER_DATE=" + at},
		"commit-tree", tree, "-p", base, "-p", req.Head, "-m", "Merge branch '"+req.Branch+"'")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("writing the merge commit: %w%s", err, stderrOf(err))
	}
	return strings.TrimSpace(string(out)), nil
}

// isAncestor reports whether commit a is in commit b's history, b itself included.
func (s *Server) isAncestor(ctx context.Context, dir, a, b string) (bool, error) {
	err := s.objectsGit(ctx, dir, "merge-base", "--is-ancestor", a, b).Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return false, nil
	}
	return false, fmt.Errorf("asking whether %s is in %s's history: %w", a, b, err)
}

// mergeTree writes the tree of the merge of req's head into base, and returns it, or a *code.MergeError naming the
// paths the two change in ways Git can't merge.
func (s *Server) mergeTree(ctx context.Context, dir string, req code.MergeRequest, base string) (string, error) {
	tree, paths, err := s.mergeTreeOf(ctx, dir, nil, base, req.Head)
	switch {
	case err != nil:
		return "", err
	case len(paths) == 0:
		return tree, nil
	}
	conflictPaths := strings.Join(paths[:min(len(paths), mergeConflicts)], ", ")
	if more := len(paths) - mergeConflicts; more > 0 {
		conflictPaths += " and " + strconv.Itoa(more) + " more"
	}
	return "", &code.MergeError{Code: code.MergeConflict, Message: req.Branch + " and " + req.Base + " both change " + conflictPaths +
		": merge " + req.Base + " into " + req.Branch + ", resolve them, and push it again"}
}

// mergePush is the push that records req's merge of its head into base, commit, by updates: its commit, what its refs
// say of the branches, and its pack, uploaded; a merge whose base's new /cobranch.yaml doesn't parse is a
// *code.MergeError.
func (s *Server) mergePush(ctx context.Context, dir string, repo repos.Repository, req code.MergeRequest, base, commit string,
	updates ...git.RefUpdate) (git.Push, error) {
	commits, err := s.newCommits(ctx, dir, nil, updates)
	if err != nil {
		return git.Push{}, err
	}
	branches, refusal, err := s.branchFacts(ctx, dir, nil, updates)
	if err != nil {
		return git.Push{}, err
	}
	if refusal != "" {
		return git.Push{}, &code.MergeError{Code: code.MergeRefused, Message: refusal}
	}
	var pack *git.Pack
	if len(commits) > 0 {
		parents := []string{req.Head}
		if base != git.ZeroSHA {
			parents = append(parents, base)
		}
		if pack, err = s.mergePack(ctx, dir, repo.ID, commit, parents...); err != nil {
			return git.Push{}, err
		}
	}
	return git.Push{ID: uuid.Must(uuid.NewV7()), RepoID: repo.ID, OrgID: repo.OrgID, PusherID: req.By.ID, Transport: git.TransportAPI, Updates: updates,
		Pack: pack, Commits: commits, ReceivedAt: time.Now(), Requirements: branches.requirements, Facts: branches.facts,
		Tips: branches.tips, Brought: branches.brought, Bypass: req.Bypass, MergeHead: &git.Head{Branch: req.Branch, SHA: req.Head},
		Settings: branches.settings, Peeled: branches.peeled, Changes: branches.changes, MayMerge: true, AutoMergeVersion: req.AutoMergeVersion}, nil
}

// mergePack packs the objects merge commit brings that its parents lack, and uploads the pack.
func (s *Server) mergePack(ctx context.Context, dir string, repoID uuid.UUID, commit string, parents ...string) (*git.Pack, error) {
	out := filepath.Join(dir, "merge")
	if err := os.Mkdir(out, 0o700); err != nil {
		return nil, fmt.Errorf("making the merge's pack directory: %w", err)
	}
	revs := commit + "\n"
	for _, p := range parents {
		revs += "^" + p + "\n"
	}
	hash, err := s.read(ctx, dir, strings.NewReader(revs), "pack-objects", "--revs", "-q", filepath.Join(out, "pack"))
	if err != nil {
		return nil, err
	}
	name := "pack-" + strings.TrimSpace(string(hash))
	return s.keepPack(ctx, repoID, name, func(file string) string { return filepath.Join(out, file) })
}

// stderrOf is what a git command that failed printed on its standard error, after a colon, or "".
func stderrOf(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		return ": " + strings.TrimSpace(string(exit.Stderr))
	}
	return ""
}
