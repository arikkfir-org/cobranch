package code

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// Document is a Markdown file a Renderer renders, with where it is, so that its relative links and images resolve:
// the repository's slug and its organization's, the ref it was asked at (links keep it, so a reader stays on a branch),
// the commit that ref resolved to (images name it, so they never change) and its path. A document of the
// organization's, such as an issue's description, names no repository: its path is its Console page's under the
// organization's, its relative links resolve beside that page, and it has no relative images. MentionOrgID is the
// organization whose members and agents a text someone wrote in Cobranch (a message, a review, a description) names
// by its @usernames, and whose branches it cites by their numbers; uuid.Nil for a file of a repository, or an
// artifact, which mention nobody and cite no branch
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mentions.mdx).
type Document struct {
	Org          string
	Repo         string
	Ref          string
	Commit       string
	Path         string
	MentionOrgID uuid.UUID
}

// Mention is a person or an agent that a text names by its username: its principal's ID, its kind (auth.KindUser or
// auth.KindAgent), its username and its display name.
type Mention struct {
	ID          uuid.UUID
	Kind        auth.Kind
	Username    string
	DisplayName string
}

// CitedBranch is a branch, live or archived, that a text of its repository cites by its number: the number and the
// branch's name.
type CitedBranch struct {
	Number int32
	Name   string
}

// CitedIssue is an issue or an epic that a text of its organization cites by its key: the organization's issue key and
// the issue's number, ACME and 42 for ACME-42.
type CitedIssue struct {
	Key    string
	Number int32
}

// References finds what texts refer to, the people and agents they mention and the branches and issues they cite, which a
// Renderer asks while it renders one: an adapter implements it over the database.
type References interface {
	// Mentionable answers who of usernames, each lower case, are organization orgID's own: its members and its
	// agents, an organization's or a repository's. A username nobody there holds is left out, whoever holds it
	// elsewhere.
	Mentionable(ctx context.Context, orgID uuid.UUID, usernames []string) ([]Mention, error)
	// CitedBranches answers which of numbers are of a branch, live or archived, of organization orgID's repository of
	// slug repo. A number no branch has is left out.
	CitedBranches(ctx context.Context, orgID uuid.UUID, repo string, numbers []int32) ([]CitedBranch, error)
	// CitedIssues answers which of cited are issues of organization orgID, by the key it has now. One with another key,
	// or whose number no issue has, is left out.
	CitedIssues(ctx context.Context, orgID uuid.UUID, cited []CitedIssue) ([]CitedIssue, error)
}

// RepoSlugs is where a repository is: its organization's ID and slug, and its own slug.
type RepoSlugs struct {
	OrgID     uuid.UUID
	Org, Repo string
}

// Renderer renders a repository's Markdown as HTML that runs nothing and loads nothing from outside the installation
// but images, which the viewer's browser fetches: the code browsing design's Markdown, which an adapter implements.
type Renderer interface {
	Render(ctx context.Context, src []byte, doc Document) (string, error)
}

// DiffRenderer is a Renderer that also renders a Markdown file's change: what a Service needs to answer
// MarkdownDiff, where every other service that renders Markdown needs a Renderer alone.
type DiffRenderer interface {
	Renderer
	// RenderDiff renders oldSrc and newSrc, a file's Markdown before and after a change, as one document: the new
	// one, sanitized as Render's, with what the change added, removed and changed marked on it.
	RenderDiff(ctx context.Context, oldSrc, newSrc []byte, oldDoc, newDoc Document) (RenderedDiff, error)
}

// RenderedDiff is a Markdown file's change as one rendered document: its HTML, marked with classes no document's own
// HTML keeps (md-added on what only the new one holds, md-removed on what only the old one held, md-changed on a
// block whose words differ and on a link whose target does), its unchanged stretches folded in details elements of
// class md-fold, and whether the change shows at all.
type RenderedDiff struct {
	HTML    string
	Changed bool
}

