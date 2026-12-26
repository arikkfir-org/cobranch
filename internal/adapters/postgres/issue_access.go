package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
)

// Grants lists the roles principals hold on the issue itself, by display name (issues.AccessStore).
func (s *IssueStore) Grants(ctx context.Context, orgID, issueID uuid.UUID) ([]issues.Grant, error) {
	rows, err := s.db.In(orgID).IssueGrantees(ctx, issueID)
	if err != nil {
		return nil, fmt.Errorf("listing the grants on issue %s: %w", issueID, err)
	}
	out := make([]issues.Grant, 0, len(rows))
	for _, r := range rows {
		if role, ok := issues.RoleOf(r.RoleID); ok {
			out = append(out, issues.Grant{Role: role,
				Principal: issues.Grantee{ID: r.ID, Kind: auth.Kind(r.Kind), DisplayName: r.DisplayName, Username: orEmpty(r.Username)}})
		}
	}
	return out, nil
}

// Grantee finds one of the organization's members, or a principal of its own (issues.AccessStore).
func (s *IssueStore) Grantee(ctx context.Context, orgID, principalID uuid.UUID) (issues.Grantee, error) {
	r, err := s.db.In(orgID).Grantee(ctx, principalID, orgID)
	if errors.Is(err, pgx.ErrNoRows) {
		return issues.Grantee{}, issues.ErrGranteeNotFound
	}
	if err != nil {
		return issues.Grantee{}, fmt.Errorf("finding principal %s in organization %s: %w", principalID, orgID, err)
	}
	return issues.Grantee{ID: r.ID, Kind: auth.Kind(r.Kind), DisplayName: r.DisplayName, Username: orEmpty(r.Username)}, nil
}

// Share gives the principal the role on the issue in place of any it held there, and records it (issues.AccessStore).
func (s *IssueStore) Share(ctx context.Context, actor uuid.UUID, issue issues.Issue, principalID, roleID uuid.UUID) error {
	return s.db.In(issue.OrgID).Transact(ctx, "sharing the issue", actor, func(ctx context.Context, q *queries.Queries) error {
		// The organization's lock holds off a member who leaves meanwhile, and the issue's its deletion.
		if _, err := q.LockOrganization(ctx, issue.OrgID); err != nil {
			return fmt.Errorf("locking the organization: %w", err)
		}
		switch _, err := q.Grantee(ctx, principalID, issue.OrgID); {
		case errors.Is(err, pgx.ErrNoRows):
			return issues.ErrGranteeNotFound
		case err != nil:
			return fmt.Errorf("finding the principal: %w", err)
		}
		switch _, err := q.LockIssue(ctx, issue.ID); {
		case errors.Is(err, pgx.ErrNoRows):
			return issues.ErrNotFound
		case err != nil:
			return fmt.Errorf("locking the issue: %w", err)
		}
		if _, err := q.DeleteIssueGrants(ctx, principalID, issue.ID); err != nil {
			return fmt.Errorf("deleting the role it held: %w", err)
		}
		if _, err := q.InsertGrant(ctx, queries.InsertGrantParams{PrincipalID: principalID, RoleID: roleID,
			Scope: string(auth.ScopeIssue), ScopeID: &issue.ID, Source: string(auth.SourceGrant)}); err != nil {
			return fmt.Errorf("inserting the grant: %w", err)
		}
		return orgEvent(ctx, q, &issue.OrgID, actor, "issue.shared", principalID, map[string]any{"issue": issue.ID, "role": roleID})
	})
}

// Unshare takes the role the principal holds on the issue itself, and records it (issues.AccessStore).
func (s *IssueStore) Unshare(ctx context.Context, actor uuid.UUID, issue issues.Issue, principalID uuid.UUID) error {
	return s.db.In(issue.OrgID).Transact(ctx, "unsharing the issue", actor, func(ctx context.Context, q *queries.Queries) error {
		deletedCount, err := q.DeleteIssueGrants(ctx, principalID, issue.ID)
		if err != nil {
			return fmt.Errorf("deleting the grant: %w", err)
		}
		if deletedCount == 0 {
			return issues.ErrGranteeNotFound
		}
		return orgEvent(ctx, q, &issue.OrgID, actor, "issue.unshared", principalID, map[string]any{"issue": issue.ID})
	})
}

// Tallies counts the issues of issueIDs that are in an epic, by the epic and then by repository (issues.Store).
func (s *IssueStore) Tallies(ctx context.Context, orgID uuid.UUID, issueIDs []uuid.UUID) (map[uuid.UUID][]issues.Tally, error) {
	rows, err := s.db.In(orgID).TalliedIssues(ctx, issueIDs)
	if err != nil {
		return nil, fmt.Errorf("counting %d issues of organization %s by their epics: %w", len(issueIDs), orgID, err)
	}
	out := map[uuid.UUID][]issues.Tally{}
	for _, r := range rows {
		out[r.EpicID] = append(out[r.EpicID], issues.Tally{RepositoryID: orNil(r.RepoID),
			Progress: issues.Progress{IssueCount: int(r.IssueCount), DeliveredCount: int(r.DeliveredCount)}})
	}
	return out, nil
}
