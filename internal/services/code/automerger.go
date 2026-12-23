package code

import (
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// autoMergeLease is how long a claim holds a queued merge or a candidate, longer than building and recording a merge
// mostly takes: a Git server that stops while it holds one leaves it to another once the claim lapses.
const autoMergeLease = 2 * time.Minute

// QueuedMerge is the merge a branch's auto-merge waits for the merge queue to make, as a Git server claimed it: the
// branch, the head it stood Ready at, and the auto-merge's holder, method and version as they were when it was claimed.
type QueuedMerge struct {
	BranchID uuid.UUID
	OrgID    uuid.UUID
	RepoID   uuid.UUID
	Branch   string
	Head     string
	// Holder is who the merge is for, with their kind and whether they are suspended.
	Holder auth.Principal
	// HolderEmail is the first email the holder holds verified, which the merge's commit writes; "" for none.
	HolderEmail string
	Method      MergeMethod
	Version     int64
}
