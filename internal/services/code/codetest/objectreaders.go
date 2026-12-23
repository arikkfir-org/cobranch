package codetest

import (
	"context"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
)

// OpenObjects opens a reader of the repository's objects, which reads them as Tree and Blob do (code.ObjectReaders).
// Fail, when set, fails the opening too. Opened counts the readers opened, and Closed those closed.
func (o *Objects) OpenObjects(_ context.Context, repoID uuid.UUID) (code.ObjectReader, error) {
	if o.Fail != nil {
		return nil, o.Fail
	}
	o.Opened++
	return &objectReader{objects: o, repoID: repoID}, nil
}

// objectReader reads one repository's objects through Objects.
type objectReader struct {
	objects *Objects
	repoID  uuid.UUID
}

// Tree reads the directory at path in commit, as Objects.Tree does.
func (r *objectReader) Tree(ctx context.Context, commit, path string) (code.Tree, error) {
	return r.objects.Tree(ctx, r.repoID, commit, path)
}

// Blob reads the file or symlink at path in commit, as Objects.Blob does.
func (r *objectReader) Blob(ctx context.Context, commit, path string, limit int64) (code.Blob, error) {
	return r.objects.Blob(ctx, r.repoID, commit, path, limit)
}

// Close counts the reader closed.
func (r *objectReader) Close() {
	r.objects.Closed++
}
