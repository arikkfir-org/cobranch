package gitserver

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
)

// Icons works out the repositories' icons: code.Service with WithIcons.
type Icons interface {
	RefreshIcons(ctx context.Context) error
}

// RunIcons works out the icons of the repositories whose main moved, until ctx ends: at once, then on each wake, a
// push's notification, and every sweep, in case a notification was lost or a pass left some for the next
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/repository-icons.mdx). Every replica of the
// Git server runs it. Two replicas may work out the same repository's icon at once, and both record the same answer.
func RunIcons(ctx context.Context, icons Icons, wake <-chan struct{}, sweep time.Duration) {
	ticker := time.NewTicker(sweep)
	defer ticker.Stop()
	for {
		if err := icons.RefreshIcons(ctx); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "Working out repositories' icons failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-ticker.C:
		}
	}
}

// OpenObjects opens the repository's objects as a snapshot read now holds them, for work that acts for nobody, such
// as working out its icon (code.ObjectReaders). It checks no permission: only the Git server's own loops call it.
func (s *Server) OpenObjects(ctx context.Context, repoID uuid.UUID) (code.ObjectReader, error) {
	dir, remove, err := s.snapshotWorkspace(ctx, repoID, "icon", false)
	if err != nil {
		return nil, fmt.Errorf("opening the objects of repository %s: %w", repoID, err)
	}
	return &objectReader{server: s, dir: dir, remove: remove}, nil
}

// objectReader reads the objects of one repository's throwaway workspace until it is closed (code.ObjectReader).
type objectReader struct {
	server *Server
	dir    string
	remove func()
}

// Tree reads the directory at path in commit, or code.ErrRefNotFound for a commit the repository lacks.
func (r *objectReader) Tree(ctx context.Context, commit, path string) (code.Tree, error) {
	resolved, err := r.server.resolve(ctx, r.dir, commit)
	if err != nil {
		return code.Tree{}, err
	}
	treeSHA, entries, err := r.server.tree(ctx, objects{dir: r.dir, commit: resolved, path: path})
	if err != nil {
		return code.Tree{}, err
	}
	return code.Tree{Commit: resolved, Path: path, SHA: treeSHA, Entries: entries}, nil
}

// Blob reads the file or symlink at path in commit, its content up to limit bytes.
func (r *objectReader) Blob(ctx context.Context, commit, path string, limit int64) (code.Blob, error) {
	resolved, err := r.server.resolve(ctx, r.dir, commit)
	if err != nil {
		return code.Blob{}, err
	}
	o := objects{dir: r.dir, commit: resolved, path: path}
	e, err := r.server.blobEntry(ctx, o)
	if err != nil {
		return code.Blob{}, err
	}
	content, err := r.server.content(ctx, r.dir, e, limit)
	if err != nil {
		return code.Blob{}, err
	}
	return code.Blob{Commit: resolved, Path: path, Kind: e.Kind, Mode: e.Mode, SHA: e.SHA, Size: e.Size, Content: content,
		Truncated: e.Size > limit}, nil
}

// Close removes the workspace.
func (r *objectReader) Close() {
	r.remove()
}
