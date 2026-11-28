package gitserver

import (
	"context"
	"path/filepath"

	"github.com/google/uuid"
	"gocloud.dev/blob"

	"cobranch.dev/internal/services/git"
)

// Workspaces builds throwaway repositories from snapshots for a workload that serves no Git itself, as the Git server
// builds its own for a fetch: the bucket's packs, kept in a cache on the pod's disk and hard-linked from it, so no
// repository is fetched or stored twice. The mirror worker pushes from them.
type Workspaces struct {
	dataDir string
	cache   *cache
}

// workspaceConfig is the configuration of a repository that is only read from.
const workspaceConfig = "[core]\n\trepositoryformatversion = 0\n\tbare = true\n\tlogAllRefUpdates = false\n[gc]\n\tauto = 0\n"

// NewWorkspaces returns the workspaces under dataDir, which it empties and which holds the pack cache, of at most
// cacheSize bytes, and the repositories, on one filesystem.
func NewWorkspaces(dataDir string, cacheSize int64, bucket *blob.Bucket) (*Workspaces, error) {
	if err := emptyDataDir(dataDir, filepath.Join(cacheDir, incomingDir), workDir); err != nil {
		return nil, err
	}
	return &Workspaces{dataDir: dataDir, cache: newCache(filepath.Join(dataDir, cacheDir), cacheSize, bucket)}, nil
}

// Open builds a throwaway bare repository from snapshot and returns its directory and what removes it, which the
// caller calls once done.
func (w *Workspaces) Open(ctx context.Context, repoID uuid.UUID, snapshot git.Snapshot) (string, func(), error) {
	return workspace(ctx, w.cache, filepath.Join(w.dataDir, workDir), workspaceConfig, repoID, snapshot)
}

// Dir is a directory under the workspaces' own, for what a caller keeps beside its repositories.
func (w *Workspaces) Dir() string {
	return filepath.Join(w.dataDir, workDir)
}
