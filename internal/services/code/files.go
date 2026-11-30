package code

import (
	"context"
	"fmt"
	"unicode/utf8"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
)

// Objects reads a repository's Git objects, which only the Git server holds, and builds merges of them: the Git
// server's internal call. Each read resolves ref in one snapshot of the repository and answers ErrRefNotFound,
// ErrPathNotFound, ErrNotTree, ErrNotBlob or ErrSubmodule for what it doesn't find there.
type Objects interface {
	// Tree reads the directory at path in the commit ref names.
	Tree(ctx context.Context, repoID uuid.UUID, ref, path string) (Tree, error)
	// Blob reads the file or symlink at path in the commit ref names, its content up to limit bytes.
	Blob(ctx context.Context, repoID uuid.UUID, ref, path string, limit int64) (Blob, error)
	// Raw streams the bytes of the file or symlink at path in the commit ref names.
	Raw(ctx context.Context, repoID uuid.UUID, ref, path string) (Raw, error)
	// Log lists the page of history q asks for: commits reachable from the commit its ref names, every parent
	// followed, newest first as git log --date-order lists them.
	Log(ctx context.Context, repoID uuid.UUID, q LogQuery) (Log, error)
	// LastCommits reads what last changed the directory at path in the commit ref names: how many commits changed it,
	// the latest of them, and the latest that changed each of its entries.
	LastCommits(ctx context.Context, repoID uuid.UUID, ref, path string) (LastCommits, error)
	// Blame reads which commit last changed each line of the file at path in the commit ref names, as git blame tells
	// it.
	Blame(ctx context.Context, repoID uuid.UUID, ref, path string) (Blame, error)
	// Paths reads the path of every file and symlink in the commit ref names, up to MaxPaths of them.
	Paths(ctx context.Context, repoID uuid.UUID, ref string) (Paths, error)
	// Merge builds the merge req asks for and records it as a push of its base, answering once it is committed:
	// ErrBranchMoved when the branch or its base moved, and a *MergeError for a merge Cobranch won't make.
	Merge(ctx context.Context, repoID uuid.UUID, req MergeRequest) (MergeResult, error)
	// Diff reads the change req asks for, up to the limits of a diff.
	Diff(ctx context.Context, repoID uuid.UUID, req DiffRequest) (Diff, error)
	// ArchiveBranch records the archiving req asks for as a push that removes its branch's ref, answering once it is
	// committed: ErrBranchMoved when the branch moved, and an *ArchiveError for an archiving Cobranch won't make.
	ArchiveBranch(ctx context.Context, repoID uuid.UUID, req ArchiveRequest) error
	// RestoreBranch records the restoring req asks for as a push that creates its branch's ref at the head it was
	// archived at, answering once it is committed: a *RestoreError for a restoring Cobranch won't make, under a name a
	// live branch has included.
	RestoreBranch(ctx context.Context, repoID uuid.UUID, req RestoreRequest) error
}

// unavailable answers every read with ErrUnavailable, for an installation that runs no Git server.
type unavailable struct{}

func (unavailable) Tree(context.Context, uuid.UUID, string, string) (Tree, error) {
	return Tree{}, ErrUnavailable
}

func (unavailable) Blob(context.Context, uuid.UUID, string, string, int64) (Blob, error) {
	return Blob{}, ErrUnavailable
}

func (unavailable) Raw(context.Context, uuid.UUID, string, string) (Raw, error) {
	return Raw{}, ErrUnavailable
}

func (unavailable) Log(context.Context, uuid.UUID, LogQuery) (Log, error) {
	return Log{}, ErrUnavailable
}

func (unavailable) LastCommits(context.Context, uuid.UUID, string, string) (LastCommits, error) {
	return LastCommits{}, ErrUnavailable
}

func (unavailable) Blame(context.Context, uuid.UUID, string, string) (Blame, error) {
	return Blame{}, ErrUnavailable
}

func (unavailable) Paths(context.Context, uuid.UUID, string) (Paths, error) {
	return Paths{}, ErrUnavailable
}

func (unavailable) Merge(context.Context, uuid.UUID, MergeRequest) (MergeResult, error) {
	return MergeResult{}, ErrUnavailable
}

func (unavailable) Diff(context.Context, uuid.UUID, DiffRequest) (Diff, error) {
	return Diff{}, ErrUnavailable
}

func (unavailable) ArchiveBranch(context.Context, uuid.UUID, ArchiveRequest) error {
	return ErrUnavailable
}

func (unavailable) RestoreBranch(context.Context, uuid.UUID, RestoreRequest) error {
	return ErrUnavailable
}

// Tags lists the repository's tags by name, each with the object its ref names; it takes repo.read.
func (s *Service) Tags(ctx context.Context, v Viewer, repoID uuid.UUID) ([]Tag, error) {
	ctx, span := tracer.Start(ctx, "code.Service.Tags")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()))
	if err := s.requireRead(ctx, v, repoID); err != nil {
		return nil, recordFailure(span, "reading the tags", err)
	}
	tags, err := s.store.Tags(ctx, repoID)
	if err != nil {
		return nil, recordFailure(span, "reading the tags", err)
	}
	return tags, nil
}

