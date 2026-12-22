package code

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/orgs"
)

// Side is the end of a branch's diff that lines are at.
type Side string

// The sides of a diff: its head, where the lines it adds and keeps are, and its base, where those it removes are.
const (
	SideHead Side = "head"
	SideBase Side = "base"
)

// Position is where an anchor's lines are in its branch's diff now: lines StartLine to EndLine of the file at Path of
// commit SHA, which is the diff's head, or, for lines the branch removes, its base, as Side says
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/reviews.md, "Where a thread's lines are now").
type Position struct {
	Side      Side
	SHA       string
	Path      string
	StartLine int
	EndLine   int
}

// block is a run of lines a change replaced: removed lines of the old file from line old, and the added lines that
// took their place; with none removed, the added lines came in before line old.
type block struct{ old, removed, added int }

// fileLines is how a file's lines moved from one commit to another: its path there, "" once the file is gone or its
// change can't be read (a binary file, one past a diff's limits, that both commits hold), which unread tells apart,
// and the blocks its change replaced, in order.
type fileLines struct {
	path   string
	unread bool
	blocks []block
}

// linesOf is how the lines of the old file of f moved: every run of removed and added lines of its hunks is a block.
func linesOf(f FileDiff) fileLines {
	if f.Status == FileDeleted || f.Status == FileAdded {
		return fileLines{}
	}
	if f.Binary || f.Truncated {
		return fileLines{unread: true}
	}
	moved := fileLines{path: f.Path}
	for _, h := range f.Hunks {
		next, open := h.OldStart, false
		if h.OldLines == 0 {
			next++ // git names the line before the one a hunk without old lines comes in at
		}
		for _, l := range h.Lines {
			if l.Kind == LineContext {
				next, open = l.Old+1, false
				continue
			}
			if !open {
				moved.blocks, open = append(moved.blocks, block{old: next}), true
			}
			b := &moved.blocks[len(moved.blocks)-1]
			if l.Kind == LineRemoved {
				b.removed++
				next = l.Old + 1
			} else {
				b.added++
			}
		}
	}
	return moved
}

// Relocate answers where lines start to end of f's old file are in its new one, and whether they are there still: see
// fileLines' relocate.
func (f FileDiff) Relocate(start, end int) (newStart, newEnd int, ok bool) {
	return linesOf(f).relocate(start, end)
}

// relocate answers where lines start to end of the old file are in the new: shifted by the blocks before them, and
// gone, which ok denies, once the file is, a block replaced one of them or put lines between them.
func (moved fileLines) relocate(start, end int) (newStart, newEnd int, ok bool) {
	if moved.path == "" {
		return 0, 0, false
	}
	shift := 0
	for _, b := range moved.blocks {
		if b.old > end {
			break
		}
		if b.old+b.removed > start || (b.removed == 0 && b.old > start) {
			return 0, 0, false
		}
		shift += b.added - b.removed
	}
	return start + shift, end + shift, true
}

// maxLineMoves is the most files' moves lineMoves keeps before it starts over.
const maxLineMoves = 10000

// moveKey names a file's move: the file at path of commit from, in commit to.
type moveKey struct {
	repoID         uuid.UUID
	from, to, path string
}

// lineMoves keeps how files' lines moved between two commits, which never changes, so the threads of a file cost one
// diff however often their chat is read.
type lineMoves struct {
	mu    sync.Mutex
	moved map[moveKey]fileLines
}

func (c *lineMoves) get(k moveKey) (fileLines, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	moved, ok := c.moved[k]
	return moved, ok
}

func (c *lineMoves) put(k moveKey, moved fileLines) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.moved == nil || len(c.moved) >= maxLineMoves {
		c.moved = map[moveKey]fileLines{}
	}
	c.moved[k] = moved
}

// BranchPositions answers where each of anchors' lines is in the branch's diff now, in their order: nil for lines the
// branch no longer shows, removed or rewritten since their commit or in a commit the repository lost, and for every
// one on the default branch, which has no diff. A branch's chat places its threads by it. It takes repo.read.
func (s *Service) BranchPositions(ctx context.Context, v Viewer, repoID uuid.UUID, branch string, anchors []Anchor) ([]*Position, error) {
	ctx, span := tracer.Start(ctx, "code.Service.BranchPositions")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch.name", branch),
		attribute.Int("cobranch.anchor_count", len(anchors)))
	req, err := s.branchDiffRequest(ctx, v, repoID, branch)
	return s.placed(ctx, span, repoID, req, err, anchors)
}

// ArchivedBranchPositions answers where each of anchors' lines is in an archived branch's diff, as BranchPositions
// does for a live one. It takes repo.read.
func (s *Service) ArchivedBranchPositions(ctx context.Context, v Viewer, repoID, id uuid.UUID, anchors []Anchor) ([]*Position, error) {
	ctx, span := tracer.Start(ctx, "code.Service.ArchivedBranchPositions")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch.id", id.String()),
		attribute.Int("cobranch.anchor_count", len(anchors)))
	req, err := s.archivedDiffRequest(ctx, v, repoID, id)
	return s.placed(ctx, span, repoID, req, err, anchors)
}

