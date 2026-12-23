package code

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// RestoreRequest is the restoring of an archived branch that the Git server records as a push for By: branch ID comes
// back as the live branch Branch, from nothing to Head, the head it was archived at, past merge requirements when
// Bypass.
type RestoreRequest struct {
	ID     uuid.UUID
	Branch string
	Head   string
	By     uuid.UUID
	Bypass bool
}

// RestoreError is the restoring of a branch that Cobranch won't make, with the code and the words its requester sees.
type RestoreError struct {
	Code    string
	Message string
}

func (e *RestoreError) Error() string {
	return e.Message
}

// The codes of the restorings Cobranch won't make.
const (
	// RestoreNameTaken is a restoring under a name a live branch has: it takes another name.
	RestoreNameTaken = "branch.name_taken"
	// RestoreRefused is a restoring that the push recording it breaks a rule of, such as the merge requirements of
	// its name, or of a branch that isn't archived at that head any more; or one that other pushes kept overtaking.
	RestoreRefused = "branch.refused"
)

// validRestoreName checks the name a branch is restored under: a branch's name, besides the default branch's, which no
// archived branch ever had.
func validRestoreName(name string) error {
	switch {
	case ValidateRef(name) != nil, shaPattern.MatchString(name):
		return &orgs.ValidationError{Field: "name", Code: "name.invalid", Message: "a branch's name"}
	case name == git.DefaultBranch:
		return &orgs.ValidationError{Field: "name", Code: "name.default", Message: name + " is the branch every other merges into: no branch is restored as it"}
	}
	return nil
}

// RestoreBranch brings one of the repository's archived branches back for v as the same branch, live again under
// name, or under the name it was archived with for "", and answers that name once the Git server recorded a push that
// creates its ref at the head it was archived at
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.mdx, "Restoring"). It takes
// repo.read to find the branch, repos.ErrNotFound for an ID no archived branch of the repository has, and repo.push to
// restore it; the push passes merge requirements only for a requester who holds repo.bypass. A restoring Cobranch
// won't make is a *RestoreError: under a name a live branch has, RestoreNameTaken, unless that branch is the one
// restored, which another restoring brought back meanwhile: RestoreRefused.
func (s *Service) RestoreBranch(ctx context.Context, v Viewer, repoID, id uuid.UUID, name string) (string, error) {
	ctx, span := tracer.Start(ctx, "code.Service.RestoreBranch")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch.id", id.String()),
		attribute.String("cobranch.branch", name))
	permissions, err := s.holds(ctx, v, repoID)
	if err != nil {
		return "", recordFailure(span, "restoring the branch", err)
	}
	b, err := s.store.ArchivedBranch(ctx, repoID, id)
	if err != nil {
		return "", recordFailure(span, "restoring the branch", fmt.Errorf("reading the archived branch: %w", err))
	}
	if !slices.Contains(permissions, repos.PermPush) {
		return "", fmt.Errorf("%w: %s on the repository", auth.ErrForbidden, repos.PermPush)
	}
	if name == "" {
		name = b.Name
	}
	if err := validRestoreName(name); err != nil {
		return "", err
	}
	req := RestoreRequest{ID: b.ID, Branch: name, Head: b.Head, By: v.ID, Bypass: slices.Contains(permissions, repos.PermBypass)}
	err = s.objects.RestoreBranch(ctx, repoID, req)
	var refused *RestoreError
	if errors.As(err, &refused) && refused.Code == RestoreNameTaken {
		err = s.restoredMeanwhile(ctx, repoID, b, err)
	}
	if errors.As(err, &refused) {
		return "", fmt.Errorf("restoring %s as %s: %w", b.Name, name, err)
	}
	if err != nil {
		return "", recordFailure(span, "restoring the branch", fmt.Errorf("at %s: %w", b.Head, err))
	}
	return name, nil
}

// restoredMeanwhile answers taken, the Git server's answer that a live branch has the name b is restored under, as
// RestoreRefused when b is archived no longer: the live branch is b, which another restoring brought back while this
// one was on its way. The Git server knows branches by name only, so the store tells them apart.
func (s *Service) restoredMeanwhile(ctx context.Context, repoID uuid.UUID, b ArchivedBranch, taken error) error {
	_, err := s.store.ArchivedBranch(ctx, repoID, b.ID)
	switch {
	case errors.Is(err, repos.ErrNotFound):
		return &RestoreError{Code: RestoreRefused, Message: b.Name + " was restored meanwhile, by another restoring"}
	case err != nil:
		return fmt.Errorf("reading the archived branch again: %w", err)
	}
	return taken
}
