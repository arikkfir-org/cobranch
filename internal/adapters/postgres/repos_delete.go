package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/repos"
)

// repoDeletedReason is why the work of a repository being deleted ended.
const repoDeletedReason = "its repository was deleted"

// Delete makes the organization's repository Deleting at `at` for actor, if it is live, in one transaction that names
// actor: it frees its slugs, deletes every grant on it, turns its GitHub mirrors deleting, and cancels its runs and
// tasks that haven't ended and its deliveries that haven't started applying. It locks the organization's row first, as
// the organization's deletion does, so it waits for the work that holds it (liveRepository), and for the organization's
// deletion, and they wait for it. A repository with live environments that hold Terraform roots is refused with
// repos.ErrTerraformEnvironments (repos.Store).
func (s *RepoStore) Delete(ctx context.Context, actor uuid.UUID, repo repos.Repository, at time.Time) error {
	return s.transact(ctx, s.db.In(repo.OrgID), "deleting the repository", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.LockOrganizationVersion(ctx, repo.OrgID); err != nil {
			return wrapRepo("locking the organization", err)
		}
		if _, err := q.LockLiveRepository(ctx, repo.ID, repo.OrgID); err != nil {
			return wrapRepo("locking the repository", err)
		}
		terraformCount, err := q.TerraformEnvironments(ctx, repo.ID)
		if err != nil {
			return fmt.Errorf("counting the repository's Terraform environments: %w", err)
		}
		if terraformCount > 0 {
			return repos.ErrTerraformEnvironments
		}
		if err := q.MarkRepositoryDeleting(ctx, at, actor, repo.ID); err != nil {
			return fmt.Errorf("marking the repository deleting: %w", err)
		}
		if err := q.DeleteRepositoryAccess(ctx, repo.ID); err != nil {
			return fmt.Errorf("deleting the repository's slugs and grants: %w", err)
		}
		if err := q.CancelRepositoryWork(ctx, repoDeletedReason, repo.ID, actor); err != nil {
			return fmt.Errorf("cancelling the repository's work: %w", err)
		}
		return nil
	})
}

// Transact runs fn in one transaction that acts for actor, which the writes of the stores it calls with its context
// join (repos.Store).
func (s *RepoStore) Transact(ctx context.Context, actor uuid.UUID, fn func(ctx context.Context) error) error {
	return s.db.Deferred().Transact(ctx, "deleting the repository", actor, func(ctx context.Context, _ *queries.Queries) error { return fn(ctx) })
}

// Purgeable lists the repositories being deleted whose rows may go, the earliest deleted first: those whose
// environments' teardowns all ended and whose GitHub mirrors let their repositories go, and those deleted before
// `before` (repos.Store).
func (s *RepoStore) Purgeable(ctx context.Context, before time.Time) ([]repos.Purgeable, error) {
	rows, err := s.db.Everywhere(maintenance).RepositoriesToPurge(ctx, before)
	if err != nil {
		return nil, fmt.Errorf("listing the repositories to purge: %w", err)
	}
	out := make([]repos.Purgeable, 0, len(rows))
	for _, r := range rows {
		out = append(out, repos.Purgeable{ID: r.ID, OrgID: r.OrgID, DeletingAt: r.DeletingAt, LiveEnvironments: r.LiveEnvironments})
	}
	return out, nil
}

// Purge deletes a repository being deleted, in a transaction that names nobody: its row, which takes every row that
// carries its repo_id with it, the grants on it, the principals it owns (its jobs', agents', targets' and mirrors') and
// its organization's events about it. False when it isn't one (repos.Store).
func (s *RepoStore) Purge(ctx context.Context, p repos.Purgeable) (bool, error) {
	var purged bool
	err := s.db.Everywhere(maintenance).Transact(ctx, "purging repository "+p.ID.String(), uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		principalIDs, err := q.RepositoryPrincipals(ctx, p.ID)
		if err != nil {
			return fmt.Errorf("listing the repository's principals: %w", err)
		}
		n, err := q.PurgeRepository(ctx, p.ID)
		if err != nil || n == 0 {
			return wrapIf(err, "deleting the repository's rows")
		}
		purged = true
		if err := q.DeletePrincipals(ctx, principalIDs); err != nil {
			return fmt.Errorf("deleting the repository's principals: %w", err)
		}
		if err := q.DeleteRepositoryEvents(ctx, p.OrgID, p.ID); err != nil {
			return fmt.Errorf("deleting the repository's events: %w", err)
		}
		return nil
	})
	return purged, err
}
