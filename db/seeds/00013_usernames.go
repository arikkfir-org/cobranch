package seeds

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"cobranch.dev/db/seeds/queries"
)

// usernames gives the demo users their emails' names as usernames: they sign in without signing up, which is where
// everyone else is given one (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/usernames.mdx).
// On a demo installation upgraded in place, the migration that brought usernames gave them the same ones already, and
// this changes nothing.
func usernames(ctx context.Context, tx *sql.Tx) error {
	q := queries.New(tx)
	for _, u := range append(append([]demoUser{}, demoUsers...), demoAdmin) {
		username, _, _ := strings.Cut(u.email, "@")
		if err := q.SetDemoUsername(ctx, username, u.id); err != nil {
			return fmt.Errorf("giving %s a username: %w", u.subject, err)
		}
	}
	return nil
}
