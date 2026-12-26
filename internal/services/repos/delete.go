package repos

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
)

// PurgeWait is the longest a deleted repository's rows wait for its environments' teardowns and its GitHub mirrors'
// releases: a cluster or a host that never answers doesn't keep them.
const PurgeWait = 24 * time.Hour

// Issues deletes the issues of a repository being deleted: issues.Service.
type Issues interface {
	// DeleteOfRepository deletes every issue and epic of the organization's repository for v, in the transaction of ctx.
	DeleteOfRepository(ctx context.Context, v Viewer, orgID, repoID uuid.UUID) error
}

// WithIssues has the service delete a repository's issues with i as it deletes the repository; without it, they go
// when the repository's rows are purged.
func (s *Service) WithIssues(i Issues) *Service {
	s.issues = i
	return s
}

// Delete deletes the repository for v, who holds repo.manage there: it is Deleting at once, gone for everyone, its
// slugs free, every grant on it gone, its work cancelled and its issues deleted, its environments torn down and its
// GitHub mirrors' repositories archived, and maintenance purges its rows once they are (Purge). The audit log names v
// on its row.
// ErrNotFound when it is gone or v may not see it; ErrTerraformEnvironments while environments of its hold Terraform
// roots, which can't be torn down without it.
func (s *Service) Delete(ctx context.Context, v Viewer, repoID uuid.UUID) (err error) {
	ctx, span := tracer.Start(ctx, "repos.Service.Delete", trace.WithAttributes(attribute.String("cobranch.repository.id", repoID.String()),
		attribute.String("enduser.id", v.ID.String())))
	defer span.End()
	defer func() { record(span, err) }()
	repo, _, err := s.require(ctx, v, repoID, PermManage)
	if err != nil {
		return err
	}
	err = s.store.Transact(ctx, v.ID, func(ctx context.Context) error {
		if err := s.store.Delete(ctx, v.ID, repo, s.now()); err != nil {
			return wrap("deleting the repository's own data", err)
		}
		if s.issues == nil {
			return nil
		}
		return wrap("deleting the repository's issues", s.issues.DeleteOfRepository(ctx, v, repo.OrgID, repo.ID))
	})
	return wrap("deleting the repository", err)
}

// Purge deletes the rows of the repositories being deleted whose environments' teardowns and GitHub mirrors' releases
// all ended, or that were deleted PurgeWait ago or longer, each with every row that carries its repo_id, the principals
// it owns and its events, and logs each one that leaves environments in their clusters. Maintenance then deletes their
// packs' files. It goes on past a repository it fails to purge, and answers how many it purged. Maintenance runs it,
// as Cobranch itself: the purge's deletes name nobody.
func (s *Service) Purge(ctx context.Context) (_ int, err error) {
	ctx, span := tracer.Start(ctx, "repos.Service.Purge")
	defer span.End()
	defer func() { record(span, err) }()
	due, err := s.store.Purgeable(ctx, s.now().Add(-PurgeWait))
	if err != nil {
		return 0, fmt.Errorf("listing the repositories to purge: %w", err)
	}
	purgedCount := 0
	var errs []error
	for _, repo := range due {
		purged, err := s.store.Purge(ctx, repo)
		if err != nil {
			errs = append(errs, fmt.Errorf("purging repository %s: %w", repo.ID, err))
			continue
		}
		if !purged {
			continue
		}
		purgedCount++
		if repo.LiveEnvironments > 0 {
			slog.WarnContext(ctx, "Purged a deleted repository whose environments weren't all torn down: what they hold stays in their clusters",
				"org", repo.OrgID, "repo", repo.ID, "deletingAt", repo.DeletingAt, "environments", repo.LiveEnvironments)
		}
	}
	span.SetAttributes(attribute.Int("cobranch.repositories.purged", purgedCount))
	return purgedCount, errors.Join(errs...)
}

// record marks the span failed with err, unless it is one the domain answers.
func record(span trace.Span, err error) {
	switch {
	case err == nil, errors.Is(err, ErrNotFound), errors.Is(err, ErrTerraformEnvironments), errors.Is(err, auth.ErrForbidden),
		errors.Is(err, auth.ErrGitCredentialLimit):
		return
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
}
