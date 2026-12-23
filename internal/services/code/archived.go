package code

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/orgs"
)

// ArchivedBranchDiff is an archived branch's change as it was when archived: from the merge base of the default
// branch's tip then and its head to its head, or, for one that merged at its head, from the tip its merge was made
// onto, so it still shows what it merged. It takes repo.read, answers repos.ErrNotFound for an ID no archived branch
// of the repository has, and branch.no_base for one archived while the repository had no default branch. filter
// holds it to what it names, as DiffFilter has it. The archived branch's page shows it as Files changed.
func (s *Service) ArchivedBranchDiff(ctx context.Context, v Viewer, repoID, id uuid.UUID, filter DiffFilter) (Diff, error) {
	ctx, span := tracer.Start(ctx, "code.Service.ArchivedBranchDiff")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch.id", id.String()),
		attribute.Int("cobranch.diff.path_count", len(filter.Paths)), attribute.Bool("cobranch.diff.whitespace_ignored", filter.WhitespaceIgnored))
	req, err := s.archivedDiffRequest(ctx, v, repoID, id)
	if err != nil {
		return Diff{}, recordFailure(span, "reading the archived branch's diff", err)
	}
	if req.Paths, err = diffPaths(filter.Paths); err != nil {
		return Diff{}, err
	}
	req.WhitespaceIgnored = filter.WhitespaceIgnored
	d, err := s.objects.Diff(ctx, repoID, req)
	if err != nil {
		return Diff{}, recordFailure(span, "reading the archived branch's diff", err)
	}
	return d, nil
}

// ArchivedBranchDiffCounts is how much an archived branch's change, as ArchivedBranchDiff reckons it, changes: its
// files and lines, counted without reading their hunks; it takes repo.read.
func (s *Service) ArchivedBranchDiffCounts(ctx context.Context, v Viewer, repoID, id uuid.UUID) (DiffCounts, error) {
	ctx, span := tracer.Start(ctx, "code.Service.ArchivedBranchDiffCounts")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch.id", id.String()))
	req, err := s.archivedDiffRequest(ctx, v, repoID, id)
	if err != nil {
		return DiffCounts{}, recordFailure(span, "counting the archived branch's diff", err)
	}
	req.CountsOnly = true
	d, err := s.objects.Diff(ctx, repoID, req)
	if err != nil {
		return DiffCounts{}, recordFailure(span, "counting the archived branch's diff", err)
	}
	return DiffCounts{Base: d.Base, BaseTip: d.BaseTip, Head: d.Head, Files: len(d.Files) + d.FilesLeftOut, Additions: d.Additions,
		Deletions: d.Deletions}, nil
}

// archivedDiffRequest is the diff of an archived branch the viewer reads: from the merge base of the default branch's
// tip when it was archived and its head to its head, or from the tip its merge was made onto for one that merged at
// its head, as branchDiffRequest reckons a live branch's.
func (s *Service) archivedDiffRequest(ctx context.Context, v Viewer, repoID, id uuid.UUID) (DiffRequest, error) {
	if err := s.requireRead(ctx, v, repoID); err != nil {
		return DiffRequest{}, err
	}
	b, err := s.store.ArchivedBranch(ctx, repoID, id)
	if err != nil {
		return DiffRequest{}, fmt.Errorf("finding archived branch %s: %w", id, err)
	}
	base := b.Base
	if b.Merged() && b.Merge.Base != "" {
		base = b.Merge.Base
	}
	if base == "" {
		return DiffRequest{}, &orgs.ValidationError{Field: "id", Code: "branch.no_base",
			Message: "the repository had no default branch when this one was archived, so it has no diff"}
	}
	return DiffRequest{Base: base, Head: b.Head, FromMergeBase: true}, nil
}

// ArchivedBranchDeliveries lists a page of an archived branch's deliveries of kinds, or of every kind when it is
// empty, newest first, before the delivery numbered before (0 for the newest): those of every environment it had,
// queued before another branch took its name, the teardowns its archiving queued included. It takes repo.read, and answers repos.ErrNotFound for an ID no archived
// branch of the repository has. limit 0 asks for DefaultPageSize. The archived branch's page shows it as Environment.
func (s *Service) ArchivedBranchDeliveries(ctx context.Context, v Viewer, repoID, id uuid.UUID, kinds []DeliveryKind, before int64,
	limit int) (DeliveryPage, error) {
	ctx, span := tracer.Start(ctx, "code.Service.ArchivedBranchDeliveries")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch.id", id.String()))
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return DeliveryPage{}, recordFailure(span, "reading the archived branch's deliveries", err)
	}
	limit, err = deliveriesLimit(kinds, before, limit)
	if err != nil {
		return DeliveryPage{}, err
	}
	if _, err := s.store.ArchivedBranch(ctx, repoID, id); err != nil {
		return DeliveryPage{}, recordFailure(span, "reading the archived branch's deliveries", err)
	}
	list, err := s.store.ArchivedBranchDeliveries(ctx, repoID, id, kinds, before, limit+1)
	if err != nil {
		return DeliveryPage{}, recordFailure(span, "reading the archived branch's deliveries", err)
	}
	page := deliveryPage(list, limit)
	if err := s.visitorPage(ctx, repoID, visiting, page); err != nil {
		return DeliveryPage{}, recordFailure(span, "reading the archived branch's deliveries", err)
	}
	return page, nil
}
