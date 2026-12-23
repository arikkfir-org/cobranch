package code

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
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
// commit SHA, which is the diff's head, or, for lines the branch removes, its base, as Side says. Changed says that
// the lines were rewritten since the anchor's commit, and these took their place
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/reviews.mdx, "Where a thread's lines are now").
type Position struct {
	Side      Side
	SHA       string
	Path      string
	StartLine int
	EndLine   int
	Changed   bool
}

// block is a run of lines a change replaced: the removed lines of the old file from line old, and the added lines of
// the new from line new that took their place, each by what its text weighs (weigh); with none removed, the added
// lines came in before line old.
type block struct {
	old, new int
	was, now []uint64
}

// weigh is a number for a line's text less the space around it, the same for the same text: lines are compared and
// followed by it, without their text being kept. It is even for a line too short to tell where it went, such as a
// closing brace, and odd for any other (telling).
func weigh(text string) uint64 {
	text = strings.TrimSpace(text)
	h := fnv.New64a()
	_, _ = h.Write([]byte(text)) // a hash's Write never fails
	if len(text) < 8 {
		return h.Sum64() &^ 1
	}
	return h.Sum64() | 1
}

// telling reports whether weight is of a line long enough to follow.
func telling(weight uint64) bool { return weight&1 == 1 }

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
		moved.blocks = append(moved.blocks, blocksOf(h)...)
	}
	return moved
}

// blocksOf is the blocks of hunk h: its runs of removed and added lines.
func blocksOf(h Hunk) []block {
	var blocks []block
	next, nextNew, open := h.OldStart, h.NewStart, false
	if h.OldLines == 0 {
		next++ // git names the line before the one a hunk without old lines comes in at
	}
	if h.NewLines == 0 {
		nextNew++
	}
	for _, l := range h.Lines {
		if l.Kind == LineContext {
			next, nextNew, open = l.Old+1, l.New+1, false
			continue
		}
		if !open {
			blocks, open = append(blocks, block{old: next, new: nextNew}), true
		}
		b := &blocks[len(blocks)-1]
		if l.Kind == LineRemoved {
			b.was = append(b.was, weigh(l.Text))
			next = l.Old + 1
		} else {
			b.now = append(b.now, weigh(l.Text))
			nextNew = l.New + 1
		}
	}
	return blocks
}

// fate is what became of lines from one commit to another.
type fate int

// The fates of lines: lost, with nothing in their place; kept, untouched, where the changes around them left them;
// followed, removed where they were and found word for word where the change added them; and changed, rewritten,
// at the lines that took their place.
const (
	lost fate = iota
	kept
	followed
	changed
)

// Relocate answers where lines start to end of f's old file are in its new one, whether what is there differs from
// them, and whether anything is: see fileLines' relocate.
func (f FileDiff) Relocate(start, end int) (newStart, newEnd int, rewritten, ok bool) {
	newStart, newEnd, how := linesOf(f).relocate(start, end)
	return newStart, newEnd, how == changed, how != lost
}

// relocate answers where lines start to end of the old file are in the new, and how they got there: kept, shifted
// by the blocks before them, while no block replaced one of them or put lines between them; otherwise where the
// lines they were went (went), or lost once the file is gone.
func (moved fileLines) relocate(start, end int) (newStart, newEnd int, how fate) {
	if moved.path == "" {
		return 0, 0, lost
	}
	shift := 0
	for _, b := range moved.blocks {
		if b.old > end {
			break
		}
		if b.old+len(b.was) > start || (len(b.was) == 0 && b.old > start) {
			return moved.went(b, start, end)
		}
		shift += len(b.now) - len(b.was)
	}
	return start + shift, end + shift, kept
}

// went answers where lines start to end went, which b, the first block to touch them, replaced or came in between.
// Lines that b removed with nothing in their place are looked for where the change added them (found). Any others
// are at the lines that took their place: from where the first of them that has a place is, to where the last is.
func (moved fileLines) went(b block, start, end int) (newStart, newEnd int, how fate) {
	if len(b.now) == 0 && start >= b.old && end < b.old+len(b.was) {
		return moved.found(b, start-b.old, end-b.old)
	}
	for ; start <= end; start++ {
		if newStart = moved.placeOf(start); newStart > 0 {
			break
		}
	}
	for ; end >= start; end-- {
		if newEnd = moved.placeOf(end); newEnd > 0 {
			break
		}
	}
	if start > end {
		return 0, 0, lost
	}
	if at := newStart - b.new; start >= b.old && end < b.old+len(b.was) && newEnd-newStart == end-start &&
		slices.Equal(b.was[start-b.old:end-b.old+1], b.now[at:at+end-start+1]) {
		return newStart, newEnd, followed // rewritten in the space around their text alone
	}
	return newStart, newEnd, changed
}

// placeOf is the line of the new file that line of the old is at, or that took its place: in a block, the added
// line as far into it, or its last; 0 for a line removed with nothing in its place.
func (moved fileLines) placeOf(line int) int {
	shift := 0
	for _, b := range moved.blocks {
		if b.old > line {
			break
		}
		if line < b.old+len(b.was) {
			if len(b.now) == 0 {
				return 0
			}
			return b.new + min(line-b.old, len(b.now)-1)
		}
		shift += len(b.now) - len(b.was)
	}
	return line + shift
}

