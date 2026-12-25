package codetest

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
)

// Objects is a code.Objects in memory, the Git server's objects for tests: the files of each commit, by path, the
// branches and tags that name commits, the walk of history from each commit, newest first, and the messages of the
// commits a walk's query searches, by name. A path ending in
// Symlink holds a symlink, and one in Submodule a submodule. Every repository holds the same objects. Fail, when set,
// fails every read, merge and archiving. Merges lists the merges asked for; each answers its head as the commit its base
// is at. Archivings lists the branch archivings asked for; OnArchive, when set, answers each first, and one it fails isn't
// listed. Diffs lists the diffs asked for.
type Objects struct {
	Files      map[string]map[string]string
	Refs       map[string]string
	Logs       map[string][]code.LogEntry
	Messages   map[string]string
	Last       map[string]code.LastCommits
	Blames     map[string][]code.BlameRange
	Fail       error
	Merges     []code.MergeRequest
	Archivings []code.ArchiveRequest
	OnArchive  func(req code.ArchiveRequest) error
	Restorings []code.RestoreRequest
	OnRestore  func(req code.RestoreRequest) error
	Diffs      []code.DiffRequest
	Binary     []string   // the paths whose change a diff answers as a binary file's
	diffsMu    sync.Mutex // GraphQL resolves a query's fields at once, and two of them may ask for a diff
	Earlier    bool       // answers a walk of history as a Git server of an earlier release: neither filtered nor counted
	Opened     int        // the readers OpenObjects opened
	Closed     int        // the readers closed
}

// The suffixes of the paths Objects holds a symlink or a submodule at.
const (
	Symlink   = ".link"
	Submodule = ".module"
)

// NewObjects returns an Objects without commits.
func NewObjects() *Objects {
	return &Objects{Files: map[string]map[string]string{}, Refs: map[string]string{}, Logs: map[string][]code.LogEntry{},
		Messages: map[string]string{}, Last: map[string]code.LastCommits{}, Blames: map[string][]code.BlameRange{}}
}

// at is the key of what Objects holds for path at the commit named sha, beside the commit's own.
func at(sha, path string) string {
	return sha + "\x00" + path
}

// Commit records the files of the commit named sha, by path, and makes refs name it.
func (o *Objects) Commit(sha string, files map[string]string, refs ...string) {
	o.Files[sha] = files
	for _, ref := range refs {
		o.Refs[ref] = sha
	}
}

// History records the walk of history from the commit named sha, newest first, and makes refs name it.
func (o *Objects) History(sha string, log []code.LogEntry, refs ...string) {
	o.Logs[sha] = log
	for _, ref := range refs {
		o.Refs[ref] = sha
	}
}

// PathHistory records the walk of the history of path from the commit named sha, newest first.
func (o *Objects) PathHistory(sha, path string, log []code.LogEntry) {
	o.Logs[at(sha, path)] = log
}

// LastChanged records what last changed the directory at last.Path in the commit last.Commit names.
func (o *Objects) LastChanged(last code.LastCommits) {
	o.Last[at(last.Commit, last.Path)] = last
}

// Blamed records the runs of lines git blame tells for the file at path in the commit named sha.
func (o *Objects) Blamed(sha, path string, ranges []code.BlameRange) {
	o.Blames[at(sha, path)] = ranges
}

// resolve finds the commit ref names: a commit's full name, or a branch or a tag.
func (o *Objects) resolve(ref string) (string, map[string]string, error) {
	if o.Fail != nil {
		return "", nil, o.Fail
	}
	if files, ok := o.Files[ref]; ok {
		return ref, files, nil
	}
	if _, ok := o.Logs[ref]; ok {
		return ref, nil, nil
	}
	if sha, ok := o.Refs[ref]; ok {
		return sha, o.Files[sha], nil
	}
	return "", nil, code.ErrRefNotFound
}

