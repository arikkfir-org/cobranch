package gitserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/adapters/gitinternal"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/repos"
)

// restoreHandler serves the internal call's restorings of archived branches: each records a push of one ref update,
// the branch from nothing to the head it was archived at, for its requester, transport api, through the same
// transaction and checks as a client's push, which brings the archived branch's row back to life
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.md, "Restoring"). It
// brings no objects: an archived branch's commits are kept. Its requester is the viewer whose token the caller sends
// on, who must hold repo.push, and repo.bypass to pass merge requirements. It answers 204 once the push is committed,
// 403 for a restoring the viewer may not ask for, 404 for a repository they can't see, and 409 for a restoring
// Cobranch won't make, under a name a live branch has included.
func (s *Server) restoreHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		viewer, ok := s.internalViewer(w, r)
		if !ok {
			return
		}
		id, err := uuid.Parse(r.PathValue("id"))
		var body gitinternal.RestoreRequest
		if err == nil {
			err = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body)
		}
		req := body.Domain()
		if err != nil || validRestore(req) != nil {
			problem(w, http.StatusBadRequest, gitinternal.Problem{Message: "a repository's ID, and a restoring of an archived branch as a branch besides main at a commit"})
			return
		}
		ctx, span := tracer.Start(auth.WithViewer(r.Context(), viewer), "gitserver.internal restore", trace.WithAttributes(
			attribute.String("cobranch.repository.id", id.String()), attribute.String("cobranch.branch", req.Branch),
			attribute.String("cobranch.branch.id", req.ID.String())))
		defer span.End()
		if err := s.restoreFor(ctx, viewer.User, id, req); err != nil {
			answerChange(ctx, w, span, "restoring", id, req.Branch, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// validRestore checks a restoring the internal call asks for: of an archived branch, as a branch besides main, at a
// commit, for a principal.
func validRestore(req code.RestoreRequest) error {
	switch {
	case req.ID == uuid.Nil:
		return errors.New("an archived branch")
	case code.ValidateRef(req.Branch) != nil, req.Branch == git.DefaultBranch, code.ValidateSHA("head", req.Head) != nil:
		return errors.New("a branch, besides main, at a commit")
	case req.By == uuid.Nil:
		return errors.New("a principal")
	}
	return nil
}

// restoreFor records req's restoring in repository repoID once viewer may ask for it: they see the repository, hold
// repo.push, and repo.bypass for a restoring past merge requirements, and restore as themselves.
func (s *Server) restoreFor(ctx context.Context, viewer auth.User, repoID uuid.UUID, req code.RestoreRequest) error {
	repo, permissions, err := s.repos.ByID(ctx, viewer, repoID)
	switch {
	case err != nil:
		return fmt.Errorf("finding repository %s for its restoring: %w", repoID, err)
	case req.By != viewer.ID:
		return fmt.Errorf("%w: a restoring only for the viewer who asks for it", auth.ErrForbidden)
	case !slices.Contains(permissions, repos.PermPush):
		return fmt.Errorf("%w: %s on the repository", auth.ErrForbidden, repos.PermPush)
	case req.Bypass && !slices.Contains(permissions, repos.PermBypass):
		return fmt.Errorf("%w: %s on the repository", auth.ErrForbidden, repos.PermBypass)
	}
	return s.restoreBranch(ctx, repo, req)
}

// restoreBranch records req's restoring as a push that creates its branch's ref, over a snapshot of the repository
// read now: a name a live branch has there is a *code.RestoreError, as is one a push took meanwhile.
func (s *Server) restoreBranch(ctx context.Context, repo repos.Repository, req code.RestoreRequest) error {
	dir, remove, err := s.snapshotWorkspace(ctx, repo.ID, opRestore)
	if err != nil {
		return err
	}
	defer remove()
	taken := &code.RestoreError{Code: code.RestoreNameTaken, Message: "a live branch is named " + req.Branch + ": restore it under another name"}
	update := git.RefUpdate{Name: "refs/heads/" + req.Branch, Old: git.ZeroSHA, New: req.Head}
	tips, err := s.branchTips(ctx, dir, nil)
	if err != nil {
		return err
	}
	if _, live := tips[req.Branch]; live {
		return taken
	}
	if _, err := s.read(ctx, dir, nil, "cat-file", "-e", req.Head+"^{commit}"); err != nil {
		return fmt.Errorf("finding the archived branch's head %s: %w", req.Head, err)
	}
	updates := []git.RefUpdate{update}
	branches, refusal, err := s.branchFacts(ctx, dir, nil, updates)
	if err != nil {
		return err
	}
	if refusal != "" {
		return &code.RestoreError{Code: code.RestoreRefused, Message: refusal}
	}
	push := git.Push{ID: uuid.Must(uuid.NewV7()), RepoID: repo.ID, OrgID: repo.OrgID, PusherID: req.By, Transport: git.TransportAPI, Updates: updates,
		ReceivedAt: time.Now(), Requirements: branches.requirements, Facts: branches.facts, Tips: branches.tips, Brought: branches.brought,
		Bypass: req.Bypass, Settings: branches.settings, Peeled: branches.peeled, RestoredBranchID: req.ID}
	answer, err := s.recorder.Record(ctx, push)
	switch {
	case err != nil:
		return fmt.Errorf("recording the restoring: %w", err)
	case answer.Stale:
		return taken
	case !answer.Accepted:
		return &code.RestoreError{Code: code.RestoreRefused, Message: answer.Message}
	}
	return nil
}
