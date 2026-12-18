package code

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
)

// IconsPerPass is the most repositories one RefreshIcons looks at. The rest wait for the next pass.
const IconsPerPass = 100

// iconExtensions are the extensions of the files a repository's icon may be: the images a browser shows in an img.
var iconExtensions = []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg"}

// IconStore keeps the repositories' icons, which the Git servers work out from their READMEs
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/repository-icons.md).
type IconStore interface {
	// IconsDue lists at most limit repositories whose main moved past the commit their icon was last worked out at,
	// or whose icon never was, each with main's head. It reads across organizations.
	IconsDue(ctx context.Context, limit int) ([]IconDue, error)
	// SetIcon records the icon found at commit, main's head, of the organization's repository: its path, or "" for
	// none.
	SetIcon(ctx context.Context, orgID, repoID uuid.UUID, commit, path string) error
}

// IconDue is a repository whose icon is due to be worked out again, with its organization and main's head.
type IconDue struct {
	OrgID  uuid.UUID
	RepoID uuid.UUID
	Head   string
}

// ImageFinder finds the images a Markdown file shows from its own repository: the markdown adapter.
type ImageFinder interface {
	// LocalImages lists the images that src, the Markdown of the file at docPath, shows from its own repository, in
	// order, each as its path from the repository's root. It leaves out images from elsewhere and inline images.
	LocalImages(src []byte, docPath string) ([]string, error)
}

// ObjectReaders opens a repository's objects for work that acts for nobody, such as working out its icon: the Git
// server, in its own process. It checks no permission.
type ObjectReaders interface {
	// OpenObjects opens the repository's objects as they are now. The caller closes the reader.
	OpenObjects(ctx context.Context, repoID uuid.UUID) (ObjectReader, error)
}

// ObjectReader reads one repository's objects as they were when it opened, until it is closed. Its errors are
// Objects': ErrPathNotFound, ErrNotTree, ErrNotBlob or ErrSubmodule for what it doesn't find at a path.
type ObjectReader interface {
	// Tree reads the directory at path in commit.
	Tree(ctx context.Context, commit, path string) (Tree, error)
	// Blob reads the file or symlink at path in commit, its content up to limit bytes.
	Blob(ctx context.Context, commit, path string, limit int64) (Blob, error)
	// Close lets the reader's objects go.
	Close()
}

// WithIcons has s work out the repositories' icons, reading their objects through readers and finding a README's
// images with images, and returns s.
func (s *Service) WithIcons(readers ObjectReaders, images ImageFinder) *Service {
	s.objectReaders, s.images = readers, images
	return s
}

// RefreshIcons works out again the icon of each repository whose main moved since its icon was last worked out, at
// most IconsPerPass of them: the Git servers call it after pushes. It acts for nobody and checks no permission. It goes
// on past a repository that fails, which stays due, and returns the failures joined.
func (s *Service) RefreshIcons(ctx context.Context) error {
	if s.objectReaders == nil || s.images == nil {
		return nil
	}
	ctx, span := tracer.Start(ctx, "code.Service.RefreshIcons")
	defer span.End()
	due, err := s.store.IconsDue(ctx, IconsPerPass)
	if err != nil {
		return recordFailure(span, "finding the repositories whose icons are due", err)
	}
	span.SetAttributes(attribute.Int("cobranch.icons.due", len(due)))
	var errs []error
	for _, d := range due {
		iconPath, err := s.repositoryIcon(ctx, d.RepoID, d.Head)
		if err == nil {
			err = s.store.SetIcon(ctx, d.OrgID, d.RepoID, d.Head, iconPath)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("working out the icon of repository %s at %s: %w", d.RepoID, d.Head, err))
		}
	}
	return recordFailure(span, "working out the icons", errors.Join(errs...))
}

// repositoryIcon is the path of the repository's icon at commit, read from its objects as they are now.
func (s *Service) repositoryIcon(ctx context.Context, repoID uuid.UUID, commit string) (string, error) {
	objects, err := s.objectReaders.OpenObjects(ctx, repoID)
	if err != nil {
		return "", fmt.Errorf("opening the repository's objects: %w", err)
	}
	defer objects.Close()
	return s.icon(ctx, objects, commit)
}

// icon is the path of the icon at commit of the repository whose objects are objects: the first image its root README
// shows that is a file of the repository with an image's extension. It is "" when the README is missing, isn't
// Markdown or shows no such image.
func (s *Service) icon(ctx context.Context, objects ObjectReader, commit string) (string, error) {
	tree, err := objects.Tree(ctx, commit, "")
	if err != nil {
		return "", fmt.Errorf("reading the root directory: %w", err)
	}
	e := readme(tree.Entries)
	if e == nil || !IsMarkdown(e.Path) {
		return "", nil
	}
	blob, err := objects.Blob(ctx, commit, e.Path, MaxText)
	if err != nil {
		return "", fmt.Errorf("reading the README %s: %w", e.Path, err)
	}
	if blob.Kind != KindBlob || Binary(blob.Content, blob.Truncated) {
		return "", nil
	}
	images, err := s.images.LocalImages(blob.Content, e.Path)
	if err != nil {
		return "", fmt.Errorf("finding the images of the README %s: %w", e.Path, err)
	}
	for _, p := range images {
		if !slices.Contains(iconExtensions, strings.ToLower(path.Ext(p))) {
			continue
		}
		image, err := objects.Blob(ctx, commit, p, 0)
		switch {
		case errors.Is(err, ErrPathNotFound), errors.Is(err, ErrNotBlob), errors.Is(err, ErrSubmodule):
			continue
		case err != nil:
			return "", fmt.Errorf("reading the image %s: %w", p, err)
		case image.Kind == KindBlob:
			return p, nil
		}
	}
	return "", nil
}