// MarkdownDiff is the change of a Markdown file between two commits, rendered: the commits Base and Head resolved to
// (Base empty when the file was added against nothing), the file's path at each, its HTML as a RenderedDiff's, and
// whether the rendered document changed. A file only one commit holds renders whole, without marks.
type MarkdownDiff struct {
	Base    string
	Head    string
	OldPath string
	Path    string
	HTML    string
	Changed bool
}

// markdownExtensions are the extensions of the files that render as Markdown, as GitHub's.
var markdownExtensions = []string{".md", ".markdown", ".mdown", ".mkd", ".mkdn"}

// readmeNames are the names a directory's README goes by, in the order one is picked, whatever their case.
var readmeNames = []string{"readme.md", "readme.markdown", "readme.mdown", "readme.mkd", "readme.mkdn", "readme.txt", "readme"}

// IsMarkdown reports whether the file at p renders as Markdown, by its extension, whatever its case.
func IsMarkdown(p string) bool {
	ext := strings.ToLower(path.Ext(p))
	for _, e := range markdownExtensions {
		if ext == e {
			return true
		}
	}
	return false
}

// readme is the entry of a directory's README among entries: the first of readmeNames that names one of its files,
// whatever its case; nil when none does.
func readme(entries []Entry) *Entry {
	for _, n := range readmeNames {
		for i, e := range entries {
			if e.Kind == KindBlob && strings.ToLower(e.Name) == n {
				return &entries[i]
			}
		}
	}
	return nil
}

// withREADME adds the README of the directory tree holds, read at the commit tree's ref resolved to, as its file,
// rendered when it is Markdown; a binary README is none.
func (s *Service) withREADME(ctx context.Context, repoID uuid.UUID, ref string, tree Tree) (Tree, error) {
	e := readme(tree.Entries)
	if e == nil {
		return tree, nil
	}
	blob, err := s.objects.Blob(ctx, repoID, tree.Commit, e.Path, MaxText)
	if err != nil {
		return Tree{}, fmt.Errorf("reading the README %s: %w", e.Path, err)
	}
	f := file(blob)
	if f.Binary {
		return tree, nil
	}
	if f, err = s.render(ctx, repoID, ref, f); err != nil {
		return Tree{}, err
	}
	tree.README = &f
	return tree, nil
}

// render adds f's text rendered as HTML when f is a Markdown file and the service has a Renderer; ref is the ref f
// was asked at.
func (s *Service) render(ctx context.Context, repoID uuid.UUID, ref string, f File) (File, error) {
	if s.markdown == nil || f.Binary || f.Kind != KindBlob || !IsMarkdown(f.Path) {
		return f, nil
	}
	slugs, err := s.store.Slugs(ctx, repoID)
	if err != nil {
		return File{}, fmt.Errorf("reading where %s is: %w", f.Path, err)
	}
	doc := Document{Org: slugs.Org, Repo: slugs.Repo, Ref: ref, Commit: f.Commit, Path: f.Path}
	if f.HTML, err = s.markdown.Render(ctx, []byte(f.Text), doc); err != nil {
		return File{}, fmt.Errorf("rendering %s: %w", f.Path, err)
	}
	return f, nil
}

