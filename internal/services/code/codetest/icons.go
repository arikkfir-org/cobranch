package codetest

import (
	"context"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
)

// Icon is what a Store recorded of a repository's icon: the commit of main it was found at, and its path.
type Icon struct {
	Commit string
	Path   string
}

// IconsDue lists at most limit of Mains, each repository with main's head, whose icon Icons doesn't hold at that
// head.
func (s *Store) IconsDue(_ context.Context, limit int) ([]code.IconDue, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	var out []code.IconDue
	for _, d := range s.Mains {
		if icon, ok := s.Icons[d.RepoID]; (!ok || icon.Commit != d.Head) && len(out) < limit {
			out = append(out, d)
		}
	}
	return out, nil
}

// SetIcon records the repository's icon at commit in Icons.
func (s *Store) SetIcon(_ context.Context, _, repoID uuid.UUID, commit, path string) error {
	if s.Fail != nil {
		return s.Fail
	}
	if s.Icons == nil {
		s.Icons = map[uuid.UUID]Icon{}
	}
	s.Icons[repoID] = Icon{Commit: commit, Path: path}
	return nil
}
