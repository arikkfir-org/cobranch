package issues

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// MaxImportedMessages is the most messages an imported issue's comments hold, their replies included.
const MaxImportedMessages = 1000

// MaxImportedNumber is the largest number an imported issue may have. It leaves the issues created after it over a
// billion more: the database keeps a number as a 32-bit integer.
const MaxImportedNumber = 1_000_000_000

// ErrNumberTaken is an import under a number that another issue of the organization has.
var ErrNumberTaken = errors.New("another issue has this number")

// ImportedIssue is an issue brought in from elsewhere: what creates an issue, and what it was there. Its creator, and
// the authors of its comments, are members or agents of the organization.
type ImportedIssue struct {
	Input
	Number    int
	CreatorID uuid.UUID
	CreatedAt time.Time
	// UpdatedAt is when it last changed. The zero time is when it closed, or when it was created if it is open.
	UpdatedAt time.Time
	// ClosedAt is when it closed, which a closed status needs and an open one refuses; nil for none.
	ClosedAt *time.Time
	Comments []ImportedComment
}

// ImportedMessage is a comment, or a reply to one, as its author wrote it elsewhere.
type ImportedMessage struct {
	// ID is the message's, which the service picks.
	ID        uuid.UUID
	AuthorID  uuid.UUID
	CreatedAt time.Time
	Body      string
}

// ImportedComment is a comment with the replies to it: a thread of the issue's chat.
type ImportedComment struct {
	ImportedMessage
	// ThreadID is the thread's, which the service picks.
	ThreadID uuid.UUID
	Replies  []ImportedMessage
}

// Import records an issue brought in from elsewhere, with its number, its creator, its dates and its comments, all of
// it or nothing; it takes issues.import, repo.read on the repository the issue belongs to, and reading the epic it is
// in. The audit log and event issue.imported name v. An agent it is assigned to gets no task: an import starts no work.
func (s *Service) Import(ctx context.Context, v Viewer, orgID uuid.UUID, in ImportedIssue) (Issue, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Import")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", in.Number))
	if err := s.require(ctx, v, orgID, PermImport); err != nil {
		return Issue{}, recordFailure(span, "importing the issue", err)
	}
	in, err := validateImported(in, s.now())
	if err != nil {
		return Issue{}, err
	}
	if err := s.checkWriters(ctx, orgID, in); err != nil {
		return Issue{}, recordFailure(span, "importing the issue", err)
	}
	r, err := s.reachOrNone(ctx, v, orgID)
	if err != nil {
		return Issue{}, recordFailure(span, "importing the issue", err)
	}
	issue, err := s.issueFrom(ctx, v, orgID, in.Input, repos.PermRead, r)
	if err != nil {
		return Issue{}, recordFailure(span, "importing the issue", err)
	}
	issue.Number, issue.CreatedBy = in.Number, &Principal{ID: in.CreatorID}
	issue.CreatedAt, issue.UpdatedAt, issue.ClosedAt = in.CreatedAt, in.UpdatedAt, in.ClosedAt
	comments, err := identified(in.Comments)
	if err != nil {
		return Issue{}, recordFailure(span, "importing the issue", err)
	}
	storedIssue, err := s.store.Import(ctx, v.ID, issue, comments)
	if err != nil {
		return Issue{}, recordFailure(span, "importing the issue", err)
	}
	readable, err := s.readable(ctx, v, orgID)
	if err != nil {
		return Issue{}, recordFailure(span, "importing the issue", err)
	}
	if storedIssue, err = s.current(ctx, storedIssue); err != nil {
		return Issue{}, recordFailure(span, "importing the issue", err)
	}
	return s.rendered(ctx, shown(marked(storedIssue, r), readable))
}

// validateImported normalizes in, or refuses it: its fields as Validate does, a number an issue can have, dates in
// order and none after now, and its comments.
func validateImported(in ImportedIssue, now time.Time) (ImportedIssue, error) {
	var err error
	if in.Input, err = Validate(in.Input); err != nil {
		return in, err
	}
	if in.Number < 1 || in.Number > MaxImportedNumber {
		return in, &orgs.ValidationError{Field: "number", Code: "number.invalid", Message: fmt.Sprintf("an imported issue's number is from 1 to %d", MaxImportedNumber)}
	}
	if in.Status.Closed() != (in.ClosedAt != nil) {
		return in, &orgs.ValidationError{Field: "closedAt", Code: "closedAt.invalid", Message: "a closed issue has the time it closed, and an open one has none"}
	}
	if in.UpdatedAt.IsZero() {
		in.UpdatedAt = in.CreatedAt
		if in.ClosedAt != nil {
			in.UpdatedAt = *in.ClosedAt
		}
	}
	if err := validateTime("createdAt", in.CreatedAt, time.Unix(0, 0), now); err != nil {
		return in, err
	}
	if err := validateTime("updatedAt", in.UpdatedAt, in.CreatedAt, now); err != nil {
		return in, err
	}
	if in.ClosedAt != nil {
		if err := validateTime("closedAt", *in.ClosedAt, in.CreatedAt, now); err != nil {
			return in, err
		}
	}
	return in, validateComments(in.Comments, now)
}

