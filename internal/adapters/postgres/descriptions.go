package postgres

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
)

// BranchDescription reads the description of the repository's live branch of name, and the branch's head, or
// repos.ErrNotFound (code.DescriptionStore).
func (s *CodeStore) BranchDescription(ctx context.Context, repoID uuid.UUID, name string) (code.BranchDescription, string, error) {
	r, err := s.db.Of(Repositories, repoID).BranchDescription(ctx, repoID, name)
	if err != nil {
		return code.BranchDescription{}, "", wrapRepo("reading the branch's description", err)
	}
	return code.BranchDescription{Markdown: r.Description, Version: r.DescriptionVersion}, r.Head, nil
}

// ArchivedBranchDescription reads the description of one of the repository's archived branches by its ID, and its
// head, or repos.ErrNotFound (code.DescriptionStore).
func (s *CodeStore) ArchivedBranchDescription(ctx context.Context, repoID, id uuid.UUID) (code.BranchDescription, string, error) {
	r, err := s.db.Of(Repositories, repoID).ArchivedBranchDescription(ctx, repoID, id)
	if err != nil {
		return code.BranchDescription{}, "", wrapRepo("reading the archived branch's description", err)
	}
	return code.BranchDescription{Markdown: r.Description, Version: r.DescriptionVersion}, r.Head, nil
}

// DescribeBranch replaces the description of the repository's live branch of name while its version is version
// (code.AnyDescription for any), as actor, whom the audit log names: repos.ErrNotFound for no such branch,
// code.ErrDescriptionChanged for one at another version (code.DescriptionStore). The branch's links to issues then
// follow the new description, in the same transaction.
func (s *CodeStore) DescribeBranch(ctx context.Context, actor, repoID uuid.UUID, name string, version int64, markdown string) (code.BranchDescription, string, error) {
	var (
		d    code.BranchDescription
		head string
	)
	err := s.db.Of(Repositories, repoID).Transact(ctx, "describing the branch", actor, func(ctx context.Context, q *queries.Queries) error {
		r, err := q.DescribeBranch(ctx, queries.DescribeBranchParams{Description: markdown, RepoID: repoID, Name: name,
			AnyVersion: version == code.AnyDescription, DescriptionVersion: version})
		if errors.Is(err, pgx.ErrNoRows) {
			// Either the branch is at another version, or there is none: reading it tells which.
			if _, err := q.BranchDescription(ctx, repoID, name); err != nil {
				return wrapRepo("finding the branch", err)
			}
			return code.ErrDescriptionChanged
		}
		if err != nil {
			return wrapRepo("writing the description", err)
		}
		d, head = code.BranchDescription{Markdown: r.Description, Version: r.DescriptionVersion}, r.Head
		return linkText(ctx, q, actor, r.ID)
	})
	if err != nil {
		return code.BranchDescription{}, "", err
	}
	return d, head, nil
}
