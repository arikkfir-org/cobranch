package issues

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/live"
	"cobranch.dev/internal/services/orgs"
)

// WithNotifier has the service's followers read an organization's issues again as soon as n says something of the
// organization's changed; without it, they read them once a minute.
func (s *Service) WithNotifier(n live.Notifier) *Service {
	s.notifier = n
	return s
}

// FollowList sends the page of the organization's issues that req asks for, as List answers it, at once, then again
// each time it changes (an issue created, changed, closed, assigned or deleted, a label renamed, the task or branch an
// issue shows moving on, the view changed), until ctx ends or a read fails, and then closes the channel. The issue
// lists and the sidebar follow it.
func (s *Service) FollowList(ctx context.Context, v Viewer, orgID uuid.UUID, req ListRequest) (<-chan Page, error) {
	pages, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) (Page, error) {
		page, err := s.List(ctx, v, orgID, req)
		return page, gone(err)
	}, orgID)
	return pages, wrap("following the issues", err)
}

// FollowGroups sends how many of the organization's issues req's list holds in each of its groups, as Groups counts
// them, at once, then again each time that changes, as FollowList does, until ctx ends or a read fails, and then
// closes the channel. A view's group headers follow it.
func (s *Service) FollowGroups(ctx context.Context, v Viewer, orgID uuid.UUID, req ListRequest) (<-chan Groups, error) {
	groups, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) (Groups, error) {
		groups, err := s.Groups(ctx, v, orgID, req)
		return groups, gone(err)
	}, orgID)
	return groups, wrap("following the issues' groups", err)
}

// FollowIssue sends one of the organization's issues, as Get answers it, at once, then again each time it changes,
// until ctx ends or a read fails (the issue deleted among them), and then closes the channel. The issue's page follows
// it.
func (s *Service) FollowIssue(ctx context.Context, v Viewer, orgID uuid.UUID, number int) (<-chan Issue, error) {
	issue, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) (Issue, error) {
		issue, err := s.Get(ctx, v, orgID, number)
		return issue, gone(err)
	}, orgID)
	return issue, wrap("following the issue", err)
}

// FollowActivity sends what happened to one of the organization's issues, as Activity lists it, at once, then again
// each time something more does (a change, a branch linked, a task's progress), until ctx ends or a read fails, and
// then closes the channel. The issue's page follows it.
func (s *Service) FollowActivity(ctx context.Context, v Viewer, orgID uuid.UUID, number int) (<-chan []Event, error) {
	events, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) ([]Event, error) {
		events, err := s.Activity(ctx, v, orgID, number)
		return events, gone(err)
	}, orgID)
	return events, wrap("following the issue's activity", err)
}

// FollowBranches sends the branches linked to one of the organization's issues, as Branches lists them, at once, then
// again each time they change (one linked or unlinked, pushed to, merged or deleted), until ctx ends or a read fails,
// and then closes the channel. The issue's page follows them.
func (s *Service) FollowBranches(ctx context.Context, v Viewer, orgID uuid.UUID, number int) (<-chan []LinkedBranch, error) {
	branches, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) ([]LinkedBranch, error) {
		branches, err := s.Branches(ctx, v, orgID, number)
		return branches, gone(err)
	}, orgID)
	return branches, wrap("following the issue's branches", err)
}

// FollowRelations sends the relations of one of the organization's issues, as Relations lists them, at once, then
// again each time they change (one added or removed, or another issue's title or status changing), until ctx ends or a
// read fails, and then closes the channel. The issue's page follows them.
func (s *Service) FollowRelations(ctx context.Context, v Viewer, orgID uuid.UUID, number int) (<-chan []Relation, error) {
	relations, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) ([]Relation, error) {
		relations, err := s.Relations(ctx, v, orgID, number)
		return relations, gone(err)
	}, orgID)
	return relations, wrap("following the issue's relations", err)
}

// FollowAccess sends whom one of the organization's issues is shared with, as Access lists them, at once, then again
// each time that changes, until ctx ends or a read fails, and then closes the channel. The issue's page follows it.
func (s *Service) FollowAccess(ctx context.Context, v Viewer, orgID uuid.UUID, number int) (<-chan []Grant, error) {
	grants, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) ([]Grant, error) {
		grants, err := s.Access(ctx, v, orgID, number)
		return grants, gone(err)
	}, orgID)
	return grants, wrap("following who the issue is shared with", err)
}

// FollowArtifacts sends the artifacts on one of the organization's issues, as Artifacts lists them, at once, then again
// each time they change (one attached, opened, closed, taken off, revised or shared), until ctx ends or a read fails, and
// then closes the channel. The issue's page follows them.
func (s *Service) FollowArtifacts(ctx context.Context, v Viewer, orgID uuid.UUID, number int) (<-chan []AttachedArtifact, error) {
	list, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) ([]AttachedArtifact, error) {
		list, err := s.Artifacts(ctx, v, orgID, number)
		return list, gone(err)
	}, orgID)
	return list, wrap("following the issue's artifacts", err)
}

// FollowBranchLinks sends the issues a repository's branch works on, as OfBranch lists them, at once, then again each
// time they change (the branch linked to an issue, unlinked, or its verb changed), until ctx ends or a read fails, and
// then closes the channel. It follows the repository, which a link names (migration 00076): a branch's page follows it
// beside the branch, and the issues' own titles and statuses show at the page's next ask.
func (s *Service) FollowBranchLinks(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, name string) (<-chan []Link, error) {
	links, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) ([]Link, error) {
		links, err := s.OfBranch(ctx, v, orgID, repoID, name)
		return links, gone(err)
	}, repoID)
	return links, wrap("following the branch's issues", err)
}

// FollowArchivedBranchLinks sends the issues an archived branch of the organization's repository worked on, as
// OfArchivedBranch lists them, at once, then again each time they change (an issue renamed, moved to another status or
// priority, or deleted: the links themselves are the archived branch's for good), until ctx ends or a read fails, and
// then closes the channel. It follows the organization, which an issue's change names: an archived branch's page
// follows it beside the branch, so what it shows of the issues is never older than the issues.
func (s *Service) FollowArchivedBranchLinks(ctx context.Context, v Viewer, orgID, repoID, branchID uuid.UUID) (<-chan []Link, error) {
	links, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) ([]Link, error) {
		links, err := s.OfArchivedBranch(ctx, v, orgID, repoID, branchID)
		return links, gone(err)
	}, orgID)
	return links, wrap("following the archived branch's issues", err)
}

// gone marks err live.ErrGone when it says that what a follower reads is gone or no longer the viewer's to read (the
// issue deleted, the organization or the viewer's access to it), so that the follower stops without reporting a
// failure.
func gone(err error) error {
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrViewNotFound) || errors.Is(err, orgs.ErrNotFound) || errors.Is(err, auth.ErrForbidden) {
		return fmt.Errorf("%w: %w", live.ErrGone, err)
	}
	return err
}
