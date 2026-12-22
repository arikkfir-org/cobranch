package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/chats"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/repos"
)

// Reviews lists at most limit of the reviews on one of the repository's commits in the order they were submitted, after
// the one named after unless it is uuid.Nil, or repos.ErrNotFound when it holds no such commit (code.Store).
func (s *CodeStore) Reviews(ctx context.Context, repoID uuid.UUID, sha string, after uuid.UUID, limit int) ([]code.Review, error) {
	if _, err := s.db.Of(Repositories, repoID).CommitOrg(ctx, repoID, sha); errors.Is(err, pgx.ErrNoRows) {
		return nil, repos.ErrNotFound
	} else if err != nil {
		return nil, fmt.Errorf("finding commit %s: %w", sha, err)
	}
	params := queries.ReviewsPageParams{RepoID: repoID, Sha: sha, Lim: int32(min(limit, code.MaxPageSize+1))}
	if after != uuid.Nil {
		params.After = &after
	}
	rows, err := s.db.Of(Repositories, repoID).ReviewsPage(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("reading the reviews of commit %s: %w", sha, err)
	}
	out := make([]code.Review, 0, len(rows))
	for _, r := range rows {
		out = append(out, reviewOf(r.Review, r.ReviewerDisplayName, r.ReviewerUsername, r.ReviewerKind))
	}
	return out, nil
}

// Review finds one of the repository's reviews, or repos.ErrNotFound (code.Store).
func (s *CodeStore) Review(ctx context.Context, repoID, id uuid.UUID) (code.Review, error) {
	row, err := s.db.Of(Repositories, repoID).ReviewOf(ctx, repoID, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return code.Review{}, repos.ErrNotFound
	}
	if err != nil {
		return code.Review{}, fmt.Errorf("finding review %s: %w", id, err)
	}
	return reviewOf(row.Review, row.ReviewerDisplayName, row.ReviewerUsername, row.ReviewerKind), nil
}

// SubmitReview records actor's review of the repository's commit in one transaction that acts for actor: it opens the
// review's comments as threads of the chat of the branch it names, appends event review.submitted and works out again
// the status of the branches at the commit (code.Store). A branch archived since the service found it is
// chats.ErrBranchArchived.
func (s *CodeStore) SubmitReview(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, sha string, in code.ReviewInput) (code.Review, error) {
	var out code.Review
	err := s.db.Of(Repositories, repoID).Transact(ctx, "submitting the review", actor, func(ctx context.Context, q *queries.Queries) error {
		orgID, err := q.CommitOrg(ctx, repoID, sha)
		if errors.Is(err, pgx.ErrNoRows) {
			return repos.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("finding commit %s: %w", sha, err)
		}
		follows, err := lockForTriggers(ctx, q, repoID, sha, jobs.EventReview)
		if err != nil {
			return err
		}
		id, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("naming the review: %w", err)
		}
		if _, err := q.InsertReview(ctx, queries.InsertReviewParams{ID: id, OrgID: orgID, RepoID: repoID, Sha: sha, ReviewerID: &actor,
			State: string(in.State), Body: in.Body}); err != nil {
			return fmt.Errorf("recording the review: %w", err)
		}
		branchID, err := openComments(ctx, q, actor, repoID, id, in)
		if err != nil {
			return err
		}
		row, err := q.ReviewOf(ctx, repoID, id)
		if err != nil {
			return fmt.Errorf("reading review %s back: %w", id, err)
		}
		out = reviewOf(row.Review, row.ReviewerDisplayName, row.ReviewerUsername, row.ReviewerKind)
		details := map[string]any{"repo": repoID, "sha": sha, "state": in.State}
		if err := orgEvent(ctx, q, &orgID, actor, "review.submitted", id, details); err != nil {
			return err
		}
		if err := restatusCommented(ctx, q, repoID, branchID, &sha); err != nil || !follows {
			return err
		}
		return queueBranchRuns(ctx, q, jobs.Event{Kind: jobs.EventReview, RepoID: repoID, SHA: sha, State: string(in.State), ActorID: actor})
	})
	return out, err
}

