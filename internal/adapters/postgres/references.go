package postgres

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
)

// ReferenceStore finds the people and agents of an organization that its texts mention by their @usernames, the
// branches they cite by their numbers and the issues they cite by their keys (code.References), for the Markdown
// renderer.
type ReferenceStore struct {
	db *DB
}

// NewReferenceStore returns the references' store on pool's database.
func NewReferenceStore(pool *pgxpool.Pool) *ReferenceStore {
	return &ReferenceStore{db: newDB(pool)}
}

var _ code.References = (*ReferenceStore)(nil)

// Mentionable answers who of usernames are organization orgID's members and agents, in the organization's scope: a
// visitor's request reads them as a member's does, since what a visitor reads names them already.
func (s *ReferenceStore) Mentionable(ctx context.Context, orgID uuid.UUID, usernames []string) ([]code.Mention, error) {
	rows, err := s.db.In(orgID).MentionablePrincipals(ctx, usernames, orgID)
	if err != nil {
		return nil, fmt.Errorf("finding the mentioned of organization %s: %w", orgID, err)
	}
	out := make([]code.Mention, 0, len(rows))
	for _, r := range rows {
		out = append(out, code.Mention{ID: r.ID, Kind: auth.Kind(r.Kind), Username: r.Username, DisplayName: r.DisplayName})
	}
	return out, nil
}

// CitedBranches answers which of numbers are of a branch of organization orgID's repository of slug repo, live or
// archived. A visitor finds those of a public repository alone.
func (s *ReferenceStore) CitedBranches(ctx context.Context, orgID uuid.UUID, repo string, numbers []int32) ([]code.CitedBranch, error) {
	rows, err := s.db.In(orgID).BranchesNumbered(ctx, orgID, repo, numbers)
	if err != nil {
		return nil, fmt.Errorf("finding the cited branches of repository %s of organization %s: %w", repo, orgID, err)
	}
	out := make([]code.CitedBranch, 0, len(rows))
	for _, r := range rows {
		out = append(out, code.CitedBranch{Number: r.Number, Name: r.Name})
	}
	return out, nil
}

// CitedIssues answers which of cited are issues of organization orgID, by the key it has now. A visitor finds those
// about a public repository alone.
func (s *ReferenceStore) CitedIssues(ctx context.Context, orgID uuid.UUID, cited []code.CitedIssue) ([]code.CitedIssue, error) {
	numbers := make([]int32, 0, len(cited))
	for _, c := range cited {
		numbers = append(numbers, c.Number)
	}
	rows, err := s.db.In(orgID).IssuesNumbered(ctx, orgID, numbers)
	if err != nil {
		return nil, fmt.Errorf("finding the cited issues of organization %s: %w", orgID, err)
	}
	var out []code.CitedIssue
	for _, r := range rows {
		if issue := (code.CitedIssue{Key: r.IssueKey, Number: r.Number}); slices.Contains(cited, issue) {
			out = append(out, issue)
		}
	}
	return out, nil
}