// Tree lists the directory at path of the commit ref names, in no order.
func (o *Objects) Tree(_ context.Context, _ uuid.UUID, ref, path string) (code.Tree, error) {
	commit, files, err := o.resolve(ref)
	if err != nil {
		return code.Tree{}, err
	}
	if _, ok := files[path]; ok {
		return code.Tree{}, notTree(path)
	}
	tree := code.Tree{Commit: commit, Path: path, SHA: name("tree " + commit + ":" + path)}
	prefix := path + "/"
	if path == "" {
		prefix = ""
	}
	for p, content := range files {
		rest, ok := strings.CutPrefix(p, prefix)
		if !ok {
			continue
		}
		child, _, deeper := strings.Cut(rest, "/")
		e := code.Entry{Name: child, Path: prefix + child, Kind: kind(child), Mode: "100644", SHA: name(content), Size: int64(len(content))}
		if deeper {
			e = code.Entry{Name: child, Path: prefix + child, Kind: code.KindTree, Mode: "040000", SHA: name("tree " + commit + ":" + prefix + child)}
		}
		if !slices.ContainsFunc(tree.Entries, func(o code.Entry) bool { return o.Name == child }) {
			tree.Entries = append(tree.Entries, e)
		}
	}
	if len(tree.Entries) == 0 && path != "" {
		return code.Tree{}, code.ErrPathNotFound
	}
	return tree, nil
}

// Blob reads the file at path of the commit ref names, up to limit bytes.
func (o *Objects) Blob(_ context.Context, _ uuid.UUID, ref, path string, limit int64) (code.Blob, error) {
	commit, content, err := o.file(ref, path)
	if err != nil {
		return code.Blob{}, err
	}
	b := code.Blob{Commit: commit, Path: path, Kind: kind(path), Mode: "100644", SHA: name(content), Size: int64(len(content)), Content: []byte(content)}
	if b.Size > limit {
		b.Content, b.Truncated = b.Content[:limit], true
	}
	return b, nil
}

// Raw streams the file at path of the commit ref names.
func (o *Objects) Raw(_ context.Context, _ uuid.UUID, ref, path string) (code.Raw, error) {
	commit, content, err := o.file(ref, path)
	if err != nil {
		return code.Raw{}, err
	}
	return code.Raw{Commit: commit, Path: path, SHA: name(content), Size: int64(len(content)), Body: io.NopCloser(strings.NewReader(content))}, nil
}

// Log lists at most limit of the walk of history from the commit ref names, after the first skip: of path's, as
// PathHistory recorded it, when it names one.
func (o *Objects) Log(_ context.Context, _ uuid.UUID, q code.LogQuery) (code.Log, error) {
	commit, _, err := o.resolve(q.Ref)
	if err != nil {
		return code.Log{}, err
	}
	log := o.Logs[commit]
	if q.Path != "" {
		log = o.Logs[at(commit, q.Path)]
	}
	if q.Grep != "" && !o.Earlier {
		log = slices.DeleteFunc(slices.Clone(log), func(e code.LogEntry) bool { return !Holds(o.Messages[e.SHA], q.Grep) })
	}
	out := code.Log{Commit: commit}
	if q.Count && !o.Earlier {
		n := len(log)
		out.Total = &n
	}
	log = log[min(q.Skip, len(log)):]
	out.Entries = slices.Clone(log[:min(q.Limit, len(log))])
	return out, nil
}

// LastCommits answers what LastChanged recorded for the directory at path in the commit ref names, or nothing changed
// it.
func (o *Objects) LastCommits(ctx context.Context, repoID uuid.UUID, ref, path string) (code.LastCommits, error) {
	tree, err := o.Tree(ctx, repoID, ref, path)
	if err != nil {
		return code.LastCommits{}, err
	}
	if last, ok := o.Last[at(tree.Commit, path)]; ok {
		return last, nil
	}
	return code.LastCommits{Commit: tree.Commit, Path: path, Entries: map[string]string{}}, nil
}

