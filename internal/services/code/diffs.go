package code

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/orgs"
)

// The limits of a diff (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/reviews.mdx, "Diffs"):
// past them, a diff says what it left out rather than grow without end.
const (
	// MaxDiffFiles is the most files a diff lists; it counts the others in FilesLeftOut.
	MaxDiffFiles = 3000
	// MaxDiffLines is the most lines of hunks a diff holds in all; the files past it are listed without their hunks.
	MaxDiffLines = 20000
	// MaxFileDiffLines is the most lines of hunks one file's diff holds; a file past it is listed without its hunks.
	MaxFileDiffLines = 5000
	// MaxDiffLineBytes is the longest line a hunk holds; a file with a longer line is listed without its hunks.
	MaxDiffLineBytes = 64 << 10
	// MaxDiffBytes is the most text a diff's hunk lines hold in all, which bounds the memory a diff takes to read and
	// answer where the line limits alone multiply to gigabytes; the files past it are listed without their hunks.
	MaxDiffBytes = 4 << 20
	// MaxFileDiffBytes is the most text one file's hunk lines hold; a file past it is listed without its hunks.
	MaxFileDiffBytes = 1 << 20
	// MaxDiffPaths is the most paths a diff can be held to.
	MaxDiffPaths = 100
)

// FileStatus is what a diff did to a file.
type FileStatus string

// The statuses of a file in a diff.
const (
	FileAdded    FileStatus = "added"
	FileModified FileStatus = "modified"
	FileDeleted  FileStatus = "deleted"
	FileRenamed  FileStatus = "renamed"
	// FileTypeChanged is a path whose kind changed, such as a file that became a symlink.
	FileTypeChanged FileStatus = "type_changed"
)

// LineKind is what a line of a hunk is.
type LineKind string

// The kinds of a hunk's lines.
const (
	LineContext LineKind = "context"
	LineAdded   LineKind = "added"
	LineRemoved LineKind = "removed"
)

// DiffLine is one line of a hunk, without its newline: its number in the old file, 0 for an added line, and in the
// new, 0 for a removed one. NoNewline reports that the file ends on it without one.
type DiffLine struct {
	Kind      LineKind
	Old       int
	New       int
	Text      string
	NoNewline bool
}

// Hunk is one run of a file's changes with the lines around them: where it starts in the old file and the new, how
// many lines it spans in each, and the section heading Git found above it, such as a function's.
type Hunk struct {
	OldStart int
	OldLines int
	NewStart int
	NewLines int
	Section  string
	Lines    []DiffLine
}

// FileDiff is one file's change: its path, and the one it had before when it was renamed; its modes and objects, ""
// where it is absent; how many lines it adds and removes, 0 for a binary file; and its hunks, none for a binary file
// and when Truncated, when it passes MaxFileDiffLines, MaxFileDiffBytes or MaxDiffLineBytes, or the diff passed
// MaxDiffLines or MaxDiffBytes before it. Generated says whether Cobranch recognizes the file as generated
// (Generated), which review agents leave out.
type FileDiff struct {
	Status  FileStatus
	Path    string
	OldPath string
	OldMode string
	Mode    string
	// OldObject and Object name its content before and after, which a person's Viewed mark holds on to.
	OldObject string
	Object    string
	Binary    bool
	Additions int
	Deletions int
	Truncated bool
	Generated bool
	Hunks     []Hunk
}

// Diff is the change from one commit to another: Base, "" for the empty tree a root commit starts from, and Head;
// for a branch, Base is the merge base of its base's tip and its head, and BaseTip that tip. It lists its files in
// Git's order, at most MaxDiffFiles, and counts those it left out.
type Diff struct {
	Base         string
	BaseTip      string
	Head         string
	Files        []FileDiff
	FilesLeftOut int
	Additions    int
	Deletions    int
}

// DiffCounts is how much a diff changes, without its files: the commits it runs between, as Diff names them, and how
// many files and lines it changes. A branch's Files changed tab shows them as its count.
type DiffCounts struct {
	Base      string
	BaseTip   string
	Head      string
	Files     int
	Additions int
	Deletions int
}

// DiffRequest is the diff the Git server is asked for: from the commit Base names, or the empty tree when it is "",
// or, when MergeBase, from the merge base of that commit and Head's; to the commit Head names. Paths, when it names
// any, holds it to them: each is a file's path or a directory's, which holds every file under it. CountsOnly asks for
// its counts alone: it lists no files, and counts every one in FilesLeftOut. WhitespaceIgnored compares lines as if
// they held no whitespace, as git diff --ignore-all-space does: a line whose change is whitespace alone shows as
// unchanged, and a file whose change is, isn't listed or counted.
type DiffRequest struct {
	Base              string
	Head              string
	FromMergeBase     bool
	Paths             []string
	CountsOnly        bool
	WhitespaceIgnored bool
}

// DiffFilter is what a diff a viewer reads is held to: Paths, as DiffRequest's are, and, when WhitespaceIgnored,
// changes to more than whitespace, as DiffRequest's WhitespaceIgnored has it.
type DiffFilter struct {
	Paths             []string
	WhitespaceIgnored bool
}

