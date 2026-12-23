package git

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
)

// ArchivePerRun is the most branches of one repository that Archive archives in a run, so that the teardowns of a
// repository with many branches due, such as those merged before its policy arrived, spread over the runs.
const ArchivePerRun = 5

// DueBranch is a live branch that its repository's archive policy names, at the head it was found at, and why.
type DueBranch struct {
	RepoID uuid.UUID
	Branch string
	Head   string
	Cause  ArchiveCause
}

// ArchiveStore finds the branches that the repositories' archive policies name: postgres.GitStore. A repository's
// policy is the archive key of its default branch's SettingsFile, or the default without one: merged branches at once,
// the others never
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.mdx, "The policy").
type ArchiveStore interface {
	// DueBranches lists at most perRepository of the live branches of each repository of a live organization that its
	// policy names at now, those due longest first: a branch merged at its head, the policy's time for merged branches
	// after its merge; any other, the policy's time for inactive ones after the last push to it, message in its
	// conversation or review of its head. Never the default branch, a branch the default branch's SettingsFile names,
	// or one that an agent task on it hasn't ended.
	DueBranches(ctx context.Context, now time.Time, perRepository int) ([]DueBranch, error)
	// MergedDue lists, as DueBranches finds them, those of the branches a push merged into the default branch that
	// their repository's policy names at now.
	MergedDue(ctx context.Context, pushID uuid.UUID, now time.Time) ([]DueBranch, error)
}

// WithArchiving returns a copy of s that also archives the branches the repositories' policies name, through store:
// the push worker's, which archives the branches each push merged, and the maintenance job's.
func (s *Service) WithArchiving(store ArchiveStore) *Service {
	c := *s
	c.archiveStore = store
	return &c
}

// ArchiveResult counts what archiving by the policies did.
type ArchiveResult struct {
	// ArchivedCount is how many branches it archived.
	ArchivedCount int
	// MovedCount is how many branches moved, or were archived by someone else, between finding them and archiving
	// them: it left them as they are, for the policy to weigh again.
	MovedCount int
}

// Archive archives the branches the repositories' policies name now, at most ArchivePerRun of each repository, each
// recorded as a push for Cobranch (auth.CobranchID), transport api, that removes its ref, with the policy's cause, so
// that its environments' teardown, its mirrors and its events follow as they follow a person's archiving
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.mdx, "The policy").
// Maintenance runs it hourly. It goes on past a branch it fails, returning every failure joined.
func (s *Service) Archive(ctx context.Context) (ArchiveResult, error) {
	ctx, span := tracer.Start(ctx, "git.Service.Archive")
	defer span.End()
	if s.archiveStore == nil {
		return ArchiveResult{}, recordFailure(span, errNoArchiving)
	}
	due, err := s.archiveStore.DueBranches(ctx, time.Now(), ArchivePerRun)
	if err != nil {
		return ArchiveResult{}, recordFailure(span, fmt.Errorf("finding the branches to archive: %w", err))
	}
	result, err := s.archiveAll(ctx, due)
	span.SetAttributes(attribute.Int("cobranch.git.archived", result.ArchivedCount), attribute.Int("cobranch.git.moved", result.MovedCount))
	if err != nil {
		return result, recordFailure(span, err)
	}
	return result, nil
}

// errNoArchiving is a Service without an ArchiveStore asked to archive by the policies.
var errNoArchiving = errors.New("no store to find the branches to archive")

// archiveMerged archives the branches push merged that their repository's policy archives by now: at once, by the
// default policy.
func (s *Service) archiveMerged(ctx context.Context, pushID uuid.UUID) error {
	ctx, span := tracer.Start(ctx, "git.Service.archiveMerged", trace.WithAttributes(attribute.String("cobranch.push.id", pushID.String())))
	defer span.End()
	due, err := s.archiveStore.MergedDue(ctx, pushID, time.Now())
	if err != nil {
		return recordFailure(span, fmt.Errorf("finding the branches push %s merged: %w", pushID, err))
	}
	result, err := s.archiveAll(ctx, due)
	span.SetAttributes(attribute.Int("cobranch.git.archived", result.ArchivedCount), attribute.Int("cobranch.git.moved", result.MovedCount))
	if err != nil {
		return recordFailure(span, err)
	}
	return nil
}

// archiveAll archives each branch of due, counting those archived and those that moved, past the failures, which it
// returns joined.
func (s *Service) archiveAll(ctx context.Context, due []DueBranch) (ArchiveResult, error) {
	var result ArchiveResult
	var errs []error
	for _, b := range due {
		archived, err := s.archiveDue(ctx, b)
		switch {
		case err != nil:
			errs = append(errs, err)
		case archived:
			result.ArchivedCount++
		default:
			result.MovedCount++
		}
	}
	return result, errors.Join(errs...)
}

// archiveDue records b's archiving as Cobranch's push, and reports whether it archived b: false when b moved since it
// was found, or its repository is gone, which leaves it as it is.
func (s *Service) archiveDue(ctx context.Context, b DueBranch) (bool, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return false, fmt.Errorf("making a push's ID: %w", err)
	}
	answer, err := s.Record(ctx, Push{ID: id, RepoID: b.RepoID, PusherID: auth.CobranchID, Transport: TransportAPI, ArchiveCause: b.Cause,
		Updates: []RefUpdate{{Name: "refs/heads/" + b.Branch, Old: b.Head, New: ZeroSHA}}, ReceivedAt: time.Now()})
	switch {
	case errors.Is(err, ErrNotFound):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("archiving branch %s of repository %s: %w", b.Branch, b.RepoID, err)
	case answer.Stale:
		return false, nil
	case !answer.Accepted:
		return false, fmt.Errorf("archiving branch %s of repository %s: refused: %s", b.Branch, b.RepoID, answer.Message)
	}
	return true, nil
}
