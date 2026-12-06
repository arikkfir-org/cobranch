package gitserver

import (
	"context"
	"fmt"

	"cobranch.dev/internal/adapters/githistory"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/repos"
)

// Guard scans what a push to a public repository adds, and answers why it refuses one that would publish what looks
// like a secret: publication.Guard.
type Guard interface {
	Scan(ctx context.Context, p publication.Push) (publication.Refusal, error)
}

// added is what updates bring to the repository at dir, whose objects git reads with env: what Guard scans of a push.
type added struct {
	history *githistory.History
	dir     string
	env     []string
	updates []git.RefUpdate
}

func (a added) Walk(ctx context.Context, maxFileSize int64, visit func(publication.Object) error) error {
	if err := a.history.WalkAdded(ctx, a.dir, a.env, a.updates, maxFileSize, visit); err != nil {
		return fmt.Errorf("walking the objects the push adds: %w", err)
	}
	return nil
}

// scan asks the guard whether what updates bring to repo, in the repository at dir whose objects git reads with env,
// may be published: before a push or a restoring is recorded, so that a refused one leaves nothing behind.
func (s *Server) scan(ctx context.Context, repo repos.Repository, dir string, env []string, updates []git.RefUpdate) (publication.Refusal, error) {
	push := publication.Push{Repository: repo, Updates: updates, Added: added{history: s.history, dir: dir, env: env, updates: updates}}
	refusal, err := s.guard.Scan(ctx, push)
	if err != nil {
		return publication.Refusal{}, fmt.Errorf("scanning the push to repository %s: %w", repo.ID, err)
	}
	return refusal, nil
}