// openComments opens the comments of the review reviewID names as threads of the chat of the repository's branch that
// in names, which it holds for the rest of the transaction, each anchored with its first message, and appends their
// events, and answers the branch's ID, uuid.Nil without comments. A branch that is gone, or archived, is
// chats.ErrBranchArchived: an archived branch takes no review.
func openComments(ctx context.Context, q *queries.Queries, actor, repoID, reviewID uuid.UUID, in code.ReviewInput) (uuid.UUID, error) {
	if len(in.Comments) == 0 {
		return uuid.Nil, nil
	}
	row, err := q.ChatSubject(ctx, repoID, in.Branch)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, chats.ErrBranchArchived
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("finding branch %s: %w", in.Branch, err)
	}
	subj := chatSubjectOf(row)
	if err := holdChat(ctx, q, subj); err != nil {
		return uuid.Nil, err
	}
	if archived, err := q.BranchArchived(ctx, subj.BranchID); err != nil {
		return uuid.Nil, fmt.Errorf("reading whether branch %s is archived: %w", in.Branch, err)
	} else if archived {
		return uuid.Nil, chats.ErrBranchArchived
	}
	for _, c := range in.Comments {
		id, err := uuid.NewV7()
		if err != nil {
			return uuid.Nil, fmt.Errorf("naming the comment's thread: %w", err)
		}
		messageID, err := uuid.NewV7()
		if err != nil {
			return uuid.Nil, fmt.Errorf("naming the comment's message: %w", err)
		}
		if _, err := insertThread(ctx, q, chats.Poster{ID: actor}, subj, id, messageID, &c.Anchor, &reviewID, chats.MessageContent{Body: c.Body}); err != nil {
			return uuid.Nil, err
		}
		if err := chatChanged(ctx, q, actor, subj, chats.ThreadStarted, chatEvent{Thread: id, Message: &messageID}); err != nil {
			return uuid.Nil, err
		}
	}
	return subj.BranchID, nil
}

// reviewsAt lists the reviews on those of the repository's commits that shas name, by commit, each commit's in the
// order they were submitted.
func reviewsAt(ctx context.Context, q *queries.Queries, repoID uuid.UUID, shas []string) (map[string][]code.Review, error) {
	if len(shas) == 0 {
		return nil, nil
	}
	rows, err := q.ReviewsOf(ctx, repoID, shas)
	if err != nil {
		return nil, fmt.Errorf("reading the reviews: %w", err)
	}
	out := map[string][]code.Review{}
	for _, r := range rows {
		out[r.Review.Sha] = append(out[r.Review.Sha], reviewOf(r.Review, r.ReviewerDisplayName, r.ReviewerUsername, r.ReviewerKind))
	}
	return out, nil
}

// authorsAt lists who is behind those of the repository's commits that shas name, by commit: the principal behind its
// author, when the push worker mapped one, and the pusher who first brought it, while they are there.
func authorsAt(ctx context.Context, q *queries.Queries, repoID uuid.UUID, shas []string) (map[string][]uuid.UUID, error) {
	rows, err := q.HeadAuthors(ctx, repoID, shas)
	if err != nil {
		return nil, fmt.Errorf("reading who is behind the commits: %w", err)
	}
	out := map[string][]uuid.UUID{}
	for _, r := range rows {
		for _, id := range []*uuid.UUID{r.AuthorID, r.PusherID} {
			if id != nil {
				out[r.Sha] = append(out[r.Sha], *id)
			}
		}
	}
	return out, nil
}

// reviewOf is the domain's view of a reviews row, with the display name, username and kind of its reviewer.
func reviewOf(r queries.Review, displayName, username, kind *string) code.Review {
	out := code.Review{ID: r.ID, SHA: r.Sha, State: code.ReviewState(r.State), Body: r.Body,
		Reviewer: principalOf(r.ReviewerID, displayName, username), SubmittedAt: r.SubmittedAt}
	if kind != nil {
		out.ReviewerKind = auth.Kind(*kind)
	}
	return out
}
