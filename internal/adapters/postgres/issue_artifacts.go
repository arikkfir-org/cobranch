package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/issues"
)

// The artifacts on issues (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/issue-files.mdx): a row of
// issue_artifacts puts an artifact on an issue, and says whether the issue's readers may read it.

// Artifacts lists the artifacts on the issue, the first attached first (issues.Store).
func (s *IssueStore) Artifacts(ctx context.Context, issueID uuid.UUID) ([]issues.AttachedArtifact, error) {
	rows, err := s.db.Of(Issues, issueID).IssueArtifacts(ctx, issueID)
	if err != nil {
		return nil, fmt.Errorf("listing the issue's artifacts: %w", err)
	}
	out := make([]issues.AttachedArtifact, 0, len(rows))
	for _, r := range rows {
		a := issues.AttachedArtifact{ID: r.ID, Title: r.Title, Kind: artifacts.Kind(r.Kind), Head: r.HeadVersion, MediaType: r.MediaType, Size: r.Size,
			OpenToReaders: r.OpenToReaders, AttachedAt: r.AttachedAt, Version: r.Version}
		if r.AttachedBy != nil && r.AttacherName != nil {
			a.AttachedBy = &issues.Principal{ID: *r.AttachedBy, DisplayName: *r.AttacherName, Username: orEmpty(r.AttacherUsername)}
		}
		out = append(out, a)
	}
	return out, nil
}

// ArtifactsWith lists the IDs of the artifacts on the issue where the principal holds permission (issues.Store).
func (s *IssueStore) ArtifactsWith(ctx context.Context, principalID, issueID uuid.UUID, permission string) ([]uuid.UUID, error) {
	ids, err := s.db.Of(Issues, issueID).IssueArtifactsWith(ctx, issueID, principalID, permission)
	if err != nil {
		return nil, fmt.Errorf("listing the issue's artifacts with %s: %w", permission, err)
	}
	return ids, nil
}

// Attach puts the artifact on the issue, and appends event issue.artifact_added, in one transaction that acts for actor
// (issues.Store).
func (s *IssueStore) Attach(ctx context.Context, actor uuid.UUID, issue issues.Issue, artifactID uuid.UUID, openToReaders bool) error {
	err := s.db.In(issue.OrgID).Transact(ctx, "attaching the artifact", actor, func(ctx context.Context, q *queries.Queries) error {
		return attachArtifact(ctx, q, actor, issue, artifactID, openToReaders)
	})
	if conflict, ok := errors.AsType[*ConflictError](err); ok && conflict.Constraint == "issue_artifacts_pkey" {
		return issues.ErrArtifactAttached
	}
	return err
}

// AddFile writes the artifact of a stored file and puts it on the issue, with the events of both, in one transaction
// that acts for actor (issues.Store).
func (s *IssueStore) AddFile(ctx context.Context, actor uuid.UUID, issue issues.Issue, file artifacts.NewArtifact, limit int64, openToReaders bool) error {
	return s.db.In(issue.OrgID).Transact(ctx, "adding the file", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := createArtifact(ctx, q, actor, file, limit); err != nil {
			return err
		}
		return attachArtifact(ctx, q, actor, issue, file.Artifact.ID, openToReaders)
	})
}

// attachArtifact puts the artifact on the issue, and appends event issue.artifact_added, in q's transaction.
func attachArtifact(ctx context.Context, q *queries.Queries, actor uuid.UUID, issue issues.Issue, artifactID uuid.UUID, openToReaders bool) error {
	insertedCount, err := q.InsertIssueArtifact(ctx, queries.InsertIssueArtifactParams{IssueID: issue.ID, ArtifactID: artifactID,
		OpenToReaders: openToReaders, ActorID: actor})
	if err != nil {
		return fmt.Errorf("inserting the issue's artifact: %w", err)
	}
	if insertedCount == 0 {
		return issues.ErrArtifactNotFound
	}
	return artifactEvent(ctx, q, issue.OrgID, actor, "issue.artifact_added", issue.ID, artifactID)
}

// lockIssueArtifact locks the artifact's place on the issue and checks it is at version (any with 0).
func lockIssueArtifact(ctx context.Context, q *queries.Queries, issueID, artifactID uuid.UUID, version int64) (queries.IssueArtifactForUpdateRow, error) {
	r, err := q.IssueArtifactForUpdate(ctx, issueID, artifactID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return r, issues.ErrArtifactNotFound
	case err != nil:
		return r, fmt.Errorf("locking the issue's artifact: %w", err)
	case issues.Stale(version, r.Version):
		return r, issues.ErrArtifactChanged
	}
	return r, nil
}

// SetArtifactOpen opens the artifact to the issue's readers, or closes it, and appends event issue.artifact_opened or
// issue.artifact_closed, in one transaction that acts for actor (issues.Store).
func (s *IssueStore) SetArtifactOpen(ctx context.Context, actor, issueID, artifactID uuid.UUID, version int64, openToReaders bool) error {
	return s.db.Of(Issues, issueID).Transact(ctx, "changing who opens the artifact", actor, func(ctx context.Context, q *queries.Queries) error {
		before, err := lockIssueArtifact(ctx, q, issueID, artifactID, version)
		if err != nil || before.OpenToReaders == openToReaders {
			return err
		}
		if err := q.UpdateIssueArtifact(ctx, openToReaders, issueID, artifactID); err != nil {
			return fmt.Errorf("updating the issue's artifact: %w", err)
		}
		kind := "issue.artifact_closed"
		if openToReaders {
			kind = "issue.artifact_opened"
		}
		return artifactEvent(ctx, q, before.OrgID, actor, kind, issueID, artifactID)
	})
}

// Detach takes the artifact off the issue, and appends event issue.artifact_removed, in one transaction that acts for
// actor (issues.Store).
func (s *IssueStore) Detach(ctx context.Context, actor, issueID, artifactID uuid.UUID, version int64) error {
	return s.db.Of(Issues, issueID).Transact(ctx, "taking the artifact off the issue", actor, func(ctx context.Context, q *queries.Queries) error {
		before, err := lockIssueArtifact(ctx, q, issueID, artifactID, version)
		if err != nil {
			return err
		}
		if err := q.DeleteIssueArtifact(ctx, issueID, artifactID); err != nil {
			return fmt.Errorf("deleting the issue's artifact: %w", err)
		}
		return artifactEvent(ctx, q, before.OrgID, actor, "issue.artifact_removed", issueID, artifactID)
	})
}

// artifactEvent appends event kind about the issue, naming the artifact by its ID alone: its title is read with the
// issue's activity, for those who may see it then.
func artifactEvent(ctx context.Context, q *queries.Queries, orgID, actor uuid.UUID, kind string, issueID, artifactID uuid.UUID) error {
	return issueEvent(ctx, q, orgID, actor, kind, issueID, map[string]any{"artifactID": artifactID})
}
