package gitserver

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/repos"
)

// BuildCandidate builds the candidate of f's branch, the first in its repository's merge queue: the merge commit of the
// branch's head into main's tip, which Merge would make, recorded on its hidden branch as a push by the branch's
// auto-merge's holder (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/merge-queue.mdx,
// "The candidate"). The holder must still see the repository and hold repo.merge (code.CandidateGit).
func (s *Server) BuildCandidate(ctx context.Context, f code.QueueFront) error {
	m := f.Merge
	ctx, span := tracer.Start(ctx, "gitserver.Server.BuildCandidate", trace.WithAttributes(
		attribute.String("cobranch.repository.id", m.RepoID.String()), attribute.String("cobranch.branch", m.Branch),
		attribute.Int64("cobranch.merge_queue.candidate", f.Number)))
	defer span.End()
	err := s.buildCandidate(ctx, f)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
	}
	return err
}

// buildCandidate does BuildCandidate's work.
func (s *Server) buildCandidate(ctx context.Context, f code.QueueFront) error {
	m := f.Merge
	repo, err := s.mergingRepo(ctx, m.Holder, m.RepoID)
	if err != nil {
		return err
	}
	dir, remove, err := s.snapshotWorkspace(ctx, repo.ID, opMerge, false)
	if err != nil {
		return err
	}
	defer remove()
	req := code.MergeRequest{Branch: m.Branch, Head: m.Head, Base: git.DefaultBranch, Method: code.MethodMerge,
		By: code.Merger{ID: m.Holder.ID, Name: m.Holder.DisplayName, Email: m.HolderEmail}, AutoMergeVersion: m.Version}
	base, err := s.mergeTips(ctx, dir, req)
	if err != nil {
		return err
	}
	commit, err := s.mergeCommit(ctx, dir, req, base)
	if err != nil {
		return err
	}
	push, err := s.mergePush(ctx, dir, repo, req, base, commit,
		git.RefUpdate{Name: "refs/heads/" + git.CandidateBranch(f.Number), Old: git.ZeroSHA, New: commit})
	if err != nil {
		return err
	}
	push.Queue = &git.QueuePush{Step: git.QueueBuild, Number: f.Number, Branch: m.Branch, Head: m.Head, Base: base, Commit: commit, Timeout: f.Timeout}
	return s.recordMerge(ctx, push)
}

// LandCandidate moves main to c, by fast-forward, and deletes c's hidden branch, in one push by c's holder, who must
// still see the repository and hold repo.merge (code.CandidateGit).
func (s *Server) LandCandidate(ctx context.Context, c code.Candidate) error {
	ctx, span := tracer.Start(ctx, "gitserver.Server.LandCandidate", trace.WithAttributes(
		attribute.String("cobranch.repository.id", c.RepoID.String()), attribute.String("cobranch.branch", c.Branch),
		attribute.Int64("cobranch.merge_queue.candidate", c.Number)))
	defer span.End()
	if err := s.landCandidate(ctx, c); err != nil {
		span.SetStatus(codes.Error, err.Error())
		return err
	}
	return nil
}

// landCandidate does LandCandidate's work.
func (s *Server) landCandidate(ctx context.Context, c code.Candidate) error {
	repo, err := s.mergingRepo(ctx, c.Holder, c.RepoID)
	if err != nil {
		return err
	}
	dir, remove, err := s.snapshotWorkspace(ctx, repo.ID, opMerge, false)
	if err != nil {
		return err
	}
	defer remove()
	req := code.MergeRequest{Branch: c.Branch, Head: c.Head, Base: git.DefaultBranch, Method: code.MethodMerge,
		By: code.Merger{ID: c.Holder.ID, Name: c.Holder.DisplayName, Email: c.HolderEmail}, AutoMergeVersion: c.AutoMergeVersion}
	push, err := s.mergePush(ctx, dir, repo, req, c.Base, c.Commit,
		git.RefUpdate{Name: "refs/heads/" + git.DefaultBranch, Old: c.Base, New: c.Commit},
		git.RefUpdate{Name: "refs/heads/" + git.CandidateBranch(c.Number), Old: c.Commit, New: git.ZeroSHA})
	if err != nil {
		return err
	}
	push.Queue = &git.QueuePush{Step: git.QueueLand, Number: c.Number, Branch: c.Branch, Head: c.Head, Base: c.Base, Commit: c.Commit}
	return s.recordMerge(ctx, push)
}

// EndCandidate deletes c's hidden branch, in a push of Cobranch's own, and ends c as settlement says: dropped, or
// ejected, which turns its branch's auto-merge off with settlement's message (code.CandidateGit). A candidate whose
// hidden branch moved or went meanwhile is another Git server's to end: code.ErrBranchMoved.
func (s *Server) EndCandidate(ctx context.Context, c code.Candidate, settlement code.Settlement) error {
	ctx, span := tracer.Start(ctx, "gitserver.Server.EndCandidate", trace.WithAttributes(
		attribute.String("cobranch.repository.id", c.RepoID.String()), attribute.String("cobranch.branch", c.Branch),
		attribute.Int64("cobranch.merge_queue.candidate", c.Number), attribute.String("cobranch.merge_queue.action", string(settlement.Action))))
	defer span.End()
	outcome := git.QueueDropped
	if settlement.Action == code.QueueEject {
		outcome = git.QueueEjected
	}
	push := git.Push{ID: uuid.Must(uuid.NewV7()), RepoID: c.RepoID, OrgID: c.OrgID, PusherID: auth.CobranchID, Transport: git.TransportAPI,
		Updates: []git.RefUpdate{{Name: "refs/heads/" + git.CandidateBranch(c.Number), Old: c.Commit, New: git.ZeroSHA}}, ReceivedAt: time.Now(),
		Queue: &git.QueuePush{Step: git.QueueEnd, Number: c.Number, Branch: c.Branch, Head: c.Head, Base: c.Base, Commit: c.Commit, Outcome: outcome,
			Message: settlement.Message, Annotation: settlement.Annotation, HolderGone: settlement.HolderGone}}
	if err := s.recordMerge(ctx, push); err != nil {
		span.SetStatus(codes.Error, err.Error())
		return fmt.Errorf("ending candidate #%d: %w", c.Number, err)
	}
	return nil
}

// mergingRepo finds repository repoID for holder, who must still see it and hold repo.merge in it: they merge
// through the queue as they would through the merge API.
func (s *Server) mergingRepo(ctx context.Context, holder auth.Principal, repoID uuid.UUID) (repos.Repository, error) {
	repo, permissions, err := s.repos.ByID(ctx, auth.User{Principal: holder}, repoID)
	switch {
	case err != nil:
		return repos.Repository{}, fmt.Errorf("finding repository %s for its merge queue: %w", repoID, err)
	case !slices.Contains(permissions, repos.PermMerge):
		return repos.Repository{}, fmt.Errorf("%w: %s on the repository", auth.ErrForbidden, repos.PermMerge)
	}
	return repo, nil
}
