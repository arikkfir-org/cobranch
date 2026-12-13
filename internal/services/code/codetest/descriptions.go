package codetest

import (
	"context"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/repos"
)

// BranchDescription reads the description of the repository's live branch of name, and its head, or
// repos.ErrNotFound.
func (s *Store) BranchDescription(ctx context.Context, repoID uuid.UUID, name string) (code.BranchDescription, string, error) {
	if s.Fail != nil {
		return code.BranchDescription{}, "", s.Fail
	}
	b, err := s.Branch(ctx, repoID, name)
	if err != nil {
		return code.BranchDescription{}, "", err
	}
	return s.Descriptions[b.ID], b.Head, nil
}

// ArchivedBranchDescription reads the description of one of the repository's archived branches by its ID, and its
// head, or repos.ErrNotFound.
func (s *Store) ArchivedBranchDescription(ctx context.Context, repoID, id uuid.UUID) (code.BranchDescription, string, error) {
	b, err := s.ArchivedBranch(ctx, repoID, id)
	if err != nil {
		return code.BranchDescription{}, "", err
	}
	return s.Descriptions[b.ID], b.Head, nil
}

// DescribeBranch replaces the description of the repository's live branch of name while its version is version, or
// any for code.AnyDescription, and counts the change: repos.ErrNotFound for no such branch, and
// code.ErrDescriptionChanged for one at another version.
func (s *Store) DescribeBranch(ctx context.Context, _, repoID uuid.UUID, name string, version int64, markdown string) (code.BranchDescription, string, error) {
	if s.Fail != nil {
		return code.BranchDescription{}, "", s.Fail
	}
	b, err := s.Branch(ctx, repoID, name)
	if err != nil {
		return code.BranchDescription{}, "", repos.ErrNotFound
	}
	d := s.Descriptions[b.ID]
	if version != code.AnyDescription && version != d.Version {
		return code.BranchDescription{}, "", code.ErrDescriptionChanged
	}
	d = code.BranchDescription{Markdown: markdown, Version: d.Version + 1}
	s.Descriptions[b.ID] = d
	return d, b.Head, nil
}