// Blame answers the runs Blamed recorded for the file at path in the commit ref names, or one run of all its lines
// that names the commit itself.
func (o *Objects) Blame(_ context.Context, _ uuid.UUID, ref, path string) (code.Blame, error) {
	commit, content, err := o.file(ref, path)
	if err != nil {
		return code.Blame{}, err
	}
	if ranges, ok := o.Blames[at(commit, path)]; ok {
		return code.Blame{Commit: commit, Path: path, Ranges: slices.Clone(ranges)}, nil
	}
	blame := code.Blame{Commit: commit, Path: path, Ranges: []code.BlameRange{}}
	if lines := strings.Count(strings.TrimSuffix(content, "\n"), "\n") + 1; content != "" {
		blame.Ranges = append(blame.Ranges, code.BlameRange{SHA: commit, Start: 1, Lines: lines})
	}
	return blame, nil
}

// Paths answers the path of every file and symlink in the commit ref names, in path order, up to code.MaxPaths.
func (o *Objects) Paths(_ context.Context, _ uuid.UUID, ref string) (code.Paths, error) {
	commit, files, err := o.resolve(ref)
	if err != nil {
		return code.Paths{}, err
	}
	paths := []string{}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		if kind(p) != code.KindSubmodule {
			paths = append(paths, p)
		}
	}
	return code.Paths{Commit: commit, Paths: paths[:min(len(paths), code.MaxPaths)], Truncated: len(paths) > code.MaxPaths}, nil
}

// file finds the file at path of the commit ref names.
func (o *Objects) file(ref, path string) (string, string, error) {
	commit, files, err := o.resolve(ref)
	if err != nil {
		return "", "", err
	}
	content, ok := files[path]
	switch {
	case ok && kind(path) == code.KindSubmodule:
		return "", "", code.ErrSubmodule
	case ok:
		return commit, content, nil
	}
	for p := range files {
		if strings.HasPrefix(p, path+"/") {
			return "", "", code.ErrNotBlob
		}
	}
	return "", "", code.ErrPathNotFound
}

// notTree is the error of a tree asked of a file's path.
func notTree(path string) error {
	if kind(path) == code.KindSubmodule {
		return code.ErrSubmodule
	}
	return code.ErrNotTree
}

// kind is the kind of the entry at path.
func kind(path string) code.EntryKind {
	switch {
	case strings.HasSuffix(path, Symlink):
		return code.KindSymlink
	case strings.HasSuffix(path, Submodule):
		return code.KindSubmodule
	}
	return code.KindBlob
}

// name is an object's name made from its content, as Git makes one.
func name(content string) string {
	sum := sha1.Sum([]byte(content))
	return hex.EncodeToString(sum[:])
}

// Merge records req and answers its head as the commit its base is at, as a fast-forward would.
func (o *Objects) Merge(_ context.Context, _ uuid.UUID, req code.MergeRequest) (code.MergeResult, error) {
	if o.Fail != nil {
		return code.MergeResult{}, o.Fail
	}
	o.Merges = append(o.Merges, req)
	return code.MergeResult{Base: req.Base, Head: req.Head, Commit: req.Head}, nil
}

