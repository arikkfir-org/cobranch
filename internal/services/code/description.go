package code

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// MaxDescription is the most characters a branch's description holds, as an issue's does.
const MaxDescription = 65536

// AnyDescription is the version of a change to whatever description a branch has.
const AnyDescription int64 = -1

// ErrDescriptionChanged answers a change to a branch's description that changed since the version it names.
var ErrDescriptionChanged = errors.New("the branch's description changed since it was read")

// BranchDescription is what a branch says of itself, as a pull request's description does: what it changes and why,
// in Markdown, which people who may push to its repository and its agents write, and everyone who reads the branch
// reads.
type BranchDescription struct {
	// Markdown is the description as written; "" for none.
	Markdown string
	// HTML is Markdown rendered, its relative links leading to the branch's files; "" without a renderer.
	HTML string
	// Version counts its changes, 0 for a branch never described: a change names it, to replace the description it
	// read and no other.
	Version int64
}

// DescriptionStore keeps branches' descriptions.
type DescriptionStore interface {
	// BranchDescription reads the description of the repository's live branch of name, and the branch's head:
	// repos.ErrNotFound for no such branch.
	BranchDescription(ctx context.Context, repoID uuid.UUID, name string) (BranchDescription, string, error)
	// ArchivedBranchDescription reads the description of one of the repository's archived branches by its ID, and its
	// head: repos.ErrNotFound for no such branch.
	ArchivedBranchDescription(ctx context.Context, repoID, id uuid.UUID) (BranchDescription, string, error)
	// DescribeBranch replaces the description of the repository's live branch of name with markdown, while its version
	// is version (AnyDescription for any), in a transaction that names actor, and answers it with the branch's head:
	// repos.ErrNotFound for no such branch, ErrDescriptionChanged for one at another version. The same transaction
	// makes the branch's links to issues follow the new description, as the issues domain says (issues.TextLinks).
	DescribeBranch(ctx context.Context, actor, repoID uuid.UUID, name string, version int64, markdown string) (BranchDescription, string, error)
}

// Description reads the description of one of the repository's live branches, rendered; it takes repo.read.
func (s *Service) Description(ctx context.Context, v Viewer, repoID uuid.UUID, name string) (BranchDescription, error) {
	ctx, span := tracer.Start(ctx, "code.Service.Description")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch", name))
	if err := s.requireRead(ctx, v, repoID); err != nil {
		return BranchDescription{}, recordFailure(span, "reading the branch's description", err)
	}
	d, err := s.liveDescription(ctx, repoID, name)
	return d, recordFailure(span, "reading the branch's description", err)
}

// ArchivedDescription reads the description of one of the repository's archived branches, rendered at the head it was
// archived at; it takes repo.read.
func (s *Service) ArchivedDescription(ctx context.Context, v Viewer, repoID, id uuid.UUID) (BranchDescription, error) {
	ctx, span := tracer.Start(ctx, "code.Service.ArchivedDescription")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch.id", id.String()))
	if err := s.requireRead(ctx, v, repoID); err != nil {
		return BranchDescription{}, recordFailure(span, "reading the archived branch's description", err)
	}
	d, head, err := s.store.ArchivedBranchDescription(ctx, repoID, id)
	if err == nil {
		d, err = s.renderDescription(ctx, repoID, d, head, head)
	}
	return d, recordFailure(span, "reading the archived branch's description", err)
}

// Describe replaces the description of one of the repository's live branches for v while it is still at version
// (AnyDescription for whatever it is), and answers it rendered; it takes repo.push. The default branch merges into
// nothing, so it has none.
func (s *Service) Describe(ctx context.Context, v Viewer, repoID uuid.UUID, name string, version int64, markdown string) (BranchDescription, error) {
	ctx, span := tracer.Start(ctx, "code.Service.Describe")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch", name))
	permissions, err := s.holds(ctx, v, repoID)
	if err != nil {
		return BranchDescription{}, recordFailure(span, "describing the branch", err)
	}
	if !slices.Contains(permissions, repos.PermPush) {
		return BranchDescription{}, fmt.Errorf("%w: %s on the repository", auth.ErrForbidden, repos.PermPush)
	}
	if err := validateDescription(name, version, markdown); err != nil {
		return BranchDescription{}, err
	}
	d, head, err := s.store.DescribeBranch(ctx, v.ID, repoID, name, version, markdown)
	if err == nil {
		d, err = s.renderDescription(ctx, repoID, d, name, head)
	}
	if errors.Is(err, ErrDescriptionChanged) {
		return BranchDescription{}, err
	}
	return d, recordFailure(span, "describing the branch", err)
}

// validateDescription checks a change to the description of the branch of name: never the default branch's, at a
// version that is AnyDescription or one a branch has, of valid UTF-8 and at most MaxDescription characters.
func validateDescription(name string, version int64, markdown string) error {
	switch {
	case name == git.DefaultBranch:
		return &orgs.ValidationError{Field: "branch", Code: "branch.default", Message: name + " merges into nothing: it has no description"}
	case version < AnyDescription:
		return &orgs.ValidationError{Field: "version", Code: "version.invalid", Message: "a description's version, 0 or more"}
	case !utf8.ValidString(markdown) || utf8.RuneCountInString(markdown) > MaxDescription:
		return &orgs.ValidationError{Field: "description", Code: "description.invalid", Message: fmt.Sprintf("a description is at most %d characters", MaxDescription)}
	}
	return nil
}

// liveDescription reads the description of the repository's live branch of name, rendered on the branch.
func (s *Service) liveDescription(ctx context.Context, repoID uuid.UUID, name string) (BranchDescription, error) {
	d, head, err := s.store.BranchDescription(ctx, repoID, name)
	if err != nil {
		return BranchDescription{}, fmt.Errorf("reading the description: %w", err)
	}
	return s.renderDescription(ctx, repoID, d, name, head)
}

// renderDescription is d rendered as Markdown, its relative links leading to the files at ref and its images to those
// of commit head; d as it is without a renderer, or without a description.
func (s *Service) renderDescription(ctx context.Context, repoID uuid.UUID, d BranchDescription, ref, head string) (BranchDescription, error) {
	if s.markdown == nil || d.Markdown == "" {
		return d, nil
	}
	slugs, err := s.store.Slugs(ctx, repoID)
	if err != nil {
		return BranchDescription{}, fmt.Errorf("reading where the description is: %w", err)
	}
	doc := Document{Org: slugs.Org, Repo: slugs.Repo, Ref: ref, Commit: head, MentionOrgID: slugs.OrgID}
	if d.HTML, err = s.markdown.Render(ctx, []byte(d.Markdown), doc); err != nil {
		return BranchDescription{}, fmt.Errorf("rendering the description: %w", err)
	}
	return d, nil
}