// validateTime refuses a time before from or after now.
func validateTime(field string, at, from, now time.Time) error {
	if at.Before(from) || at.After(now) {
		return &orgs.ValidationError{Field: field, Code: "time.invalid", Message: "a time from " + from.UTC().Format(time.RFC3339) + " until now"}
	}
	return nil
}

// validateComments refuses more than MaxImportedMessages messages, one that says nothing or too much, one from the
// future, and a reply from before its comment.
func validateComments(comments []ImportedComment, now time.Time) error {
	messageCount := len(comments)
	for i, c := range comments {
		messageCount += len(c.Replies)
		field := fmt.Sprintf("comments[%d]", i)
		if err := validateMessage(field, c.ImportedMessage, time.Unix(0, 0), now); err != nil {
			return err
		}
		for j, r := range c.Replies {
			if err := validateMessage(fmt.Sprintf("%s.replies[%d]", field, j), r, c.CreatedAt, now); err != nil {
				return err
			}
		}
	}
	if messageCount > MaxImportedMessages {
		return &orgs.ValidationError{Field: "comments", Code: "comments.too_many",
			Message: fmt.Sprintf("an import carries at most %d comments and replies", MaxImportedMessages)}
	}
	return nil
}

func validateMessage(field string, m ImportedMessage, from, now time.Time) error {
	if err := validateTime(field+".createdAt", m.CreatedAt, from, now); err != nil {
		return err
	}
	return code.ValidateMessage(field+".body", m.Body) //nolint:wrapcheck // a validation error is the caller's answer as it is
}

// checkWriters refuses an import whose creator, or a comment's author, is neither a member nor an agent of the
// organization, naming the first who isn't.
func (s *Service) checkWriters(ctx context.Context, orgID uuid.UUID, in ImportedIssue) error {
	checkedIDs := map[uuid.UUID]bool{}
	check := func(id uuid.UUID, field string) error {
		if checkedIDs[id] {
			return nil
		}
		checkedIDs[id] = true
		_, err := s.store.Assignee(ctx, orgID, id)
		if errors.Is(err, ErrNotFound) {
			return &orgs.ValidationError{Field: field, Code: "writer.invalid", Message: "not a member or an agent of this organization"}
		}
		if err != nil {
			return fmt.Errorf("finding the principal of %s: %w", field, err)
		}
		return nil
	}
	if err := check(in.CreatorID, "creatorID"); err != nil {
		return err
	}
	for i, c := range in.Comments {
		if err := check(c.AuthorID, fmt.Sprintf("comments[%d].authorID", i)); err != nil {
			return err
		}
		for j, r := range c.Replies {
			if err := check(r.AuthorID, fmt.Sprintf("comments[%d].replies[%d].authorID", i, j)); err != nil {
				return err
			}
		}
	}
	return nil
}

// identified is comments with an ID for each thread and message, which keep the order of those of one time.
func identified(comments []ImportedComment) ([]ImportedComment, error) {
	out := make([]ImportedComment, 0, len(comments))
	for i, c := range comments {
		var err error
		if c.ThreadID, err = idAt(c.CreatedAt, i); err != nil {
			return nil, err
		}
		if c.ID, err = idAt(c.CreatedAt, 0); err != nil {
			return nil, err
		}
		replies := make([]ImportedMessage, 0, len(c.Replies))
		for j, r := range c.Replies {
			if r.ID, err = idAt(r.CreatedAt, j+1); err != nil {
				return nil, err
			}
			replies = append(replies, r)
		}
		c.Replies = replies
		out = append(out, c)
	}
	return out, nil
}

// idAt is a new UUIDv7 of the time at, not of now, since a chat lists its threads by their IDs. Of two of one
// millisecond, the one of the greater position, below 4096, comes later.
func idAt(at time.Time, position int) (uuid.UUID, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, fmt.Errorf("making an ID: %w", err)
	}
	// A UUIDv7 starts with 48 bits of milliseconds, 4 of the version and 12 that may order those of one millisecond.
	binary.BigEndian.PutUint64(id[:8], uint64(at.UnixMilli())<<16|7<<12|uint64(position)) //nolint:gosec // the time is after 1970
	return id, nil
}