// Diff compares the files of the commits req names, file by file in path order: each changed file is one hunk of its
// old lines removed and its new ones added, or, for CountsOnly, none, each counted as left out; for WhitespaceIgnored,
// a file whose change is whitespace alone is left out. A file is generated by its path and its first lines alone, as
// no .gitattributes says anything here. Commits here have no history, so a merge base is the base itself; Diffs lists
// the diffs asked for.
func (o *Objects) Diff(_ context.Context, _ uuid.UUID, req code.DiffRequest) (code.Diff, error) {
	o.diffsMu.Lock()
	o.Diffs = append(o.Diffs, req)
	o.diffsMu.Unlock()
	head, after, err := o.resolve(req.Head)
	if err != nil {
		return code.Diff{}, err
	}
	d := code.Diff{Head: head}
	before := map[string]string{}
	if req.Base != "" {
		if d.Base, before, err = o.resolve(req.Base); err != nil {
			return code.Diff{}, err
		}
	}
	if req.FromMergeBase {
		d.BaseTip = d.Base
	}
	paths := slices.Collect(maps.Keys(before))
	for p := range after {
		if _, ok := before[p]; !ok {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	for _, p := range paths {
		if !heldTo(p, req.Paths) {
			continue
		}
		old, had := before[p]
		content, has := after[p]
		if had && has && (old == content || req.WhitespaceIgnored && withoutWhitespace(old) == withoutWhitespace(content)) {
			continue
		}
		f := fileDiff(p, old, had, content, has)
		if slices.Contains(o.Binary, p) {
			f.Binary, f.Hunks, f.Additions, f.Deletions = true, nil, 0, 0
		}
		d.Files = append(d.Files, f)
		d.Additions += f.Additions
		d.Deletions += f.Deletions
	}
	if req.CountsOnly {
		d.Files, d.FilesLeftOut = nil, len(d.Files)
	}
	return d, nil
}

// withoutWhitespace is s with its whitespace left out, as a diff that ignores whitespace compares it.
func withoutWhitespace(s string) string {
	return strings.Join(strings.Fields(s), "")
}

// heldTo says whether a diff held to paths shows the file at path: every file when paths names none, and otherwise one
// that is a path, or under a directory that is, as Git takes them literally.
func heldTo(path string, paths []string) bool {
	return len(paths) == 0 || slices.ContainsFunc(paths, func(held string) bool {
		return path == held || strings.HasPrefix(path, held+"/")
	})
}

// fileDiff is the change at path from old, when the base had it, to content, when the head has it: one hunk, and
// generated by its path and the content it has after, or before when it is deleted.
func fileDiff(path, old string, had bool, content string, has bool) code.FileDiff {
	f := code.FileDiff{Status: code.FileModified, Path: path, OldMode: "100644", Mode: "100644",
		Generated: code.Generated(path, code.AttributeUnspecified, []byte(content))}
	switch {
	case !had:
		f.Status, f.OldMode = code.FileAdded, ""
	case !has:
		f.Status, f.Mode = code.FileDeleted, ""
		f.Generated = code.Generated(path, code.AttributeUnspecified, []byte(old))
	}
	h := code.Hunk{OldStart: 1, NewStart: 1}
	for i, line := range lines(old) {
		h.Lines = append(h.Lines, code.DiffLine{Kind: code.LineRemoved, Old: i + 1, Text: line})
		h.OldLines++
	}
	for i, line := range lines(content) {
		h.Lines = append(h.Lines, code.DiffLine{Kind: code.LineAdded, New: i + 1, Text: line})
		h.NewLines++
	}
	f.Deletions, f.Additions, f.Hunks = h.OldLines, h.NewLines, []code.Hunk{h}
	return f
}

// lines splits content into its lines, without their newlines.
func lines(content string) []string {
	if content == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(content, "\n"), "\n")
}

// ArchiveBranch records the archiving asked for.
func (o *Objects) ArchiveBranch(_ context.Context, _ uuid.UUID, req code.ArchiveRequest) error {
	if o.Fail != nil {
		return o.Fail
	}
	if o.OnArchive != nil {
		if err := o.OnArchive(req); err != nil {
			return err
		}
	}
	o.Archivings = append(o.Archivings, req)
	return nil
}

// RestoreBranch records the restoring asked for.
func (o *Objects) RestoreBranch(_ context.Context, _ uuid.UUID, req code.RestoreRequest) error {
	if o.Fail != nil {
		return o.Fail
	}
	if o.OnRestore != nil {
		if err := o.OnRestore(req); err != nil {
			return err
		}
	}
	o.Restorings = append(o.Restorings, req)
	return nil
}
