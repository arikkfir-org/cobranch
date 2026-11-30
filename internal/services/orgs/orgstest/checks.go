package orgstest

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/orgs"
)

var _ orgs.Checks = Checks(nil)

// Checks is a fake orgs.Checks that clears making anything public but the scopes it holds, each with why not: an
// organization's own content by the organization's ID, a repository by its own. The zero Checks clears everything.
type Checks map[uuid.UUID]string

// Cleared answers orgs.ErrNotCleared, saying why, for a scope c holds, and nil for any other.
func (c Checks) Cleared(_ context.Context, orgID, repoID uuid.UUID) error {
	scope := repoID
	if scope == uuid.Nil {
		scope = orgID
	}
	if why, held := c[scope]; held {
		return fmt.Errorf("%w: %s", orgs.ErrNotCleared, why)
	}
	return nil
}
