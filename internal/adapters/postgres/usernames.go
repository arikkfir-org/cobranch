package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
)

// maxUsernameTries is how many numberings of a username freeUsername tries before it gives up: a base that many
// principals hold numbered is one to change, not to count further.
const maxUsernameTries = 1000

// freeUsername is the first of base, base-2, base-3 and on (auth.NumberedUsername) that nobody holds and that isn't
// reserved, for a new principal to take in q's transaction
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/usernames.mdx, "A username").
func freeUsername(ctx context.Context, q *queries.Queries, base string) (string, error) {
	for n := 1; n <= maxUsernameTries; n++ {
		candidate := base
		if n > 1 {
			candidate = auth.NumberedUsername(base, n)
		}
		if slices.Contains(auth.ReservedUsernames, candidate) {
			continue
		}
		taken, err := q.UsernameTaken(ctx, candidate)
		if err != nil {
			return "", fmt.Errorf("finding whether %s is taken: %w", candidate, err)
		}
		if !taken {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("finding a free username like %s: %d numberings are taken", base, maxUsernameTries)
}

// usernameTaken is err, or auth.ErrUsernameTaken when the unique index on usernames refused it.
func usernameTaken(err error) error {
	var conflict *ConflictError
	if errors.As(err, &conflict) && conflict.Constraint == "principals_username" {
		return auth.ErrUsernameTaken
	}
	return err
}

// SetUsername gives user userID username, from version or from any version for auth.AnyVersion, works out again the
// status of the branches that require the username they leave or the one they take, and answers them as they now are;
// auth.ErrUsernameTaken when another principal holds it, auth.ErrChanged when they changed since version (auth.Store).
func (s *AuthStore) SetUsername(ctx context.Context, userID uuid.UUID, version int64, username string) (auth.User, error) {
	var out auth.User
	err := s.transact(ctx, "changing the username", userID, func(ctx context.Context, q *queries.Queries) error {
		before, err := q.Principal(ctx, userID)
		if err != nil {
			return fmt.Errorf("reading the user: %w", err)
		}
		_, err = q.SetUsername(ctx, &username, userID, version)
		if errors.Is(err, pgx.ErrNoRows) {
			return auth.ErrChanged
		}
		if err != nil {
			return fmt.Errorf("setting the username: %w", err)
		}
		if err := restatusNaming(ctx, q, derefString(before.Username), username); err != nil {
			return err
		}
		if err := event(ctx, q, userID, "user.username_changed", userID, map[string]any{"username": username}); err != nil {
			return err
		}
		row, err := q.Principal(ctx, userID)
		if err != nil {
			return fmt.Errorf("reading the user: %w", err)
		}
		out = userOf(row)
		emails, err := q.Emails(ctx, userID)
		if err != nil {
			return fmt.Errorf("listing the user's emails: %w", err)
		}
		for _, e := range emails {
			out.Emails = append(out.Emails, auth.Email{Email: e.Email, Verified: e.Verified})
		}
		return nil
	})
	return out, usernameTaken(err)
}

// UsernameTaken reports whether a principal holds username (auth.Store).
func (s *AuthStore) UsernameTaken(ctx context.Context, username string) (bool, error) {
	taken, err := s.db.Everywhere("finding whether a username is taken: usernames are installation-wide").UsernameTaken(ctx, username)
	if err != nil {
		return false, fmt.Errorf("finding whether %s is taken: %w", username, err)
	}
	return taken, nil
}
