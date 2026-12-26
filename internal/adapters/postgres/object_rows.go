package postgres

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ObjectRows answers whether rows still name what the object store's objects belong to, for maintenance's deletions
// from a store objects moved from (blob.Rows).
type ObjectRows struct {
	db *DB
}

// NewObjectRows returns the rows of pool's database that name the store's objects.
func NewObjectRows(pool *pgxpool.Pool) *ObjectRows {
	return &ObjectRows{db: newDB(pool)}
}

// PackUploadListed reports whether a pack's row, whatever its state, names a repository's upload.
func (s *ObjectRows) PackUploadListed(ctx context.Context, repoID, uploadID uuid.UUID) (bool, error) {
	listed, err := s.db.Everywhere(maintenance).PackUploadListed(ctx, repoID, uploadID)
	return listed, wrapIf(err, "finding the pack row of an upload")
}

// RunListed reports whether a repository's run is there still.
func (s *ObjectRows) RunListed(ctx context.Context, runID, repoID uuid.UUID) (bool, error) {
	listed, err := s.db.Everywhere(maintenance).RunListed(ctx, runID, repoID)
	return listed, wrapIf(err, "finding a run")
}

// RunArtifactListed reports whether a run's artifact has its row, kept or not yet.
func (s *ObjectRows) RunArtifactListed(ctx context.Context, runID uuid.UUID, name string) (bool, error) {
	listed, err := s.db.Everywhere(maintenance).RunArtifactListed(ctx, runID, name)
	return listed, wrapIf(err, "finding a run's artifact")
}

// ListedFiles lists which of keys, objects of the store, hold the bytes of an artifact that is a file.
func (s *ObjectRows) ListedFiles(ctx context.Context, keys []string) ([]string, error) {
	listedKeys, err := s.db.Everywhere(maintenance).ListedArtifactObjects(ctx, keys)
	return listedKeys, wrapIf(err, "finding the artifacts of files")
}
