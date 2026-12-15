package litellm

import (
	_ "embed" // bundled.json
	"encoding/json"
	"fmt"
	"time"

	"cobranch.dev/internal/services/modelcatalog"
)

// bundledFile is the snapshot this release carries: LiteLLM's file at a commit, trimmed to what the catalog reads
// (Trim), which snapshot/refresh.sh writes.
//
//go:embed bundled.json
var bundledFile []byte

// SnapshotFile is the snapshot's file: the LiteLLM commit it was read from, when, and the trimmed file.
type SnapshotFile struct {
	LiteLLMCommit string          `json:"liteLLMCommit"`
	TakenAt       time.Time       `json:"takenAt"`
	Models        json.RawMessage `json:"models"`
}

// Bundled reads the snapshot this release carries.
func Bundled() (modelcatalog.Snapshot, error) {
	return readSnapshot(bundledFile)
}

// readSnapshot reads a snapshot's file.
func readSnapshot(file []byte) (modelcatalog.Snapshot, error) {
	var f SnapshotFile
	if err := json.Unmarshal(file, &f); err != nil {
		return modelcatalog.Snapshot{}, fmt.Errorf("reading the bundled model catalog: %w", err)
	}
	models, err := Parse(f.Models)
	if err != nil {
		return modelcatalog.Snapshot{}, fmt.Errorf("reading the bundled model catalog: %w", err)
	}
	return modelcatalog.Snapshot{LiteLLMCommit: f.LiteLLMCommit, TakenAt: f.TakenAt, Models: models}, nil
}