// placed places anchors in the diff req asks for, which a branch's request for its diff answered with reqErr: a branch
// that has no diff, as a validation error says, places none.
func (s *Service) placed(ctx context.Context, span trace.Span, repoID uuid.UUID, req DiffRequest, reqErr error, anchors []Anchor) ([]*Position, error) {
	if _, noDiff := errors.AsType[*orgs.ValidationError](reqErr); noDiff {
		return make([]*Position, len(anchors)), nil
	}
	if reqErr != nil {
		return nil, recordFailure(span, "placing the branch's anchors", reqErr)
	}
	positions, err := s.positions(ctx, repoID, req, anchors)
	if err != nil {
		return nil, recordFailure(span, "placing the branch's anchors", err)
	}
	return positions, nil
}

// positions places anchors in the diff req asks for: at its head, and those gone from there at its base, where the
// lines the diff removes are. The base is read with a count of the files those anchors name alone. An anchor in a
// file whose change to the head can't be read has no position: its lines aren't known to be removed.
func (s *Service) positions(ctx context.Context, repoID uuid.UUID, req DiffRequest, anchors []Anchor) ([]*Position, error) {
	positions, unread := make([]*Position, len(anchors)), make([]bool, len(anchors))
	if err := s.place(ctx, repoID, req.Head, SideHead, anchors, positions, unread); err != nil {
		return nil, err
	}
	var gone []string
	for i, a := range anchors {
		if positions[i] == nil && !unread[i] && !slices.Contains(gone, a.Path) && len(gone) < MaxDiffPaths {
			gone = append(gone, a.Path)
		}
	}
	if len(gone) == 0 {
		return positions, nil
	}
	req.Paths, req.CountsOnly = gone, true
	ends, err := s.objects.Diff(ctx, repoID, req)
	if err != nil {
		return nil, fmt.Errorf("reading the diff's base: %w", err)
	}
	if ends.Base != "" {
		err = s.place(ctx, repoID, ends.Base, SideBase, anchors, positions, unread)
	}
	return positions, err
}

// place fills in the position at commit to, a diff's side, of each of anchors that has none yet and whose lines are
// there, and marks as unread those in a file whose change can't be read, which it places no more.
func (s *Service) place(ctx context.Context, repoID uuid.UUID, to string, side Side, anchors []Anchor, positions []*Position, unread []bool) error {
	paths := map[string][]string{}
	for i, a := range anchors {
		if positions[i] == nil && !unread[i] && !slices.Contains(paths[a.SHA], a.Path) {
			paths[a.SHA] = append(paths[a.SHA], a.Path)
		}
	}
	for i, a := range anchors {
		if positions[i] != nil || unread[i] {
			continue
		}
		moved, err := s.moved(ctx, repoID, a.SHA, to, a.Path, paths[a.SHA])
		if err != nil {
			return err
		}
		unread[i] = moved.unread
		if start, end, ok := moved.relocate(a.StartLine, a.EndLine); ok {
			positions[i] = &Position{Side: side, SHA: to, Path: moved.path, StartLine: start, EndLine: end}
		}
	}
	return nil
}

// moved is how the lines of the file at path of commit from moved in commit to. What lineMoves lacks it reads in one
// diff of beside, the paths asked of the same commits, path among them, and keeps; a commit the repository lost
// leaves the file gone, and isn't kept.
func (s *Service) moved(ctx context.Context, repoID uuid.UUID, from, to, path string, beside []string) (fileLines, error) {
	if from == to {
		return fileLines{path: path}, nil
	}
	key := func(p string) moveKey { return moveKey{repoID: repoID, from: from, to: to, path: p} }
	if moved, ok := s.lineMoves.get(key(path)); ok {
		return moved, nil
	}
	missing := slices.DeleteFunc(slices.Clone(beside), func(p string) bool {
		_, ok := s.lineMoves.get(key(p))
		return ok
	})
	found := map[string]fileLines{}
	for held := range slices.Chunk(missing, MaxDiffPaths) {
		d, err := s.objects.Diff(ctx, repoID, DiffRequest{Base: from, Head: to, Paths: held})
		if errors.Is(err, ErrRefNotFound) {
			return fileLines{}, nil
		}
		if err != nil {
			return fileLines{}, fmt.Errorf("reading what became of lines of commit %s: %w", from, err)
		}
		for _, p := range held {
			found[p] = fileLines{path: p}
		}
		renamed := false
		for _, f := range d.Files {
			found[f.Path] = linesOf(f)
			renamed = renamed || f.Status == FileDeleted
		}
		if renamed {
			if err := s.renamed(ctx, repoID, from, to, found); err != nil {
				return fileLines{}, err
			}
		}
	}
	for p, moved := range found {
		s.lineMoves.put(key(p), moved)
	}
	return found[path], nil
}

// renamed fills in the files of found, which a diff held to their paths shows as deleted, that the whole diff from
// commit from to commit to shows as renamed: Git finds a rename only where it sees both of its paths.
func (s *Service) renamed(ctx context.Context, repoID uuid.UUID, from, to string, found map[string]fileLines) error {
	d, err := s.objects.Diff(ctx, repoID, DiffRequest{Base: from, Head: to})
	if err != nil {
		return fmt.Errorf("reading what commit %s renamed: %w", to, err)
	}
	for _, f := range d.Files {
		if _, asked := found[f.OldPath]; asked && f.Status == FileRenamed {
			found[f.OldPath] = linesOf(f)
		}
	}
	return nil
}
