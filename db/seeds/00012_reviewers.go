package seeds

import (
	"context"
	"database/sql"
)

// reviewers seeded each demo organization's built-in AI reviewer until Cobranch had none
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/review-agents.mdx, "The built-in reviewer
// goes"). It seeds nothing now, and stays so that installations that applied it keep a known version; a demo
// installation that applied it keeps that agent, as an ordinary one.
func reviewers(context.Context, *sql.Tx) error {
	return nil
}