// BranchDiff is a branch's change: from the merge base of its base's tip and its head to its head, so what its base
// gained since doesn't show; a merged branch's, from the tip its merge was made onto, so it still shows what it merged.
// filter holds it to what it names, as DiffFilter has it. It takes repo.read. The default branch has no base, and so
// no diff.
func (s *Service) BranchDiff(ctx context.Context, v Viewer, repoID uuid.UUID, branch string, filter DiffFilter) (Diff, error) {
	ctx, span := tracer.Start(ctx, "code.Service.BranchDiff")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch", branch),
		attribute.Int("cobranch.diff.path_count", len(filter.Paths)), attribute.Bool("cobranch.diff.whitespace_ignored", filter.WhitespaceIgnored))
	req, err := s.branchDiffRequest(ctx, v, repoID, branch)
	if err != nil {
		return Diff{}, recordFailure(span, "reading the branch's diff", err)
	}
	if req.Paths, err = diffPaths(filter.Paths); err != nil {
		return Diff{}, err
	}
	req.WhitespaceIgnored = filter.WhitespaceIgnored
	d, err := s.objects.Diff(ctx, repoID, req)
	if err != nil {
		return Diff{}, recordFailure(span, "reading the branch's diff", err)
	}
	return d, nil
}

// BranchDiffCounts is how much a branch's change, as BranchDiff reckons it, changes: its files and lines, counted
// without reading their hunks; it takes repo.read.
func (s *Service) BranchDiffCounts(ctx context.Context, v Viewer, repoID uuid.UUID, branch string) (DiffCounts, error) {
	ctx, span := tracer.Start(ctx, "code.Service.BranchDiffCounts")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch", branch))
	req, err := s.branchDiffRequest(ctx, v, repoID, branch)
	if err != nil {
		return DiffCounts{}, recordFailure(span, "counting the branch's diff", err)
	}
	req.CountsOnly = true
	d, err := s.objects.Diff(ctx, repoID, req)
	if err != nil {
		return DiffCounts{}, recordFailure(span, "counting the branch's diff", err)
	}
	return DiffCounts{Base: d.Base, BaseTip: d.BaseTip, Head: d.Head, Files: len(d.Files) + d.FilesLeftOut, Additions: d.Additions,
		Deletions: d.Deletions}, nil
}

// branchDiffRequest is the diff of a branch the viewer reads: from the merge base of its base's tip and its head to its
// head. A branch that is Merged compares with the tip its merge was made onto instead, as its base's tip now holds its
// head and would show no change. The default branch has no base, and answers branch.default.
func (s *Service) branchDiffRequest(ctx context.Context, v Viewer, repoID uuid.UUID, branch string) (DiffRequest, error) {
	if err := s.requireRead(ctx, v, repoID); err != nil {
		return DiffRequest{}, err
	}
	b, err := s.store.Branch(ctx, repoID, branch)
	if err != nil {
		return DiffRequest{}, fmt.Errorf("finding branch %q: %w", branch, err)
	}
	if b.Base == "" {
		return DiffRequest{}, &orgs.ValidationError{Field: "branch", Code: "branch.default",
			Message: "the default branch merges into nothing, so it has no diff"}
	}
	base := b.Base
	if b.Merge != nil && b.Merge.Head == b.Head && b.Merge.Base != "" {
		base = b.Merge.Base
	}
	return DiffRequest{Base: base, Head: b.Head, FromMergeBase: true}, nil
}

// CommitDiff is a commit's change against its first parent, or against the empty tree when it has none; filter holds
// it to what it names, as DiffFilter has it. It takes repo.read.
func (s *Service) CommitDiff(ctx context.Context, v Viewer, repoID uuid.UUID, sha string, filter DiffFilter) (Diff, error) {
	ctx, span := tracer.Start(ctx, "code.Service.CommitDiff")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.commit.sha", sha),
		attribute.Int("cobranch.diff.path_count", len(filter.Paths)), attribute.Bool("cobranch.diff.whitespace_ignored", filter.WhitespaceIgnored))
	if err := s.requireRead(ctx, v, repoID); err != nil {
		return Diff{}, recordFailure(span, "reading the commit's diff", err)
	}
	if err := ValidateSHA("sha", sha); err != nil {
		return Diff{}, err
	}
	held, err := diffPaths(filter.Paths)
	if err != nil {
		return Diff{}, err
	}
	c, _, err := s.store.Commit(ctx, repoID, sha)
	if err != nil {
		return Diff{}, recordFailure(span, "reading the commit's diff", err)
	}
	base := ""
	if len(c.Parents) > 0 {
		base = c.Parents[0]
	}
	d, err := s.objects.Diff(ctx, repoID, DiffRequest{Base: base, Head: c.SHA, Paths: held, WhitespaceIgnored: filter.WhitespaceIgnored})
	if err != nil {
		return Diff{}, recordFailure(span, "reading the commit's diff", err)
	}
	return d, nil
}

// diffPaths are paths, which a diff is to be held to, as the Git server takes them: none for a whole diff; otherwise at
// most MaxDiffPaths, each a path from the repository's root, as ValidatePath has them.
func diffPaths(paths []string) ([]string, error) {
	if len(paths) > MaxDiffPaths {
		return nil, &orgs.ValidationError{Field: "path", Code: "path.too_many", Message: fmt.Sprintf("a diff can be held to at most %d paths", MaxDiffPaths)}
	}
	for _, path := range paths {
		if path == "" {
			return nil, &orgs.ValidationError{Field: "path", Code: "path.invalid", Message: "names separated by /, from the repository's root, without . or .."}
		}
		if err := ValidatePath(path); err != nil {
			return nil, err
		}
	}
	if len(paths) == 0 {
		return nil, nil
	}
	return paths, nil
}