// Tree reads the directory at path in the commit ref names (a full commit name, a branch or a tag, in that order),
// its directories first and then its files, each by name, and its README; it takes repo.read.
func (s *Service) Tree(ctx context.Context, v Viewer, repoID uuid.UUID, ref, path string) (Tree, error) {
	ctx, span := tracer.Start(ctx, "code.Service.Tree")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.ref", ref), attribute.String("cobranch.path", path))
	if _, err := s.check(ctx, v, repoID, ref, path); err != nil {
		return Tree{}, recordFailure(span, "reading the tree", err)
	}
	tree, err := s.objects.Tree(ctx, repoID, ref, path)
	if err != nil {
		return Tree{}, recordFailure(span, "reading the tree", err)
	}
	sortEntries(tree.Entries)
	if tree, err = s.withREADME(ctx, repoID, ref, tree); err != nil {
		return Tree{}, recordFailure(span, "reading the tree", err)
	}
	return tree, nil
}

// Paths reads the path of every file and symlink in the commit ref names (a full commit name, a branch or a tag, in
// that order), in the order Git keeps them, up to MaxPaths of them, for a viewer to find a file by its path; it takes
// repo.read.
func (s *Service) Paths(ctx context.Context, v Viewer, repoID uuid.UUID, ref string) (Paths, error) {
	ctx, span := tracer.Start(ctx, "code.Service.Paths")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.ref", ref))
	if _, err := s.check(ctx, v, repoID, ref, ""); err != nil {
		return Paths{}, recordFailure(span, "reading the tree's paths", err)
	}
	paths, err := s.objects.Paths(ctx, repoID, ref)
	if err != nil {
		return Paths{}, recordFailure(span, "reading the tree's paths", err)
	}
	if paths.Paths == nil {
		paths.Paths = []string{}
	}
	return paths, nil
}

// File reads the file or symlink at path in the commit ref names: whether it is binary and, when it isn't, its text
// up to MaxText, rendered as HTML when it is Markdown; it takes repo.read.
func (s *Service) File(ctx context.Context, v Viewer, repoID uuid.UUID, ref, path string) (File, error) {
	ctx, span := tracer.Start(ctx, "code.Service.File")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.ref", ref), attribute.String("cobranch.path", path))
	if _, err := s.check(ctx, v, repoID, ref, path); err != nil {
		return File{}, recordFailure(span, "reading the file", err)
	}
	if path == "" {
		return File{}, ErrNotBlob
	}
	blob, err := s.objects.Blob(ctx, repoID, ref, path, MaxText)
	if err != nil {
		return File{}, recordFailure(span, "reading the file", err)
	}
	f, err := s.render(ctx, repoID, ref, file(blob))
	if err != nil {
		return File{}, recordFailure(span, "reading the file", err)
	}
	return f, nil
}

// file is blob as people read it: its text, unless it is binary, without a character the limit cut in two.
func file(blob Blob) File {
	f := File{Commit: blob.Commit, Path: blob.Path, Name: name(blob.Path), Kind: blob.Kind, Mode: blob.Mode, SHA: blob.SHA, Size: blob.Size,
		Truncated: blob.Truncated, Binary: Binary(blob.Content, blob.Truncated)}
	if f.Binary {
		return f
	}
	text := blob.Content
	for !utf8.Valid(text) {
		text = text[:len(text)-1]
	}
	f.Text = string(text)
	return f
}

// Raw streams the bytes of the file or symlink at path in the commit ref names; the caller closes its Body. It takes
// repo.read.
func (s *Service) Raw(ctx context.Context, v Viewer, repoID uuid.UUID, ref, path string) (Raw, error) {
	ctx, span := tracer.Start(ctx, "code.Service.Raw")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.ref", ref), attribute.String("cobranch.path", path))
	if _, err := s.check(ctx, v, repoID, ref, path); err != nil {
		return Raw{}, recordFailure(span, "reading the file's bytes", err)
	}
	if path == "" {
		return Raw{}, ErrNotBlob
	}
	raw, err := s.objects.Raw(ctx, repoID, ref, path)
	if err != nil {
		return Raw{}, recordFailure(span, "reading the file's bytes", err)
	}
	return raw, nil
}

// check checks that v reads the repository, then that ref and path are ones the Git server takes, and reports whether
// v visits the repository (reads).
func (s *Service) check(ctx context.Context, v Viewer, repoID uuid.UUID, ref, path string) (bool, error) {
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return false, err
	}
	if err := ValidateRef(ref); err != nil {
		return false, fmt.Errorf("checking the ref: %w", err)
	}
	if err := ValidatePath(path); err != nil {
		return false, fmt.Errorf("checking the path: %w", err)
	}
	return visiting, nil
}