// MarkdownDiff reads the change of the Markdown file at path between the commits base and head name, rendered as one
// document with what was added, removed and changed marked on it, for a diff to show beside the file's lines; it takes
// repo.read. oldPath is the file's path at base, for a file the change renamed; empty for the same path. An empty
// base, or a commit that doesn't hold the file, renders the other commit's file whole, as a diff shows a file added
// or deleted; a file neither holds is ErrPathNotFound. A path that isn't Markdown's is a path.markdown
// ValidationError, and a file whose text the API doesn't show whole (a symlink, a binary file, one over MaxText) a
// path.text one.
func (s *Service) MarkdownDiff(ctx context.Context, v Viewer, repoID uuid.UUID, base, head, oldPath, path string) (MarkdownDiff, error) {
	ctx, span := tracer.Start(ctx, "code.Service.MarkdownDiff")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.base", base),
		attribute.String("cobranch.ref", head), attribute.String("cobranch.path", path))
	if oldPath == "" {
		oldPath = path
	}
	if err := s.checkMarkdownDiff(ctx, v, repoID, base, head, oldPath, path); err != nil {
		return MarkdownDiff{}, recordFailure(span, "reading the file's rendered change", err)
	}
	slugs, err := s.store.Slugs(ctx, repoID)
	if err != nil {
		return MarkdownDiff{}, recordFailure(span, "reading where the file is", err)
	}
	after, err := s.markdownSide(ctx, repoID, head, path)
	if err != nil {
		return MarkdownDiff{}, recordFailure(span, "reading the file's rendered change", err)
	}
	var before *Blob
	if base != "" {
		if before, err = s.markdownSide(ctx, repoID, base, oldPath); err != nil {
			return MarkdownDiff{}, recordFailure(span, "reading the file's rendered change", err)
		}
	}
	out := MarkdownDiff{OldPath: oldPath, Path: path, Changed: true}
	doc := func(ref string, b *Blob) Document {
		return Document{Org: slugs.Org, Repo: slugs.Repo, Ref: ref, Commit: b.Commit, Path: b.Path}
	}
	switch {
	case before == nil && after == nil:
		return MarkdownDiff{}, recordFailure(span, "reading the file's rendered change", ErrPathNotFound)
	case before == nil:
		out.Head = after.Commit
		out.HTML, err = s.markdown.Render(ctx, after.Content, doc(head, after))
	case after == nil:
		out.Base = before.Commit
		out.HTML, err = s.markdown.Render(ctx, before.Content, doc(base, before))
	default:
		var rendered RenderedDiff
		rendered, err = s.markdown.RenderDiff(ctx, before.Content, after.Content, doc(base, before), doc(head, after))
		out.Base, out.Head, out.HTML, out.Changed = before.Commit, after.Commit, rendered.HTML, rendered.Changed
	}
	if err != nil {
		return MarkdownDiff{}, recordFailure(span, "rendering the file's change", err)
	}
	return out, nil
}

// checkMarkdownDiff checks that v reads the repository, that the service renders Markdown, and that the refs and
// paths of a rendered change are ones the Git server takes and Markdown's.
func (s *Service) checkMarkdownDiff(ctx context.Context, v Viewer, repoID uuid.UUID, base, head, oldPath, path string) error {
	if _, err := s.check(ctx, v, repoID, head, path); err != nil {
		return err
	}
	if s.markdown == nil {
		return ErrUnavailable
	}
	if path == "" {
		return ErrNotBlob
	}
	if base != "" {
		if err := ValidateRef(base); err != nil {
			return fmt.Errorf("checking the base: %w", err)
		}
	}
	if err := ValidatePath(oldPath); err != nil {
		return fmt.Errorf("checking the old path: %w", err)
	}
	if !IsMarkdown(path) || !IsMarkdown(oldPath) {
		return &orgs.ValidationError{Field: "path", Code: "path.markdown", Message: "a Markdown file: one whose name ends in .md, .markdown, .mdown, .mkd or .mkdn"}
	}
	return nil
}

// markdownSide reads the file at path in the commit ref names, as one side of a rendered change: nil when the commit
// holds nothing there, and a path.text ValidationError for what doesn't render whole.
func (s *Service) markdownSide(ctx context.Context, repoID uuid.UUID, ref, path string) (*Blob, error) {
	blob, err := s.objects.Blob(ctx, repoID, ref, path, MaxText)
	if errors.Is(err, ErrPathNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s at %s: %w", path, ref, err)
	}
	if blob.Kind != KindBlob || blob.Truncated || Binary(blob.Content, blob.Truncated) {
		return nil, &orgs.ValidationError{Field: "path", Code: "path.text",
			Message: "a file whose text the API shows: not a symlink, not binary, and at most 1 MiB"}
	}
	return &blob, nil
}