// maxFollowed is how far from lines, in the run removed with them, found looks for a line to follow.
const maxFollowed = 32

// found answers where the removed lines first to last of b, counted from 0, are among the lines the change added:
// a block moved elsewhere in its file. It follows the first of them whose text an added line has, then the lines
// removed beside them, nearest first, since a block may be rewritten on its way; of several added lines with that
// text, the one nearest to where b was. The lines are then as far from it as they were, within the added run it is
// in, and changed unless that run has their very text there. Lines too short to tell apart lead nowhere.
func (moved fileLines) found(b block, first, last int) (newStart, newEnd int, how fate) {
	for _, i := range nearest(first, last, len(b.was)) {
		if !telling(b.was[i]) {
			continue
		}
		var to *block
		at := 0
		for c := range moved.blocks {
			for j, w := range moved.blocks[c].now {
				if line := moved.blocks[c].new + j; w == b.was[i] && (to == nil || abs(line-b.new) < abs(at-b.new)) {
					to, at = &moved.blocks[c], line
				}
			}
		}
		if to == nil {
			continue
		}
		length := min(last-first+1, len(to.now))
		newStart = min(max(at-(i-first), to.new), to.new+len(to.now)-length)
		if length == last-first+1 && slices.Equal(b.was[first:last+1], to.now[newStart-to.new:newStart-to.new+length]) {
			return newStart, newStart + length - 1, followed
		}
		return newStart, newStart + length - 1, changed
	}
	return 0, 0, lost
}

// nearest is the numbers from first to last, then those beside them from 0 up to n, nearest first, maxFollowed away
// at most.
func nearest(first, last, n int) []int {
	order := make([]int, 0, last-first+1+2*maxFollowed)
	for i := first; i <= last; i++ {
		order = append(order, i)
	}
	for d := 1; d <= maxFollowed; d++ {
		if first-d >= 0 {
			order = append(order, first-d)
		}
		if last+d < n {
			order = append(order, last+d)
		}
	}
	return order
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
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
// branch no longer shows, removed since their commit with nothing in their place or in a commit the repository lost, and for every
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

// positions places anchors in the diff req asks for: at its head while their lines are kept there, those that aren't
// at its base, where the lines the diff removes are, and the rest at the head again, where their lines moved to or
// what took their place is. The base is read with a count of the files those anchors name alone. An anchor in a
// file whose change to the head can't be read has no position: its lines aren't known to be removed.
func (s *Service) positions(ctx context.Context, repoID uuid.UUID, req DiffRequest, anchors []Anchor) ([]*Position, error) {
	positions, unread, moved := make([]*Position, len(anchors)), make([]bool, len(anchors)), make([]*Position, len(anchors))
	if err := s.place(ctx, repoID, req.Head, SideHead, anchors, positions, moved, unread); err != nil {
		return nil, err
	}
	if err := s.placeAtBase(ctx, repoID, req, anchors, positions, unread); err != nil {
		return nil, err
	}
	for i, p := range positions {
		if p == nil {
			positions[i] = moved[i]
		}
	}
	return positions, nil
}

// placeAtBase places at the base of the diff req asks for the anchors that have no position yet and whose lines are
// kept there.
func (s *Service) placeAtBase(ctx context.Context, repoID uuid.UUID, req DiffRequest, anchors []Anchor, positions []*Position, unread []bool) error {
	var gone []string
	for i, a := range anchors {
		if positions[i] == nil && !unread[i] && !slices.Contains(gone, a.Path) && len(gone) < MaxDiffPaths {
			gone = append(gone, a.Path)
		}
	}
	if len(gone) == 0 {
		return nil
	}
	req.Paths, req.CountsOnly = gone, true
	ends, err := s.objects.Diff(ctx, repoID, req)
	if err != nil {
		return fmt.Errorf("reading the diff's base: %w", err)
	}
	if ends.Base == "" {
		return nil
	}
	return s.place(ctx, repoID, ends.Base, SideBase, anchors, positions, make([]*Position, len(anchors)), unread)
}

// place fills in the position at commit to, a diff's side, of each of anchors that has none yet and whose lines are
// kept there, and in moved that of each whose lines moved there or were rewritten; it marks as unread those in a
// file whose change can't be read, which it places no more.
func (s *Service) place(ctx context.Context, repoID uuid.UUID, to string, side Side, anchors []Anchor, positions, moved []*Position, unread []bool) error {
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
		lines, err := s.moved(ctx, repoID, a.SHA, to, a.Path, paths[a.SHA])
		if err != nil {
			return err
		}
		unread[i] = lines.unread
		start, end, how := lines.relocate(a.StartLine, a.EndLine)
		p := &Position{Side: side, SHA: to, Path: lines.path, StartLine: start, EndLine: end, Changed: how == changed}
		switch how {
		case kept:
			positions[i] = p
		case followed, changed:
			moved[i] = p
		case lost:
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
